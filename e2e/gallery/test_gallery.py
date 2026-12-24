"""Browser checks of the gallery: ui.Gallery's grid and the elm/gallery lightbox.

run.sh serves the tests' data (cmd/asparges/e2e.go) at $BASE: /galleri with
all its photos, and the Christmas market with three of them and a poster.
Every test runs with the site's Content-Security-Policy
and fails on a violation or a page error.
"""

import re

import pytest
from conftest import BASE, OUT, Checked, shoot
from playwright.sync_api import expect

PHOTOS = 6

DIALOG = "[role=dialog]"
SHOWN = "[role=dialog] figure img"

def galleries(page):
    return page.evaluate(
        "[...document.querySelectorAll('[data-gallery]')].map(g => JSON.parse(g.dataset.gallery))"
    )


def link(page, index, gallery=0):
    return page.locator("[data-gallery]").nth(gallery).locator(f"a[data-index='{index}']")


def expect_shown(page, photo):
    expect(page.locator(SHOWN)).to_have_attribute("src", photo["src"])


def test_csp_is_enforced_and_listened_to(desktop):
    page = desktop.page("/galleri")
    csp = page.request.get(BASE + "/galleri").headers["content-security-policy"]
    # The harness sets no analytics, so scripts are the site's own only.
    assert "script-src 'self';" in csp and "style-src 'self';" in csp
    # An inline script must be refused, and the listener must see it; then
    # forget it so the fixture's own check covers the gallery alone.
    page.evaluate(
        "document.body.append(Object.assign(document.createElement('script'), {textContent: 'window.x = 1'}))"
    )
    page.wait_for_function("() => window.__csp.length > 0")
    assert page.evaluate("window.x") is None
    page.evaluate("window.__csp = []")
    desktop.errors.clear()  # the browser also logs the refusal


def test_one_script_only_on_gallery_pages(desktop):
    page = desktop.page("/galleri")
    assert page.locator("script[src*='/static/gallery.js']").count() == 1
    page = desktop.page("/lokaler")
    assert page.locator("script[src*='/static/gallery.js']").count() == 0


def test_without_javascript_links_open_the_photo(browser):
    ctx = browser.new_context(java_script_enabled=False)
    ctx.route("https://umami.kradalby.no/**", lambda r: r.abort())
    page = ctx.new_page()
    page.goto(BASE + "/galleri")
    assert page.locator("[data-gallery] a[data-index]").count() == PHOTOS
    href = link(page, 0).get_attribute("href")
    assert "/full-" in href and href.endswith(".jpg")
    with page.expect_navigation() as nav:
        link(page, 0).click()
    assert nav.value.ok
    assert nav.value.headers["content-type"] == "image/jpeg"
    assert page.url == BASE + href
    ctx.close()


def test_keys_browse_and_wrap(desktop):
    page = desktop.page("/galleri")
    photos = galleries(page)[0]
    link(page, 0).click()
    expect(page.locator(DIALOG)).to_have_attribute("aria-label", f"Bilde 1 av {PHOTOS}")
    expect_shown(page, photos[0])
    page.keyboard.press("ArrowRight")
    expect_shown(page, photos[1])
    page.keyboard.press("ArrowLeft")
    expect_shown(page, photos[0])
    page.keyboard.press("ArrowLeft")  # wraps
    expect_shown(page, photos[-1])
    expect(page.locator(DIALOG)).to_have_attribute("aria-label", f"Bilde {PHOTOS} av {PHOTOS}")
    page.keyboard.press("ArrowRight")
    expect_shown(page, photos[0])


