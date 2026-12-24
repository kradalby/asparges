// Starts the admin app (Admin.elm) and registers the custom elements it
// renders. build.sh bundles this with its imports (package.json pins them)
// and appends it to the Elm output; the page runs no inline script.
import "./js/asp-cropper.js";
import "./js/asp-md-insert.js";
import "./js/asp-modal.js";
import "./js/asp-fit.js";

// Elm cannot listen to beforeunload, and the browser only warns before leaving
// when the handler asks for it, so the app reports its unsaved state here.
let dirty = false;
addEventListener("beforeunload", (e) => {
  if (!dirty) return;
  e.preventDefault();
  e.returnValue = "";
});

const app = window.Elm.Admin.init({ flags: null });
app.ports.setDirty.subscribe((d) => {
  dirty = d;
});
// Unsaved text is kept here under its editor's address (Page/Editor.elm).
// Storage can be blocked or full: then there is no copy, and nothing else.
const stored = (use) => {
  try {
    return use(localStorage) ?? null;
  } catch {
    return null;
  }
};
app.ports.keepCopy.subscribe(([address, copy]) => {
  stored((s) =>
    copy === null ? s.removeItem(address) : s.setItem(address, copy),
  );
});
app.ports.readCopy.subscribe((address) => {
  app.ports.gotCopy.send(stored((s) => s.getItem(address)));
});
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "hidden") app.ports.pageHidden.send(null);
});
