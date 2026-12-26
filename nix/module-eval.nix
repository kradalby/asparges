# Eval-time smoke test for the NixOS module: assemble a minimal system and
# assert the rendered unit, so a broken option or service definition fails
# `nix flake check` without spinning up a VM.
{
  pkgs,
  self,
  nixpkgs,
  system,
}:
let
  inherit (pkgs) lib;

  configWith =
    extra: cfg:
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
          # Tracks the pinned nixpkgs so the module is checked against the
          # defaults a fresh install would get, not a frozen old release.
          system.stateVersion = lib.trivial.release;
          services.asparges = cfg;
        }
        extra
      ];
    }).config;
  configFor = configWith { };
  unitFor = cfg: (configFor cfg).systemd.services.asparges.serviceConfig;
  failedIn =
    extra: cfg: map (a: a.message) (lib.filter (a: !a.assertion) (configWith extra cfg).assertions);
  failedAssertions = failedIn { };
  refused = cfg: !(builtins.tryEval (unitFor ({ enable = true; } // cfg)).ExecStart).success;

  # A host nixpkgs with an Elm other than 0.19.2.
  elmAt = version: _: prev: {
    elmPackages = prev.elmPackages // {
      elm = prev.elmPackages.elm // {
        inherit version;
      };
    };
  };
  oldElm.nixpkgs.overlays = [ (elmAt "0.19.1") ];
  newElm.nixpkgs.overlays = [ (elmAt "0.19.3") ];

  default = unitFor { enable = true; };
  tmpfiles = (configFor { enable = true; }).systemd.tmpfiles.rules;

  custom = unitFor {
    enable = true;
    dataDir = "/var/lib/asparges-beta";
    hostname = "asparges-beta";
    listenAddr = "127.0.0.1:9000";
    baseURL = "https://beta.aspargesgaarden.no";
    noindex = true;
    umamiSiteId = "11111111-2222-4333-8444-555555555555";
    calendarURL = "https://calendar.example/ical/a%40b/basic.ics";
    logLevel = "debug";
    tailscaleKeyPath = "/run/agenix/asparges-tskey";
    environmentFile = "/run/agenix/asparges-env";
  };

  check = cond: msg: if cond then true else throw "module-eval: ${msg}";

  # The sandbox a decoder of uploads runs in. hardening-smoke runs whatever
  # the unit holds, so only this notices a line gone.
  hardening = {
    CapabilityBoundingSet = [ "CAP_NET_ADMIN" ];
    AmbientCapabilities = [ "CAP_NET_ADMIN" ];
    NoNewPrivileges = true;
    ProtectSystem = "strict";
    ProtectHome = true;
    PrivateTmp = true;
    PrivateDevices = true;
    ProtectKernelTunables = true;
    ProtectKernelModules = true;
    ProtectKernelLogs = true;
    ProtectControlGroups = true;
    ProtectClock = true;
    ProtectHostname = true;
    ProtectProc = "invisible";
    RestrictAddressFamilies = [
      "AF_UNIX"
      "AF_INET"
      "AF_INET6"
      "AF_NETLINK"
    ];
    RestrictNamespaces = true;
    RestrictRealtime = true;
    RestrictSUIDSGID = true;
    LockPersonality = true;
    MemoryDenyWriteExecute = true;
    NoExecPaths = [ "/" ];
    ExecPaths = [ "/nix/store" ];
    PrivateIPC = true;
    RemoveIPC = true;
    SystemCallArchitectures = "native";
    SystemCallFilter = [ "@system-service" ];
    SystemCallErrorNumber = "EPERM";
    UMask = "0007";
    # The database and image.key's folder: the service and litestream only.
    StateDirectoryMode = "2770";
  };

  # Every other line of the default unit. A line added, which could loosen
  # the sandbox (ReadWritePaths, BindPaths, DeviceAllow), fails until it is
  # listed here or in hardening.
  known = builtins.attrNames hardening ++ [
    "ExecStart"
    "Group"
    "KillMode"
    "MemoryMax"
    "OOMPolicy"
    "Restart"
    "RestartSec"
    "StateDirectory"
    "TimeoutStopSec"
    "User"
  ];
in
assert check (builtins.intersectAttrs hardening default == hardening)
  "the unit's sandbox lost or changed a line: ${
    builtins.toJSON (lib.filterAttrs (k: v: default.${k} or null != v) hardening)
  }";
assert check (lib.subtractLists known (builtins.attrNames default) == [ ])
  "the unit has lines nobody checked for the sandbox: ${toString (lib.subtractLists known (builtins.attrNames default))}";
assert check (
  lib.hasInfix "/bin/asparges serve " default.ExecStart
  && lib.hasInfix "--data-dir=/var/lib/asparges'" default.ExecStart
) "default ExecStart missing serve --data-dir: ${default.ExecStart}";
assert check (
  default.StateDirectory == "asparges"
) "default StateDirectory is ${default.StateDirectory}";
assert check (
  !lib.hasInfix "--tailscale-auth-key-path" default.ExecStart && !(default ? LoadCredential)
) "default must not wire an auth key credential: ${default.ExecStart}";
assert check (
  !lib.hasInfix "--noindex" default.ExecStart
) "the default must be indexable: ${default.ExecStart}";
assert check (lib.hasInfix "--log-level=info" default.ExecStart)
  "default ExecStart missing log-level: ${default.ExecStart}";
