// <asp-modal><dialog>…</dialog></asp-modal> opens its dialog as a modal as
// soon as Elm inserts it, so the page behind is inert and focus stays inside;
// Elm cannot call showModal() itself. Elm alone closes it, by removing the
// element, and hears Escape through the dialog's `cancel` event, which it
// prevents. Browsers also close a dialog without a `cancel` (on a second
// Escape with no click between): it opens again at once, and that Escape
// reaches Elm as a `cancel` all the same.
function reopen(e) {
  const d = e.currentTarget;
  if (!d.isConnected) return;
  d.showModal();
  d.dispatchEvent(new Event("cancel", { cancelable: true }));
}

class AspModal extends HTMLElement {
  connectedCallback() {
    const d = this.querySelector(":scope > dialog");
    if (!d) return;
    if (!d.open) d.showModal();
    d.addEventListener("close", reopen);
  }
}

customElements.define("asp-modal", AspModal);
