// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// Context menus on rows (style guide §4.5.7, the owner and the designer,
// 2026-11-28): a right-click, or a long-press on touch, opens a row's menu
// of the actions that row already has. One menu serves a whole list
// (views.rowMenu, shadcn-templ's context menu): a scope names it
// (data-row-menu), this script fills it for the row pressed and moves the
// menu's trigger marker onto that row, so the vendored runtime opens it at
// the pointer, rings the row and returns focus there.
//
// An item says what it does (data-rm-act):
//   open, open-tab     go to the row's page (open-tab: a new tab, pointer only)
//   edit               the row's sheet, or its editor page (data-edit-page)
//   proxy              press the row's own control (data-rm-target)
//   post               post to data-rm-url with data-rm-vals and the row's item
//   delete             ask through the layout's alert, then post op=delete
//   copy               copy the row's value (data-rm-value names the attribute)
//   select             start the list's select mode with the row ticked
// and when it shows: data-rm-when="attr=value" against the row, a proxy
// only when its target is there. While a list is selecting there is no
// menu: a press toggles the row. A row's "…" circle (data-rm-more) opens
// the same menu for its row.
(function () {
  "use strict";

  var TRIGGER = "data-templ-context-menu-trigger";
  var ROWS = "[data-rm-row], [data-slot='card']:has([data-select-mark]), [data-slot='item']:has([data-select-mark]), tr[data-ref], tr[data-row-ref], tr[data-channel-row], tr[data-hub]";
  var current = null; // the row ringed while its menu is open
  var menuRow = null; // the row the menu was last filled for

  function scopeOf(el) {
    return el && el.closest ? el.closest("[data-row-menu]") : null;
  }
  function rowOf(el, scope) {
    var row = el.closest(ROWS);
    return row && scope.contains(row) ? row : null;
  }
  function menuFor(scope) {
    return document.querySelector('[data-rm-menu="' + scope.getAttribute("data-row-menu") + '"]');
  }
  // A list selecting (or Hubs editing) takes a press as a toggle: no menu.
  function selecting(scope, row) {
    return !!(scope.closest("[data-selecting], [data-editing]") || (row && row.closest("[data-selecting], [data-editing]")) ||
      scope.querySelector("[data-select-scope][data-selecting], [data-channels-scope][data-selecting]"));
  }
  // A row's fact: its own attribute, a descendant's, or its select mark's.
  function fact(row, name) {
    if (row.hasAttribute(name)) return row.getAttribute(name);
    var el = row.querySelector("[" + name + "]");
    return el ? el.getAttribute(name) : null;
  }
  function refOf(row) {
    return fact(row, "data-ref") || fact(row, "data-row-ref") || fact(row, "data-rm-ref") || "";
  }
  function itemOf(row) {
    var ref = refOf(row).split("/");
    var kind = fact(row, "data-kind");
    return ref.length === 2 && kind ? ref[0] + "/" + kind + "/" + ref[1] : refOf(row);
  }
  function titleOf(row) {
    var t = fact(row, "data-rm-title");
    if (t) return t;
    var el = row.querySelector("[data-slot='card-title'], [data-slot='item-title'], [data-episode-title], [data-card-link], [data-channel-name]");
    return el ? (el.getAttribute("aria-label") || el.textContent || "").trim() : "";
  }
  function hrefOf(row) {
    var h = fact(row, "data-rm-href");
    if (h) return h;
    var a = row.querySelector("a[href]:not([href='#']):not([data-modal-open])");
    return a ? a.getAttribute("href") : "";
  }
  function editOf(row) {
    var mark = row.querySelector("[data-select-mark]");
    if (mark && mark.getAttribute("data-edit-href")) return { href: mark.getAttribute("data-edit-href"), page: mark.hasAttribute("data-edit-page") };
    var h = fact(row, "data-edit-href");
    return h ? { href: h, page: false } : null;
  }
  function target(row, item) {
    var sel = item.getAttribute("data-rm-target");
    if (!sel) return null;
    // A poster's actions are its card's bar, which library.js moves into
    // the card holding focus.
    if (row.querySelector("[data-card-link]") && !row.querySelector("[data-card-actions]")) {
      var link = row.querySelector("[data-card-link]");
      link.dispatchEvent(new FocusEvent("focusin", { bubbles: true }));
    }
    return row.querySelector(sel);
  }
  function shows(row, item) {
    var when = item.getAttribute("data-rm-when");
    if (when) {
      var i = when.indexOf("=");
      if (fact(row, when.slice(0, i)) !== when.slice(i + 1)) return false;
    }
    var act = item.getAttribute("data-rm-act");
    if (act === "proxy" && !target(row, item)) return false;
    if (act === "edit" && !editOf(row)) return false;
    if ((act === "open" || act === "open-tab") && !hrefOf(row)) return false;
    if (act === "copy" && !fact(row, item.getAttribute("data-rm-value"))) return false;
    return true;
  }
  // Paint the menu for row: its header (touch), each item shown or not, a
  // checkable item's check from the row's control, separators between
  // shown groups only.
  function paint(menu, row) {
    var header = menu.querySelector("[data-rm-header]");
    if (header) header.textContent = titleOf(row);
    menu.querySelectorAll("[data-rm-act]").forEach(function (item) {
      item.hidden = !shows(row, item);
      var on = item.getAttribute("data-rm-checked");
      if (on) {
        var el = row.querySelector(on);
        item.toggleAttribute("data-rm-on", !!el && (el.getAttribute("aria-checked") === "true" || el.hasAttribute("data-checked")));
      }
    });
    // A separator stands only between two groups that show an item.
    var groups = [[]], seps = [];
    menu.querySelectorAll("[data-slot='context-menu-separator'], [data-rm-act]").forEach(function (el) {
      if (el.matches("[data-rm-act]")) groups[groups.length - 1].push(el);
      else { seps.push(el); groups.push([]); }
    });
    var visible = function (g) { return g.some(function (x) { return !x.hidden; }); };
    var seen = visible(groups[0]);
    seps.forEach(function (sep, k) {
      var v = visible(groups[k + 1]);
      sep.hidden = !(seen && v);
      if (v) seen = true;
    });
  }

  function post(url, values) {
    if (window.htmx) window.htmx.ajax("POST", url, { values: values, target: "#action-status", swap: "innerHTML" });
  }
  function fill(s, row) {
    return (s || "").replace(/\{item\}/g, itemOf(row)).replace(/\{ref\}/g, refOf(row));
  }
  function run(item, row) {
    var act = item.getAttribute("data-rm-act");
    var vals = {};
    try { vals = JSON.parse(item.getAttribute("data-rm-vals") || "{}"); } catch (e) { vals = {}; }
    switch (act) {
      case "open":
        location.assign(hrefOf(row));
        break;
      case "open-tab":
        window.open(hrefOf(row), "_blank", "noopener");
        break;
      case "edit": {
        var e = editOf(row);
        if (!e) return;
        if (e.page) { location.assign(e.href); return; }
        var a = document.createElement("a");
        a.href = e.href;
        a.setAttribute("data-modal-open", "");
        a.hidden = true;
        document.body.appendChild(a);
        a.click();
        a.remove();
        break;
      }
      case "proxy": {
        var t = target(row, item);
        if (!t) return;
        t.click();
        var controls = t.getAttribute("data-templ-controls");
        if (controls && t.getAttribute("data-slot") !== "popover-trigger" && window.templ && window.templ.dialog && !window.templ.dialog.isOpen(controls)) window.templ.dialog.open(controls);
        break;
      }
      case "post":
        vals.item = refOf(row);
        post(fill(item.getAttribute("data-rm-url"), row), vals);
        break;
      case "delete": {
        var noun = item.getAttribute("data-rm-noun") || "";
        var ask = window.clustarr && window.clustarr.confirm;
        var go = function () { post(fill(item.getAttribute("data-rm-url"), row), { op: "delete", item: refOf(row) }); };
        if (!ask || !ask({ title: "Delete “" + titleOf(row) + "”?", text: item.getAttribute("data-rm-text") || "", action: ("Delete " + noun).trim() }, go)) go();
        break;
      }
      case "copy": {
        var v = fact(row, item.getAttribute("data-rm-value"));
        if (navigator.clipboard && v) navigator.clipboard.writeText(v).then(function () {
          if (window.templ && window.templ.toast) window.templ.toast.add({ type: "success", title: "Copied", timeout: 2500 });
        });
        break;
      }
      case "select": {
        var scope = scopeOf(row);
        var toggle = item.getAttribute("data-rm-toggle");
        var t2 = toggle && (scope.querySelector(toggle) || document.querySelector(toggle));
        if (t2 && !selecting(scope, row)) t2.click();
        var mark = item.getAttribute("data-rm-mark");
        setTimeout(function () {
          var m = mark ? row.querySelector(mark) : row;
          if (m) m.click();
        }, 0);
        break;
      }
    }
  }

  // Open: before the vendored runtime (a capture listener on the document
  // runs first), fill the menu and give the row the trigger marker.
  document.addEventListener("contextmenu", function (e) {
    if (!(e.target instanceof Element)) return;
    var scope = scopeOf(e.target);
    if (!scope) return;
    if (e.target.closest("input, textarea, [contenteditable]")) return;
    var row = rowOf(e.target, scope);
    if (!row) return;
    if (selecting(scope, row)) {
      e.preventDefault();
      e.stopPropagation();
      return;
    }
    var menu = menuFor(scope);
    if (!menu) return;
    paint(menu, row);
    var id = scope.getAttribute("data-row-menu");
    document.querySelectorAll("[" + TRIGGER + '="' + id + '"]').forEach(function (r) {
      if (r !== row) r.removeAttribute(TRIGGER);
    });
    row.setAttribute(TRIGGER, id);
    if (current && current !== row) current.removeAttribute("data-context-open");
    current = row;
    menuRow = row;
    row.setAttribute("data-context-open", "");
    keep.disconnect();
    keep.observe(scope, { subtree: true, childList: true, attributes: true, attributeFilter: ["data-context-open"] });
    menu.toggleAttribute("data-rm-touch", !!row._rmTouch);
    row._rmTouch = false;
  }, true);

  // A row of a live list, found again when a redraw replaced it.
  function live(row) {
    if (!row || row.isConnected) return row;
    var ref = refOf(row);
    if (!ref) return row;
    var q = CSS.escape(ref);
    var hit = document.querySelector('[data-ref="' + q + '"], [data-row-ref="' + q + '"], [data-channel="' + q + '"], [data-hub="' + q + '"]');
    var scope = hit && scopeOf(hit);
    return (scope && rowOf(hit, scope)) || row;
  }

  // A live list redrawn under an open menu (a morph drops attributes the
  // server did not send, a swap replaces the row) keeps its row ringed.
  var keep = new MutationObserver(function () {
    if (!current) return;
    var row = live(current);
    if (row !== current) {
      current = row;
      menuRow = row;
    }
    if (!current.hasAttribute("data-context-open")) current.setAttribute("data-context-open", "");
  });

  document.addEventListener("contextmenu-open-change", function (e) {
    if (e.detail && e.detail.open === false && current) {
      keep.disconnect();
      current.removeAttribute("data-context-open");
      current = null;
    }
  });

  // An item: do it for the row the menu was opened on, after the menu has
  // closed (a sheet never opens under the menu).
  document.addEventListener("click", function (e) {
    var item = e.target.closest && e.target.closest("[data-rm-menu] [data-rm-act]");
    if (!item || !menuRow) return;
    var row = menuRow;
    setTimeout(function () { run(item, live(row)); }, 0);
  }, true);

  // A row's "…" circle (data-rm-more: the Manage lists on a phone, where
  // the row's own controls fold away) opens the list's one menu for its
  // row, under the circle and kept 16px inside the window as a long-press's
  // is: no row carries a menu of its own.
  document.addEventListener("click", function (e) {
    var more = e.target.closest && e.target.closest("[data-rm-more]");
    if (!more) return;
    var scope = scopeOf(more);
    var row = scope && rowOf(more, scope);
    if (!row) return;
    e.preventDefault();
    var r = more.getBoundingClientRect();
    row._rmTouch = e.pointerType === "touch" || matchMedia("(pointer: coarse)").matches;
    more.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true,
      clientX: Math.max(16, Math.min(r.right, window.innerWidth - 16 - 250)), clientY: r.bottom }));
  });

  // A long-press on touch (500 ms, cancelled by 10px of movement) is a
  // right-click: iOS fires no contextmenu event of its own.
  var press = null;
  var swallow = 0;
  document.addEventListener("pointerdown", function (e) {
    if (e.pointerType !== "touch") return;
    var scope = scopeOf(e.target);
    if (!scope || !rowOf(e.target, scope)) return;
    // The menu opens at the press, kept 16px inside the window (it is at
    // least 250 wide on touch): shifted, never shrunk.
    var x = Math.max(16, Math.min(e.clientX, window.innerWidth - 16 - 250)), y = e.clientY, el = e.target;
    var pressed = rowOf(el, scope);
    press = { x: x, y: y, timer: setTimeout(function () {
      press = null;
      // A live list may have redrawn the row under the finger.
      var row = el.isConnected ? rowOf(el, scope) : live(pressed);
      if (!row || !row.isConnected) return;
      if (!el.isConnected) el = row;
      row._rmTouch = true;
      swallow = Date.now() + 800;
      el.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: x, clientY: y }));
    }, 500) };
  });
  function cancel() {
    if (press) { clearTimeout(press.timer); press = null; }
  }
  document.addEventListener("pointermove", function (e) {
    if (press && Math.hypot(e.clientX - press.x, e.clientY - press.y) > 10) cancel();
  });
  document.addEventListener("pointerup", cancel);
  document.addEventListener("pointercancel", cancel);
  document.addEventListener("scroll", cancel, true);
  // The tap a long-press ends in does not also open the row.
  document.addEventListener("click", function (e) {
    if (Date.now() < swallow && !(e.target.closest && e.target.closest("[data-rm-menu]"))) {
      swallow = 0;
      e.preventDefault();
      e.stopPropagation();
    }
  }, true);
})();
