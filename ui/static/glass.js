// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// Glare (docs/design/style-guide.md §9.4): interactive Liquid Glass catches
// the light where the pointer is. This sets --glare-x, the pointer's place
// across the hovered glass control as a percentage, for the theme's
// --lg-glare. The light's angle never chases the pointer: on macOS it stays
// at the top leading corner.
(function () {
  "use strict";
  var GLASS = ":is([data-toolbar], [data-page-actions], [data-tabbar], [data-selection-bar], [data-toptabs]) :is([data-slot='button'], .group\\/button, a)";
  var el = null, x = 0, queued = false;
  var paint = function () {
    queued = false;
    if (!el) return;
    var r = el.getBoundingClientRect();
    if (r.width) el.style.setProperty("--glare-x", (((x - r.left) / r.width) * 100).toFixed(1) + "%");
  };
  document.addEventListener("pointermove", function (e) {
    if (e.pointerType !== "mouse") return;
    var t = e.target.closest && e.target.closest(GLASS);
    if (t !== el) {
      if (el) el.style.removeProperty("--glare-x");
      el = t;
    }
    if (!el) return;
    x = e.clientX;
    if (!queued) {
      queued = true;
      requestAnimationFrame(paint);
    }
  }, { passive: true });
})();
