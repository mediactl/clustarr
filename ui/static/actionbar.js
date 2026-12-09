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
(function () {
  "use strict";

  var OVERFLOWED = "data-overflowed";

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
  function fit(bar) {
    if (!bar.isConnected) return;
    var list = circles(bar);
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
      var face = bar.querySelector('[data-act="primary"] > *');
      if (face) ro.observe(face);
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