def test_buttons_browse_and_close(desktop):
    page = desktop.page("/galleri")
    photos = galleries(page)[0]
    link(page, 1).click()
    expect_shown(page, photos[1])
    page.get_by_role("button", name="Neste bilde").click()
    expect_shown(page, photos[2])
    page.get_by_role("button", name="Forrige bilde").click()
    expect_shown(page, photos[1])
    assert page.evaluate("getComputedStyle(document.documentElement).overflow") == "hidden"
    page.get_by_role("button", name="Lukk").click()
    expect(page.locator(DIALOG)).to_have_count(0)
    expect(link(page, 1)).to_be_focused()
    assert page.evaluate("getComputedStyle(document.documentElement).overflow") != "hidden"


def test_scrollbar_gutter_takes_the_backdrop_colour(desktop):
    """Chromium paints the kept scrollbar gutter with the root's background."""
    page = desktop.page("/galleri")
    link(page, 0).click()
    # brown at 60% over white, the backdrop's colour on a white page
    expect(page.locator("html")).to_have_css("background-color", re.compile(r"^color\(srgb 0\.8305"))
    page.keyboard.press("Escape")
    expect(page.locator("html")).to_have_css("background-color", "rgba(0, 0, 0, 0)")


def test_shows_caption_only_where_set_and_credit(desktop):
    page = desktop.page("/galleri")
    photos = galleries(page)[0]
    caption = page.locator("[role=dialog] figcaption")

    i = next(i for i, p in enumerate(photos) if "caption" in p and "by" in p)
    link(page, i).click()
    expect(page.locator(SHOWN)).to_have_attribute("alt", photos[i]["alt"])
    expect(caption).to_contain_text(photos[i]["caption"])
    expect(caption).to_contain_text("Foto: Kari Nordmann")
    expect(caption).not_to_contain_text(photos[i]["alt"])
    page.keyboard.press("Escape")

    # No caption: the credit alone, a link here, and the alt is still announced.
    i = next(i for i, p in enumerate(photos) if "caption" not in p and "link" in p)
    link(page, i).click()
    expect(page.locator(SHOWN)).to_have_attribute("alt", photos[i]["alt"])
    expect(caption).to_have_text("Foto: Ola Nordmann")
    expect(caption.locator("a")).to_have_attribute("href", "https://example.no")
    expect(page.locator("[role=dialog] [aria-live=polite]")).to_contain_text(photos[i]["alt"])
    page.keyboard.press("Escape")

    # Neither: nothing under the photo.
    i = next(i for i, p in enumerate(photos) if "caption" not in p and "by" not in p)
    link(page, i).click()
    expect(caption).to_have_text("")


def test_frame(desktop):
    """The frame: white, p-4 pb-10, the credit right over the
    caption, X in the corner, the arrows' top edge at half height."""
    page = desktop.page("/galleri")
    link(page, 0).click()
    frame = page.locator("[role=dialog] figure")
    expect(frame).to_have_css("padding", "16px 16px 40px")
    expect(page.get_by_role("button", name="Lukk")).to_have_text("X")
    assert page.get_by_role("button", name="Neste bilde").evaluate("b => b.getBoundingClientRect().top") == 400


def test_whole_caption_on_a_phone(phone):
    """A long caption wraps in full; nothing is cut off with an ellipsis."""
    page = phone.page("/galleri")
    photos = galleries(page)[0]
    i = max(range(len(photos)), key=lambda i: len(photos[i].get("caption", "")))
    link(page, i).tap()
    caption = page.locator("[role=dialog] figcaption > div:last-child")
    expect(caption).to_have_text(photos[i]["caption"])
    assert caption.evaluate("c => c.scrollHeight <= c.clientHeight && getComputedStyle(c).webkitLineClamp === 'none'")


def test_phone_on_its_side_uses_the_height(browser):
    c = Checked(browser, viewport={"width": 844, "height": 390}, has_touch=True)
    page = c.page("/galleri")
    photos = galleries(page)[0]
    i = next(i for i, p in enumerate(photos) if p["width"] > p["height"])
    link(page, i).tap()
    box = page.locator(SHOWN).bounding_box()
    assert box["height"] >= 390 - 32 - 1 or box["width"] >= 844 * 0.6, box
    c.close()


