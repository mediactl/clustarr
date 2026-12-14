// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// The light of interactive Liquid Glass (docs/design/style-guide.md §12.1;
// input.css, "Interactive Liquid Glass"). A press lights a glass control
// from where it landed -- "starting right under your fingertips, the glow
// spreads throughout the element" (WWDC25, Meet Liquid Glass) -- so at a
// pointerdown of any kind this sets --lx and --ly, the press's place across
// the control as percentages. A mouse over one lights its top edge under the
// pointer: --lx follows it, rAF-throttled, --ly 0%. The light's angle never
// chases the pointer: on macOS it stays at the top leading corner.
(function () {
  "use strict";
  var GLASS = [
    "[data-toolbar] :is([data-slot='button'], .group\\/button, [data-slot$='-trigger'], [data-slot='toggle'])",
    ":is([data-topbar], [data-tablet-bar], [data-page-actions], [data-page-head-actions]) :is([data-slot='button'], .group\\/button, [data-slot$='-trigger'], [data-slot='toggle'])",
    "[data-back]",
    "div[data-neighbours] [data-slot='button']",
    "[data-tabbar] :is(a, [data-slot='button'], .group\\/button)",
    "[data-toptabs] a",
    ":is([data-selection-bar], [data-bottom-bar], [data-bulk-bar]) :is([data-slot='button'], .group\\/button)",
    "[data-hero] :is([data-slot='button'], .group\\/button, [data-slot$='-trigger'])",
    "[data-card-actions] :is([data-slot='button'], .group\\/button)",
    "[data-jump-handle]",
    ":is([data-slot='button'], .group\\/button).bg-primary",
  ].join(", ");
  var place = function (el, x, y) {
    var r = el.getBoundingClientRect();
    if (!r.width || !r.height) return;
    el.style.setProperty("--lx", (((x - r.left) / r.width) * 100).toFixed(1) + "%");
    el.style.setProperty("--ly", y === null ? "0%" : (((y - r.top) / r.height) * 100).toFixed(1) + "%");
  };
  var over = null, x = 0, queued = false;
  var paint = function () {
    queued = false;
    if (over) place(over, x, null);
  };
  document.addEventListener("pointermove", function (e) {
    if (e.pointerType !== "mouse" || e.buttons) return;
    var t = e.target.closest && e.target.closest(GLASS);
    over = t;
    if (!t) return;
    x = e.clientX;
    if (!queued) {
      queued = true;
      requestAnimationFrame(paint);
    }
  }, { passive: true });
  document.addEventListener("pointerdown", function (e) {
    var t = e.target.closest && e.target.closest(GLASS);
    if (t) place(t, e.clientX, e.clientY);
  }, { passive: true, capture: true });
})();