assert check (lib.hasInfix "--log-level=debug" custom.ExecStart)
  "custom ExecStart missing log-level: ${custom.ExecStart}";
assert check (
  !lib.hasInfix "--dev" default.ExecStart && !lib.hasInfix "--e2e-fixtures" default.ExecStart
) "the module must never reach the dev-only switches: ${default.ExecStart}";
assert check (
  !lib.hasInfix "--umami-site-id" default.ExecStart
) "the default must load no tracker: ${default.ExecStart}";
assert check (lib.hasInfix "--umami-site-id=11111111-2222-4333-8444-555555555555" custom.ExecStart)
  "custom ExecStart missing umami-site-id: ${custom.ExecStart}";
assert check
  (lib.hasInfix "--calendar-url=https://calendar.example/ical/a%%40b/basic.ics" custom.ExecStart)
  "custom ExecStart must pass calendar-url with % escaped for systemd: ${custom.ExecStart}";
assert check (
  !lib.hasInfix "--calendar-url" default.ExecStart
) "the default must read no calendar: ${default.ExecStart}";
assert check (lib.hasInfix "--noindex" custom.ExecStart)
  "custom ExecStart missing noindex: ${custom.ExecStart}";
assert check (lib.hasInfix "--hostname=asparges-beta" custom.ExecStart)
  "custom ExecStart missing hostname: ${custom.ExecStart}";
assert check (lib.hasInfix "--listen-addr=127.0.0.1:9000" custom.ExecStart)
  "custom ExecStart missing listen-addr: ${custom.ExecStart}";
assert check (lib.hasInfix "--base-url=https://beta.aspargesgaarden.no" custom.ExecStart)
  "custom ExecStart missing base-url: ${custom.ExecStart}";
assert check (lib.hasInfix "--tailscale-auth-key-path=%d/tskey" custom.ExecStart)
  "custom ExecStart missing auth key path: ${custom.ExecStart}";
assert check (
  custom.LoadCredential == [ "tskey:/run/agenix/asparges-tskey" ]
) "unexpected Tailscale credential";
assert check (
  let
    unit = unitFor {
      enable = true;
      tailscaleKeyPath = "/run/key";
      caldavFile = "/run/calendar";
    };
  in
  unit.LoadCredential == [
    "tskey:/run/key"
    "caldav:/run/calendar"
  ]
  && lib.hasInfix "--caldav-file=%d/caldav" unit.ExecStart
  && !lib.hasInfix "/run/calendar" unit.ExecStart
) "pass the CalDAV credential through systemd";
assert check (
  failedAssertions {
    enable = true;
    caldavFile = "/run/calendar";
    calendarURL = "https://calendar.example/a";
  } != [ ]
) "refuse two calendar sources";
assert check (
  custom.StateDirectory == "asparges-beta"
) "custom StateDirectory is ${custom.StateDirectory}";
assert check (
  custom.EnvironmentFile == "/run/agenix/asparges-env"
) "custom EnvironmentFile not set";
assert check (default.MemoryMax == "2G") "default MemoryMax is ${default.MemoryMax}";
assert check (
  default.OOMPolicy == "continue"
) "a vips child killed at MemoryMax must not stop the unit: OOMPolicy is ${default.OOMPolicy}";
assert check (lib.all (f: lib.elem "z /var/lib/asparges/${f} 0660 asparges asparges -" tmpfiles) [
  "asparges.db"
  "asparges.db-wal"
  "asparges.db-shm"
]) "litestream needs the database files group-writable: ${toString tmpfiles}";
assert check (
  failedAssertions {
    enable = true;
    dataDir = "/srv/asparges";
  } != [ ]
) "a dataDir outside /var/lib must fail an assertion";
assert check (lib.any (lib.hasInfix "Elm 0.19.1") (
  failedIn oldElm { enable = true; }
)) "the default package on a host with Elm 0.19.1 must fail an assertion that names it";
assert check (lib.any (lib.hasInfix "Elm 0.19.3") (
  failedIn newElm { enable = true; }
)) "the default package on a host with Elm 0.19.3 must fail an assertion that names it";
assert check (
  !(builtins.tryEval (pkgs.extend (lib.composeExtensions (elmAt "0.19.1") self.overlays.default))
    .asparges.drvPath).success
) "the overlay on a host with Elm 0.19.1 must refuse to build";
assert check (
  failedIn oldElm {
    enable = true;
    package = pkgs.hello;
  } == [ ]
) "a package set by hand must pass on a host with Elm 0.19.1";
assert check (lib.all refused [
  { baseURL = "http://:8090"; }
  { baseURL = "https://u@aspargesgaarden.no"; }
  { baseURL = "https://aspargesgaarden.no x"; }
  { calendarURL = "https:///basic.ics"; }
  { calendarURL = "https://u@calendar.example/a"; }
  { calendarURL = "https://calendar.example/a b"; }
]) "the module must refuse an address serve refuses";
pkgs.runCommand "asparges-module-eval-ok" { } "touch $out"