def test_phone_on_its_side_scrolls_to_a_long_caption(browser):
    """On its side the frame is taller than the window: a finger drawn up
    scrolls to the caption, and does not count as a swipe."""
    if browser.browser_type.name != "chromium":
        pytest.skip("only Chromium takes real touch input (CDP); touch-action is the browser's")
    c = Checked(browser, viewport={"width": 667, "height": 375}, has_touch=True)
    page = c.page("/galleri")
    photos = galleries(page)[0]
    i = max(range(len(photos)), key=lambda i: len(photos[i].get("caption", "")))
    link(page, i).tap()
    dialog = page.locator(DIALOG)
    tall, window = dialog.evaluate("d => [d.scrollHeight, d.clientHeight]")
    assert tall > window + 50, (tall, window, photos[i].get("caption"))
    swipe(page, "chromium", 0, -200, y=300)
    # Scrolled to the bottom: the whole caption in view.
    page.wait_for_function("() => { const d = document.querySelector('[role=dialog]'); return d.scrollTop + d.clientHeight >= d.scrollHeight - 1 }", timeout=5000)
    expect(dialog).to_have_attribute("aria-label", f"Bilde {i + 1} av {PHOTOS}")
    c.close()


def credited(page):
    """The first photo whose credit is a link, and that link's bar."""
    i = next(i for i, p in enumerate(galleries(page)[0]) if p.get("link"))
    item = link(page, i).locator("xpath=..")
    item.scroll_into_view_if_needed()
    return i, item.locator("a[target=_blank]")


def test_credit_strip_opens_the_lightbox_mouse(desktop):
    """Off the name, the strip is the photo; the name
    opens the photographer's site."""
    page = desktop.page("/galleri")
    desktop.ctx.route("https://example.no/**", lambda r: r.fulfill(status=200, body=""))
    i, name = credited(page)
    link(page, i).hover()
    expect(name).to_be_visible()
    strip = name.locator("xpath=..").bounding_box()
    page.mouse.click(strip["x"] + 4, strip["y"] + strip["height"] / 2)
    expect(page.locator(DIALOG)).to_have_attribute("aria-label", f"Bilde {i + 1} av {PHOTOS}")
    page.keyboard.press("Escape")
    with page.expect_popup() as popup:
        name.click()
    assert popup.value.url.startswith("https://example.no")
    expect(page.locator(DIALOG)).to_have_count(0)


def test_credit_strip_opens_the_lightbox_touch(phone):
    """A tap on the hidden strip, name or not, opens the photo it covers."""
    page = phone.page("/galleri")
    i, name = credited(page)
    box = name.bounding_box()
    page.touchscreen.tap(box["x"] + box["width"] / 2, box["y"] + box["height"] / 2)
    expect(page.locator(DIALOG)).to_have_attribute("aria-label", f"Bilde {i + 1} av {PHOTOS}")
    assert len(phone.ctx.pages) == 1, "no photographer's site opened"


def test_banner_credit_on_a_phone(phone, browser):
    """A banner opens no lightbox: on a touch screen its credit shows and its
    name opens the photographer's site."""
    if browser.browser_type.name == "firefox":
        pytest.skip("Firefox has no mobile mode: its pointer is fine")
    phone.ctx.route("https://example.no/**", lambda r: r.fulfill(status=200, body=""))
    page = phone.page("/arrangementer/2025/julemarked")
    name = page.get_by_role("link", name="Foto: Ola Nordmann")
    expect(name.locator("xpath=..")).to_have_css("opacity", "1")
    box = name.bounding_box()
    with page.expect_popup() as popup:
        page.touchscreen.tap(box["x"] + box["width"] / 2, box["y"] + box["height"] / 2)
    assert popup.value.url.startswith("https://example.no")


