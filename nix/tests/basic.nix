# The service as a deployer runs it, through the module and its hardening:
# public pages, old addresses, photos taken in and built by vips inside the
# unit, noindex, a restore from database and originals alone, a clean stop,
# and a child killed at the memory cap. Tailscale is the tsnet test's
# business.
{
  pkgs,
  vips,
  module,
}:
let
  inherit (pkgs) lib;

  # The photos serve's test data is made of (cmd/asparges/e2e.go), each large
  # enough for every crop. One is scaled up to a camera-sized photo, so the
  # unit's memory cap meets a real AVIF encode.
  photos = pkgs.linkFarm "asparges-photos" {
    "landskap.jpg" = pkgs.runCommand "stor.jpg" { nativeBuildInputs = [ (lib.getBin vips) ]; } ''
      vips resize ${../../images/testdata/upright.jpg} "stor.jpg[Q=90]" 5
      mv stor.jpg $out
    '';
    "kaker.jpg" = ../../images/testdata/p3.jpg;
    "tunet.jpg" = ../../images/testdata/rotated.heic;
    "kranser.jpg" = ../../images/testdata/orient6.jpg;
    "portrett.jpg" = ../../images/testdata/orient2.jpg;
    "plakat.jpg" = ../../images/testdata/gps.jpg;
  };

  node =
    noindex:
    { config, ... }:
    {
      imports = [ module ];
      # Over the unit as it is, once: serve fills an empty site with its test
      # data.
      environment.etc."asparges-fill.conf".text = ''
        [Service]
        ExecStart=
        ExecStart=${lib.getExe config.services.asparges.package} serve --dev --e2e-fixtures=${photos}
      '';
      services.asparges = {
        enable = true;
        baseURL = "https://beta.aspargesgaarden.no";
        inherit noindex;
      };
      # No control server here: tsnet just keeps retrying in the background.
      systemd.services.asparges.environment.TS_NO_LOGS_NO_SUPPORT = "1";
      # Nothing for vips: the service has to find it by itself.
      environment.systemPackages = [ pkgs.curl ];
    };
