// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// Edit mode (2026-11-28, the Liquid Glass redesign, after the Music app's
// Library > Edit): an [data-edit-toggle] turns its [data-edit-scope] into
// Edit mode (data-editing) and reads Done; the theme shows the scope's
// [data-edit-only] parts and hides its [data-edit-hide] ones.
//
// The Hubs page's reorder handles ([data-hub-handle], views.hubHandle): a
// drag moves the row under the pointer and, dropped somewhere new, posts
// the move; ArrowUp and ArrowDown post a move of one place. Either is
// answered like every hub edit, the toast and, out of band, the library's
// rows as written; focus goes back to the moved hub's handle.
(function () {
  "use strict";

  document.addEventListener("click", function (e) {
    var t = e.target.closest && e.target.closest("[data-edit-toggle]");
    if (!t) return;
    var scope = t.closest("[data-edit-scope]");
    if (!scope) return;
    var on = !scope.hasAttribute("data-editing");
    scope.toggleAttribute("data-editing", on);
    t.setAttribute("aria-pressed", on ? "true" : "false");
    var ew = t.querySelector("[data-edit-word]"), dw = t.querySelector("[data-done-word]");
    if (ew) ew.hidden = on;
    if (dw) dw.hidden = !on;
  });

  var refocus = "";
  var move = function (h, to) {
    refocus = h.getAttribute("data-hub-key");
    htmx.ajax("POST", h.getAttribute("data-hub-path"), {
      target: "#action-status",
      swap: "innerHTML",
      values: { library: h.getAttribute("data-hub-library"), op: "move", hub: refocus, to: String(to) },
    });
  };
  document.addEventListener("htmx:afterSettle", function () {
    if (!refocus) return;
    var key = refocus;
    refocus = "";
    document.querySelectorAll("[data-hub-handle]").forEach(function (h) {
      if (h.getAttribute("data-hub-key") === key && h.offsetParent) h.focus();
    });
  });

  document.addEventListener("keydown", function (e) {
    var h = e.target.closest && e.target.closest("[data-hub-handle]");
    if (!h || (e.key !== "ArrowUp" && e.key !== "ArrowDown")) return;
    e.preventDefault();
    var row = h.closest("tr");
    var last = row.parentElement.children.length - 1;
    var i = parseInt(h.getAttribute("data-hub-index"), 10);
    var to = e.key === "ArrowUp" ? i - 1 : i + 1;
    if (to < 0 || to > last) return;
    move(h, to);
  });

  var drag = null;
  document.addEventListener("pointerdown", function (e) {
    var h = e.target.closest && e.target.closest("[data-hub-handle]");
    if (!h || e.button !== 0) return;
    var row = h.closest("tr");
    if (!row) return;
    e.preventDefault();
    h.setPointerCapture(e.pointerId);
    drag = { h: h, row: row, body: row.parentElement, from: Array.prototype.indexOf.call(row.parentElement.children, row) };
    row.setAttribute("data-dragging", "");
  });
  document.addEventListener("pointermove", function (e) {
    if (!drag) return;
    var before = null;
    var rows = drag.body.children;
    for (var i = 0; i < rows.length; i++) {
      var r = rows[i];
      if (r === drag.row) continue;
      var box = r.getBoundingClientRect();
      if (e.clientY < box.top + box.height / 2) {
        before = r;
        break;
      }
    }
    if (before !== drag.row.nextElementSibling || (!before && drag.row !== drag.body.lastElementChild)) {
      drag.body.insertBefore(drag.row, before);
    }
  });
  // drop ends a drag: a pointerup posts the move, a cancel puts the row
  // back where it was.
  var drop = function (e) {
    if (!drag) return;
    var d = drag;
    drag = null;
    d.row.removeAttribute("data-dragging");
    var to = Array.prototype.indexOf.call(d.body.children, d.row);
    if (to === d.from) return;
    if (e.type === "pointercancel") {
      d.body.insertBefore(d.row, d.body.children[d.from > to ? d.from + 1 : d.from] || null);
      return;
    }
    move(d.h, to);
  };
  document.addEventListener("pointerup", drop);
  document.addEventListener("pointercancel", drop);
})();
