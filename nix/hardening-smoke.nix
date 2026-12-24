# The service's own sandbox on a real kernel: taking photos in, then building
# and serving every kind of variant, under systemd-run with the module's
# hardening, so a syscall, W^X mapping or decoder path that only one
# architecture takes fails here and not on deploy. It needs root and a running systemd, so it is a program CI
# runs on the runner, not a check inside the nix sandbox.
{
  pkgs,
  self,
  nixpkgs,
  system,
}:
let
  inherit (pkgs) lib;

  svc =
    (import (nixpkgs + "/nixos/lib/eval-config.nix") {
      inherit system;
      modules = [
        self.nixosModules.default
        {
          boot.loader.grub.enable = false;
          fileSystems."/" = {
            device = "/dev/sda1";
            fsType = "ext4";
          };
          system.stateVersion = lib.trivial.release;
          services.asparges.enable = true;
        }
      ];
    }).config.systemd.services.asparges;

  # What makes a run a run; the rest of serviceConfig is the sandbox under
  # test. DynamicUser stands in for the module's static user.
  runOwn = [
    "ExecStart"
    "User"
    "Group"
    "StateDirectory"
    "Restart"
    "RestartSec"
  ];
  value =
    v:
    if lib.isList v then
      lib.concatStringsSep " " v
    else if lib.isBool v then
      lib.boolToString v
    else
      toString v;
  props = lib.escapeShellArgs (
    lib.mapAttrsToList (k: v: "--property=${k}=${value v}") (removeAttrs svc.serviceConfig runOwn)
    ++ [
      "--property=DynamicUser=yes"
      "--property=StateDirectory=asparges-smoke"
      "--setenv=PATH=${svc.environment.PATH}"
    ]
  );

  # The photos serve's test data is made of (cmd/asparges/e2e.go): the
  # decoders an upload reaches, each large enough for every crop.
  photos = pkgs.linkFarm "asparges-photos" {
    "landskap.jpg" = ../images/testdata/upright.jpg;
    "kaker.jpg" = ../images/testdata/p3.jpg;
    "tunet.jpg" = ../images/testdata/rotated.heic;
    "kranser.jpg" = ../images/testdata/orient6.jpg;
    "portrett.jpg" = ../images/testdata/orient2.jpg;
    "plakat.jpg" = ../images/testdata/gps.jpg;
  };

  asparges = lib.getExe self.packages.${system}.default;
  data = "/var/lib/asparges-smoke";
in
pkgs.writeShellApplication {
  name = "asparges-hardening-smoke";
  runtimeInputs = [
    pkgs.curl
    pkgs.gnugrep
  ];
  # systemd-run is the host's: it has to talk to the running manager.
  text = ''
    systemctl stop asparges-smoke.service 2>/dev/null || true
    rm -rf /var/lib/private/asparges-smoke /var/lib/asparges-smoke

    # --max-time: a server that takes the connection and never answers
    # must not hold the runner.
    get() { curl -fsS --max-time 30 "$@"; }
    start() {
      systemd-run --unit=asparges-smoke --collect --quiet ${props} --setenv=TS_NO_LOGS_NO_SUPPORT=1 -- \
        ${asparges} serve --data-dir=${data} --listen-addr=127.0.0.1:8099 "$@"
      get --retry 60 --retry-delay 1 --retry-all-errors -o /dev/null http://127.0.0.1:8099/
    }
    trap 'systemctl stop asparges-smoke.service; journalctl -u asparges-smoke.service --no-pager | tail -n 50' EXIT

    # The listener opens once every photo is in.
    start --dev --e2e-fixtures=${photos}
    systemctl stop asparges-smoke.service
    # Not --dev: tsnet starts under the sandbox too (and, with no key, waits
    # for a login it never gets).
    start
    # serve builds every size at start; each picture answers once built.
    urls=$(get http://127.0.0.1:8099/galleri | grep -o '/img/[^"&, ]*' | sort -u || true)
    # The six photos, each in every format: an empty or short list would
    # pass the loop below without checking those photos.
    for ext in avif webp jpg; do
      n=$(grep "\.$ext\$" <<<"$urls" | cut -d/ -f4 | sort -u | wc -l || true)
      if [ "$n" != 6 ]; then
        echo "galleri lists $n photos as $ext, not 6:" "$urls" >&2
        exit 1
      fi
    done
    # The course's card, banner and share image: the cropped kinds.
    crops=$(get http://127.0.0.1:8099/arrangementer http://127.0.0.1:8099/arrangementer/2026/takkebakstkurs |
      grep -o '/img/[^"&, ]*' | grep -v /full- | sort -u || true)
    for kind in card banner share; do
      if ! grep -q "/$kind-" <<<"$crops"; then
        echo "the course shows no $kind picture:" "$crops" >&2
        exit 1
      fi
    done
    for u in $urls $crops; do
      get --retry 120 --retry-delay 1 --retry-all-errors -o /dev/null "http://127.0.0.1:8099$u"
    done
    systemctl is-active --quiet asparges-smoke.service
    echo "hardening smoke passed"
  '';
}
