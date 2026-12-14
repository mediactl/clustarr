// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// One app-wide modal region, #modal in Shell holds at most one dialog, #modal-dialog (views.FormDialog
// or any dialog a handler renders with that id). This script opens it (a[data-modal-open][href], the
// address #modal=<url>, clustarr.modal.open), gives it a history entry, guards unsaved changes, and
// fills a form's __baseline.
//
// And for every sheet and alert, the region's or not (style guide §4.5.4, 2026-12-08): Back closes
// the topmost (each presented layer has a history entry of its own, the URL unchanged), it opens with
// the focus on itself, and its close gives the focus back to the control that opened it. A fetched
// sheet answers in the tap's frame: its opener dims at once and, past 150 ms, its pending frame
// presents (Presenting, below); an open asked for while a sheet leaves runs once it is gone.
//
// And sheet modality (the designer's ruling R3-overlay-B2, 2026-12-08; style guide §4.5.4, Closing):
// a press on the scrim is a dismissal attempt, as on iOS, owned here for every layer (Scrim, below);
// every edit sheet with a form is guarded (dirty), its baseline retaken after each settle inside it
// until the person's first input; a page-level sheet closed without its verb starts clean (clean);
// the pending frame has a history entry of its own; and a layer's close closes every layer opened
// from inside it.
(function () {
  "use strict";
  var HASH = "#modal=";
  // Dialog URLs that may be opened from the address: nothing else is fetched on a hash's word.
  var ROUTES = [/^\/settings\/(new|edit|bulk)\/[a-z]+(\/|\?|$)/, /^\/library\/collections\/bulk\/edit(\?|$)/, /^\/library\/hubs\/[^\/?#]+\/[^\/?#]+\/hub\?/, /^\/livetv\/channels\/[^\/?#]+\/[^\/?#]+\/edit$/];
  // pushed: the dialog's #modal= entry is one this script pushed (its close pops it); held: the
  // dialog owns a #modal= entry (pushed, or the one a document load opened it on); depth: that
  // entry's depth; addr: an address the dialog's content pushed while it was up (follow).
  // touched: the person's first input in the dialog's form ends its baseline's retaking.
  var st = { opener: null, url: "", pending: "", pushed: false, held: false, depth: 0, addr: null, closing: false, opening: false, base: null, touched: false, seq: 0, queued: null };

  function region() { return document.getElementById("modal"); }
  function popup() { return document.getElementById("modal-dialog"); }
  function form() { var p = popup(); return p ? p.querySelector("form[data-modal-form]") : null; }
  function addressable(u) { return ROUTES.some(function (re) { return re.test(u); }); }
  function here() { return location.pathname + location.search; }
  function ser(f) { var d = new FormData(f); d.delete("__baseline"); return new URLSearchParams(d).toString(); }
  // dirty is asked only when it matters (a close, Back, the scrim, leaving), of the region's dialog
  // (no argument) or of any guarded layer. The region's baseline is st.base, as it always was; a
  // page-level sheet's is guards' (presented, the settle rule below).
  var guards = new WeakMap();   // a page-level guarded sheet -> { base, touched }
  function guardForm(el) {
    if (!el || !el.hasAttribute || !el.hasAttribute("data-modal-guard")) return null;
    if (el === popup()) return form();
    // The form the bar's verb submits (views.Sheet: FormID), looked up in the sheet, never by a
    // document-wide id (a kept library tab holds copies).
    var b = el.querySelector('[data-sheet-bar] [type="submit"][form]');
    var id = b && b.getAttribute("form");
    return (id && el.querySelector('form[id="' + CSS.escape(id) + '"]')) || null;
  }
  function dirty(el) {
    var p = popup();
    if (el === undefined || el === p) {
      var f = form();
      return !!p && !!f && p.hasAttribute("data-modal-guard") && st.base !== null && ser(f) !== st.base;
    }
    var g = guards.get(el), gf = g && guardForm(el);
    return !!gf && g.base !== null && ser(gf) !== g.base;
  }
  function anyDirty() { return dirty() || layers.some(function (l) { return !l.frame && l.el !== popup() && dirty(l.el); }); }
  function guardFrom(el) {
    var f = guardForm(el);
    if (!f || el === popup()) return;
    guards.set(el, { base: ser(f), touched: false });
  }
  // The person's first input ends the rebasing: a trusted input, change or key in a field, or an
  // input a control raises inside a trusted press or key (a switch's forwarded click, a select's
  // commit). A swap of the server's markup is none of these: it runs in no person's task.
  var gesture = false, gestureTimer = 0;
  function gestured(e) {
    if (!e.isTrusted) return;
    gesture = true;
    if (!gestureTimer) gestureTimer = setTimeout(function () { gesture = false; gestureTimer = 0; }, 0);
  }
  ["pointerup", "click", "keydown", "keyup"].forEach(function (t) { document.addEventListener(t, gestured, true); });
  function touched(e) {
    if (!(e.isTrusted || gesture)) return;
    var t = e.target, el = t && t.closest ? (t.closest(LAYER) || (t.form && t.form.closest(LAYER))) : null;
    var g = el && guards.get(el);
    if (g) g.touched = true;
    if (el && el === popup()) st.touched = true;
  }
  document.addEventListener("input", touched, true);
  document.addEventListener("change", touched, true);
  document.addEventListener("keydown", function (e) {
    if (!e.isTrusted || /^(Tab|Escape|Shift|Control|Alt|Meta)$/.test(e.key)) return;
    if (e.target && e.target.matches && e.target.matches("input, textarea, select, [role=switch], [role=checkbox], [role=combobox], [data-slot=select-trigger]")) touched(e);
  }, true);
  function hashURL() {
    if (location.hash.indexOf(HASH) !== 0) return null;
    var u = location.hash.slice(HASH.length);
    return u.charAt(0) === "/" && u.charAt(1) !== "/" && addressable(u) ? u : null;
  }

  // ----- History: one mechanism for every layer (style guide §4.5.4, Closing; R4-overlay-B1) ------
  // A presented layer's history entry is marked {modal, depth}: modal "sheet" (a layer's own entry)
  // or true (an addressable #modal= entry), depth its place in the stack of entries over the page's
  // own (1 for the first). Every decision is by the mark and the depth, never by comparing URLs: a
  // layer whose content pushed an address (the Live TV Filter's changes) carries that address on its
  // entry. history.go answers later, by a popstate; a second move before it lands would be misread,
  // and a page's push while a pop of ours is in flight would have the pop take the new page's entry.
  // So every move of ours waits for the one before it, and so does anybody's push (the wrapper below).
  var push0 = history.pushState, replace0 = history.replaceState;
  var hist = { pending: 0, queue: [], timer: 0, land: null };
  function markOf(s) { return s && typeof s === "object" && s.modal ? s.modal : false; }
  function pageOf(href) { var u = new URL(href, location.href); return u.pathname + u.search; }
  // The entry we stand on: its mark (a #modal= hash with no state is one too), depth and page.
  function entry() {
    var s = history.state, m = markOf(s);
    if (!m && location.hash.indexOf(HASH) === 0) m = true;
    return { modal: m, depth: m ? ((s && s.depth) || 1) : 0, href: location.href, page: here() };
  }
  var cur = entry();
  function track() { cur = entry(); }
  function settled() {
    clearTimeout(hist.timer);
    while (!hist.pending && hist.queue.length) hist.queue.shift()();
  }
  function whenSettled(fn) { if (hist.pending) hist.queue.push(fn); else fn(); }
  // land, when given, says whether the pop the move raises is ours (htmx not told); default yes.
  function go(n, land) {
    whenSettled(function () {
      hist.pending++;
      hist.land = land || null;
      history.go(n);
      // A move with nowhere to go raises no popstate: the queue does not wait for it for ever.
      clearTimeout(hist.timer);
      hist.timer = setTimeout(function () { hist.pending = 0; hist.land = null; settled(); }, 2000);
    });
  }
  // The entries the open layers hold, bottom first: each layer's own, and the dialog's #modal=.
  function holders() {
    var out = [];
    layers.forEach(function (L) { if (L.pushed) out.push({ L: L, depth: L.depth }); });
    if (st.held) out.push({ L: null, depth: st.depth });
    return out.sort(function (a, b) { return a.depth - b.depth; });
  }
  function topHolder() { var h = holders(); return h.length ? h[h.length - 1] : null; }
  function heldAt(d) { return holders().some(function (x) { return x.depth === d; }); }
  function marked(state) {
    var o = state && typeof state === "object" ? Object.assign({}, state) : {};
    o.modal = cur.modal;
    o.depth = cur.depth;
    return o;
  }
  // The next history step htmx takes is a region's own (an hx-push-url whose target is not the
  // page), not a navigation: htmx raises beforeHistoryUpdate right before it.
  var inPlace = false;
  document.addEventListener("htmx:beforeHistoryUpdate", function (e) {
    var t = e.detail && e.detail.target, pb = document.getElementById("page-body");
    inPlace = !!t && t !== document.body && t !== pb && !(pb && t.contains && t.contains(pb));
  });
  function addrTo(h, href) { var a = href.split("#")[0]; if (h.L) h.L.addr = a; else st.addr = a; }
  // Anybody's push (htmx's, a kept tab's) waits for our pop in flight. One made while a layer holds
  // the entry we stand on never adds an entry: a region's own step (an hx-push-url inside a sheet)
  // takes the top layer's entry over, its mark kept, and the layer remembers the address (follow);
  // a page followed from a sheet takes that entry's place unmarked, so Back from the new page lands
  // on the page, never on a sheet that is gone.
  history.pushState = function (state, title, url) {
    var args = arguments;
    if (hist.pending) { hist.queue.push(function () { history.pushState.apply(history, args); }); return; }
    var own = inPlace, top = cur.modal ? topHolder() : null;
    inPlace = false;
    if (top && own) {
      var to = new URL(url == null ? location.href : url, location.href).href;
      if (!top.L && location.hash.indexOf(HASH) === 0) to = to.split("#")[0] + location.hash;
      replace0.call(history, marked(state), title, to);
      addrTo(top, to);
    } else if (cur.modal) {
      layers.forEach(function (l) { l.pushed = false; });
      st.pushed = false; st.held = false;
      replace0.apply(history, args);
    } else push0.apply(history, args);
    track();
  };
  // A replace while we stand on a layer's entry (htmx's snapshot writes {htmx: true} over the entry
  // it leaves; a page's scroll memo) keeps the entry's mark, its depth and its #modal= hash.
  history.replaceState = function (state, title, url) {
    var own = inPlace;
    inPlace = false;
    if (cur.modal && !hist.pending) {
      var to = new URL(url == null ? location.href : url, location.href).href;
      var same = pageOf(to) === here(), top = topHolder();
      if (same || (own && top)) {
        if (location.hash.indexOf(HASH) === 0 && to.indexOf(HASH) < 0) to = to.split("#")[0] + location.hash;
        replace0.call(history, marked(state), title, to);
        if (!same) addrTo(top, to);
        track();
        return;
      }
    }
    replace0.apply(history, arguments);
    track();
  };
  // The address follows at the close (style guide §4.5.2; now every sheet's rule): a layer that
  // changed the address while it was up leaves it changed. Once its entry has popped, by any close
  // route, that address is pushed once, unless it is the one landed on (a Reset back to the start).
  function sameAddr(a, b) {
    var x = new URL(a, location.href), y = new URL(b, location.href);
    var q = function (u) { var o = []; u.searchParams.forEach(function (v, k) { if (v !== "") o.push(k + "=" + v); }); return o.sort().join("&"); };
    return x.pathname === y.pathname && q(x) === q(y);
  }
  function follow(addr) {
    if (!addr) return;
    whenSettled(function () {
      if (cur.modal || sameAddr(addr, location.href)) return;
      // The entry it leaves is a page htmx restores on a Back to it (a cold load's entry has no
      // state, and htmx answers only {htmx: true}): the list as it was before the sheet.
      var s = history.state && typeof history.state === "object" ? history.state : {};
      if (!s.htmx) replace0.call(history, Object.assign({}, s, { htmx: true }), "", location.href);
      push0.call(history, { htmx: true }, "", addr);
      track();
    });
  }

  function dropHash() {
    var a = st.addr;
    st.addr = null;
    if (location.hash.indexOf(HASH) === 0) {
      if (st.pushed) go(-1);
      else { replace0.call(history, null, "", here()); track(); }
    }
    st.pushed = false;
    st.held = false;
    follow(a);
  }

  // ----- Layers: every sheet and alert presented, bottom first ------------------------------------
  var LAYER = '[data-slot="dialog-content"], [data-slot="alert-dialog-content"]';
  // { el, pushed, depth, addr, gone, frame }: frame, the pending frame (Presenting); depth, its
  // entry's; addr, an address its content pushed while it was up (follow).
  var layers = [];
  var homes = new WeakMap();  // layer element -> its opener, { ref, kbd }
  var shown = new WeakSet();  // layer elements seen with data-open
  function layerOf(el) { for (var i = 0; i < layers.length; i++) if (layers[i].el === el) return layers[i]; return null; }
  function frameLayer(f) { for (var i = 0; i < layers.length; i++) if (layers[i].frame && layers[i].el === f) return layers[i]; return null; }
  // A layer's entry stands over the one we stand on (a kept form's entry put back carries the
  // address its content had pushed).
  function pushEntry(L) {
    L.pushed = true;
    L.depth = (cur.modal ? cur.depth : 0) + 1;
    push0.call(history, { modal: "sheet", depth: L.depth }, "", L.addr || location.href);
    track();
  }
  // An addressable #modal route keeps its #modal= entry (open, onPop); every other layer pushes one.
  function hashed(el) { return el.id === "modal-dialog" && addressable(st.pending || st.url || ""); }

  function presented(el) {
    wrapPop();
    if (layerOf(el)) return;
    if (el.matches('[data-slot="dialog-content"]')) guardFrom(el);
    if (el.id === "modal-dialog") {
      // A dialog that replaced the region's last one (opened from inside it) takes its place, its entry
      // and its opener with it.
      for (var i = 0; i < layers.length; i++) {
        var old = layers[i];
        if (old.el.id === "modal-dialog" && old.el !== el) {
          homes.set(el, homes.get(old.el));
          old.el = el;
          return;
        }
      }
    }
    homes.set(el, openerFor(el));
    // The answer to a pending frame takes over the frame's layer and its history entry, with no
    // second push; an addressable route's #modal= entry takes the frame's place (open, absorb).
    var F = hand && frameLayer(hand.frame);
    if (F) {
      if (hashed(el)) absorb(F);
      else { F.el = el; F.frame = false; return; }
    }
    var L = { el: el, pushed: false, depth: 0, addr: null, gone: false, frame: false };
    layers.push(L);
    if (hashed(el)) return;
    whenSettled(function () { if (!L.gone && !L.pushed && el.hasAttribute("data-open")) pushEntry(L); });
  }
  // A frame's layer leaves the stack with its entry kept, for the #modal= entry to take its place.
  function absorb(F) {
    var i = layers.indexOf(F);
    if (i < 0) return;
    layers.splice(i, 1);
    F.gone = true;
    st.fromFrame = F;
  }
  function dismissed(el) {
    var L = layerOf(el);
    if (!L) return;
    if (el.id === "modal-dialog" && !st.closing) {
      // Replaced by a new load (it takes this layer over), or swapped away with no dialog after it.
      setTimeout(function () { if (L.el === el && !(el.isConnected && el.hasAttribute("data-open"))) closed(L); }, 150);
      return;
    }
    closed(L);
  }
  // A close by any route but Back (Escape, Cancel, Done, a save's modal-close, an alert's action)
  // takes its entry with it, first.
  function closed(L) {
    var i = layers.indexOf(L);
    if (i < 0) return;
    layers.splice(i, 1);
    L.gone = true;
    if (L.pushed) { L.pushed = false; go(-1); }
    follow(L.addr);
    L.addr = null;
    if (!L.frame) closeChildren(L.el);
    modality();
  }
  // Nothing stays open from a sheet that is gone (R3-overlay-B2): every layer whose opener lies in
  // it (an alert asked from inside it) closes with it, and a fetch it asked for is dropped.
  function closeChildren(el) {
    layers.slice().forEach(function (M) {
      if (M.frame || M.el === el || !M.el.hasAttribute("data-open")) return;
      var o = homes.get(M.el), at = o && resolve(o.ref);
      if (at && el.contains(at) && window.templ && window.templ.dialog) window.templ.dialog.close(M.el);
    });
    if (pend && [pend.opener].concat(pend.dims).some(function (d) { return d && el.contains(d); })) cancelPending(true);
  }
  function repush(L) {
    whenSettled(function () { if (!L.gone && !L.pushed && L.el.hasAttribute("data-open")) pushEntry(L); });
  }
  // shut closes a layer without asking: dialog.js's close skips the cancelable dialog-open-change.
  function shut(el) {
    if (el === popup()) { force(); return; }
    var g = guards.get(el);
    if (g) g.base = null;
    window.templ.dialog.close(el);
  }
  // Back left the top layer's entry: close it, asking first when its form changed; kept, it has its
  // entry again, so a further Back asks again.
  function closeByBack(L) {
    L.pushed = false;
    if (L.frame) { cancelPending(); return; }   // the pending frame: Back is its Cancel
    var el = L.el;
    if (el === popup()) {
      if (dirty()) ask(force, function () { repush(L); });
      else force();
      return;
    }
    if (dirty(el)) { ask(function () { shut(el); }, function () { repush(L); }); return; }
    var ok = el.dispatchEvent(new CustomEvent("dialog-open-change", { bubbles: true, cancelable: true, detail: { open: false } }));
    if (ok && window.templ && window.templ.dialog) window.templ.dialog.close(el);
    else repush(L);
  }

  // ----- Focus comes home -------------------------------------------------------------------------
  // The control last pressed (pointer, Enter or Space; capture phase, before anything closes), as the
  // opener a layer presented next records. A press inside a menu stands for the menu's trigger: the
  // item unmounts with its menu. Any other key forgets it (typing, Escape, Tab): a sheet's Escape then
  // opens its discard alert with no press inside it, and the alert goes back to the sheet.
  var INTERACTIVE = 'a[href], button, input, select, textarea, summary, [role="button"], [role^="menuitem"], [role="option"], [role="tab"], [role="switch"], [role="checkbox"], [role="radio"], [tabindex]:not([tabindex="-1"])';
  var MENU = '[data-slot="dropdown-menu-content"], [data-slot="dropdown-menu-sub-content"], [data-slot="menubar-content"], [data-slot="menubar-sub-content"], [data-slot="context-menu-content"], [data-slot="context-menu-sub-content"]';
  var FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]';
  // A form sheet's first editable field (where a pointer screen's focus starts).
  var FIRST_FIELD = '[data-modal-body] :is(input:not([type=hidden]):not([readonly]):not([disabled]):not([tabindex="-1"]), textarea:not([readonly]), [data-slot="select-trigger"]:not([disabled]))';
  var act = null;
  // A library tab kept by Back (#page-keep, library.js) holds copies of the page's ids: a lookup
  // by id or by a menu's id answers from the page shown, and nothing when only the kept copy has it.
  function kept(el) { return !!(el && el.closest && el.closest("#page-keep")); }
  function shownOf(list) { for (var i = 0; i < list.length; i++) if (!kept(list[i])) return list[i]; return null; }
  function byId(id) { return shownOf(document.querySelectorAll('[id="' + CSS.escape(id) + '"]')); }
  function triggerOfMenu(m) {
    if (!m.id) return null;
    var q = CSS.escape(m.id);
    // a dropdown's or menubar's trigger (aria-controls while open, data-templ-controls always), or
    // the row rowmenu.js marked for a context menu
    return shownOf(document.querySelectorAll('[aria-controls="' + q + '"]:not(' + MENU + '), [data-templ-controls="' + q + '"], [data-templ-context-menu-trigger="' + q + '"]'));
  }
  function home(t) {
    for (var n = 0; n < 4; n++) {
      var m = t.closest(MENU), trig = m && triggerOfMenu(m);
      if (!trig) return t;
      t = trig;
    }
    return t;
  }
  // A reference that survives a morph or a poll's redraw: the element, its id, or its nearest
  // ancestor's id and the path from there (and its label, should the path move); and, with no id,
  // its request (R6-lens-input-2): a Guide tile redrawn under its open sheet is the button with
  // the same hx-get.
  function keyOf(el) { return el.getAttribute("hx-get") || el.getAttribute("hx-post") || el.getAttribute("href") || ""; }
  function refTo(el) {
    var r = { el: el, id: el.id || "", anchor: "", path: "", tag: el.tagName.toLowerCase(), label: el.getAttribute("aria-label") || "", key: "" };
    if (r.id) return r;
    r.key = keyOf(el);
    var a = el.parentElement && el.parentElement.closest("[id]");
    if (!a) return r;
    var parts = [];
    for (var n = el; n && n !== a; n = n.parentElement) {
      var i = 1;
      for (var s = n.previousElementSibling; s; s = s.previousElementSibling) if (s.tagName === n.tagName) i++;
      parts.unshift(n.tagName.toLowerCase() + ":nth-of-type(" + i + ")");
    }
    r.anchor = a.id;
    r.path = ":scope > " + parts.join(" > ");
    return r;
  }
  function resolve(r) {
    if (!r) return null;
    if (r.el && r.el.isConnected && !kept(r.el)) return r.el;
    if (r.id) return byId(r.id);
    var a = r.anchor && byId(r.anchor), hit = a ? a.querySelector(r.path) : null;
    if (a && !(hit && (!r.label || hit.getAttribute("aria-label") === r.label)) && r.label) hit = a.querySelector(r.tag + '[aria-label="' + CSS.escape(r.label) + '"]');
    if (!r.key || (hit && keyOf(hit) === r.key)) return hit;
    var k = CSS.escape(r.key);
    return shownOf(document.querySelectorAll('[hx-get="' + k + '"], [hx-post="' + k + '"], a[href="' + k + '"]')) || hit;
  }
  // A double press keeps its opener (R6-item-video-3): the press before the last is kept too, each
  // with its time, and a press on no control (the page, the rising scrim, the sheet) within
  // DOUBLE_MS of the last recorded one replaces nothing: a double-click's second press, once the
  // menu whose row took the first has gone, landed on the page and the home was lost.
  var prevAct = null, DOUBLE_MS = 500;
  function press(e, kbd) {
    if (!e.isTrusted) return;
    var t = e.target && e.target.closest ? e.target.closest(INTERACTIVE) : null, now = performance.now();
    if (!t) {
      if (act && now - act.at < DOUBLE_MS) return;
      act = null; prevAct = null;
      return;
    }
    // The click of the same press (or a press on the same control) renews the record.
    if (act && act.raw === t) { act.kbd = kbd; act.at = now; act.x = e.clientX; act.y = e.clientY; return; }
    prevAct = act;
    act = { ref: refTo(home(t)), kbd: kbd, raw: t, at: now, x: e.clientX, y: e.clientY };
  }
  // That second press takes no focus either: it focused #page-body (tabindex -1), the sheet's focus
  // manager gave the focus back there at the close (its first link, "Back to Movies"), and a focus
  // placed on the page is never moved home (comeHome). And one on the spot of a menu row's press is
  // that press again (R5-livetv-5's rule), swallowed whole: on an author's phone page the menu's
  // "Edit…" row sits over the Goodreads link, which the second press opened. Only while the first
  // press's control has gone since (unmounted, undrawn, or in a menu that has closed): a press
  // beside a control still there is the person's.
  var NEAR = 16, swallowed = false;
  function leftBehind(raw) {
    if (!raw.isConnected || !raw.getClientRects().length) return true;
    var m = raw.closest(MENU);
    return !!m && !m.hasAttribute("data-open");
  }
  function secondPress(e) {
    if (e.type === "pointerdown") swallowed = false;
    if (!e.isTrusted) return;
    if (e.type === "click") {
      if (swallowed) { swallowed = false; e.preventDefault(); e.stopImmediatePropagation(); }
      return;
    }
    if (!swallowed) {
      if (!act || performance.now() - act.at >= DOUBLE_MS || !leftBehind(act.raw)) return;
      var t = e.target && e.target.closest ? e.target.closest(INTERACTIVE) : null;
      if (!t) { e.preventDefault(); return; }
      // A menu's row only: a select's option chosen then the field under it pressed, or a control
      // a page redrew pressed twice, are two presses.
      if (e.type !== "pointerdown" || !act.raw.closest(MENU) || !(Math.abs(e.clientX - act.x) <= NEAR && Math.abs(e.clientY - act.y) <= NEAR)) return;
      swallowed = true;
    }
    e.preventDefault();
    e.stopImmediatePropagation();
  }
  ["pointerdown", "mousedown", "click"].forEach(function (t) { window.addEventListener(t, secondPress, true); });
  document.addEventListener("pointerdown", function (e) { press(e, false); }, true);
  // A click a key raised (detail 0) keeps the key's ring.
  document.addEventListener("click", function (e) { press(e, e.detail === 0 && !!act && act.kbd); }, true);
  document.addEventListener("keydown", function (e) {
    if (!e.isTrusted) return;
    if (e.key === "Enter" || e.key === " ") press(e, true);
    else if (!/^(Shift|Control|Alt|Meta)$/.test(e.key)) { act = null; prevAct = null; }
  }, true);

  // The layer's opener: the control pressed for it; over another layer, one inside that layer, else
  // that layer itself (an alert over a sheet goes back into the sheet).
  function openerFor(el) {
    var below = null;
    for (var i = layers.length - 1; i >= 0; i--) if (!layers[i].frame && layers[i].el !== el && layers[i].el.isConnected) { below = layers[i].el; break; }
    // The presses, newest first: the first that resolves, lies outside this layer and, over another
    // layer, inside it (a double press's second landed in the sheet: the first is the opener).
    var cand = null, a = null;
    [act, prevAct].some(function (c) {
      var at = c && resolve(c.ref);
      if (!at || el.contains(at) || (below && !below.contains(at))) return false;
      cand = c; a = at;
      return true;
    });
    // A fetched sheet's home is the opener whose request landed (R5-livetv-6): a press that replaced
    // a pending open (tile A, then tile B) made B the record's opener, so B is the home, whatever
    // was pressed last or however it was pressed (a script's click is no trusted press). Its ring
    // only when the press on it was a key.
    var o = pend && el.matches('[data-slot="dialog-content"]') && pend.opener && pend.opener.isConnected && pend.opener.tagName !== "FORM" ? pend.opener : null;
    if (o && !el.contains(o) && (!below || below.contains(o))) {
      var h = home(o);
      return { ref: refTo(h), kbd: !!(a && cand.kbd && (a === h || a === o)) };
    }
    if (a) return { ref: cand.ref, kbd: cand.kbd };
    return below ? { ref: refTo(below), kbd: false } : null;
  }
  function focusable(el) {
    if (!el || !el.isConnected) return null;
    var hidden = el.closest("[hidden], [inert]");
    if (hidden) return null;
    // Only a control drawn at this width takes the focus (a row's own Interactive Search is not
    // drawn on a phone, where its menu's row pressed it): else the next candidate does.
    var drawn = function (c) { return c.getClientRects().length > 0; };
    if (el.matches(FOCUSABLE)) return drawn(el) ? el : null;
    var cs = el.querySelectorAll('a[href], button:not([disabled]), [tabindex]:not([tabindex="-1"])');
    for (var i = 0; i < cs.length; i++) if (drawn(cs[i])) return cs[i];
    return null;
  }
  function layerAround(el) { return el && el.closest ? el.closest(LAYER) : null; }
  // After the layer closed (dialog-close, its exit animation done and the focus manager through):
  // a focus that fell to the page, or stayed in the closed layer, or that a sheet's own focus manager
  // put elsewhere in the sheet the opener sits in, goes to the opener. A ring only after a key.
  function comeHome(el) {
    var o = homes.get(el);
    homes.delete(el);
    setTimeout(function () {
      var to = o ? focusable(resolve(o.ref)) : null;
      if (!to && el.id === "modal-dialog") to = document.getElementById("page-body");
      if (!to) return;
      var a = document.activeElement;
      // A focus left in a layer that is itself leaving (an alert closed with its sheet) is not placed.
      var around = layerAround(a);
      var placed = a && a !== document.body && !el.contains(a) && !(around && !around.hasAttribute("data-open"));
      if (placed && !(layerAround(a) && layerAround(a) === layerAround(to))) return;
      if (a === to) return;
      to.focus({ preventScroll: true, focusVisible: !!(o && o.kbd) });
    }, 0);
  }

  // ask puts the discard question through the layout's confirm (foundation.md 4.8: clustarr.confirm(opts,
  // onOK), which says nothing of a Cancel). The confirm's own dialog-close tells the rest: onCancel runs
  // when the action was not pressed. The focus goes where every alert's goes (comeHome): to what opened
  // it inside the sheet, else the sheet.
  function ask(onOK, onCancel) {
    var c = window.clustarr && window.clustarr.confirm;
    if (!c) { onOK(); return; }
    var box = document.getElementById("confirm");
    if (box && box.hasAttribute("data-open")) return;   // asking already: its trigger would toggle it shut
    // No alert ever stands beside a pop-up (R6-add-flow-1): every open one closes first, by its Escape.
    openPopups().reverse().forEach(escapeOut);
    var ok = false;
    c({ title: "Discard changes?", text: "Your edits are not saved.", action: "Discard" }, function () { ok = true; onOK(); });
    document.addEventListener("dialog-close", function closed(e) {
      if (e.target.id !== "confirm") return;
      document.removeEventListener("dialog-close", closed);
      if (!ok && onCancel) onCancel();
    });
  }
  // force closes without asking: the public close skips the cancelable dialog-open-change.
  function force() {
    var p = popup();
    if (!p) return;
    st.base = null;
    st.closing = true;
    window.templ.dialog.close(p);
  }

  // ----- Presenting: the tap answers in its frame ------------------------------------------------
  // (style guide §4.5.4, Presenting; the designer's ruling R2-overlay-B1, 2026-12-08.) A fetch for a
  // sheet -- open() below, or an [hx-get] whose target is a sheet's region -- dims its opener in the
  // tap's own task. When no answer has come 150 ms later, the sheet's frame presents (views.SheetPending,
  // the layout's <template id="sheet-pending">) with Cancel and a spinner; the answer takes its place
  // with no second slide (handOver). Cancel and Escape abort the request. A press while one is on its
  // way replaces it: the last press wins and nothing is dropped.
  // Every sheet region, by id (R3-overlay-B2): the app's #modal, the pickers' regions, the programme
  // sheet's, and an item page's #<kind>-modal (views.ModalRegion: #movie-modal, #episode-modal,
  // #issue-modal, #audiobook-modal, #album-modal, ...), so every opener of every sheet presents.
  var REGIONS = ["modal", "epg-picker", "settings-picker", "episode-modal", "issue-modal", "audiobook-modal", "guide-dialog"];
  var PENDING_MS = 150;
  var pend = null;    // { opener, abort, timer, frame, layer, dims, title }
  var hand = null;    // a frame whose answer has landed, waiting for the sheet to open in its place
  function sheetRegion(el) { return !!el && !!el.id && (REGIONS.indexOf(el.id) >= 0 || /-modal$/.test(el.id)); }
  function busy(el, on) { if (!el) return; if (on) el.setAttribute("aria-busy", "true"); else el.removeAttribute("aria-busy"); }
  // The one busy look (modal.css, [data-opening]): every visible face of the opener.
  function opening(els, on) {
    (els || []).forEach(function (el) { busy(el, on); if (on) el.setAttribute("data-opening", ""); else el.removeAttribute("data-opening"); });
  }
  // A busy opener swallows a press; it never passes it through (R5-livetv-5). [data-opening] takes
  // pointer events (modal.css), and a press on it ends here, first of all (window, capture): neither
  // htmx, nor the stretched row link drawn beneath it (a Channels row's Edit Channel took the second
  // click of a double-click on its Category), nor a vendored dismissal hears it. Also the Delete
  // alert's busy "…" (feedback.js marks it the same way).
  function swallow(e) {
    var t = e.target;
    if (!t || !t.closest || !t.closest("[data-opening]")) return;
    e.preventDefault();
    e.stopImmediatePropagation();
  }
  ["pointerdown", "mousedown", "click"].forEach(function (t) { window.addEventListener(t, swallow, true); });
  // A row's stretched hit anchor (a settings row's full-size "Edit", a Manage row's link) is drawn
  // at opacity 0: dimmed to .45 it would show its hidden label over the row (R4-lens-bottom-2). Its
  // face is its closest visible row; so is a row's own control not drawn at this width (a season
  // row's Interactive Search on a phone, pressed through the row's menu). An invisible opener with
  // no row has no face.
  var ROW = '[data-slot="item"], [data-slot="card"], tr, [data-row-ref]';
  function invisible(el) { return !!el && el.nodeType === 1 && getComputedStyle(el).opacity === "0"; }
  function rowOf(el) { var r = el.parentElement && el.parentElement.closest(ROW); return r && !invisible(r) ? r : null; }
  // An opener transparent by its own design but drawn at opacity 1, so its focus ring shows (Live TV
  // Channels' stretched Edit Channel link, R5-carried-review-00e-8), says so: data-opening-face="row".
  function face(el) { return el.getAttribute("data-opening-face") === "row" || invisible(el) || !el.getClientRects().length ? rowOf(el) : el; }
  // A request's faces: the element itself, or a form's verbs (its submit buttons and the buttons
  // elsewhere that name it, an item action's circle), never a kept tab's copy, and each visible.
  function facesOf(elt) {
    if (!elt || elt.tagName !== "FORM") return elt ? [elt] : [];
    var out = [], id = elt.getAttribute("id");
    var add = function (b) { if (out.indexOf(b) < 0 && !kept(b)) out.push(b); };
    elt.querySelectorAll('[type="submit"], button:not([type])').forEach(add);
    if (id) document.querySelectorAll('[form="' + CSS.escape(id) + '"]').forEach(add);
    return out;
  }
  function visibleFaces(els) {
    var out = [];
    (els || []).forEach(function (el) { var f = el && face(el); if (f && out.indexOf(f) < 0) out.push(f); });
    return out;
  }
  // The frame's title: the opener's data-sheet-title, else its words (aria-label, else its text),
  // a trailing ellipsis trimmed: a menu's "Interactive Search…" names "Interactive Search". An
  // invisible anchor's words are never read: its row's own title is (rowTitle).
  var ROW_TITLE = '[data-slot="item-title"], [data-slot="card-title"], [data-row-title], [data-album-title], [data-book-title]';
  function rowTitle(el) {
    var r = rowOf(el), t = r && r.querySelector(ROW_TITLE);
    return t ? t.textContent.replace(/\s+/g, " ").trim() : "";
  }
  function words(el) {
    if (!el || !el.getAttribute || el.tagName === "FORM") return "";
    if (invisible(el)) return rowTitle(el);
    var t = el.getAttribute("aria-label") || el.getAttribute("title") || el.textContent || "";
    return t.replace(/\s+/g, " ").trim().replace(/\s*(…|\.\.\.)$/, "");
  }
  function titleFor(opener, dims, raw) {
    var all = [opener].concat(dims || [], raw ? [raw] : []);
    for (var i = 0; i < all.length; i++) {
      var t = all[i] && all[i].getAttribute && all[i].getAttribute("data-sheet-title");
      if (t) return t;
    }
    // A form sent by a menu's row (its proxy) is named by that row; else by its own face.
    if (opener && opener.tagName === "FORM" && raw && raw.closest && raw.closest(MENU)) return words(raw);
    var w = words(opener);
    for (var j = 0; !w && dims && j < dims.length; j++) w = words(dims[j]);
    return w || words(raw);
  }
  function anyOpen() { return !!document.querySelector('[data-slot="dialog-content"][data-open], [data-slot="alert-dialog-content"][data-open]'); }
  function reduced() { return matchMedia("(prefers-reduced-motion: reduce)").matches; }
  // The frame leaves; its layer (not handed to a sheet) leaves with its entry, first.
  function frameOut(f) {
    if (!f) return;
    var L = frameLayer(f);
    if (L) closed(L);
    var unlock = f.__unlock;
    f.__unlock = null;
    if (typeof unlock === "function") unlock();
    f.remove();
    if (!document.querySelector("[data-sheet-pending]")) document.documentElement.removeAttribute("data-with-pending-sheet");
    modality();
  }
  function pending(opener, abort, dims) {
    var frame = null, layer = null, old = pend;
    pend = null;
    if (old) { clearTimeout(old.timer); opening(old.dims, false); frame = old.frame; layer = old.layer; old.frame = null; old.layer = null; old.abort(); }
    var raw = (act && act.raw) || null;
    var p = { opener: opener, abort: abort, timer: 0, frame: frame, layer: layer, dims: visibleFaces(dims || [opener]), title: "", back: null };
    p.title = titleFor(opener, (dims || [opener]).filter(Boolean), raw);
    // Where the focus goes when it is cancelled: the opener, else a face of it, else the control
    // pressed for it (a menu's row stands for the menu's trigger, which outlives it).
    p.back = (act && act.ref) || null;
    pend = p;
    opening(p.dims, true);
    if (frame) titleFrame(frame, p);
    else p.timer = setTimeout(function () { if (pend === p) present(p); }, PENDING_MS);
    return p;
  }
  function backOf(p) {
    var to = focusable(p.opener);
    for (var i = 0; !to && i < p.dims.length; i++) to = focusable(p.dims[i]);
    return to || (p.back ? focusable(resolve(p.back)) : null);
  }
  function titleFrame(f, p) {
    var t = f.querySelector("[data-sheet-pending-title]");
    if (t) t.textContent = p.title || "";
  }
  function present(p) {
    var tpl = document.getElementById("sheet-pending");
    var f = tpl && tpl.content.firstElementChild && tpl.content.firstElementChild.cloneNode(true);
    if (!f) return;
    titleFrame(f, p);
    // In <body>, beside the region, never in it: the answer's swap of the region would take the frame
    // away before the sheet opens in its place. It is the topmost layer, over an open sheet too (whose
    // portal is inert under it, modality): it takes the focus.
    document.body.appendChild(f);
    p.frame = f;
    // Modal from its first frame (R6-livetv-1): the page holds still under it, not only once the
    // sheet lands (the Guide scrolled 500 px behind its spinner). The release rides on the frame and
    // goes with it (frameOut); a sheet that lands has taken its own lock at its open by then.
    var sl = window.templ && window.templ.scrollLock;
    if (sl) f.__unlock = sl.acquire(f);
    document.documentElement.setAttribute("data-with-pending-sheet", "");
    f.focus({ preventScroll: true, focusVisible: false });
    // The frame is a presented layer: it has a history entry, so Back is its Cancel (R3-settings-1).
    // The sheet that lands takes the layer and the entry over (presented); a #modal= route replaces it.
    var L = { el: f, pushed: false, depth: 0, addr: null, gone: false, frame: true };
    p.layer = L;
    layers.push(L);
    modality();
    whenSettled(function () {
      if (L.gone || L.pushed) return;
      if (L.frame ? L.el.isConnected : L.el.hasAttribute("data-open")) pushEntry(L);
    });
  }
  // The fetch ended. Deferred a task: a sheet that landed opens in the dialog runtime's microtasks and
  // takes the frame first. Anything else (an error's toast, a page, an abort) leaves the frame to go
  // here, its entry with it, the focus back on the opener if the frame held it.
  function unpend(p) {
    setTimeout(function () {
      if (pend === p) { pend = null; clearTimeout(p.timer); }
      opening(p.dims, false);
      var f = p.frame;
      p.frame = null;
      if (hand && hand.frame === f) hand = null;
      if (!f || !f.isConnected) return;
      var had = f.contains(document.activeElement);
      frameOut(f);
      if (had) applyModality();
      var o = had && backOf(p);
      if (o) o.focus({ preventScroll: true, focusVisible: false });
    }, 0);
  }
  // Cancel, Escape, Back or the scrim on the frame: the request is aborted, the frame and its entry
  // go, and the focus goes back to the opener (unless its sheet is the one going: quiet).
  function cancelPending(quiet) {
    var p = pend;
    if (!p) return;
    pend = null;
    clearTimeout(p.timer);
    opening(p.dims, false);
    var f = p.frame;
    p.frame = null;
    p.abort();
    frameOut(f);
    applyModality();
    if (quiet) return;
    // The abort let go of the opener's hx-disabled-elt; else a task later.
    var o = backOf(p);
    if (o) { o.focus({ preventScroll: true, focusVisible: false }); return; }
    setTimeout(function () {
      var o2 = backOf(p);
      if (o2) o2.focus({ preventScroll: true, focusVisible: false });
    }, 0);
  }
  // The answer swapped into its region: a sheet in it is the frame's, marked before its first frame so
  // it neither slides nor zooms in again, its scrim already there.
  document.addEventListener("htmx:afterSwap", function (e) {
    var t = e.detail && e.detail.target;
    if (!pend || !pend.frame || !sheetRegion(t)) return;
    var dlg = t.querySelectorAll('[data-slot="dialog-content"], [data-slot="dialog-overlay"]');
    if (!dlg.length) return;
    dlg.forEach(function (d) { d.setAttribute("data-instant", ""); });
    hand = { frame: pend.frame };
  });
  // The sheet opens where the frame stood: when it stands at another height, its bar starts at the
  // frame's bar and glides to its own (sheet-detent, modal.css); then the frame goes.
  function handOver(el) {
    var h = hand;
    if (!h || !el.hasAttribute("data-instant")) return;
    hand = null;
    var f = h.frame;
    if (f && f.isConnected && !reduced()) {
      var a = f.querySelector("[data-sheet-bar]"), b = el.querySelector("[data-sheet-bar]");
      var dy = a && b ? a.getBoundingClientRect().top - b.getBoundingClientRect().top : 0;
      if (Math.abs(dy) >= 1) { el.style.setProperty("--sheet-detent-from", Math.round(dy) + "px"); el.setAttribute("data-detent", ""); }
    }
    if (pend && pend.frame === f) pend.frame = null;
    // The focus the frame held goes to the sheet in its place, never to <body> between them (an
    // open sheet with the focus on <body> for 150 to 350 ms, R3-add-flow-2's class); the sheet's
    // own focus rules then move it on (the MutationObserver below, the region's focusin rule).
    var had = !!f && f.isConnected && f.contains(document.activeElement);
    frameOut(f);
    if (had) el.focus({ preventScroll: true, focusVisible: false });
  }
  // Only an open sheet's own leaving clears the marks: a sheet opened again by its trigger slides in.
  function unmark(el) {
    el.removeAttribute("data-instant");
    el.removeAttribute("data-detent");
    el.style.removeProperty("--sheet-detent-from");
    var ov = el.parentElement && el.parentElement.querySelector(':scope > [data-slot="dialog-overlay"]');
    if (ov) ov.removeAttribute("data-instant");
  }
  function inOpenLayer(el) { var l = layerAround(el); return !!l && l.hasAttribute("data-open"); }
  // Every verb into a sheet region presents (R3-overlay-B2): a GET from anywhere (a picker's row in
  // a sheet included), and a POST from the page or a menu (Interactive Search, its row-menu proxy).
  // A save posted from inside an open sheet does not: its verb is busy instead (verbBusy).
  document.addEventListener("htmx:beforeRequest", function (e) {
    var d = e.detail, elt = d && d.elt;
    if (e.defaultPrevented || !elt || elt === region() || !sheetRegion(d.target)) return;
    var h = d.requestConfig && d.requestConfig.headers;
    if (h && h["HX-Preloaded"] === "true") return;
    var verb = d.requestConfig && d.requestConfig.verb;
    if (verb && verb !== "get" && inOpenLayer(elt)) return;
    // Its own request is aborted, not elt's: htmx keeps the request on the hx-sync element
    // (an item action's is #action-status), so an htmx:abort on elt aborted nothing.
    var xhr = d.xhr;
    pending(elt, function () { if (xhr) xhr.abort(); else htmx.trigger(elt, "htmx:abort"); }, facesOf(elt));
  });
  document.addEventListener("htmx:afterRequest", function (e) {
    var elt = e.detail && e.detail.elt;
    if (pend && elt && elt !== region() && pend.opener === elt) unpend(pend);
  });
  document.addEventListener("click", function (e) {
    if (e.target.closest && e.target.closest("[data-sheet-pending-cancel]")) { e.preventDefault(); cancelPending(); }
  });
  window.addEventListener("keydown", function (e) {
    // A pop-up's Escape sent by a script (peel, escapeOut) is the pop-up's, never the frame's Cancel.
    if (e.key !== "Escape" || !e.isTrusted || !pend || !pend.frame) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    cancelPending();
  }, true);

  // ----- The scrim: a dismissal attempt, as on iOS ------------------------------------------------
  // (the designer's ruling R3-overlay-B2, 2026-12-08; style guide §4.5.4, Closing.) Every sheet keeps
  // the vendored DisablePointerDismissal; this owns the press for every open layer. The press never
  // moves the focus (its pointerdown and mousedown are prevented, in capture), so the focus stays in
  // the top layer. Its click: the pending frame is Cancel; an alert stays (iOS never dismisses one
  // from outside); a sheet whose verb is on its way stays; any other sheet closes by its own Cancel
  // or Done, so a changed guarded form asks "Discard changes?" exactly as Escape does. Over a stacked
  // picker only the picker closes: the top layer is the one asked.
  var SCRIM = '[data-slot="dialog-overlay"], [data-slot="alert-dialog-overlay"], [data-sheet-pending-scrim]';
  function onScrim(e) {
    var t = e.target;
    if (!t || !t.matches) return false;
    if (t.matches(SCRIM)) return true;
    // A dialog's internal backdrop (dialog.js), never a menu's (the same element, beside a menu).
    return t.matches('[role="presentation"][data-base-ui-inert]') && !!t.parentElement &&
      !!t.parentElement.querySelector(':scope > [data-slot="dialog-content"], :scope > [data-slot="alert-dialog-content"]');
  }
  // An outside press peels the topmost pop-up only (R6-add-flow-1): with a select, a menu or a
  // popover open over the layer, the press on the scrim is that pop-up's outside press and nothing
  // more. It closes by its own Escape (peel's path, so the focus goes back to its trigger), and the
  // press's click is no dismissal attempt; the next press on the scrim is. Decided at the
  // pointerdown, before any dismissal ran: a mouse's closed the pop-up there, and a touch's, whose
  // mousedown the prevented pointerdown never raises, left it open over the sheet's "Discard
  // changes?".
  var peeling = false;
  function holdFocus(e) {
    if (e.type === "pointerdown") peeling = false;
    if (!onScrim(e) || !(anyOpen() || (pend && pend.frame))) return;
    e.preventDefault();
    if (e.type !== "pointerdown") return;
    var pops = openPopups();
    if (!pops.length) return;
    peeling = true;
    escapeOut(pops[pops.length - 1]);
  }
  document.addEventListener("pointerdown", holdFocus, true);
  document.addEventListener("mousedown", holdFocus, true);
  function topLayer() {
    for (var i = layers.length - 1; i >= 0; i--) {
      var L = layers[i];
      if (L.frame ? L.el.isConnected : (L.el.isConnected && L.el.hasAttribute("data-open"))) return L;
    }
    return null;
  }
  var scrimClicked = false;   // the last trusted click was on a scrim
  document.addEventListener("click", function (e) {
    if (!e.isTrusted || e.button !== 0) return;
    var again = scrimClicked;
    scrimClicked = onScrim(e);
    if (!scrimClicked) return;
    // The second press of a double-click or a double tap is the first press again (R5-livetv-5):
    // the scrim that rose under it since is no dismissal attempt. One whose first press was on the
    // scrim too (the pop-up's peel, then the sheet's own attempt) is a press of the scrim's own.
    if (e.detail > 1 && !again) { e.preventDefault(); return; }
    if (peeling) { peeling = false; e.preventDefault(); return; }
    if (pend && pend.frame) { e.preventDefault(); cancelPending(); return; }
    var L = topLayer();
    if (!L || L.frame) return;
    var el = L.el;
    e.preventDefault();
    if (el.matches('[data-slot="alert-dialog-content"]')) return;
    if (el.querySelector('[data-sheet-bar] [type="submit"][aria-busy="true"]')) return;
    var word = el.querySelector("[data-sheet-bar] > [data-sheet-cancel], [data-sheet-bar] > [data-sheet-done], [data-sheet-bar] > :first-child[data-templ-dialog-close]");
    if (word) word.click();
    else if (window.templ && window.templ.dialog) window.templ.dialog.toggle(el);
  }, true);

  function open(url, opener) {
    if (st.closing && !popup()) st.closing = false;
    // A sheet still leaving: this open runs once it has unmounted (dialog-close), the last one asked.
    // One asked from inside the leaving sheet is dropped with it (R3-overlay-B2).
    if (st.closing) {
      var leaving = popup();
      if (!(leaving && opener && leaving.contains(opener))) st.queued = { url: url, opener: opener };
      return;
    }
    var before = popup();
    // One press, one open, one entry (R5-lens-chaos-2): the same address asked again while it is on
    // its way, or while its sheet is up, is the first open, unless it is asked from inside that
    // sheet (a sheet that reloads itself). A second request had landed a second form after the
    // first's baseline, and its push a second entry.
    if (url === st.pending && (st.opening || (before && before.hasAttribute("data-open"))) && !(before && opener && before.contains(opener))) return;
    if (dirty()) { ask(function () { st.base = null; open(url, opener); }); return; }
    var pressed = opener;
    if (before && opener && before.contains(opener)) opener = st.opener;   // opened from inside the dialog
    var token = ++st.seq;
    st.opening = true;
    st.pending = url;
    // One open on its way at a time: a second press aborts the first (pending), never waits behind it.
    // Cancelled (the frame's Cancel, Escape, Back): the next press is a new open, never folded.
    var pd = pending(pressed, function () {
      htmx.trigger(region(), "htmx:abort");
      if (st.seq === token) { st.opening = false; st.pending = ""; }
    });
    var done = function () { if (st.seq === token) st.opening = false; unpend(pd); };
    // The region is its own source: the request inherits nobody's hx-select, hx-include or hx-push-url,
    // and waits in nobody else's per-element queue (a request without a source is <body>'s).
    htmx.ajax("GET", url, { source: "#modal", target: "#modal", swap: "innerHTML" }).then(function () {
      done();
      if (st.seq !== token) return;
      var p = popup();
      if (!p || p === before) { st.pending = ""; if (!before) dropHash(); return; }   // an error toast, not a dialog
      st.opener = opener || null;
      st.url = url; st.base = null; st.touched = false; st.closing = false;
      wrapPop();
      // The pending frame's entry, when it had one: the #modal= entry takes its place, no second push.
      var F = st.fromFrame || (pd.layer && pd.layer.frame && layers.indexOf(pd.layer) >= 0 ? pd.layer : null);
      st.fromFrame = null;
      if (F && !F.gone && addressable(url)) { absorb(F); st.fromFrame = null; }
      if (addressable(url) && hashURL() !== url) {
        whenSettled(function () {
          if (location.hash.indexOf(HASH) === 0) replace0.call(history, { modal: true, depth: cur.depth }, "", HASH + url);
          else if (F && F.pushed) { F.pushed = false; replace0.call(history, { modal: true, depth: F.depth }, "", HASH + url); st.pushed = true; }
          else { push0.call(history, { modal: true, depth: (cur.modal ? cur.depth : 0) + 1 }, "", HASH + url); st.pushed = true; }
          track();
          st.held = true;
          st.depth = cur.depth;
        });
      } else if (addressable(url)) {
        // Opened on the entry it stands on (a document load's #modal= address): that entry is its.
        st.held = true;
        st.depth = cur.depth || 1;
      }
    }, function () { if (st.seq === token) st.pending = ""; done(); });
  }

  // Presented and dismissed, for every sheet and alert. A sheet or an alert opens with the focus on
  // itself (style guide §4.5.4, the designer's component round, and one rule since 2026-12-08): no
  // button wears a ring it was not given, and none takes the focus (a sheet's had landed on the bar's
  // Cancel, an alert's on its checkbox's span or on Cancel); Tab then reaches the first control. A
  // sheet whose purpose is one text entry focuses that field on a pointer screen, and a form sheet in
  // the region its first field there (the focusin rule below).
  new MutationObserver(function (records) {
    var changed = false;
    records.forEach(function (r) {
      var el = r.target;
      if (!el.matches(LAYER)) {
        if (!el.hasAttribute("data-open") && el.matches(POPUP_SLOT)) noteShut(el);
        return;
      }
      var open = el.hasAttribute("data-open");
      if (open === shown.has(el)) return;
      changed = true;
      if (!open) { shown.delete(el); leaving(el); dismissed(el); return; }
      left(el);
      shown.add(el);
      presented(el);
      var alert = el.matches('[data-slot="alert-dialog-content"]');
      if (alert) overSheet(el);
      else handOver(el);
      // The open's own focus moves come first (its focus manager's, and this one two frames on):
      // the <body> guard waits for them, and a field's first focusin stays the person's.
      opens++;
      requestAnimationFrame(function () {
        requestAnimationFrame(function () {
          opens--;
          if (!el.hasAttribute("data-open")) return;
          // A phone's keyboard would cover a picker's list: a touch screen
          // keeps the focus on the sheet, its field a tap away.
          var field = alert ? null : el.querySelector("[autofocus]");
          if (field && window.matchMedia("(pointer: fine)").matches) { field.focus(); return; }
          // A form sheet's first field (the region's fresh-dialog rule below) keeps it; a button of
          // the bar (the focus manager's first tabbable, Cancel) does not.
          var a = document.activeElement;
          if (!alert && !field && el.contains(a) && a !== el && a.matches('input, textarea, select, [data-slot="select-trigger"]')) return;
          // A region sheet handed the focus from its pending frame (handOver) that the focus
          // manager left on itself: its first field on a pointer screen, as the focusin rule does.
          if (!alert && a === el && el.hasAttribute("data-modal-fresh") && window.matchMedia("(pointer: fine)").matches) {
            var first = el.querySelector(FIRST_FIELD);
            el.removeAttribute("data-modal-fresh");
            if (first) { first.focus({ preventScroll: true }); return; }
          }
          if (!el.hasAttribute("tabindex")) el.setAttribute("tabindex", "-1");
          el.focus({ preventScroll: true, focusVisible: false });
        });
      });
    });
    // The page behind the topmost layer follows every open and close at once (modality).
    if (changed) modality();
  }).observe(document.documentElement, { subtree: true, attributes: true, attributeFilter: ["data-open"] });

  // A route that answers a whole document is a page, not a sheet: go there instead of putting a
  // document in the region (a collection's editor once landed inside it, its second sidebar and all).
  document.addEventListener("htmx:beforeSwap", function (e) {
    var d = e.detail;
    if (!d || d.target !== region() || !/^\s*<!doctype/i.test(d.serverResponse || "")) return;
    d.shouldSwap = false;
    location.assign((d.pathInfo && d.pathInfo.requestPath) || st.url || "/");
  });
  // An answer that navigates (HX-Redirect: a save or a delete whose page is gone) while layers hold
  // entries: their entries go first, then the page, so Back from it lands on the page, not a sheet.
  document.addEventListener("htmx:beforeOnLoad", function (e) {
    var xhr = e.detail && e.detail.xhr;
    var to = xhr && xhr.getResponseHeader && xhr.getResponseHeader("HX-Redirect");
    if (!to) return;
    var n = layers.filter(function (l) { return l.pushed; }).length + (st.pushed ? 1 : 0);
    if (!n && !hist.pending) return;
    e.preventDefault();
    st.base = null;   // saved: nothing to ask on leaving
    layers.forEach(function (l) { l.pushed = false; l.addr = null; });
    st.pushed = false; st.held = false; st.addr = null;
    if (n) go(-n);
    whenSettled(function () { location.href = to; });
  });

  document.addEventListener("click", function (e) {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    var a = e.target.closest && e.target.closest("a[data-modal-open][href]");
    if (!a) return;
    e.preventDefault();
    open(a.getAttribute("href"), a);
  });

  // The baseline: the form as it landed, after settings.js's condition pass of the same settle. A
  // page-level guarded sheet's is taken again after every settle inside it until the person's first
  // input: its lazy fields (an item's GET .../edit/fields) are part of the form as it landed.
  document.addEventListener("htmx:afterSettle", function (e) {
    var p = popup(), r = region();
    var sheet = layerAround(e.target), g = sheet && sheet !== p && guards.get(sheet);
    if (g && !g.touched) setTimeout(function () { if (!g.touched && sheet.hasAttribute("data-open")) guardFrom(sheet); }, 0);
    if (!p || !r || !(r.contains(e.target) || p.contains(e.target))) return;
    // The region's form follows the same rule (R5-lens-chaos-2): retaken after every settle until
    // the person's first input, so a form the server swapped in after the first is no change.
    setTimeout(function () {
      var f = form();
      if (!f) return;
      if (st.base === null || !st.touched) st.base = ser(f);
      var b = f.querySelector('input[name="__baseline"]');
      if (b && b.value === "") b.value = st.base;   // also the form a rejected save re-rendered
    }, 0);
  });
  // A sheet's verb says its form is on its way (views.SheetProps.SubmitBusy, "Adding…"): aria-busy
  // on the bar's submit from the form's request to its answer, an abort or a failure included.
  function verbBusy(e, on) {
    var f = e.detail && e.detail.elt;
    // The attribute, never f.id: a form holding an input named "id" (Add New's) answers that input.
    var id = f && f.tagName === "FORM" && f.getAttribute("id");
    if (!id) return;
    document.querySelectorAll('[data-sheet-bar] [type="submit"][form="' + CSS.escape(id) + '"]').forEach(function (b) { busy(b, on); });
  }
  document.addEventListener("htmx:beforeRequest", function (e) { if (!e.defaultPrevented) verbBusy(e, true); });
  document.addEventListener("htmx:afterRequest", function (e) { verbBusy(e, false); });
  // A page-level sheet whose form was sent and answered is not cleaned at its close (clean).
  var saved = new WeakSet();
  document.addEventListener("htmx:afterRequest", function (e) {
    var d = e.detail, elt = d && d.elt;
    var verb = d && d.requestConfig && d.requestConfig.verb;
    if (!elt || !d.successful || !verb || verb === "get" || !(elt.tagName === "FORM" || elt.matches('[type="submit"]'))) return;
    var sheet = layerAround(elt) || (elt.form && layerAround(elt.form));
    if (sheet && sheet !== popup()) saved.add(sheet);
  });
  // A page-level sheet closed without its verb starts clean (R3-overlay-B2, R3-add-flow-3): its error
  // slots are emptied and its form returns to its rendered values. form.reset() puts the values
  // back; a vendored control learns it from a change on its input (a switch redraws on any change;
  // a select is told through its own setValue, as it redraws only on a trusted change).
  function clean(el) {
    if (saved.has(el) && !el.querySelector("[data-form-error]")) { saved.delete(el); return; }
    saved.delete(el);
    el.querySelectorAll("[data-sheet-error], [data-add-error]").forEach(function (s) { s.replaceChildren(); });
    el.querySelectorAll("[data-form-error]").forEach(function (n) { n.remove(); });
    el.querySelectorAll("form").forEach(function (f) {
      var inputs = Array.prototype.slice.call(f.elements);
      var was = inputs.map(function (i) { return [i.value, i.checked]; });
      f.reset();
      inputs.forEach(function (i, k) {
        if (i.value === was[k][0] && i.checked === was[k][1]) return;
        if (i.type !== "checkbox" && i.matches(SELECT_INPUT)) {
          var t = triggerOf(i);
          if (t && window.templ && window.templ.select) window.templ.select.setValue(t, i.value);
        }
        i.dispatchEvent(new Event("change", { bubbles: true }));
      });
    });
  }

  // A rejected save: show and focus the error. The region's sheet, or any open sheet the answer
  // landed in (an Add New hit's, whose form answers into its own error slot).
  document.addEventListener("htmx:afterSwap", function (e) {
    var p = popup();
    if (!p || !p.contains(e.target)) p = layerAround(e.target);
    if (!p || !p.hasAttribute("data-open")) return;
    var err = p.querySelector("[data-form-error]");
    if (!err) return;
    // Smoothly, at once under reduced motion: feedback.js's toTop rule (R6-carried-review-f4f-2).
    var b = p.querySelector("[data-modal-body]");
    if (b) b.scrollTo({ top: 0, behavior: reduced() ? "auto" : "smooth" });
    err.focus({ preventScroll: true });
  });

  // Escape, Cancel, Done and the scrim (by the bar's word) all pass here (dialog.js
  // requestOpenChange): a changed guarded form asks first, the region's or any page-level sheet's.
  document.addEventListener("dialog-open-change", function (e) {
    var el = e.target;
    if (!e.detail || e.detail.open !== false || !el.matches || !el.matches('[data-slot="dialog-content"]')) return;
    if (el.id === "modal-dialog") {
      if (dirty()) { e.preventDefault(); ask(force); return; }
      st.closing = true;
      return;
    }
    if (dirty(el)) { e.preventDefault(); ask(function () { shut(el); }); }
  });
  document.addEventListener("modal-close", force);   // the server's HX-Trigger
  document.addEventListener("dialog-close", function (e) {
    var el = e.target;
    if (!el.matches || !el.matches(LAYER)) return;
    left(el);   // a sheet replaced by a new load too (st.closing false): its exit is over
    unmark(el);
    // A dialog replaced by a new load fires this too (lifecycle destroy); only a real close cleans up.
    if (el.id === "modal-dialog") {
      if (!st.closing) return;
      region().replaceChildren();
      st.opener = null; st.url = ""; st.pending = ""; st.base = null; st.touched = false; st.closing = false;
      dropHash();
    } else if (el.matches('[data-slot="dialog-content"]')) clean(el);
    applyModality();
    comeHome(el);
    // An open asked for while this sheet left (open, st.queued) runs now that it is gone.
    if (el.id !== "modal-dialog" || !st.queued) return;
    var q = st.queued;
    st.queued = null;
    open(q.url, q.opener);
  });

  // The foot returns after the sheet has gone (R6-lens-bottom-1; style guide §4.5.4, "The foot hides
  // under it"). html[data-with-dialog] follows the open state, so the tab bar came back through the
  // glass of a sheet still on its way down. From the moment a sheet (never an alert) loses data-open
  // until its dialog-close (its exit over), or LEAVING_MS at most (--dur-3 280 ms and a margin),
  // html[data-with-leaving-sheet] keeps the foot's bars hidden (input.css). One count for every
  // sheet leaving; a sheet that opens again is no longer leaving. Not a layer fact: --foot-clear,
  // feedback.js and guide.js never read it.
  var LEAVING_MS = 600;
  var leavingSheets = new Map();   // a sheet on its way out -> its fallback timer
  function leaving(el) {
    if (!el.matches('[data-slot="dialog-content"]')) return;
    clearTimeout(leavingSheets.get(el));
    leavingSheets.set(el, setTimeout(function () { left(el); }, LEAVING_MS));
    document.documentElement.setAttribute("data-with-leaving-sheet", "");
  }
  function left(el) {
    if (!leavingSheets.has(el)) return;
    clearTimeout(leavingSheets.get(el));
    leavingSheets.delete(el);
    if (!leavingSheets.size) document.documentElement.removeAttribute("data-with-leaving-sheet");
  }

  // An alert over a sheet takes a lighter scrim of its own (modal.css, [data-over-sheet]): a mark on
  // its scrim, never a rule on <html> reaching every [data-slot] of the page.
  function overSheet(el) {
    var ov = el.previousElementSibling;
    if (!ov || !ov.matches('[data-slot="alert-dialog-overlay"]')) return;
    ov.toggleAttribute("data-over-sheet", !!document.querySelector('[data-slot="dialog-content"][data-open]'));
  }

  // ----- Modality: the page behind the topmost layer is inert (R4-lens-input-3) ------------------
  // (style guide §4.5.4, Closing.) While a sheet, an alert or the pending frame is presented, every
  // child of <body> but the topmost layer's portal is inert, and inside a lower layer's portal that
  // holds the top one (a nested portal), every sibling on the way: a picker over a form, an alert
  // over a sheet, leave the lower layer inert. Live: the toast viewport's portal, live regions
  // ([aria-live], #action-status) and popup portals (a select's list, a menu, a popover: the page
  // under the layer is inert, so one can only have been opened from the layer). A body childList
  // observer keeps a portal added later live or inert by the same rule. On close exactly what was
  // set is taken back; an inert attribute this script did not add is never removed. Another modal
  // surface (the tablet drawer) asks for the same through clustarr.modal.hold(el) / release(el),
  // which also lock the page's scroll.
  var inerted = [];   // elements this script made inert
  var holds = [];     // { el, unlock }
  var DIALOG_PORTAL = '[data-slot="dialog-portal"], [data-slot="alert-dialog-portal"], [data-slot="sheet-portal"]';
  var POPUP_CONTENT = '[data-slot="select-content"], [data-slot="popover-content"], [data-slot="tooltip-content"], [data-slot="navigation-menu-content"], ' + MENU;
  // An open select, menu or context menu (Back peels it first, onPopCapture).
  var POPUP_OPEN = ('[data-slot="select-content"], ' + MENU).split(", ").map(function (s) { return s + "[data-open]"; }).join(", ");
  function surface() {
    var L = topLayer();
    if (L) return L.el;
    for (var i = holds.length - 1; i >= 0; i--) if (holds[i].el.isConnected) return holds[i].el;
    return null;
  }
  // What a layer's element stands in: its portal node, the pending frame's root, or a held surface.
  function rootOf(el) {
    return (el.closest && (el.closest("[data-base-ui-portal]") || el.closest("[data-sheet-pending]"))) || el;
  }
  function liveAtBody(c) {
    if (/^(SCRIPT|TEMPLATE|STYLE|LINK|META|NOSCRIPT)$/.test(c.tagName)) return true;
    if (c.matches('[aria-live], #action-status, [data-slot="toast-portal"]')) return true;
    return c.matches("[data-base-ui-portal]") && !c.matches(DIALOG_PORTAL) && !c.querySelector(LAYER);
  }
  // Inert on the page's root restyles its whole subtree (as pointer-events would: 150 ms on
  // Channels' 6,000 nodes), so the change waits until the layers' own motion is over (a sheet's
  // rise, its exit): never a dropped frame in it. Keys are held meanwhile by the Tab rule below, and
  // the scrim already takes every press. A close that gives the focus back applies it first.
  var modGen = 0;
  // A layer never opens inert (R5-lens-input-2, R5-settings-1): the inert this script set on the
  // topmost layer's root or on any ancestor of it -- the layout's #confirm alert, inert under the
  // sheet presented before it; a picker opening in a form sheet's portal while the pending frame
  // held the top -- is taken back at once, in the open's own microtask, before its focus manager
  // moves the focus in (a rAF later). Only the rest waits for the motion. The second open of a
  // sheet's Delete alert landed on <body> this way: its focus manager found it inert, and the
  // deferred pass then inerted the sheet under the focused Delete.
  function unblock(top) {
    for (var n = rootOf(top); n && n !== document.body; n = n.parentElement) {
      var i = inerted.indexOf(n);
      if (i < 0) continue;
      n.removeAttribute("inert");
      inerted.splice(i, 1);
    }
  }
  function moving(a) {
    var t = a.effect && a.effect.target, end = a.effect && a.effect.getComputedTiming ? a.effect.getComputedTiming().endTime : 0;
    if (!t || !t.closest || a.playState !== "running" || !isFinite(end)) return false;
    return !!t.closest("[data-base-ui-portal], [data-sheet-pending]") || holds.some(function (h) { return h.el.contains(t); });
  }
  function modality() {
    var g = ++modGen;
    var top0 = surface();
    if (top0) unblock(top0);
    guardSoon();
    var anims = document.getAnimations ? document.getAnimations().filter(moving) : [];
    if (!anims.length) { applyModality(); return; }
    Promise.all(anims.map(function (a) { return a.finished.catch(function () {}); })).then(function () {
      requestAnimationFrame(function () { if (g === modGen) applyModality(); });
    });
  }
  function applyModality() {
    modGen++;
    var top = surface(), want = [];
    if (top && top.isConnected) {
      for (var n = rootOf(top); n && n.parentElement; n = n.parentElement) {
        var par = n.parentElement, body = par === document.body;
        for (var c = par.firstElementChild; c; c = c.nextElementSibling) {
          if (c === n || (body && liveAtBody(c)) || (!body && c.matches("[data-base-ui-focus-guard]"))) continue;
          want.push(c);
        }
        if (body) break;
      }
    }
    inerted = inerted.filter(function (el) {
      if (want.indexOf(el) >= 0 && el.isConnected) return true;
      el.removeAttribute("inert");
      return false;
    });
    want.forEach(function (el) {
      if (inerted.indexOf(el) >= 0 || el.hasAttribute("inert")) return;
      el.setAttribute("inert", "");
      inerted.push(el);
    });
    if (top) guardSoon();
  }
  new MutationObserver(function () { if (inerted.length || surface()) modality(); }).observe(document.body || document.documentElement, { childList: true });
  function hold(el) {
    if (!el || holds.some(function (h) { return h.el === el; })) return;
    var sl = window.templ && window.templ.scrollLock;
    holds.push({ el: el, unlock: sl ? sl.acquire(el) : null });
    modality();
  }
  function release(el) {
    holds = holds.filter(function (h) {
      if (h.el !== el) return true;
      if (typeof h.unlock === "function") h.unlock();
      return false;
    });
    modality();
  }
  // Tab and Shift+Tab wrap inside the topmost layer (capture, before the vendored focus guards,
  // which are never a stop): from the last tabbable to the first (the bar's Cancel, or Done), and
  // from the first, or the layer itself, to the last. A popup opened from it keeps its own keys.
  function tabbables(el) {
    var t = window.templ && window.templ.tabbable;
    var list = t ? t.tabbable(el) : Array.prototype.slice.call(el.querySelectorAll(FOCUSABLE)).filter(function (c) { return c.tabIndex >= 0 && !c.closest("[inert], [hidden]") && c.getClientRects().length > 0; });
    return list.filter(function (c) { return c !== el && !c.matches("[data-base-ui-focus-guard]"); });
  }
  document.addEventListener("keydown", function (e) {
    if (e.key !== "Tab" || e.defaultPrevented || e.ctrlKey || e.altKey || e.metaKey) return;
    var top = surface();
    if (!top) return;
    var a = document.activeElement;
    if (a && a.closest && !top.contains(a) && a.closest(POPUP_CONTENT)) return;
    var list = tabbables(top);
    e.preventDefault();
    if (!list.length) { if (top.tabIndex < 0 && !top.hasAttribute("tabindex")) top.setAttribute("tabindex", "-1"); top.focus({ preventScroll: true }); return; }
    var i = list.indexOf(a), n = list.length;
    var to = i < 0 ? (e.shiftKey ? list[n - 1] : list[0]) : list[(i + (e.shiftKey ? n - 1 : 1)) % n];
    to.focus({ focusVisible: true });
  }, true);

  // ----- The focus never rests on <body> while a layer is open (R5-lens-input-2, R5-settings-1) ---
  // (style guide §4.5.4, Focus on open.) The backstop, not the fix (unblock is): when the focus
  // falls to <body> under an open sheet, alert, pending frame or stacked picker (the focused node
  // was swapped away, made inert, or a focus move landed on nothing), the next frame gives it to
  // the topmost layer: a pointer screen's search field of a Picker ([data-sheet-search], or any
  // [autofocus] in a sheet), else the layer itself (tabindex -1). Never a ring: it was no key.
  var guardRaf = 0, opens = 0;
  function guardSoon() { if (!guardRaf) guardRaf = requestAnimationFrame(guardFocus); }
  function guardFocus() {
    guardRaf = 0;
    if (opens > 0) { guardSoon(); return; }
    var a = document.activeElement;
    if (a && a !== document.body && a !== document.documentElement) return;
    var L = topLayer();
    if (!L) return;
    var el = L.el;
    unblock(el);
    var alert = !L.frame && el.matches('[data-slot="alert-dialog-content"]');
    var field = L.frame || alert ? null : el.querySelector("[data-sheet-search] [autofocus], [autofocus]");
    if (field && window.matchMedia("(pointer: fine)").matches && focusable(field)) { field.focus({ preventScroll: true }); return; }
    if (!el.hasAttribute("tabindex")) el.setAttribute("tabindex", "-1");
    el.focus({ preventScroll: true, focusVisible: false });
  }
  // A focus that left for nothing, and a swap or a settle that may have taken the focused node.
  document.addEventListener("focusout", function (e) { if (!e.relatedTarget && layers.length) guardSoon(); }, true);
  ["htmx:afterSwap", "htmx:afterSettle"].forEach(function (t) { document.addEventListener(t, function () { if (layers.length) guardSoon(); }); });

  // ----- Escape closes the topmost layer only, wherever the focus is (R5-lens-input-2) -----------
  // A focus inside the topmost layer, or in a popup opened from it, keeps the vendored dismissal's
  // own Escape (the top dialog's, or the popup's). A focus anywhere else (<body>, a lower layer's
  // control) would reach every open dialog's document listener in turn, and the one under the alert
  // closed with it: the key is the topmost layer's alone, through its own close request, so a
  // changed guarded form still asks.
  window.addEventListener("keydown", function (e) {
    if (e.key !== "Escape" || !e.isTrusted || e.defaultPrevented || e.isComposing) return;
    var L = topLayer();
    if (!L || L.frame) return;
    var a = document.activeElement, el = L.el;
    if (a && a !== document.body && (el.contains(a) || (a.closest && a.closest(POPUP_CONTENT)))) return;
    if (document.querySelector(POPUP_OPEN)) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    if (window.templ && window.templ.dialog) window.templ.dialog.toggle(el);
  }, true);

  // History. htmx restores the page on a popstate whose state is {htmx:true}; its handler is
  // window.onpopstate, set at its own start, and it runs before any listener added later, capture or
  // not (measured, Chromium 152). So that handler is wrapped. A pop that is ours (our own move, Back
  // leaving a layer's entry, a step off an entry nobody holds) is not a navigation: htmx is not
  // told, and clustarr.modal.ownsPop(e) says so to other listeners.
  var lastPop = null;
  function onPop(e) {
    var left = cur;
    track();
    var mine = handlePop(left);
    lastPop = { e: e, mine: mine };
    return mine;
  }
  function handlePop(left) {
    if (hist.pending) {
      hist.pending--;
      var land = hist.land;
      hist.land = null;
      var mine = land ? land() : true;
      settled();
      return mine;
    }
    var H = holders(), d = cur.depth;
    // Back with a select, a menu or a context menu open over the topmost layer (R5-lens-chaos-1):
    // the pop-up closes by its own dismissal (Escape's path: the focus goes back to its trigger)
    // and the layer's entry is put back, its mark and depth; the layer is not touched and nothing
    // is asked. The next Back is the layer's. A pop-up with no layer under it takes no entry.
    var top = H.length ? H[H.length - 1] : null, pops = popupsAtPop();
    if (left.modal && top && top.depth === left.depth && left.depth === d + 1 && pops.length) {
      peel(top, pops);
      return true;
    }
    // Back off held entries: every layer above where it landed closes, the top first, whatever URL
    // its entry carries now (an alert over the dialog has an entry over the dialog's #modal=).
    if (left.modal && left.depth > d && H.length && H[H.length - 1].depth > d) {
      for (var i = H.length - 1; i >= 0 && H[i].depth > d; i--) closeHeld(H[i]);
      return true;
    }
    // Onto an entry no open layer holds (Forward onto a closed sheet's entry, a #modal= address
    // after its sheet closed): nothing opens and nothing is fetched; we step off it at once, onto
    // the page's own entry (R4-settings-1). Back from another page onto one goes on to that page,
    // which htmx restores.
    if (cur.modal && !heldAt(d)) {
      bounce(left.page);
      return true;
    }
    // Back off an entry whose layer is gone, onto its page's own: the page stays as it is.
    if (left.modal && !cur.modal && here() === left.page) return true;
    return false;
  }
  function bounce(from) {
    var land = function () {
      if (cur.modal && !heldAt(cur.depth)) { go(-1, land); return true; }
      return here() === from;
    };
    go(-1, land);
  }
  // Back left a held entry: close its layer, asking first when its form changed; a kept form puts
  // its entry back, so a further Back asks again.
  function closeHeld(x) {
    if (x.L) { closeByBack(x.L); return; }
    st.pushed = false;
    st.held = false;
    var p = popup();
    if (!p || st.closing) return;
    if (dirty()) ask(force, rehash);
    else force();
  }
  // The region's #modal= entry, put back (a kept form, a peeled pop-up).
  function rehash() {
    whenSettled(function () {
      var p = popup();
      if (!p || st.closing || st.held) return;
      var dd = (cur.modal ? cur.depth : 0) + 1;
      push0.call(history, { modal: true, depth: dd }, "", HASH + st.url);
      st.pushed = true; st.held = true; st.depth = dd;
      track();
    });
  }
  // The pop-ups open as Back began: those still open, and those an earlier popstate listener of
  // this same dispatch closed (shell.js closes every pop-up on Back by its Escape, and it runs
  // before htmx's handler, which this one wraps: a capture listener on window does not run first).
  // A pop-up's close is noted for the rest of its task only (popShut, the layer observer below).
  var POPUP_SLOT = '[data-slot="select-content"], ' + MENU;
  var popShut = [], popShutTimer = 0;
  function noteShut(el) {
    popShut.push(el);
    if (!popShutTimer) popShutTimer = setTimeout(function () { popShut = []; popShutTimer = 0; }, 0);
  }
  function popupsAtPop() {
    if (!layers.length) return [];
    var open = Array.prototype.slice.call(document.querySelectorAll(POPUP_OPEN));
    popShut.forEach(function (p) { if (open.indexOf(p) < 0) open.push(p); });
    return open;
  }
  // A pop-up closes by its own Escape: the focus goes back to its trigger.
  function escapeOut(p) {
    // Closed already (shell.js's popstate closes them too): a second Escape would reach the
    // sheet's own dismissal.
    if (!p.isConnected || !p.hasAttribute("data-open")) return;
    var t = p.querySelector("[data-base-ui-focusable]") || p;
    t.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", code: "Escape", bubbles: true, cancelable: true }));
  }
  // The pop-ups open now, a popover too, bottom first (the last is the topmost).
  function openPopups() { return Array.prototype.slice.call(document.querySelectorAll(POPUP_OPEN + ', [data-slot="popover-content"][data-open]')); }
  function peel(x, popups) {
    popups.slice().reverse().forEach(escapeOut);
    if (x.L) { x.L.pushed = false; repush(x.L); }
    else { st.pushed = false; st.held = false; rehash(); }
  }
  // For a listener that runs before the wrapped handler (registered before htmx's start): the same
  // answer from the entry being left (cur) and the event's state.
  function ownsPop(e) {
    if (lastPop && lastPop.e === e) return lastPop.mine;
    if (hist.pending > 0 || markOf(e && e.state)) return true;
    return !!cur.modal && (!!topHolder() || here() === cur.page);
  }
  var popWrapped = false;
  function wrapPop() {
    var prev = window.onpopstate;
    if (popWrapped || (prev && prev.__modal)) return;
    // Before htmx's start there is nothing to wrap yet: htmx's assignment would drop the wrapper.
    if (!prev && document.readyState !== "complete") return;
    popWrapped = true;
    var w = function (e) { if (!onPop(e) && prev) prev.call(window, e); };
    w.__modal = true;
    window.onpopstate = w;
  }
  window.addEventListener("beforeunload", function (e) { if (anyDirty()) { e.preventDefault(); e.returnValue = ""; } });

  // A dialog that lands by a load focuses its first field; on a touch screen that raises the keyboard
  // over a sheet nobody has read. The popup takes the focus there, as a dialog opened by its trigger does.
  document.addEventListener("focusin", function (e) {
    var p = popup();
    // The popup itself (handed the focus from its pending frame) is no landing: the rule waits
    // for the focus manager's first move inside it.
    if (!p || !p.hasAttribute("data-modal-fresh") || !p.contains(e.target) || e.target === p) return;
    p.removeAttribute("data-modal-fresh");
    var coarse = matchMedia("(pointer: coarse)").matches;
    if (coarse && e.target.matches("input:not([type=checkbox]):not([type=radio]), textarea")) {
      p.focus({ preventScroll: true });
      return;
    }
    // The sheet's navigation bar is never where it starts (2026-11-28): the
    // first editable field takes the focus, or on a touch screen the sheet.
    if (e.target.closest("[data-sheet-bar]")) {
      var first = coarse ? null : p.querySelector(FIRST_FIELD);
      (first || p).focus({ preventScroll: true });
    }
  });

  // A required select: the component's visually hidden input is what the browser refuses, with a bubble
  // on a 1px box. Mark the trigger instead; the browser still reports the first native field.
  var SELECT_INPUT = 'input[aria-hidden="true"][tabindex="-1"]';
  function triggerOf(input) {
    var el = input.previousElementSibling;
    while (el && !(el.matches && el.matches('[data-slot="select-trigger"]'))) el = el.previousElementSibling;
    return el;
  }
  document.addEventListener("invalid", function (e) {
    var input = e.target;
    if (!input.matches || !input.matches(SELECT_INPUT)) return;
    var t = triggerOf(input);
    if (!t) return;
    e.preventDefault();
    t.setAttribute("aria-invalid", "true");
    var f = input.form;
    setTimeout(function () {
      var a = document.activeElement;
      if (a && a.matches && a.matches(":invalid")) return;   // the browser took a native field
      var first = f && f.querySelector('[data-slot="select-trigger"][aria-invalid="true"]');
      if (first) { first.scrollIntoView({ block: "center" }); first.focus({ preventScroll: true }); }
    }, 0);
  }, true);
  document.addEventListener("change", function (e) {
    if (!e.target.matches || !e.target.matches(SELECT_INPUT)) return;
    var t = triggerOf(e.target);
    if (t) t.removeAttribute("aria-invalid");
  });

  window.clustarr = window.clustarr || {};
  window.clustarr.modal = { open: open, close: force, ownsPop: ownsPop, hold: hold, release: release };
  // A #modal= address opens its sheet only here, at a document load (a cold load, a reload, a shared
  // link); a pop onto one opens nothing (handlePop).
  function start() {
    wrapPop();
    track();
    if (hashURL()) open(hashURL(), null);
    // After htmx's start (its DOMContentLoaded) and the kept tab's wrapper (library.js).
    if (document.readyState === "complete") wrapPop();
    else window.addEventListener("DOMContentLoaded", function () { setTimeout(wrapPop, 0); });
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", start); else start();
})();
