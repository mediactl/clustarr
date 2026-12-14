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
// only when its target is there (a poster's are the grid's one action bar,
// which library.js places in the card for the menu: window.clustarr.cardBar).
// While a list is selecting there is no menu: a press toggles the row. A
// row's "…" circle (data-rm-more) opens the same menu for its row. A
// long-press's lift is consumed, so the menu it opened stays (below).
// A tile that stands for a row (an artist's album, an author's book:
// data-rm-row naming the row's ref) opens its row's menu: the facts, the
// header and every proxy are the row's, closed disclosure or not, while
// the ring and the focus are the tile's; a tile has no Select (rowFor).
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
  // The row a pressed element stands for: a tile's Manage row, found in
  // the tile's own scope (never a kept tab's copy), else the element.
  function rowFor(el) {
    var ref = el && el.getAttribute("data-rm-row");
    if (!ref) return el;
    var scope = scopeOf(el);
    var row = scope && scope.querySelector('tr[data-row-ref="' + CSS.escape(ref) + '"]');
    return row || el;
  }
  function isTile(el) {
    return !!(el && el.getAttribute && el.getAttribute("data-rm-row"));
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
    // A poster's actions are the grid's one bar (views.cardActionBar), which
    // library.js places in a card (2026-12-13, the designer's round 3,
    // R3-grids-other-1): placed silently, with no tooltip, and drawn only by
    // a hovering pointer or the keyboard's focus (input.css), so on touch
    // the menu finds Search, Monitor, Refresh & Scan and Delete in the card
    // and nothing shows beside it. A synthetic focusin placed it only for
    // the keyboard, so a touch's menu held Select alone.
    if (posterOf(row) && !row.querySelector("[data-card-actions]")) {
      var bar = window.clustarr && window.clustarr.cardBar;
      if (bar) bar.place(row);
    }
    return row.querySelector(sel);
  }
  function posterOf(row) {
    return row && row.querySelector("[data-card-link]") ? row : null;
  }
  function shows(row, item, tile) {
    var when = item.getAttribute("data-rm-when");
    if (when) {
      var i = when.indexOf("=");
      if (fact(row, when.slice(0, i)) !== when.slice(i + 1)) return false;
    }
    var act = item.getAttribute("data-rm-act");
    if (tile && act === "select") return false;
    if (act === "proxy" && !target(row, item)) return false;
    if (act === "edit" && !editOf(row)) return false;
    if ((act === "open" || act === "open-tab") && !hrefOf(row)) return false;
    if (act === "copy" && !fact(row, item.getAttribute("data-rm-value"))) return false;
    return true;
  }
  // Paint the menu for row: its header (touch), each item shown or not, a
  // checkable item's check from the row's control, separators between
  // shown groups only.
  function paint(menu, row, tile) {
    var header = menu.querySelector("[data-rm-header]");
    if (header) header.textContent = titleOf(row);
    menu.querySelectorAll("[data-rm-act]").forEach(function (item) {
      item.hidden = !shows(row, item, tile);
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
        // The page shown's toggle, never a kept tab's (#page-keep).
        var t2 = toggle && (scope.querySelector(toggle) || (scope.closest("#page-body") || document).querySelector(toggle));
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
    if (!isTile(row) && selecting(scope, row)) {
      e.preventDefault();
      e.stopPropagation();
      return;
    }
    var menu = menuFor(scope);
    if (!menu) return;
    // The browser's own long-press (Chromium's or Android's, at the hold or
    // at the lift) for the touch whose menu is already open: neither moved
    // nor toggled.
    if (e.isTrusted && held && held.row === row && current === row) {
      e.preventDefault();
      e.stopPropagation();
      return;
    }
    // It came first (Android's long-press is 400 ms): it opens the menu,
    // and the touch is the timer's as if it had fired.
    if (e.isTrusted && press && press.row === row) {
      clearTimeout(press.timer);
      held = { row: row, lifted: false };
      press = null;
      row._rmTouch = true;
      swallow = Date.now() + 800;
    }
    paint(menu, rowFor(row), isTile(row));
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
    // The page shown's row, never a kept tab's copy (#page-keep).
    var hit = (document.getElementById("page-body") || document).querySelector('[data-ref="' + q + '"], [data-row-ref="' + q + '"], [data-channel="' + q + '"], [data-hub="' + q + '"]');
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

  // A menu opening closes every other context menu first (the vendored
  // openAt), and each close is announced on its trigger even when that menu
  // was never open: a kept tab's copy of this menu (#page-keep) names the
  // same trigger, so its close reached the row being opened and dropped it
  // (2026-12-13, R3-grids-video-3: after Back and Forward a held poster's
  // menu closed at the lift). Closes announced inside an open are not this
  // menu's.
  var opening = false;
  document.addEventListener("contextmenu-open-change", function (e) {
    if (!e.detail || e.detail.open !== true || opening) return;
    opening = true;
    queueMicrotask(function () {
      opening = false;
    });
  });
  document.addEventListener("contextmenu-open-change", function (e) {
    if (e.detail && e.detail.open === false && current && !opening) {
      keep.disconnect();
      current.removeAttribute("data-context-open");
      // A touch's menu leaves no bar in the poster: focus comes back to the
      // card's link as the menu closes, and the bar showed at its focus. An
      // item chosen places it again before it runs.
      var scope = scopeOf(current);
      var menu = scope && menuFor(scope);
      var bar = window.clustarr && window.clustarr.cardBar;
      if (menu && menu.hasAttribute("data-rm-touch") && bar && posterOf(current)) bar.park();
      current = null;
    }
  });

  // An item: do it for the row the menu was opened on, after the menu has
  // closed (a sheet never opens under the menu).
  document.addEventListener("click", function (e) {
    var item = e.target.closest && e.target.closest("[data-rm-menu] [data-rm-act]");
    if (!item || !menuRow) return;
    var row = menuRow;
    setTimeout(function () { run(item, rowFor(live(row))); }, 0);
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
  //
  // The touch that opens a menu is consumed (2026-12-13, the designer's
  // round 3, R3-grids-video-3): the menu opens under the finger, and at the
  // lift Chromium sent its compatibility mousedown onto the menu's own
  // backdrop, which the vendored dismissal took for a press outside and
  // closed the menu 0 ms after the lift (iOS's mouse events and click come
  // the same way). held is that touch: its touchend is preventDefault'd, so
  // no mousedown, mouseup or click follows, and the menu stays until a row
  // is chosen, a tap lands outside it, or Escape. swallow is the fallback
  // for a browser whose touchend cannot be cancelled: the click it still
  // sends within 800 ms is dropped.
  var press = null;
  var held = null; // { row, lifted }: the touch that opened the menu, until the next press
  var swallow = 0;
  document.addEventListener("pointerdown", function (e) {
    held = null;
    if (e.pointerType !== "touch") return;
    var scope = scopeOf(e.target);
    if (!scope || !rowOf(e.target, scope)) return;
    cancel();
    // The menu opens at the press, kept 16px inside the window (it is at
    // least 250 wide on touch): shifted, never shrunk. The finger's own
    // point is what movement is measured from (the shifted one cancelled
    // every press right of 136 px on a phone at the first jitter).
    var x = Math.max(16, Math.min(e.clientX, window.innerWidth - 16 - 250)), y = e.clientY, el = e.target;
    var pressed = rowOf(el, scope);
    press = { x0: e.clientX, y0: e.clientY, row: pressed, timer: setTimeout(function () {
      press = null;
      // A live list may have redrawn the row under the finger.
      var row = el.isConnected ? rowOf(el, scope) : live(pressed);
      if (!row || !row.isConnected) return;
      if (!el.isConnected) el = row;
      row._rmTouch = true;
      held = { row: row, lifted: false };
      swallow = Date.now() + 800;
      el.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: x, clientY: y }));
      // No menu opened (a list selecting): the lift is the tap's own.
      if (current !== row) held = null;
    }, 500) };
  });
  function cancel() {
    if (press) { clearTimeout(press.timer); press = null; }
  }
  document.addEventListener("pointermove", function (e) {
    if (press && Math.hypot(e.clientX - press.x0, e.clientY - press.y0) > 10) cancel();
  });
  document.addEventListener("pointerup", cancel);
  document.addEventListener("pointercancel", cancel);
  document.addEventListener("scroll", cancel, true);
  // The lift of the touch that opened a menu: nothing follows it.
  window.addEventListener("touchend", function (e) {
    if (!held || held.lifted || e.touches.length) return;
    held.lifted = true;
    if (!e.cancelable) return; // swallow stands in
    e.preventDefault();
    swallow = 0;
  }, { capture: true, passive: false });
  // A press outside an open menu closes it and does nothing else (as iOS
  // and macOS dismiss a context menu): its click never reaches what lies
  // under it once the menu's backdrop has gone.
  var dismissed = -1e9;
  document.addEventListener("pointerdown", function (e) {
    var open = !!current && !!document.querySelector("[data-rm-menu][data-open]");
    dismissed = open && e.button === 0 && !(e.target.closest && e.target.closest("[data-rm-menu]")) ? performance.now() : -1e9;
  }, true);
  ["pointercancel", "contextmenu"].forEach(function (name) {
    document.addEventListener(name, function () {
      dismissed = -1e9;
    }, true);
  });
  // The tap a long-press ends in does not also open the row.
  document.addEventListener("click", function (e) {
    if (!e.isTrusted || (e.target.closest && e.target.closest("[data-rm-menu]"))) return;
    var late = performance.now() - dismissed < 1500;
    dismissed = -1e9;
    if (Date.now() < swallow || late) {
      swallow = 0;
      e.preventDefault();
      e.stopPropagation();
    }
  }, true);
})();