def test_banner_credit_waits_for_the_mouse(desktop):
    page = desktop.page("/arrangementer/2025/julemarked")
    bar = page.get_by_role("link", name="Foto: Ola Nordmann").locator("xpath=..")
    expect(bar).to_have_css("opacity", "0")
    bar.locator("xpath=..").hover()
    expect(bar).to_have_css("opacity", "1")


def test_credit_is_reachable_by_keyboard(desktop):
    page = desktop.page("/galleri")
    i, name = credited(page)
    link(page, i).focus()
    page.keyboard.press("Tab")
    expect(name).to_be_focused()
    expect(name).to_be_visible()


def test_escape_closes_and_returns_focus(desktop):
    page = desktop.page("/galleri")
    link(page, 3).focus()
    page.keyboard.press("Enter")
    expect(page.get_by_role("button", name="Lukk")).to_be_focused()
    page.keyboard.press("Escape")
    expect(page.locator(DIALOG)).to_have_count(0)
    expect(link(page, 3)).to_be_focused()


def test_backdrop_closes_photo_does_not(desktop):
    page = desktop.page("/galleri")
    link(page, 0).click()
    page.locator(SHOWN).click()
    expect(page.locator(DIALOG)).to_have_count(1)
    page.mouse.click(640, 4)
    expect(page.locator(DIALOG)).to_have_count(0)


@pytest.mark.parametrize(
    "path,cycle",
    [
        ("/galleri", ["Lukk", "Foto: Ola Nordmann", "Forrige bilde", "Neste bilde"]),
        # No credit links among the event's photos.
        ("/arrangementer/2025/julemarked", ["Lukk", "Forrige bilde", "Neste bilde"]),
    ],
)
def test_tab_goes_round_the_controls(desktop, path, cycle):
    """Round and round both ways, however fast the keys come."""
    page = desktop.page(path)
    # A photo whose credit is a link, where there is one.
    links = [i for i, p in enumerate(galleries(page)[0]) if p.get("link")]
    link(page, links[0] if links else 0).click()
    expect(page.get_by_role("button", name="Lukk")).to_be_focused()
    name = "(e => e.getAttribute('aria-label') || e.textContent.trim())(document.activeElement)"
    got = []
    for _ in range(2 * len(cycle)):
        page.keyboard.press("Tab")
        got.append(page.evaluate(name))
    assert got == (cycle[1:] + cycle + cycle[:1]), got
    got = []
    for _ in range(2 * len(cycle)):
        page.keyboard.press("Shift+Tab")
        got.append(page.evaluate(name))
    back = cycle[::-1]
    assert got == (back + back), got


def test_focus_stays_in_the_lightbox_after_clicking_the_photo(desktop):
    page = desktop.page("/galleri")
    link(page, 0).click()
    page.locator(SHOWN).click()
    inside = "document.activeElement.closest('[role=dialog]') !== null"
    assert page.evaluate(inside), "a click on the photo keeps focus in the dialog"
    page.keyboard.press("Tab")
    expect(page.get_by_role("button", name="Lukk")).to_be_focused()
    page.locator(SHOWN).click()
    page.keyboard.press("Shift+Tab")
    expect(page.get_by_role("button", name="Neste bilde")).to_be_focused()


def test_announces_the_photo_it_moves_to(desktop):
    page = desktop.page("/galleri")
    photos = galleries(page)[0]
    link(page, 0).click()
    live = page.locator("[role=dialog] [aria-live=polite]")
    expect(live).to_have_text(f"Bilde 1 av {PHOTOS}: {photos[0]['alt']}")
    page.get_by_role("button", name="Neste bilde").click()
    expect(live).to_have_text(f"Bilde 2 av {PHOTOS}: {photos[1]['alt']}")
    # The same node, changed: a live region read out, not a new one.
    assert live.evaluate("p => p === document.querySelector('[role=dialog]').firstElementChild")


