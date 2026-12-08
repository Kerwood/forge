// Which collapsible sections and machine rows are open. Loaded in <head>
// without defer, so it runs before the page is drawn.
//
// Open content is shown by a style element with a rule per open section or
// row, rather than by removing the hidden attribute after the page loads.
// The rules match from the first paint, and keep matching the new HTML that
// live updates swap in, so open content never shows closed for a moment.
//
// Sections are remembered in the browser. Machine rows are only remembered
// until the page is left.
(() => {
  const sectionKey = "forge:section:";
  const sections = new Set(
    Object.keys(localStorage)
      .filter((k) => k.startsWith(sectionKey) && localStorage.getItem(k) === "open")
      .map((k) => k.slice(sectionKey.length)),
  );
  const machines = new Set();

  const style = document.createElement("style");
  document.head.appendChild(style);

  // Closed by default. Not with the hidden attribute: Tailwind makes that
  // display: none !important in a cascade layer, which no unlayered rule can
  // override. The open rules win here by being more specific.
  const sel = (attr, value) => `[${attr}="${CSS.escape(value)}"]`;
  function render() {
    const rules = ["[data-section-body], [data-machine-details] { display: none; }"];
    for (const s of sections) {
      rules.push(`${sel("data-section-body", s)}[data-section-body] { display: block; }`);
      rules.push(`${sel("data-section", s)} [data-chevron] { rotate: 90deg; }`);
    }
    for (const m of machines) {
      rules.push(`${sel("data-machine-details", m)}[data-machine-details] { display: table-row; }`);
      rules.push(`${sel("data-machine", m)} [data-chevron] { rotate: 90deg; }`);
    }
    style.textContent = rules.join("\n");
  }
  render();

  window.forgeOpen = {
    section: (name) => sections.has(name),
    machine: (name) => machines.has(name),
    toggleSection(name) {
      if (sections.delete(name)) localStorage.setItem(sectionKey + name, "closed");
      else sections.add(name), localStorage.setItem(sectionKey + name, "open");
      render();
    },
    toggleMachine(name) {
      if (!machines.delete(name)) machines.add(name);
      render();
    },
  };
})();
