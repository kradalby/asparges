{
  description = "asparges — aspargesgaarden.no: public site rendered in Go, tailnet-only admin";

  # Inputs are tack pins (.tack/pins.toml); `tack update` moves them. These
  # placeholders let a plain flake `follows` them (manic-systems/tack#260).
  inputs = {
    empty = {
      url = "file+https://raw.githubusercontent.com/NixOS/nixpkgs/619c39f6eac5d1ed6b8f073a9414baf7034b2356/nixos/tests/empty-file";
      flake = false;
    };
    nixpkgs.follows = "empty";
    go.follows = "empty";
    flake-utils.follows = "empty";
  };
  outputs =
    { self, ... }@args:
    let
      inputs = (import ./.tack) {
        overrides = args.tackOverrides or { };
        flakeInputs = args;
      };
      inherit (inputs)
        nixpkgs
        flake-utils
        kranix
        headscale
        ;
      hashes = builtins.fromJSON (builtins.readFile ./flakehashes.json);
      kn = kranix.lib;
      callApp = pkgs: kn.callGoApp pkgs inputs.go ./package.nix { };
    in
    {
      # Builds where final's Elm is 0.19.2 (see nix/module.nix).
      overlays.default = final: _: { asparges = callApp final; };
      nixosModules.default = import ./nix/module.nix callApp;

      # The alert rules for one host, a file for services.prometheus.ruleFiles:
      # job is its scrape job; calendar, whether it sets calendarURL.
      lib.prometheusRules =
        {
          pkgs,
          job,
          calendar,
        }:
        pkgs.runCommand "asparges-alert-rules.yaml" { } ''
          ${
            self.packages.${pkgs.stdenv.hostPlatform.system}.dashboard
          }/bin/dashboard -alerts ${pkgs.lib.escapeShellArg job} ${pkgs.lib.optionalString calendar "-calendar"} > $out
        '';
    }
    # eachDefaultSystem still lists x86_64-darwin, which nixpkgs 26.11 dropped:
    # evaluating any output for it throws.
    // flake-utils.lib.eachSystem [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" ] (
      system:
      let
        pkgs = nixpkgs.legacyPackages.${system};
        inherit (pkgs) lib;
        asparges = callApp pkgs;
        inherit (asparges)
          vips
          imagesbuild
          dashboard
          staticPhotos
          withStatic
          ;
        # Running the generator is the validation: a dashboard that does not
        # build exits non-zero and fails the derivation.
        grafanaDashboards = pkgs.runCommand "asparges-grafana-dashboards" { } ''
          mkdir -p $out
          ${dashboard}/bin/dashboard > $out/asparges.json
        '';

        common = {
          inherit pkgs;
          root = ./.;
          pname = "asparges";
          vendorHash = hashes.vendor.sri;
          # go.dev's newest Go; nixpkgs lags it.
          goSource = inputs.go;
          package = asparges;
          # db/db.go embeds schema.sql; kranix' source filter keeps only
          # .go files, so the schema has to be added by hand. cmd/asparges'
          # tests read the module, to keep every serve flag settable there;
          # ui's read the lightbox's widest photo; server's, the API contract
          # every code it sends must be in, and the app's copy of its examples.
          extraSrc = [
            ./db/schema.sql
            ./nix/module.nix
            ./elm/gallery/src/Lightbox.elm
            ./docs/admin-api.md
            ./elm/admin/tests/ApiExamples.elm
          ];
          # Committed embedded files; static/dist comes from withStatic.
          embedDirs = [
            ./content
            ./static/files
          ];

          prettier = true;
          # Pulls .elm into the formatting check's source, so elm-format sees
          # the Elm apps instead of silently checking nothing.
          fmtExts = [ "elm" ];
          treefmtExtra = {
            programs.elm-format.enable = true;
            programs.rumdl-check.enable = true;
            # prettier reads .editorconfig and walks past the repo root to find
            # one, so a developer's ~/.editorconfig would restyle files the
            # sandboxed check sees differently. Pin it off.
            settings.formatter.prettier.options = [ "--no-editorconfig" ];
            # Mistakes prettier formats around: broken links and tables, and HTML
            # or bare addresses, which the pages would drop or show as text.
            settings.formatter.rumdl-check.options = [
              "--isolated"
              "--enable=MD001,MD011,MD033,MD034,MD042,MD045,MD051,MD052,MD056"
            ];
            # Golden files are byte-exact renderer output, one tag per line.
            settings.global.excludes = [ "**/testdata/**" ];
          };
        };
        tools = kn.goDevTools common;
      in
      {
        packages = {
          default = asparges;
          inherit
            vips
            imagesbuild
            dashboard
            grafanaDashboards
            ;
          photo-variants = staticPhotos;
        }
        # The NixOS module and systemd-run need a Linux system.
        // lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux {
          hardening-smoke = import ./nix/hardening-smoke.nix {
            inherit
              pkgs
              self
              nixpkgs
              system
              ;
          };
        };
        formatter = kn.formatter common;
        devShells.default = pkgs.mkShell {
          packages = [
            tools.go
            tools.gopls
            tools.golangci-lint
            tools.gofumpt
            tools.govulncheck
            pkgs.sqlc
            (kn.formatter common)
            pkgs.prek
            pkgs.gnumake

            pkgs.elmPackages.elm
            pkgs.elmPackages.elm-format
            pkgs.elmPackages.elm-json
            pkgs.elmPackages.elm-test-rs
            pkgs.elm2nix
            pkgs.nodejs
            pkgs.yarn
            pkgs.esbuild
            pkgs.tailwindcss_4
            pkgs.woff2

            (lib.getBin vips)
          ];
          shellHook = ''
            # Never fetch a toolchain: a go.mod ahead of the pinned Go must be a
            # loud error, not a silent download from go.dev outside the store.
            export GOTOOLCHAIN=local
          '';
        };
        checks = {
          build = asparges;
          gotest = withStatic (
            kn.goTest (
              common
              // {
                goRace = true;
                # Tests that lean on each other's leftovers fail here, not later.
                testFlags = [ "-shuffle=on" ];
                # The images tests run the real vips on testdata/.
                nativeCheckInputs = [ (lib.getBin vips) ];
              }
            )
          );
          photo-variants = staticPhotos;
          inherit grafanaDashboards;
          # A rule changes only with its promtool test, and an alert with no
          # test is not done.
          alerts =
            let
              rules =
                calendar:
                self.lib.prometheusRules {
                  inherit pkgs calendar;
                  job = "asparges";
                };
            in
            pkgs.runCommand "asparges-alert-tests" { nativeBuildInputs = [ pkgs.prometheus.cli ]; } ''
              mkdir work && cd work
              cp ${rules true} rules.yaml
              cp ${./cmd/dashboard/alerts.test.yaml} alerts.test.yaml
              promtool check rules rules.yaml ${rules false}
              promtool test rules alerts.test.yaml
              for a in $(sed -n 's/^ *- alert: //p' rules.yaml); do
                grep -q "alertname: $a\$" alerts.test.yaml || {
                  echo "$a has no test in cmd/dashboard/alerts.test.yaml" >&2
                  exit 1
                }
              done
              touch $out
            '';
          golangci-lint = withStatic (kn.goLint common);
          formatting = kn.goFormat common;
          # db/dbsqlc is sqlc output with no //go:generate directive, so the
          # drift check runs sqlc itself over the config, schema and queries.
          generate = kn.goGenerate (
            common
            // {
              extraSrc = common.extraSrc ++ [
                ./sqlc.yaml
                ./db/queries
              ];
              nativeCheckInputs = [ pkgs.sqlc ];
              generateCommand = "sqlc generate";
            }
          );
        }
        // asparges.tests
        # NixOS module evaluation needs a Linux system.
        // lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux {
          module-eval = import ./nix/module-eval.nix {
            inherit
              pkgs
              self
              nixpkgs
              system
              ;
          };
        }
        # VM tests run on x86_64-linux only; on aarch64, where the server
        # runs, hardening-smoke checks the unit's sandbox instead.
        // lib.optionalAttrs (system == "x86_64-linux") {
          vm-basic = pkgs.testers.nixosTest (
            import ./nix/tests/basic.nix {
              inherit pkgs vips;
              module = self.nixosModules.default;
            }
          );
          vm-tsnet = pkgs.testers.nixosTest (
            import ./nix/tests/tsnet.nix {
              inherit pkgs;
              module = self.nixosModules.default;
              headscaleTestkit = headscale.nixosModules.testkit;
              headscaleTestkitPeer = headscale.nixosModules.testkit-peer;
            }
          );
        };
      }
    );
}