def test_fits_the_window_it_opens_in(desktop):
    """A phone turned while the lightbox is closed: the next photo fits the new window."""
    page = desktop.page("/galleri")
    link(page, 0).click()
    wide = page.locator(SHOWN).evaluate("i => [i.width, i.height]")
    page.keyboard.press("Escape")
    page.set_viewport_size({"width": 390, "height": 844})
    page.wait_for_function("() => innerWidth === 390")
    link(page, 0).click()
    narrow = page.locator(SHOWN).evaluate("i => [i.width, i.height]")
    assert narrow[0] <= 390 - 16 < wide[0], (wide, narrow)


def test_event_page_gallery(desktop):
    """The Christmas market's further photos open in the lightbox too; its poster is no part of them."""
    page = desktop.page("/arrangementer/2025/julemarked")
    assert page.locator("script[src*='/static/gallery.js']").count() == 1
    (photos,) = galleries(page)
    assert len(photos) == 3
    poster = page.locator("article a:not([data-index]) img[alt^='Julemarked 15.']")
    expect(poster).to_have_count(1)
    link(page, 2).click()
    expect_shown(page, photos[2])
    expect(page.locator(DIALOG)).to_have_attribute("aria-label", "Bilde 3 av 3")
    page.keyboard.press("ArrowRight")  # wraps within the event's photos
    expect_shown(page, photos[0])
    page.keyboard.press("Escape")
    expect(link(page, 2)).to_be_focused()


def test_lightbox_fetches_the_size_the_viewport_needs(desktop, phone):
    for c, path in ((desktop, "/galleri"), (phone, "/galleri")):
        page = c.page(path)
        link(page, 0).click()
        img = page.locator(SHOWN)
        page.wait_for_function(
            "() => document.querySelector('[role=dialog] figure img')?.complete && document.querySelector('[role=dialog] figure img').currentSrc !== ''"
        )
        shown, src, dpr, srcset = img.evaluate("i => [i.width, i.currentSrc, devicePixelRatio, i.srcset]")
        width = int(src.rsplit("-", 1)[1].split(".")[0])
        # The photo's own rungs: a crop between ladder steps adds its width.
        widths = sorted(int(s.rsplit(" ", 1)[1][:-1]) for s in srcset.split(", "))
        want = next(w for w in widths if w >= shown * dpr)
        assert width == want, (shown, dpr, src)
        assert not src.endswith(".jpg"), src  # AVIF or WebP where supported


def test_lightbox_preloads_neighbours(desktop):
    page = desktop.page("/galleri")
    photos = galleries(page)[0]
    link(page, 0).click()
    for neighbour in (photos[1], photos[-1]):
        sha = neighbour["src"].split("/")[3]
        page.wait_for_function(
            "sha => performance.getEntriesByType('resource').some(e => e.name.includes(sha + '/full-') && e.name.includes('-1200.'))",
            arg=sha,
        )


def test_reduced_motion(browser):
    for motion, want in (("reduce", "0s"), ("no-preference", "0.2s")):
        c = Checked(browser, reduced_motion=motion)
        page = c.page("/galleri")
        link(page, 0).click()
        got = page.locator(DIALOG).evaluate("d => getComputedStyle(d).transitionDuration")
        assert got == want, motion
        c.close()


def test_mounting_moves_nothing(browser):
    def layout(block):
        ctx = browser.new_context(viewport={"width": 1280, "height": 800})
        ctx.route("https://umami.kradalby.no/**", lambda r: r.abort())
        # Boxes come from width/height alone; a decoded variant's rounding
        # would move the page by a pixel either way and hide what this checks.
        ctx.route("**/img/**", lambda r: r.abort())
        if block:
            ctx.route("**/static/gallery.js*", lambda r: r.abort())
        page = ctx.new_page()
        page.goto(BASE + "/galleri", wait_until="load")
        page.evaluate("document.fonts.ready")
        got = page.evaluate(
            """[document.documentElement.scrollHeight,
                ...[...document.querySelectorAll('[data-gallery] a')].slice(0, 8)
                   .map(a => JSON.stringify(a.getBoundingClientRect()))]"""
        )
        mounted = page.evaluate("document.body.lastChild.nodeType")
        ctx.close()
        return got, mounted

    without, _ = layout(block=True)
    with_js, last = layout(block=False)
    assert with_js == without
    assert last == 3  # Elm's closed view: an empty text node, not a box