in
{
  name = "asparges-basic";

  nodes = {
    site = {
      imports = [ (node false) ];
      # More than the unit's MemoryMax, so the cap is what limits vips.
      virtualisation.memorySize = 3072;
      # The test driver panics on any OOM, the unit's own cap included; the
      # last subtest wants the kernel to kill one process of the unit.
      boot.kernel.sysctl."vm.panic_on_oom" = 0;
    };
    beta = node true;
  };

  testScript = ''
    import re, shlex, time

    def get(m, path, *args, body=True):
        """GET (or whatever args say) on the public listener: code, headers, body."""
        code = m.succeed(
            "curl -sS -o /tmp/body -D /tmp/head -w '%{http_code}' "
            + " ".join(shlex.quote(a) for a in args)
            + " " + shlex.quote("http://127.0.0.1:8090" + path)
        )
        headers = {}
        for line in m.succeed("cat /tmp/head").splitlines()[1:]:
            k, sep, v = line.partition(":")
            if sep:
                headers[k.strip().lower()] = v.strip()
        return int(code), headers, (m.succeed("cat /tmp/body") if body else None)

    def page(m, path, *needles):
        code, _, html = get(m, path)
        assert code == 200, (path, code)
        for n in needles:
            assert n in html, (path, n)
        return html

    def no_errors(m):
        m.fail("journalctl -u asparges.service -o cat | grep -E 'level=ERROR|panic'")

    start_all()
    for m in (site, beta):
        m.wait_for_unit("asparges.service")
        m.wait_for_open_port(8090)

    with subtest("public pages answer with their content"):
        for path in ["/", "/lokaler", "/arrangementer", "/galleri", "/om-oss", "/kontakt"]:
            html = page(site, path, "<html lang=\"nb\"", "Aspargesgården", "<h1")
            assert "/admin" not in html, path

    with subtest("every old address redirects permanently"):
        for old, new in {
            "/facilities": "/lokaler",
            "/about": "/om-oss",
            "/contact": "/kontakt",
            "/events": "/arrangementer",
            "/christmas": "/julemarked",
            "/christmas/2026": "/arrangementer/2026/julemarked",
            "/gallery": "/galleri",
            "/lokaler/": "/lokaler",
        }.items():
            code, h, _ = get(site, old, body=False)
            assert (code, h.get("location")) == (301, new), (old, code, h.get("location"))

    with subtest("an unknown address is a real 404"):
        code, _, html = get(site, "/finnes-ikke")
        assert code == 404, code
        assert "Aspargesgården" in html
        # No julemarked is published yet, so it leads nowhere.
        assert get(site, "/julemarked", body=False)[0] == 404

    with subtest("sitemap, robots and llms.txt"):
        page(site, "/sitemap.xml", "<urlset", "https://beta.aspargesgaarden.no/lokaler")
        robots = page(site, "/robots.txt", "Sitemap: https://beta.aspargesgaarden.no/sitemap.xml")
        assert "Disallow: /\n" not in robots, robots
        page(site, "/llms.txt", "Aspargesgården")
        _, h, html = get(site, "/")
        assert "x-robots-tag" not in h, h
        assert 'content="max-image-preview:large"' in html

    with subtest("admin, metrics and debug are not on the public listener"):
        for path in ["/admin", "/admin/", "/admin/api/me", "/admin/api/events", "/metrics",
                     "/debug/", "/debug/pprof/", "/debug/vars", "/who"]:
            code, _, _ = get(site, path, body=False)
            assert code == 404, (path, code)
        for path in ["/admin/api/events", "/quitquitquit"]:
            code, _, _ = get(site, path, "-X", "POST", "-H", "Content-Type: application/json",
                             "--data", "{}", body=False)
            assert code in (404, 405), (path, code)
        site.succeed("systemctl is-active asparges.service")

    with subtest("noindex keeps the beta site out of search engines"):
        _, h, html = get(beta, "/")
        assert h.get("x-robots-tag") == "noindex", h
        assert "max-image-preview" not in html
        robots = page(beta, "/robots.txt")
        assert "User-agent: *\nDisallow: /\n" in robots, robots
        # The router answers an unclean path itself, before the site's handler.
        for path in ["/finnes-ikke", "/lokaler//"]:
            _, h, _ = get(beta, path, body=False)
            assert h.get("x-robots-tag") == "noindex", (path, h)

    with subtest("the unit takes photos in"):
        # vips comes with the package, not from the system.
        site.fail("command -v vips")
        site.succeed(
            "mkdir -p /run/systemd/system/asparges.service.d",
            "cp /etc/asparges-fill.conf /run/systemd/system/asparges.service.d/fill.conf",
            "systemctl daemon-reload",
        )
        site.systemctl("restart asparges.service")
        # The listener opens once every photo is in.
        site.wait_until_succeeds("curl -sf http://127.0.0.1:8090/galleri | grep -q /img/", timeout=300)
        site.systemctl("stop asparges.service")
        # Every variant below comes from the unit as deployed.
        site.succeed(
            "rm -r /var/lib/asparges/variants /run/systemd/system/asparges.service.d/fill.conf",
            "systemctl daemon-reload",
        )
        site.systemctl("start asparges.service")
        site.wait_for_open_port(8090)
        assert get(site, "/admin/", body=False)[0] == 404

    def variants(m, path):
        """The event page's photo URLs per format, each fetched and checked."""
        html = page(m, path)
        urls = sorted(set(re.findall(r"/img/v\d+/[0-9a-f]{64}/[a-z]+-[0-9a-f]{16}-\d+\.(?:avif|webp|jpg)", html)))
        found = {}
        for url in urls:
            ext = url.rsplit(".", 1)[1]
            # A 404 until the unit's start-up queue has built it.
            m.wait_until_succeeds("curl -sf -o /dev/null " + shlex.quote("http://127.0.0.1:8090" + url), timeout=600)
            code, h, _ = get(m, url, body=False)
            assert code == 200, (url, code)
            assert h["cache-control"] == "public, max-age=31536000, immutable", (url, h)
            ctype = {"avif": "image/avif", "webp": "image/webp", "jpg": "image/jpeg"}[ext]
            assert h["content-type"] == ctype, (url, h)
            # The bytes are what the name says.
            magic = bytes.fromhex("".join(m.succeed("od -An -tx1 -N12 /tmp/body").split()))
            assert {
                "avif": magic[4:12] == b"ftypavif",
                "webp": magic[:4] == b"RIFF" and magic[8:12] == b"WEBP",
                "jpg": magic[:3] == b"\xff\xd8\xff",
            }[ext], (url, magic)
            found.setdefault(ext, []).append(url)
        assert set(found) == {"avif", "webp", "jpg"}, found
        return found

    with subtest("events render with photos vips built inside the unit"):
        page(site, "/arrangementer", "Julemarked", "Takkebakstkurs")
        page(site, "/arrangementer/2025/julemarked", "Julemarked", "Kom og handle julegaver", "Ola Nordmann")
        page(site, "/arrangementer/2026/takkebakstkurs", "Takkebakstkurs", "Kr 1650,-")
        code, h, _ = get(site, "/julemarked", body=False)
        assert (code, h.get("location")) == (302, "/arrangementer/2025/julemarked"), (code, h)
        page(site, "/sitemap.xml", "/arrangementer/2025/julemarked", "/arrangementer/2026/takkebakstkurs")
        # No poster on this one: its share image is the main photo's crop.
        course = "/arrangementer/2026/takkebakstkurs"
        before = variants(site, course)
        assert any("/share-" in u for u in before["jpg"]), before
        # Holds the camera-sized photo, up to its widest AVIF.
        gallery = variants(site, "/galleri")
        no_errors(site)
        # Peak memory of the unit's cgroup, children included, against its cap.
        peak = site.succeed("systemctl show -P MemoryPeak asparges.service").strip()
        cap = site.succeed("systemctl show -P MemoryMax asparges.service").strip()
        print(f"asparges MemoryPeak={peak} MemoryMax={cap}")
        # The cgroup never goes past its cap (the kernel reclaims or kills at
        # it), so only a margin below it shows the builds fit.
        assert int(peak) < int(cap) // 2, (peak, cap)

    with subtest("SIGTERM stops the unit cleanly, well inside its timeout"):
        t0 = time.monotonic()
        site.systemctl("stop asparges.service")
        took = time.monotonic() - t0
        print(f"asparges stopped in {took:.1f}s")
        assert took < 30, took
        result = site.succeed("systemctl show -P Result asparges.service").strip()
        status = site.succeed("systemctl show -P ExecMainStatus asparges.service").strip()
        assert (result, status) == ("success", "0"), (result, status)
        # A clean close folds the WAL back into the database file.
        site.fail("test -s /var/lib/asparges/asparges.db-wal")

    with subtest("a restart keeps the data"):
        site.systemctl("start asparges.service")
        site.wait_for_open_port(8090)
        page(site, "/arrangementer/2025/julemarked", "Julemarked")
        site.systemctl("restart asparges.service")
        site.wait_for_open_port(8090)
        page(site, "/arrangementer/2026/takkebakstkurs", "Takkebakstkurs")

    with subtest("restore from the database, originals and image key alone"):
        # What litestream (asparges.db) and restic (originals/, image.key)
        # give back; the key keeps every address.
        site.systemctl("stop asparges.service")
        site.succeed(
            "mv /var/lib/asparges /var/lib/asparges.lost",
            "mkdir /var/lib/asparges",
            "cp -a /var/lib/asparges.lost/asparges.db /var/lib/asparges.lost/originals /var/lib/asparges.lost/image.key /var/lib/asparges/",
            "chown -R asparges:asparges /var/lib/asparges",
        )
        site.systemctl("start asparges.service")
        site.wait_for_open_port(8090)
        after = variants(site, course)
        assert after == before, (before, after)
        assert variants(site, "/galleri") == gallery
        no_errors(site)

    with subtest("a child killed at the memory cap leaves the site up"):
        unit = "asparges.service"
        pid = site.succeed(f"systemctl show -P MainPID {unit}").strip()
        cgroup = site.succeed(f"systemctl show -P ControlGroup {unit}").strip()
        # In the unit, a process that only grows until the cap: a vips child
        # on a photo too large, without waiting minutes for one. Its
        # oom_score_adj makes it the one the kernel picks; the lower cap,
        # still above what the builds need, makes it quick.
        site.succeed(f"systemctl set-property --runtime {unit} MemoryMax=512M")
        site.execute(
            f"sh -c 'echo $$ > /sys/fs/cgroup{cgroup}/cgroup.procs"
            " && echo 1000 > /proc/$$/oom_score_adj && exec tail /dev/zero'"
        )
        site.wait_until_succeeds(f"journalctl -u {unit} | grep -q 'OOM killer killed'", timeout=30)
        assert site.succeed(f"systemctl show -P MainPID {unit}").strip() == pid
        site.succeed(f"systemctl is-active {unit}")
        page(site, "/arrangementer/2025/julemarked", "Julemarked")
  '';
}
