# callPackage-style, so `.override { buildGoModule = …; }` swaps the Go.
{
  lib,
  buildGoModule,
  callPackage,
  runCommand,
  makeWrapper,
  tailwindcss_4,
  woff2,
  elmPackages,
  esbuild,
  fetchYarnDeps,
  yarnConfigHook,
  nodejs,
}:
let
  fs = lib.fileset;
  hashes = builtins.fromJSON (builtins.readFile ./flakehashes.json);

  # serve shells out to it; the wrapper below carries it.
  vips = callPackage ./nix/vips.nix { };

  goBuild = buildGoModule {
    pname = "asparges";
    version = "0-unstable-2026-12-01";
    src = fs.toSource {
      root = ./.;
      fileset = fs.unions [
        ./go.mod
        ./go.sum
        (fs.fileFilter (f: f.hasExt "go") ./.)
        # Embedded: the schema, the pages' words and the committed files;
        # static/dist comes from withStatic.
        ./db/schema.sql
        ./content
        ./static/files
        # cmd/asparges' tests read the module, to keep every serve flag settable
        # there, and import the images package's photos.
        ./nix/module.nix
        ./images/testdata
      ];
    };
    vendorHash = hashes.vendor.sri;
    env.CGO_ENABLED = 0;
    subPackages = [ "cmd/asparges" ];
  };

  # static/dist is built here and copied in before go:embed sees it, for the
  # binary and for every Go check. Locally `go generate ./static` runs the same
  # build.sh. Photos are their own derivation so a Go edit (which can change
  # the class list) never re-encodes them.
  # pre runs in the copied tree before build.sh, e.g. to install an app's
  # pinned npm packages.
  staticStepWith =
    pre: name: step: inputs: tools:
    runCommand "asparges-static-${name}"
      {
        src = fs.toSource {
          root = ./.;
          fileset = fs.unions ([ ./static/build.sh ] ++ inputs);
        };
        nativeBuildInputs = tools;
      }
      ''
        cp -r $src/. . && chmod -R u+w .
        ${pre}
        cd static
        bash build.sh $out ${step}
      '';
  staticStep = staticStepWith "";
  staticCSS =
    staticStep "css" "css fonts"
      (
        [
          ./static/input.css
          ./static/admin-input.css
          ./static/theme.css
          ./static/fonts-src
        ]
        # Tailwind scans Go and Elm sources for class names (input.css
        # @source picks the folders); photos stay cached either way.
        ++ [ (fs.fileFilter (f: f.hasExt "go" || f.hasExt "elm") ./.) ]
      )
      [
        tailwindcss_4
        woff2
      ];
  staticPhotos =
    staticStep "photos" "photos"
      [ ./static/photos-src ]
      [
        (lib.getBin vips)
        imagesbuild
      ];

  # The Elm apps: elm/<app>, each with its own elm.json and the packages
  # elm2nix pinned next to it (elm-srcs.nix, registry.dat), so apps keep
  # their dependencies apart. Adding an app is adding its name here.
  elmApps = [
    "gallery"
    "calendar"
    "admin"
  ];
  # Elm 0.19.2 exactly, as the apps' elm.json and the package cache below
  # say; another fails offline naming no version.
  elmHome =
    app:
    assert lib.assertMsg (elmPackages.elm.version == "0.19.2")
      "asparges: the Elm apps need Elm 0.19.2, and this nixpkgs has ${elmPackages.elm.version}; build the flake's packages.<system>.default instead";
    elmPackages.fetchElmDeps {
      elmVersion = "0.19.2";
      elmPackages = import (./elm + "/${app}/elm-srcs.nix");
      registryDat = ./elm + "/${app}/registry.dat";
    };
  # build.sh's <app> step, offline: <app>.js for static/dist. An app with a
  # yarn.lock (its boot.js bundles npm packages) gets them from fetchYarnDeps,
  # pinned by its hash in flakehashes.json.
  elmApp =
    app:
    let
      dir = ./elm + "/${app}";
      yarn = builtins.pathExists (dir + "/yarn.lock");
      yarnDeps = fetchYarnDeps {
        # A fixed-output path is found by name and hash alone: naming it after
        # yarn.lock makes a stale hash fail instead of reusing old packages
        # from the store.
        name = "yarn-${app}-${builtins.substring 0 16 (builtins.hashFile "sha256" (dir + "/yarn.lock"))}";
        yarnLock = dir + "/yarn.lock";
        hash = hashes.yarn.${app};
      };
    in
    (staticStepWith
      (lib.optionalString yarn ''
        export HOME=$TMPDIR
        (cd elm/${app} && yarnOfflineCache=${yarnDeps} yarnConfigHook)
      '')
      "elm-${app}"
      app
      [ dir ]
      (
        [
          elmPackages.elm
          esbuild
        ]
        ++ lib.optionals yarn [
          yarnConfigHook
          nodejs
        ]
      )
    ).overrideAttrs
      (old: {
        buildCommand = elmHome app + old.buildCommand;
      });
  elmTest =
    app:
    runCommand "asparges-elm-test-${app}"
      {
        src = ./elm + "/${app}";
        nativeBuildInputs = [
          elmPackages.elm
          elmPackages.elm-test-rs
          nodejs # elm-test-rs runs the compiled suite on node
        ];
      }
      ''
        ${elmHome app}
        cp -r $src/. . && chmod -R u+w .
        elm-test-rs --offline --compiler ${elmPackages.elm}/bin/elm
        touch $out
      '';

  withStatic =
    drv:
    drv.overrideAttrs (old: {
      postPatch = (old.postPatch or "") + ''
        mkdir -p static/dist
        cp -r ${staticCSS}/. ${staticPhotos}/. ${
          lib.concatMapStringsSep " " (app: "${elmApp app}/.") elmApps
        } static/dist/
        chmod -R u+w static/dist
      '';
    });

  # imagesbuild runs the images pipeline in staticPhotos. It is its own binary
  # because asparges embeds its output, so it starts from the plain Go build
  # (no withStatic), reuses that vendor tree and sees only images/: unrelated
  # Go edits do not re-encode the photos.
  imagesbuild = goBuild.overrideAttrs (_: {
    pname = "asparges-imagesbuild";
    src = fs.toSource {
      root = ./.;
      fileset = fs.unions [
        ./go.mod
        ./go.sum
        ./cmd/imagesbuild
        (fs.fileFilter (f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name) ./images)
      ];
    };
    subPackages = [ "cmd/imagesbuild" ];
    inherit (goBuild) goModules;
    meta.mainProgram = "imagesbuild";
  });

  # The dashboard generator is its own build so the Grafana Foundation SDK
  # stays out of the service binary.
  dashboard = goBuild.overrideAttrs (_: {
    pname = "asparges-dashboard";
    subPackages = [ "cmd/dashboard" ];
    meta.mainProgram = "dashboard";
  });
in
(withStatic goBuild).overrideAttrs (old: {
  nativeBuildInputs = (old.nativeBuildInputs or [ ]) ++ [ makeWrapper ];
  # The tests take in and sweep photos with the real vips.
  nativeCheckInputs = (old.nativeCheckInputs or [ ]) ++ [ (lib.getBin vips) ];
  postFixup = (old.postFixup or "") + ''
    wrapProgram $out/bin/asparges --prefix PATH : ${lib.getBin vips}/bin
  '';
  passthru = (old.passthru or { }) // {
    inherit
      vips
      imagesbuild
      dashboard
      staticPhotos
      withStatic
      ;
    tests = lib.genAttrs' elmApps (app: lib.nameValuePair "elm-test-${app}" (elmTest app));
  };
  meta = {
    description = "aspargesgaarden.no web server";
    homepage = "https://github.com/kradalby/asparges";
    # The code; NOTICE lists the embedded files it does not cover.
    license = lib.licenses.eupl12;
    mainProgram = "asparges";
  };
})
