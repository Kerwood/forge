// Small additions to the docs site. Every handler is on the document, so pages
// loaded by instant navigation are covered too.

// The site name in the header goes to the front page, like the logo.
document.addEventListener("click", function (event) {
  if (!event.target.closest(".md-header__topic:first-child")) return;
  var logo = document.querySelector(".md-header__button.md-logo");
  if (logo) location.href = logo.href;
});

// Links to other sites open in a new tab.
document.addEventListener("click", function (event) {
  var link = event.target.closest("a[href]");
  if (!link || link.host === location.host || !/^https?:$/.test(link.protocol)) return;
  link.target = "_blank";
  link.rel = "noopener";
}, true);

// Screenshots open full size when clicked. Click again, or press Escape, to close.
(function () {
  function close() {
    var box = document.querySelector(".forge-lightbox");
    if (box) box.remove();
  }

  document.addEventListener("click", function (event) {
    if (event.target.closest(".forge-lightbox")) {
      close();
      return;
    }
    var img = event.target.closest("img.forge-shot");
    if (!img) return;
    var box = document.createElement("div");
    box.className = "forge-lightbox";
    var big = document.createElement("img");
    big.src = img.currentSrc || img.src;
    big.alt = img.alt;
    box.appendChild(big);
    document.body.appendChild(box);
  });

  document.addEventListener("keydown", function (event) {
    if (event.key === "Escape") close();
  });
})();

// On pages with a <div class="forge-toc-collapse">, like Helm values, the
// second level of "On this page" is collapsible: each top-level entry gets a
// chevron, and the entry you're reading opens by itself as you scroll.
(function () {
  function entries() {
    return document.querySelectorAll(".forge-toc-collapsible > .md-nav__list > .md-nav__item");
  }

  function setup() {
    if (!document.querySelector(".md-content .forge-toc-collapse")) return;
    document.querySelectorAll(".md-nav--secondary").forEach(function (toc) {
      if (toc.classList.contains("forge-toc-collapsible")) return;
      toc.classList.add("forge-toc-collapsible");
      toc.querySelectorAll(":scope > .md-nav__list > .md-nav__item").forEach(function (item) {
        if (!item.querySelector(":scope > nav.md-nav")) return;
        var button = document.createElement("button");
        button.type = "button";
        button.className = "forge-toc-toggle";
        button.setAttribute("aria-label", "Show or hide the values");
        item.classList.add("forge-toc-parent");
        item.insertBefore(button, item.querySelector(":scope > nav.md-nav"));
      });
    });
    follow();
  }

  // Opens the entry with the active link, and closes the others that were
  // opened by scrolling, not by a click.
  function follow() {
    entries().forEach(function (item) {
      var active = !!item.querySelector(".md-nav__link--active");
      item.classList.toggle("forge-toc-current", active);
      if (!active) item.classList.remove("forge-toc-closed");
    });
  }

  document.addEventListener("click", function (event) {
    var button = event.target.closest(".forge-toc-toggle");
    if (!button) return;
    var item = button.parentElement;
    var open = item.classList.contains("forge-toc-open") || item.classList.contains("forge-toc-current");
    item.classList.toggle("forge-toc-open", !open);
    item.classList.toggle("forge-toc-closed", open);
  });

  var queued = false;
  document.addEventListener("scroll", function () {
    if (queued) return;
    queued = true;
    requestAnimationFrame(function () {
      queued = false;
      follow();
    });
  }, { passive: true });

  if (window.document$) window.document$.subscribe(setup);
  else document.addEventListener("DOMContentLoaded", setup);
})();
