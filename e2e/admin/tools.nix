# Playwright's test runner with the browsers that version drives, from the
# nixpkgs tack pins (no npm install, no browser download).
let
  pkgs = (import ../../.tack { }).nixpkgs.legacyPackages.${builtins.currentSystem};
in
{
  playwright = pkgs.playwright-test;
  # WebKit needs an EGL display even headless; a host without GL drivers
  # (no /run/opengl-driver) gets Mesa's software one.
  mesa = pkgs.mesa;
}
