// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// An item's action row never clips (2026-12-08, round 2, R1-lens-input-11;
// style guide §4.5.1; HIG: a toolbar's items that do not fit move into its
// More menu). The row (views.actionRow) is one line that never wraps: the
// primary capsule, the circles, the "…". Each circle that may leave the
// row carries data-overflow-rank (1 leaves first, the least used) and has
// a twin row in the "…" menu, data-overflow-twin, hidden by default.
//
// A ResizeObserver watches each row and its capsule (whose size follows the
// text size; the row's follows the window). In its callback, and only
// there, this reads the row's layout: while the row is wider than its box
// it hides the visible circle of the lowest rank and shows its twin; when
// room comes back it brings circles back, the highest rank first. The
// capsule and the "…" never leave the row. A row whose overflow is one
// action or none has its "…" hidden (data-act-overflow) while it holds no
// twin. A twin presses its circle, after the menu has closed.
//
// The last step (R3-item-other-5, 2026-12-09): a row that still overflows
// with every ranked circle in the "…" (a long capsule at 175% or 200%)
// takes data-stacked: the capsule spans the row on its own line, its label
// whole, and what is left of the circles, the "…" last, trails on the line
// below (input.css). It unstacks only when the single row, its circles
// still out, fits again; from there they come back as before. The "…" is
// never hidden. A stack changes the row's height, so the observer lets go
// of the row while the attribute flips and takes it up again on the next
// frame: a size change inside its own callback would be a loop error.
(function () {
  "use strict";

  var OVERFLOWED = "data-overflowed";
  var STACKED = "data-stacked";

  function rank(el) {
    return +el.getAttribute("data-overflow-rank") || 0;
  }
  function circles(bar) {
    return Array.prototype.slice.call(bar.querySelectorAll("[data-overflow-rank]")).sort(function (a, b) {
      return rank(a) - rank(b);
    });
  }
  function trigger(bar) {
    return bar.querySelector("[data-act-more], [data-act-overflow]");
  }
  // The menu's content, wherever the runtime has portalled it.
  function menu(bar) {
    var t = trigger(bar);
    var id = t && t.getAttribute("data-templ-controls");
    return id ? document.getElementById(id) : null;
  }
  function twin(bar, r) {
    var m = menu(bar);
    return m ? m.querySelector('[data-overflow-twin="' + r + '"]') : null;
  }
  function set(bar, circle, out) {
    if (out) circle.setAttribute(OVERFLOWED, "");
    else circle.removeAttribute(OVERFLOWED);
    var t = twin(bar, rank(circle));
    if (t) t.hidden = !out;
    var only = bar.querySelector("[data-act-overflow]");
    if (only) only.hidden = !bar.querySelector("[" + OVERFLOWED + "]");
  }
  function over(bar) {
    return bar.scrollWidth > bar.clientWidth + 1;
  }
  // The capsule: the primary slot's button (its hidden form comes first).
  function face(bar) {
    return bar.querySelector('[data-act="primary"] > :is(button, a, [data-slot="button"])');
  }
  function fit(bar) {
    if (!bar.isConnected) return;
    var list = circles(bar);
    var stacked = bar.hasAttribute(STACKED);
    if (stacked) {
      // Unstack only when the single row fits with every circle still out.
      bar.removeAttribute(STACKED);
      if (over(bar)) {
        bar.setAttribute(STACKED, "");
        return;
      }
    }
    // Room back: the highest-ranked circle out of the row first.
    for (var i = list.length - 1; i >= 0; i--) {
      if (!list[i].hasAttribute(OVERFLOWED)) continue;
      set(bar, list[i], false);
      if (over(bar)) {
        set(bar, list[i], true);
        break;
      }
    }
    // Too little: the lowest-ranked circle in the row leaves first.
    for (var j = 0; j < list.length && over(bar); j++) {
      if (!list[j].hasAttribute(OVERFLOWED)) set(bar, list[j], true);
    }
    // Still too little with every ranked circle out: the capsule takes a
    // line of its own.
    var stack = over(bar);
    if (stack) bar.setAttribute(STACKED, "");
    if (stack !== stacked) rewatch(bar);
  }
  // The row's height changed under the observer's callback: let go of the
  // row and its capsule, and observe them again on the next frame.
  function rewatch(bar) {
    var f = face(bar);
    ro.unobserve(bar);
    if (f) ro.unobserve(f);
    requestAnimationFrame(function () {
      if (!bar.isConnected) return;
      ro.observe(bar);
      var g = face(bar);
      if (g) ro.observe(g);
    });
  }

  var ro = new ResizeObserver(function (entries) {
    var bars = [];
    entries.forEach(function (e) {
      var bar = e.target.closest("[data-action-bar]");
      if (bar && bars.indexOf(bar) < 0) bars.push(bar);
    });
    bars.forEach(fit);
  });
  var watched = new WeakSet();
  function watch(root) {
    if (!root || !root.querySelectorAll) return;
    var bars = root.matches && root.matches("[data-action-bar]") ? [root] : [];
    bars = bars.concat(Array.prototype.slice.call(root.querySelectorAll("[data-action-bar]")));
    bars.forEach(function (bar) {
      if (watched.has(bar) || !bar.querySelector("[data-overflow-rank]")) return;
      watched.add(bar);
      ro.observe(bar);
      var f = face(bar);
      if (f) ro.observe(f);
    });
  }

  // A twin presses the circle it stands for once the menu has closed, so a
  // sheet the circle opens never opens under the menu.
  document.addEventListener("click", function (e) {
    var item = e.target.closest && e.target.closest("[data-overflow-twin]");
    if (!item) return;
    var bars = document.querySelectorAll("[data-action-bar]");
    for (var k = 0; k < bars.length; k++) {
      var m = menu(bars[k]);
      if (!m || !m.contains(item)) continue;
      var circle = bars[k].querySelector('[data-overflow-rank="' + item.getAttribute("data-overflow-twin") + '"]');
      var press = circle && circle.querySelector("button, [data-slot='button']");
      if (press) setTimeout(function () { press.click(); }, 0);
      return;
    }
  });

  document.addEventListener("htmx:load", function (e) {
    watch(e.detail && e.detail.elt);
  });
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { watch(document.body); });
  } else {
    watch(document.body);
  }
})();