def test_a_picture_not_built_yet_keeps_its_box(browser):
    """/img/ answers 404 until the server has built a size. The page must not
    reflow when such a picture fails: WebKit would shrink it to its alt text."""
    ctx = browser.new_context(viewport={"width": 1280, "height": 800})
    ctx.route("https://umami.kradalby.no/**", lambda r: r.abort())
    ctx.route("**/img/**", lambda r: r.fulfill(status=404))
    page = ctx.new_page()
    page.goto(BASE + "/galleri", wait_until="load")
    boxes = page.evaluate(
        """[...document.querySelectorAll('[data-gallery] img')].map(i => {
             const r = i.getBoundingClientRect();
             return [i.complete && i.naturalWidth === 0, r.width, r.height,
                     +i.getAttribute('width'), +i.getAttribute('height')];
           })"""
    )
    ctx.close()
    # The first photo is fetched eagerly, so it has failed by load.
    assert boxes[0][0], boxes[0]
    for failed, w, h, aw, ah in boxes:
        assert abs(h - w * ah / aw) <= 1, (failed, w, h, aw, ah)


def swipe(page, browser_name, dx, dy=0, x=200, y=420):
    if browser_name == "chromium":
        # Real touch input, through the browser's touch-action handling.
        cdp = page.context.new_cdp_session(page)
        cdp.send("Input.dispatchTouchEvent", {"type": "touchStart", "touchPoints": [{"x": x, "y": y, "id": 1}]})
        for step in range(1, 6):
            cdp.send(
                "Input.dispatchTouchEvent",
                {"type": "touchMove", "touchPoints": [{"x": x + dx * step / 5, "y": y + dy * step / 5, "id": 1}]},
            )
        cdp.send("Input.dispatchTouchEvent", {"type": "touchEnd", "touchPoints": []})
        cdp.detach()
    else:
        page.locator(DIALOG).evaluate(
            """(d, [x, y, dx, dy]) => {
                 const fire = (type, f) => d.dispatchEvent(new PointerEvent(type, {
                   pointerId: 7, pointerType: 'touch', isPrimary: true, bubbles: true,
                   clientX: x + dx * f, clientY: y + dy * f }));
                 fire('pointerdown', 0); fire('pointermove', 0.5); fire('pointermove', 1); fire('pointerup', 1);
               }""",
            [x, y, dx, dy],
        )


def test_phone_swipe(phone, browser):
    page = phone.page("/galleri")
    photos = galleries(page)[0]
    link(page, 0).tap()
    expect_shown(page, photos[0])
    assert page.locator(SHOWN).evaluate("i => i.getBoundingClientRect().right") <= 390
    # Before any swipe: Chromium drops a tap that follows a touch gesture
    # within a few hundred ms, as a phone does after a fling.
    page.get_by_role("button", name="Neste bilde").tap()
    expect_shown(page, photos[1])

    name = browser.browser_type.name
    swipe(page, name, -150)
    expect_shown(page, photos[2])
    swipe(page, name, 150)
    expect_shown(page, photos[1])
    swipe(page, name, -30)  # a wobble, not a swipe
    swipe(page, name, -60, 120)  # mostly vertical
    expect(page.locator(DIALOG)).to_have_attribute("aria-label", f"Bilde 2 av {PHOTOS}")


