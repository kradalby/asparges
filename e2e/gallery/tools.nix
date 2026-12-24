# Python with Playwright, and the browsers that Playwright version drives,
# from the nixpkgs tack pins (no pip, no npm, no browser download).
let
  pkgs = (import ../../.tack { }).nixpkgs.legacyPackages.${builtins.currentSystem};
in
{
  python = pkgs.python3.withPackages (ps: [
    ps.playwright
    ps.pytest
  ]);
  browsers = pkgs.playwright-driver.browsers;
  # WebKit needs an EGL display even headless; a host without GL drivers
  # (no /run/opengl-driver) gets Mesa's software one.
  mesa = pkgs.mesa;
}
