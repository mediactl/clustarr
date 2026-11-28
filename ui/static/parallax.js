// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// Parallax (docs/design/style-guide.md §9a, after tvOS): a pointer over a
// [data-parallax] tile tilts its art toward the pointer. This sets the
// pointer's place on the tile's art as --px/--py in [-1, 1] and the sheen's
// as --sx/--sy, one rect read a frame; the theme does the rest with
// transforms. Only where there is a fine pointer to hover with and motion is
// not reduced.
(function () {
  "use strict";
  var fine = window.matchMedia("(hover: hover) and (pointer: fine)");
  var still = window.matchMedia("(prefers-reduced-motion: reduce)");
  var tile = null, x = 0, y = 0, queued = false;

  var paint = function () {
    queued = false;
    if (!tile) return;
    var art = tile.querySelector("[data-card-art]") || tile;
    var r = art.getBoundingClientRect();
    if (!r.width || !r.height) return;
    var px = Math.max(-1, Math.min(1, ((x - r.left) / r.width) * 2 - 1));
    var py = Math.max(-1, Math.min(1, ((y - r.top) / r.height) * 2 - 1));
    tile.style.setProperty("--px", px.toFixed(3));
    tile.style.setProperty("--py", py.toFixed(3));
    tile.style.setProperty("--sx", ((px + 1) * 50).toFixed(1) + "%");
    tile.style.setProperty("--sy", ((py + 1) * 50).toFixed(1) + "%");
    tile.setAttribute("data-tilting", "");
  };
  var settle = function (t) {
    if (!t) return;
    ["--px", "--py", "--sx", "--sy"].forEach(function (p) {
      t.style.removeProperty(p);
    });
    t.removeAttribute("data-tilting");
  };

  document.addEventListener("pointermove", function (e) {
    if (!fine.matches || still.matches || e.pointerType !== "mouse") return;
    var t = e.target.closest && e.target.closest("[data-parallax]");
    if (t && t.closest("[data-selecting]")) t = null;
    if (t !== tile) {
      settle(tile);
      tile = t;
    }
    if (!tile) return;
    x = e.clientX;
    y = e.clientY;
    if (!queued) {
      queued = true;
      requestAnimationFrame(paint);
    }
  }, { passive: true });
  document.addEventListener("pointerleave", function () {
    settle(tile);
    tile = null;
  });
})();
