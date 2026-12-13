// Small behaviors the components don't cover. Event delegation on document,
// so it keeps working for elements that live updates replace.

// The list and cluster pages keep an event stream open for live updates.
// Over plain HTTP the browser opens at most 6 connections to a site, so
// streams of pages that are left but kept, like in the back-forward cache,
// would soon use them all, and every request after that waits: the site
// hangs. So a page closes its streams when it is hidden, and reloads, with a
// fresh stream and state, when the browser shows it again from the cache.
// This runs before htmx opens the streams, see defer in the layout.
const streams = new Set();
const createEventSource = htmx.createEventSource;
htmx.createEventSource = (url) => {
  const source = createEventSource(url);
  streams.add(source);
  return source;
};
window.addEventListener("pagehide", () => {
  streams.forEach((source) => source.close());
  streams.clear();
});
window.addEventListener("pageshow", (e) => {
  if (e.persisted) location.reload();
});

// A confirmation input: the submit buttons of its dialog are only enabled
// when the input says exactly what data-confirm-word asks for.
document.addEventListener("input", (e) => {
  const input = e.target.closest("[data-confirm-word]");
  if (!input) return;
  const scope = input.closest("[data-slot=alert-dialog-content]") || input.form;
  scope.querySelectorAll("[type=submit]").forEach((b) => {
    b.disabled = input.value !== input.dataset.confirmWord;
  });
});

// A checkbox with data-toggles enables the input with that ID while checked,
// like the domain of the whoami demo, which is only for the NetBird proxy.
function syncToggle(box) {
  const target = document.getElementById(box.dataset.toggles);
  if (target) target.disabled = box.disabled || !box.checked;
}

document.addEventListener("change", (e) => {
  if (e.target.matches("[data-toggles]")) syncToggle(e.target);
});

// Opening a dialog starts it fresh: forms reset, confirmed buttons disabled.
// A reset doesn't restore disabled, so the toggled inputs are synced again.
document.addEventListener("click", (e) => {
  const trigger = e.target.closest("[data-templ-controls]");
  if (!trigger) return;
  const dialog = document.getElementById(trigger.dataset.templControls);
  if (!dialog) return;
  dialog.querySelectorAll("form").forEach((f) => f.reset());
  dialog.querySelectorAll("[data-toggles]").forEach(syncToggle);
  if (dialog.querySelector("[data-confirm-word]")) {
    dialog.querySelectorAll("[type=submit]").forEach((b) => (b.disabled = true));
  }
}, true);

// Machine rows open a details row below them, and section headers open
// their body. The open state lives in open.js, which shows the open ones.
// aria-expanded is kept in step here, for screen readers.
function syncExpanded() {
  document.querySelectorAll("[data-machine]").forEach((row) => {
    row.setAttribute("aria-expanded", String(forgeOpen.machine(row.dataset.machine)));
  });
  document.querySelectorAll("[data-section]").forEach((header) => {
    header.setAttribute("aria-expanded", String(forgeOpen.section(header.dataset.section)));
  });
}

function toggle(e) {
  const row = e.target.closest("[data-machine]");
  if (row && !e.target.closest("a, button")) {
    forgeOpen.toggleMachine(row.dataset.machine);
    syncExpanded();
    return true;
  }
  const header = e.target.closest("[data-section]");
  if (header) {
    forgeOpen.toggleSection(header.dataset.section);
    syncExpanded();
    return true;
  }
  return false;
}

document.addEventListener("click", toggle);
document.addEventListener("keydown", (e) => {
  if ((e.key === "Enter" || e.key === " ") && e.target.matches("[data-machine], [data-section]")) {
    e.preventDefault();
    toggle(e);
  }
});

document.addEventListener("DOMContentLoaded", syncExpanded);
document.addEventListener("htmx:afterSettle", syncExpanded);

// The server closes a dialog after its form did its work, with an HX-Trigger
// of forge:close-dialog and the dialog's ID: like its Cancel button does.
document.body.addEventListener("forge:close-dialog", (e) => {
  const id = e.detail && e.detail.value;
  if (!id) return;
  const close = document.querySelector(`[data-templ-dialog-close="${CSS.escape(id)}"]`);
  if (close) close.click();
});
