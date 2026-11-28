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

  function scope() {
    return document.querySelector("[data-select-scope]");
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
    var every = n > 0 && n === all.length;
    document.querySelectorAll("[data-pick-all]").forEach(function (b) {
      var sw = b.querySelector("[data-select-all-word]"), dw = b.querySelector("[data-deselect-all-word]");
      if (sw) sw.hidden = every;
      if (dw) dw.hidden = !every;
    });
  }

  function setSelecting(on) {
    var s = scope();
    if (!s) return;
    s.toggleAttribute("data-selecting", on);
    document.documentElement.toggleAttribute("data-selecting-rows", on);
    document.querySelectorAll("[data-pick-toggle]").forEach(function (t) {
      t.setAttribute("aria-pressed", on ? "true" : "false");
    });
    if (!on) chosen.clear();
    paint();
  }
  function toggle(mark) {
    var r = mark.getAttribute("data-ref");
    if (chosen.has(r)) chosen.delete(r);
    else chosen.add(r);
    paint();
  }
  function selectAll(turnOn) {
    marks().forEach(function (m) {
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
      var all = marks();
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
  document.addEventListener("keydown", function (ev) {
    if (!scope()) return;
    if (ev.key === "Escape" && selecting() && !document.querySelector('[role="dialog"]:not([hidden]), dialog[open]')) {
      setSelecting(false);
      return;
    }
    var a = document.activeElement;
    var typing = a && (a.matches("input, textarea, select") || a.isContentEditable);
    if ((ev.metaKey || ev.ctrlKey) && ev.key === "a" && selecting() && !typing) {
      ev.preventDefault();
      selectAll(true);
    }
  });
  // A redraw keeps the selection; a saved bulk sheet ends select mode.
  document.addEventListener("htmx:afterSettle", paint);
  document.addEventListener("htmx:sseMessage", function () { setTimeout(paint, 0); });
  ["config-saved", "collections-changed", "list-saved"].forEach(function (name) {
    document.body.addEventListener(name, function () {
      if (selecting()) setSelecting(false);
    });
  });
})();
