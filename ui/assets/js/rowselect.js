// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
/*
 * Row selection for an inner table (owner, 2026-11-17: a season's episodes,
 * an artist's albums, an author's books, a comic's issues, the Live TV
 * channels). views.selectHead / selectCell draw the marks (a button
 * role=checkbox, no component script), views.RowAttrs names each row
 * (data-row-ref), views.selectionBar is the page's one bar.
 *
 * The selection is a page-level map of ref to the value posted for it (the
 * row's data-row-value, else the ref), so it survives a row swapped by its
 * own toggle, a season fetched again and a table refetched: rows are
 * re-marked when htmx settles, and a ref whose row is gone is dropped. A
 * click with Shift selects the range from the last row toggled, within one
 * table (its [data-select-scope]); the toolbar's Select All capsule
 * (datatable.templ) selects the whole table.
 * The bar's verbs post through htmx; the selected values are added as
 * "item" fields at htmx:configRequest. The server's rows-bulk-done event
 * clears the selection; a reply that reports failures keeps it.
 *
 * Only attributes and text nodes are written, each only when it differs,
 * so the component lifecycle's observer has nothing to rescan.
 */
(function () {
  "use strict";
  var selected = new Map();
  var anchor = null;

  function rowOf(el) {
    return el.closest("[data-row-ref]");
  }
  function refOf(row) {
    return row.getAttribute("data-row-ref");
  }
  function valueOf(row) {
    return row.getAttribute("data-row-value") || refOf(row);
  }
  function scopeOf(el) {
    return el.closest("[data-select-scope]") || document;
  }
  function rowsIn(scope) {
    return Array.prototype.slice.call(scope.querySelectorAll("[data-row-ref]"));
  }
  function setAttr(el, name, value) {
    if (value === null) {
      if (el.hasAttribute(name)) el.removeAttribute(name);
    } else if (el.getAttribute(name) !== value) {
      el.setAttribute(name, value);
    }
  }

  // html[data-with-selection-bar]: the page shown has its selection bar
  // up (input.css: --foot-clear, so a phone's toasts stand over it and a
  // focused control scrolls clear of it; R4-content-B5). Looked up in
  // #page-body, never document-wide: a kept library tab is elsewhere.
  function barFact() {
    var body = document.getElementById("page-body");
    var bar = body && selected.size > 0 ? body.querySelector("[data-selection-bar]") : null;
    var on = !!bar && !bar.hidden;
    var d = document.documentElement;
    if (d.hasAttribute("data-with-selection-bar") !== on) d.toggleAttribute("data-with-selection-bar", on);
  }

  // markRows writes each row's state and its mark's.
  function markRows(rows) {
    rows.forEach(function (row) {
      var on = selected.has(refOf(row));
      setAttr(row, "data-state", on ? "selected" : null);
      var mark = row.querySelector("[data-select-row]");
      if (mark) setAttr(mark, "aria-checked", on ? "true" : "false");
    });
  }
  // A pass of rows still to mark after Select All; a newer render drops it.
  var pass = 0;

  // render marks the rows (all of them, or those Select All left for
  // later frames are skipped by passing skipRows) and the page's counts,
  // capsules and bar.
  function render(skipRows) {
    if (selected.size === 0 && !document.querySelector('[data-row-ref][data-state="selected"]')) {
      pass++;
      document.querySelectorAll("[data-selection-bar]").forEach(function (bar) {
        if (!bar.hidden) bar.hidden = true;
      });
      capsules();
      barFact();
      return;
    }
    if (!skipRows) {
      pass++;
      markRows(Array.prototype.slice.call(document.querySelectorAll("[data-row-ref]")));
    }
    capsules();
    document.querySelectorAll("[data-rows-count]").forEach(function (c) {
      var text = String(selected.size);
      if (c.firstChild) {
        if (c.firstChild.nodeValue !== text) c.firstChild.nodeValue = text;
      } else {
        c.textContent = text;
      }
    });
    document.querySelectorAll("[data-rows-noun]").forEach(function (n) {
      var noun = selected.size === 1 ? "item" : "items";
      if (n.textContent !== noun) n.textContent = noun;
    });
    document.querySelectorAll("[data-selection-bar]").forEach(function (bar) {
      var hide = selected.size === 0;
      if (bar.hidden !== hide) bar.hidden = hide;
    });
    barFact();
  }

  // capsules sets each table's Select All capsule (datatable.templ) to
  // "Deselect All" once every row of its table is ticked.
  function capsules() {
    document.querySelectorAll("[data-select-all]").forEach(function (all) {
      var rows = rowsIn(scopeOf(all));
      var every =
        rows.length > 0 &&
        rows.every(function (r) {
          return selected.has(refOf(r));
        });
      var sw = all.querySelector("[data-select-all-word]"),
        dw = all.querySelector("[data-deselect-all-word]");
      if (sw && sw.hidden !== every) sw.hidden = every;
      if (dw && dw.hidden !== !every) dw.hidden = !every;
    });
  }

  // selectAll ticks (or unticks) every row of a table without an event per
  // circle (style guide §4.5.3): the rows near the screen in this frame,
  // the rest 60 a frame.
  function selectAll(rows, on) {
    rows.forEach(function (r) {
      set(r, on);
    });
    var h = window.innerHeight;
    var near = [],
      later = [];
    rows.forEach(function (r) {
      var b = r.getBoundingClientRect();
      (b.bottom > -h && b.top < 2 * h ? near : later).push(r);
    });
    markRows(near);
    render(true);
    var mine = ++pass;
    function next() {
      if (mine !== pass || later.length === 0) return;
      markRows(later.splice(0, 60));
      if (later.length) requestAnimationFrame(next);
    }
    if (later.length) requestAnimationFrame(next);
  }

  function set(row, on) {
    if (on) selected.set(refOf(row), valueOf(row));
    else selected.delete(refOf(row));
  }
  function clear() {
    selected.clear();
    anchor = null;
    render();
  }

  document.addEventListener("mousedown", function (e) {
    if (e.shiftKey && e.target.closest && e.target.closest("[data-select-row]")) e.preventDefault();
  });

  // toggle flips a row, or with Shift the range from the last row toggled.
  function toggle(row, shift) {
    var on = !selected.has(refOf(row));
    var scope = scopeOf(row);
    var from = anchor && shift ? scope.querySelector('[data-row-ref="' + CSS.escape(anchor) + '"]') : null;
    if (from) {
      var rows = rowsIn(scope);
      var a = rows.indexOf(from);
      var b = rows.indexOf(row);
      for (var i = Math.min(a, b); i <= Math.max(a, b); i++) set(rows[i], on);
    } else {
      set(row, on);
    }
    anchor = refOf(row);
    render();
  }

  // Photos-style selection (style guide §4.5.7; R2-content-B3, 2026-12-08):
  // while a table selects, a press anywhere on a row toggles it, not only
  // its mark. The row's links are inert meanwhile (input.css, the scope's
  // --select-pass). The pressed fill is the row's data-pressed, set at
  // pointerdown and cleared at pointerup, pointercancel, when the pointer
  // leaves the row or a scroll starts: :hover stuck on a tapped row before.
  // A press that becomes a scroll toggles nothing; the click that follows
  // a press is swallowed, so no control in the row acts on it.
  var press = null;
  var swallow = { row: null, until: 0 };
  function selectingRow(el) {
    if (!el || !el.closest) return null;
    var row = el.closest("[data-row-ref]");
    if (!row) return null;
    var scope = row.closest("[data-select-scope]");
    return scope && scope.hasAttribute("data-selecting") ? row : null;
  }
  // rowFor is the selecting row under a pointer event: its target's, or,
  // where the target is the table itself (a cell resting while selecting,
  // the chevron's, is visibility: hidden and so no target), the row whose
  // band holds the pointer.
  function rowFor(e) {
    var row = selectingRow(e.target);
    if (row || !e.target || !e.target.closest) return row;
    var table = e.target.closest("table");
    var scope = table && table.closest("[data-select-scope]");
    if (!scope || !scope.hasAttribute("data-selecting")) return null;
    var rows = table.querySelectorAll("[data-row-ref]");
    for (var i = 0; i < rows.length; i++) {
      var b = rows[i].getBoundingClientRect();
      if (e.clientY >= b.top && e.clientY < b.bottom) return rows[i];
    }
    return null;
  }
  function own(el) {
    return !!el.closest("[data-select-row], [data-select-all], [data-selection-bar]");
  }
  function endPress(cancelled) {
    if (!press) return;
    setAttr(press.row, "data-pressed", null);
    if (cancelled) swallow = { row: press.row, until: performance.now() + 600 };
    press = null;
  }
  document.addEventListener(
    "pointerdown",
    function (e) {
      endPress(true);
      if (e.button !== 0) return;
      var row = rowFor(e);
      if (!row || own(e.target)) return;
      press = { row: row, id: e.pointerId, x: e.clientX, y: e.clientY };
      setAttr(row, "data-pressed", "");
    },
    true,
  );
  document.addEventListener(
    "pointermove",
    function (e) {
      if (press && e.pointerId === press.id && Math.abs(e.clientX - press.x) + Math.abs(e.clientY - press.y) > 10) endPress(true);
    },
    true,
  );
  document.addEventListener(
    "pointerout",
    function (e) {
      if (press && e.pointerId === press.id && !(e.relatedTarget && press.row.contains(e.relatedTarget))) endPress(true);
    },
    true,
  );
  document.addEventListener(
    "pointercancel",
    function () {
      endPress(true);
    },
    true,
  );
  document.addEventListener(
    "scroll",
    function () {
      endPress(true);
    },
    { capture: true, passive: true },
  );
  document.addEventListener(
    "pointerup",
    function (e) {
      if (!press || e.pointerId !== press.id) return;
      var row = press.row;
      endPress(false);
      if (rowFor(e) !== row) return;
      swallow = { row: row, until: performance.now() + 600 };
      toggle(row, e.shiftKey);
    },
    true,
  );
  // The press's click, or one with no press before it (a script's, the
  // keyboard's on a control in the row): nothing in the row acts on it;
  // the latter toggles the row.
  document.addEventListener(
    "click",
    function (e) {
      var row = selectingRow(e.target);
      if (!row || own(e.target)) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      var pressed = swallow.row === row && performance.now() < swallow.until;
      swallow = { row: null, until: 0 };
      if (!pressed) toggle(row, e.shiftKey);
    },
    true,
  );
  // Space and Enter on whatever has focus in a selecting row toggle it.
  document.addEventListener(
    "keydown",
    function (e) {
      if (e.key !== " " && e.key !== "Enter") return;
      var row = selectingRow(e.target);
      if (!row || own(e.target) || e.target.closest("input, textarea, select, [contenteditable]")) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      toggle(row, e.shiftKey);
    },
    true,
  );

  document.addEventListener("click", function (e) {
    var t = e.target.closest ? e.target : null;
    if (!t) return;
    var mark = t.closest("[data-select-row]");
    if (mark) {
      var row = rowOf(mark);
      if (!row) return;
      toggle(row, e.shiftKey);
      return;
    }
    var all = t.closest("[data-select-all]");
    if (all) {
      var rs = rowsIn(scopeOf(all));
      var every = rs.length > 0 && rs.every(function (r) {
        return selected.has(refOf(r));
      });
      selectAll(rs, !every);
      return;
    }
    if (t.closest("[data-rows-clear]")) clear();
  });

  // Escape does what Done does (R3-item-video-10, 2026-12-13): it clears the
  // ticks and leaves Select mode, with something ticked or not, and focus
  // returns to the Select toggle. Not while an overlay is open (it closes
  // first: a dialog or sheet, a menu, a listbox; library.js's test, never a
  // bare [role=dialog], which the always-present sidebar sheet matches), nor
  // in a field. Captured, so the test sees the overlay before it closes.
  var OPEN_OVERLAY =
    '[data-slot$="dialog-content"][data-open], [data-slot="sheet-content"][data-open], [data-slot$="menu-content"][data-open], [data-slot="select-content"][data-open], [role="menu"][data-open], [role="listbox"][data-open]';
  document.addEventListener(
    "keydown",
    function (e) {
      if (e.key !== "Escape" || e.defaultPrevented) return;
      var scopes = document.querySelectorAll("[data-select-scope][data-selecting]");
      if (scopes.length === 0 && selected.size === 0) return;
      if (e.target.closest && e.target.closest("input, textarea, select, [contenteditable]")) return;
      if (document.querySelector(OPEN_OVERLAY)) return;
      var toggle = null;
      scopes.forEach(function (scope) {
        var t = scope.querySelector("[data-select-toggle]");
        if (t) setSelecting(scope, t, false);
        toggle = toggle || t;
      });
      clear();
      if (toggle && toggle.offsetParent !== null) toggle.focus();
    },
    true,
  );

  // The bar's verbs, and a dialog's form marked data-rows-form, post the
  // selection.
  document.addEventListener("htmx:configRequest", function (e) {
    var elt = e.detail && e.detail.elt;
    if (!elt || !elt.closest || !elt.closest("[data-selection-bar], [data-rows-form]")) return;
    if (selected.size === 0) {
      e.preventDefault();
      return;
    }
    selected.forEach(function (v) {
      e.detail.formData.append("item", v);
    });
  });

  function resync() {
    if (selected.size === 0) return;
    selected.forEach(function (_, ref) {
      var row = document.querySelector('[data-row-ref="' + CSS.escape(ref) + '"]');
      if (row) selected.set(ref, valueOf(row));
      else selected.delete(ref);
    });
    render();
  }
  document.addEventListener("htmx:afterSettle", resync);
  document.addEventListener("htmx:oobAfterSwap", resync);
  document.addEventListener("rows-bulk-done", clear);
  // The bar's fact never outlives the page it was raised on: a page body
  // going out drops it, and a page put back from the history (its snapshot
  // taken mid-selection: the rows ticked, the bar up) takes its ticks back
  // from its rows, so the bar, its count and the fact say what it shows.
  document.addEventListener("htmx:beforeSwap", function (e) {
    var t = e.detail && e.detail.target;
    if (t && t.id === "page-body") document.documentElement.removeAttribute("data-with-selection-bar");
  });
  document.addEventListener("htmx:historyRestore", function () {
    var body = document.getElementById("page-body");
    if (body) {
      body.querySelectorAll('[data-row-ref][data-state="selected"]').forEach(function (row) {
        selected.set(refOf(row), valueOf(row));
      });
    }
    if (selected.size) resync();
    else render();
  });

  // Select mode: a list's Select shows its rows' marks and reads Done;
  // Done hides them and clears what they selected.
  function setSelecting(scope, t, on) {
    scope.toggleAttribute("data-selecting", on);
    t.setAttribute("aria-pressed", on ? "true" : "false");
    var sw = t.querySelector("[data-select-word]"), dw = t.querySelector("[data-done-word]");
    if (sw) sw.hidden = on;
    if (dw) dw.hidden = !on;
    // The toolbar group's Select All shows while the table selects.
    scope.querySelectorAll("[data-select-all]").forEach(function (all) {
      if (all.closest("[data-select-scope]") === scope && all.hidden === on) all.hidden = !on;
    });
  }
  document.addEventListener("click", function (e) {
    var t = e.target.closest && e.target.closest("[data-select-toggle]");
    if (!t) return;
    var scope = t.closest("[data-select-scope]");
    if (!scope) return;
    var on = !scope.hasAttribute("data-selecting");
    setSelecting(scope, t, on);
    if (!on) clear();
    // Select keeps the focus on the toggle, which now reads Done.
    if (document.activeElement !== t) t.focus();
  });
})();