def test_phone_pinch_zooms_and_pans(phone, browser):
    """Two fingers spreading sideways zoom the photo, and a sideways finger
    then pans it: neither is a swipe to another photo."""
    if browser.browser_type.name != "chromium":
        pytest.skip("real touch input only through Chromium's CDP")
    page = phone.page("/galleri")
    link(page, 1).tap()
    expect(page.locator(DIALOG)).to_have_attribute("aria-label", f"Bilde 2 av {PHOTOS}")
    cdp = page.context.new_cdp_session(page)

    def touch(kind, *points):
        cdp.send("Input.dispatchTouchEvent", {"type": kind, "touchPoints": [{"x": x, "y": y, "id": i} for i, (x, y) in enumerate(points)]})

    x, y = 195, 420
    touch("touchStart", (x - 20, y), (x + 20, y))
    for s in range(1, 11):
        touch("touchMove", (x - 20 - 12 * s, y), (x + 20 + 12 * s, y))
    touch("touchEnd")
    page.wait_for_function("visualViewport.scale > 1")
    left = page.evaluate("visualViewport.offsetLeft")

    touch("touchStart", (x, y))
    for s in range(1, 11):
        touch("touchMove", (x - 15 * s, y))
    touch("touchEnd")
    page.wait_for_function(f"visualViewport.offsetLeft > {left}")
    cdp.detach()
    expect(page.locator(DIALOG)).to_have_attribute("aria-label", f"Bilde 2 av {PHOTOS}")


@pytest.mark.parametrize("width,height", [(390, 844), (1280, 800)])
def test_screenshots(browser, width, height):
    # Reduced motion: the lightbox's fade would catch it half drawn.
    c = Checked(browser, viewport={"width": width, "height": height}, reduced_motion="reduce")
    page = c.page("/galleri")
    name = f"{OUT}/{browser.browser_type.name}-{width}"
    decoded = "imgs => Promise.all(imgs.map(i => i.decode()))"
    page.evaluate(f"() => ({decoded})([...document.querySelectorAll('[data-gallery] img')].slice(0, 2))")
    shoot(c, page, f"{name}-grid.png")
    link(page, 0).click()
    page.locator(SHOWN).evaluate(f"i => ({decoded})([i])")
    shoot(c, page, f"{name}-lightbox.png")
    c.close()


def test_data_matches_the_grid(desktop):
    """The single source: every link's index finds its own photo in the data."""
    page = desktop.page("/galleri")
    photos = galleries(page)[0]
    pairs = page.evaluate(
        """[...document.querySelectorAll('[data-gallery] a[data-index]')]
             .map(a => [Number(a.dataset.index), a.querySelector('img').getAttribute('src')])"""
    )
    assert [i for i, _ in pairs] == list(range(len(photos)))
    assert [src for _, src in pairs] == [p["src"] for p in photos]


def test_om_oss_icons_rows_of_three(desktop, phone):
    """The occasion icons sit three to a row, each row centred in its column,
    Konfirmasjon last and alone."""
    for c in (desktop, phone):
        page = c.page("/om-oss")
        box, rows = page.evaluate(
            """() => {
                 const centre = r => Math.round(r.left + r.width / 2);
                 const grid = document.querySelector('img[alt=Bryllup]').parentElement.parentElement;
                 const rows = {};
                 for (const i of grid.querySelectorAll('img')) {
                   const r = i.getBoundingClientRect();
                   (rows[Math.round(r.top)] ??= []).push(r);
                 }
                 const sorted = Object.keys(rows).map(Number).sort((a, b) => a - b).map(t => rows[t]);
                 return [centre(grid.getBoundingClientRect()),
                         sorted.map(rs => [rs.length, Math.round((rs[0].left + rs.at(-1).right) / 2)])];
               }"""
        )
        assert [n for n, _ in rows] == [3, 3, 3, 1], rows
        last = "[...document.querySelector('img[alt=Bryllup]').parentElement.parentElement.querySelectorAll('img')].at(-1).alt"
        assert page.evaluate(last) == "Konfirmasjon"
        assert all(abs(mid - box) <= 1 for _, mid in rows), (box, rows)
