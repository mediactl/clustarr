// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// Select, then one Edit on a configuration list (docs/design/style-guide.md
// §4.5.3; ui/views/listselect.templ): Collections, Import Lists and the
// Settings categories. Select (the list-checks icon) puts the page's
// [data-select-scope] in select mode: each row's [data-select-mark] shows,
// a tap on a row toggles it, and Edit opens the one selected row's sheet
// (its mark's data-edit-href) or, for several, the list's bulk sheet
// (data-select-bulk with an item=namespace/name per row). Select All, Done
// and Esc, Cmd/Ctrl-A, and Cmd/Ctrl/Shift-click on a row (which enters the
// mode) are macOS's. The selection is kept by ref, so a live redraw of the
// rows (Import Lists' stream, a list's refresh) keeps it.
(function () {
  "use strict";
  var chosen = new Set();

  // The list's scope, only on a page that has this script's Select toggle:
  // an inner table's scope (a season's episodes, rowselect.js) is its own,
  // and its Escape and Done are not this script's (R3-item-video-10).
  function scope() {
    return document.querySelector("[data-pick-toggle]") ? document.querySelector("[data-select-scope]") : null;
  }
  function selecting() {
    var s = scope();
    return !!s && s.hasAttribute("data-selecting");
  }
  function marks() {
    var s = scope();
    return s ? Array.prototype.slice.call(s.querySelectorAll("[data-select-mark]")) : [];
  }
  function rowOf(mark) {
    return mark.closest('[data-slot="card"], [data-slot="item"]') || mark.parentElement;
  }
  function markOf(row) {
    return row && row.querySelector("[data-select-mark]");
  }
  // A built-in row cannot be selected (R3-settings-4): its mark is
  // aria-disabled, drawn at 30%, a press or Space on the row does nothing,
  // and Select All passes it by, so Edit N never counts one.
  function locked(mark) {
    var row = rowOf(mark);
    return !!row && row.getAttribute("data-built-in") === "true";
  }
  function selectable() {
    return marks().filter(function (m) { return !locked(m); });
  }
  function withItems(url, refs) {
    var q = refs.map(function (r) { return "item=" + encodeURIComponent(r); }).join("&");
    return url + (url.indexOf("?") < 0 ? "?" : "&") + q;
  }

  // paint draws the marks from the kept selection, dropping refs whose rows
  // are gone, then the count, Select All's word and Edit.
  function paint() {
    var s = scope();
    if (!s) return;
    var all = marks();
    var present = new Set(all.map(function (m) { return m.getAttribute("data-ref"); }));
    chosen.forEach(function (r) { if (!present.has(r)) chosen.delete(r); });
    all.forEach(function (m) {
      if (locked(m)) {
        chosen.delete(m.getAttribute("data-ref"));
        if (m.getAttribute("aria-disabled") !== "true") m.setAttribute("aria-disabled", "true");
      }
      var on = chosen.has(m.getAttribute("data-ref"));
      m.setAttribute("aria-checked", on ? "true" : "false");
      var row = rowOf(m);
      if (row) row.toggleAttribute("data-selected", on);
    });
    var n = chosen.size;
    document.querySelectorAll("[data-pick-count]").forEach(function (el) {
      var text = n + " Selected";
      if (el.textContent !== text) el.textContent = text;
    });
    var href = "#";
    var on = all.filter(function (m) { return chosen.has(m.getAttribute("data-ref")); });
    // One row edits where its row opens: a sheet, or a page (a collection's editor) the link goes to.
    var page = on.length === 1 && on[0].hasAttribute("data-edit-page");
    if (on.length === 1) {
      href = on[0].getAttribute("data-edit-href") || "#";
    } else if (on.length > 1) {
      href = withItems(s.getAttribute("data-select-bulk") || "#", on.map(function (m) { return m.getAttribute("data-ref"); }));
    }
    var plural = s.getAttribute("data-select-plural") || "Items";
    document.querySelectorAll("[data-pick-edit]").forEach(function (el) {
      el.setAttribute("href", href);
      el.toggleAttribute("data-modal-open", !page);
      el.setAttribute("aria-disabled", n === 0 ? "true" : "false");
      el.textContent = n > 1 ? "Edit " + n + " " + plural : "Edit";
    });
    var every = n > 0 && n === all.filter(function (m) { return !locked(m); }).length;
    document.querySelectorAll("[data-pick-all]").forEach(function (b) {
      var sw = b.querySelector("[data-select-all-word]"), dw = b.querySelector("[data-deselect-all-word]");
      if (sw) sw.hidden = every;
      if (dw) dw.hidden = !every;
    });
  }

  // focusFor puts the focus back where the press came from (R3-settings-9,
  // 2026-12-13): entering select mode, on the control that stands where the
  // Select toggle was (Done; the toggle itself while it still shows);
  // leaving, on the Select toggle, never BODY.
  function focusFor(on) {
    var toggle = document.querySelector("[data-pick-toggle]");
    var done = document.querySelector("[data-pick-done]");
    var to = on ? (toggle && toggle.offsetParent !== null ? toggle : done) : toggle;
    if (to && to.offsetParent !== null && document.activeElement !== to) to.focus();
  }
  function setSelecting(on, keepFocus) {
    var s = scope();
    if (!s) return;
    s.toggleAttribute("data-selecting", on);
    document.documentElement.toggleAttribute("data-selecting-rows", on);
    document.querySelectorAll("[data-pick-toggle]").forEach(function (t) {
      t.setAttribute("aria-pressed", on ? "true" : "false");
    });
    if (!on) chosen.clear();
    paint();
    if (!keepFocus) focusFor(on);
  }
  function toggle(mark) {
    if (locked(mark)) return;
    var r = mark.getAttribute("data-ref");
    if (chosen.has(r)) chosen.delete(r);
    else chosen.add(r);
    paint();
  }
  function selectAll(turnOn) {
    selectable().forEach(function (m) {
      var r = m.getAttribute("data-ref");
      if (turnOn) chosen.add(r);
      else chosen.delete(r);
    });
    paint();
  }

  // An Edit with nothing selected does nothing (modal.js opens a link).
  document.addEventListener("click", function (ev) {
    var e = ev.target.closest && ev.target.closest('[data-pick-edit][aria-disabled="true"]');
    if (e) {
      ev.preventDefault();
      ev.stopImmediatePropagation();
    }
  }, true);
  document.addEventListener("click", function (ev) {
    if (!ev.target.closest || !scope()) return;
    var t = ev.target;
    if (t.closest("[data-pick-toggle]")) {
      setSelecting(!selecting());
      return;
    }
    if (t.closest("[data-pick-done]")) {
      setSelecting(false);
      return;
    }
    if (t.closest("[data-pick-all]")) {
      var all = selectable();
      selectAll(!(all.length && all.every(function (m) { return chosen.has(m.getAttribute("data-ref")); })));
      return;
    }
    var row = t.closest('[data-select-scope] :is([data-slot="card"], [data-slot="item"])');
    var mark = markOf(row);
    if (!mark) return;
    var modified = ev.metaKey || ev.ctrlKey || ev.shiftKey;
    if (!selecting() && !modified) return;
    ev.preventDefault();
    ev.stopImmediatePropagation();
    if (!selecting()) setSelecting(true);
    toggle(mark);
  }, true);
  var OPEN_OVERLAY =
    '[data-slot$="dialog-content"][data-open], [data-slot="sheet-content"][data-open], [data-slot$="menu-content"][data-open], [data-slot="select-content"][data-open], [role="menu"][data-open], [role="listbox"][data-open]';
  document.addEventListener("keydown", function (ev) {
    if (!scope()) return;
    // Escape is Done (R3-settings-9): not while an overlay is open, which it
    // closes first (library.js's test; never a bare [role=dialog], which the
    // always-present sidebar sheet matches).
    if (ev.key === "Escape" && selecting() && !ev.defaultPrevented && !document.querySelector(OPEN_OVERLAY)) {
      setSelecting(false);
      return;
    }
    var a = document.activeElement;
    var typing = a && (a.matches("input, textarea, select") || a.isContentEditable);
    if ((ev.metaKey || ev.ctrlKey) && ev.key === "a" && selecting() && !typing) {
      ev.preventDefault();
      selectAll(true);
    }
  }, true);
  // A redraw keeps the selection; a saved bulk sheet ends select mode.
  document.addEventListener("htmx:afterSettle", paint);
  document.addEventListener("htmx:sseMessage", function () { setTimeout(paint, 0); });
  ["config-saved", "collections-changed", "list-saved"].forEach(function (name) {
    document.body.addEventListener(name, function () {
      if (selecting()) setSelecting(false, true);
    });
  });
})();
