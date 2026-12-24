// Starts the booking calendar (Calendar.elm) on the months ui.BookingCalendar
// rendered. Elm draws off the page first and replaces the server's months
// only once it has read their data (its root carries data-booted): a visitor
// never gets less than the page without script.
document.querySelectorAll("[data-calendar]").forEach((node) => {
  // performance.now is steady: a wall clock set back does not make the tab
  // younger.
  const loaded = performance.now();
  let flags;
  try {
    flags = JSON.parse(node.dataset.calendar);
  } catch {
    return;
  }

  const list = node.closest("section")?.querySelector("details");
  const holder = document.createElement("div");
  const mount = holder.appendChild(document.createElement("div"));
  const app = Elm.Calendar.init({ node: mount, flags });
  const drawn = holder.firstElementChild;
  if (!drawn || !drawn.hasAttribute("data-booted")) return;
  node.replaceWith(drawn);

  const oslo = new Intl.DateTimeFormat("en", {
    timeZone: "Europe/Oslo",
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  });
  // YYYY-MM-DD from the parts: a locale's order and separators are its data,
  // not a promise.
  const day = (now) => {
    const p = {};
    for (const { type, value } of oslo.formatToParts(now)) p[type] = value;
    return `${p.year}-${p.month}-${p.day}`;
  };
  const tick = () => {
    const now = new Date();
    const today = day(now);
    // The weekend list is the server's day's: on a later day it can offer
    // one gone.
    if (today > flags.today) list?.remove();
    app.ports.tick.send({
      today,
      now: now.getTime(),
      elapsed: performance.now() - loaded,
    });
  };
  setInterval(tick, 60 * 1000);
  // At the deadline, not up to a minute after it. A timer that wakes before
  // it by Booking.expired's reckoning (a clock set back, coarse timers)
  // waits again.
  const deadline = () => {
    const wait = Math.min(
      flags.expires - Date.now(),
      flags.left - (performance.now() - loaded),
    );
    if (wait > 0) setTimeout(deadline, Math.ceil(wait));
    else tick();
  };
  deadline();
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) tick();
  });
  // A page brought back from the browser's cache keeps its old data.
  window.addEventListener("pageshow", tick);

  // The weekend list is the server's: too old for the calendar, too old
  // for it.
  app.ports.expired.subscribe(() => list?.remove());

  // A page loaded past its deadline (a restored tab) stops at once.
  tick();

  // After Elm has drawn the answer.
  app.ports.answered.subscribe(() =>
    requestAnimationFrame(() =>
      document
        .getElementById("kalender-svar")
        ?.scrollIntoView({ block: "nearest" }),
    ),
  );
});
