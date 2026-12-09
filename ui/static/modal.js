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
(function () {
  "use strict";
  var HASH = "#modal=";
  // Dialog URLs that may be opened from the address: nothing else is fetched on a hash's word.
  var ROUTES = [/^\/settings\/(new|edit|bulk)\/[a-z]+(\/|\?|$)/, /^\/library\/collections\/bulk\/edit(\?|$)/, /^\/library\/hubs\/[^\/?#]+\/[^\/?#]+\/hub\?/, /^\/livetv\/channels\/[^\/?#]+\/[^\/?#]+\/edit$/];
  var st = { opener: null, url: "", pending: "", host: "", pushed: false, closing: false, opening: false, base: null, seq: 0, queued: null };

  function region() { return document.getElementById("modal"); }
  function popup() { return document.getElementById("modal-dialog"); }
  function form() { var p = popup(); return p ? p.querySelector("form[data-modal-form]") : null; }
  function addressable(u) { return ROUTES.some(function (re) { return re.test(u); }); }
  function here() { return location.pathname + location.search; }
  function ser(f) { var d = new FormData(f); d.delete("__baseline"); return new URLSearchParams(d).toString(); }
  // dirty is asked only when it matters (a close, Back, leaving): nothing listens to input events.
  function dirty() {
    var p = popup(), f = form();
    return !!p && !!f && p.hasAttribute("data-modal-guard") && st.base !== null && ser(f) !== st.base;
  }
  function hashURL() {
    if (location.hash.indexOf(HASH) !== 0) return null;
    var u = location.hash.slice(HASH.length);
    return u.charAt(0) === "/" && u.charAt(1) !== "/" && addressable(u) ? u : null;
  }

  // ----- History: our own moves, one at a time ---------------------------------------------------
  // history.go answers later, by a popstate; a second move before it lands would be misread, and a
  // page's push while a pop of ours is in flight would have the pop take the new page's entry. So
  // every move of ours waits for the one before it, and so does anybody's push (the wrapper below).
  var push0 = history.pushState, replace0 = history.replaceState;
  var hist = { pending: 0, queue: [], timer: 0 };
  var cur = { sheet: false, href: location.href };   // the entry we stand on
  function isSheet(s) { return !!(s && s.modal === "sheet"); }
  function track() { cur = { sheet: isSheet(history.state), href: location.href }; }
  function settled() {
    clearTimeout(hist.timer);
    while (!hist.pending && hist.queue.length) hist.queue.shift()();
  }
  function whenSettled(fn) { if (hist.pending) hist.queue.push(fn); else fn(); }
  function go(n) {
    whenSettled(function () {
      hist.pending++;
      history.go(n);
      // A move with nowhere to go raises no popstate: the queue does not wait for it for ever.
      clearTimeout(hist.timer);
      hist.timer = setTimeout(function () { hist.pending = 0; settled(); }, 2000);
    });
  }
  // Anybody's push (htmx's, a kept tab's) waits for our pop in flight; one made from a sheet's entry
  // (a link followed inside a sheet) takes that entry's place, so Back from the new page lands on
  // the page, never on a sheet that is gone.
  history.pushState = function () {
    var args = arguments;
    if (hist.pending) { hist.queue.push(function () { history.pushState.apply(history, args); }); return; }
    if (isSheet(history.state)) {
      layers.forEach(function (l) { l.pushed = false; });
      replace0.apply(history, args);
    } else push0.apply(history, args);
    track();
  };
  history.replaceState = function () { replace0.apply(history, arguments); track(); };

  function dropHash() {
    if (location.hash.indexOf(HASH) === 0) {
      if (st.pushed) go(-1);
      else { replace0.call(history, null, "", here()); track(); }
    }
    st.pushed = false;
  }

  // ----- Layers: every sheet and alert presented, bottom first ------------------------------------
  var LAYER = '[data-slot="dialog-content"], [data-slot="alert-dialog-content"]';
  var layers = [];            // { el, pushed, gone }
  var homes = new WeakMap();  // layer element -> its opener, { ref, kbd }
  var shown = new WeakSet();  // layer elements seen with data-open
  function layerOf(el) { for (var i = 0; i < layers.length; i++) if (layers[i].el === el) return layers[i]; return null; }
  function pushedCount() { return layers.filter(function (l) { return l.pushed; }).length; }
  function topPushed() { for (var i = layers.length - 1; i >= 0; i--) if (layers[i].pushed) return layers[i]; return null; }
  function pushEntry(L) {
    L.pushed = true;
    push0.call(history, { modal: "sheet", depth: pushedCount() }, "", location.href);
    track();
  }
  // An addressable #modal route keeps its #modal= entry (open, onPop); every other layer pushes one.
  function hashed(el) { return el.id === "modal-dialog" && addressable(st.pending || st.url || ""); }

  function presented(el) {
    wrapPop();
    if (layerOf(el)) return;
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
    var L = { el: el, pushed: false, gone: false };
    layers.push(L);
    if (hashed(el)) return;
    whenSettled(function () { if (!L.gone && !L.pushed && el.hasAttribute("data-open")) pushEntry(L); });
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
  }
  function repush(L) {
    whenSettled(function () { if (!L.gone && !L.pushed && L.el.hasAttribute("data-open")) pushEntry(L); });
  }
  // Back left the top layer's entry: close it, asking first when its form changed; kept, it has its
  // entry again, so a further Back asks again.
  function closeByBack(L) {
    L.pushed = false;
    var el = L.el;
    if (el === popup()) {
      if (dirty()) ask(force, function () { repush(L); });
      else force();
      return;
    }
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
  var act = null;
  function triggerOfMenu(m) {
    if (!m.id) return null;
    var q = CSS.escape(m.id);
    // a dropdown's or menubar's trigger (aria-controls while open, data-templ-controls always), or
    // the row rowmenu.js marked for a context menu
    return document.querySelector('[aria-controls="' + q + '"]:not(' + MENU + '), [data-templ-controls="' + q + '"], [data-templ-context-menu-trigger="' + q + '"]');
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
  // ancestor's id and the path from there (and its label, should the path move).
  function refTo(el) {
    var r = { el: el, id: el.id || "", anchor: "", path: "", tag: el.tagName.toLowerCase(), label: el.getAttribute("aria-label") || "" };
    if (r.id) return r;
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
    if (r.el && r.el.isConnected) return r.el;
    if (r.id) return document.getElementById(r.id);
    var a = r.anchor && document.getElementById(r.anchor);
    if (!a) return null;
    var hit = a.querySelector(r.path);
    if (hit && (!r.label || hit.getAttribute("aria-label") === r.label)) return hit;
    return r.label ? a.querySelector(r.tag + '[aria-label="' + CSS.escape(r.label) + '"]') : hit;
  }
  function press(e, kbd) {
    if (!e.isTrusted) return;
    var t = e.target && e.target.closest ? e.target.closest(INTERACTIVE) : null;
    act = t ? { ref: refTo(home(t)), kbd: kbd } : null;
  }
  document.addEventListener("pointerdown", function (e) { press(e, false); }, true);
  // A click a key raised (detail 0) keeps the key's ring.
  document.addEventListener("click", function (e) { press(e, e.detail === 0 && !!act && act.kbd); }, true);
  document.addEventListener("keydown", function (e) {
    if (!e.isTrusted) return;
    if (e.key === "Enter" || e.key === " ") press(e, true);
    else if (!/^(Shift|Control|Alt|Meta)$/.test(e.key)) act = null;
  }, true);

  // The layer's opener: the control pressed for it; over another layer, one inside that layer, else
  // that layer itself (an alert over a sheet goes back into the sheet).
  function openerFor(el) {
    var below = null;
    for (var i = layers.length - 1; i >= 0; i--) if (layers[i].el !== el && layers[i].el.isConnected) { below = layers[i].el; break; }
    var a = act && resolve(act.ref);
    if (a && !el.contains(a) && (!below || below.contains(a))) return { ref: act.ref, kbd: act.kbd };
    return below ? { ref: refTo(below), kbd: false } : null;
  }
  function focusable(el) {
    if (!el || !el.isConnected) return null;
    var hidden = el.closest("[hidden], [inert]");
    if (hidden) return null;
    if (el.matches(FOCUSABLE)) return el;
    return el.querySelector('a[href], button:not([disabled]), [tabindex]:not([tabindex="-1"])');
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
      var placed = a && a !== document.body && !el.contains(a);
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
  var REGIONS = ["modal", "epg-picker"];
  var PENDING_MS = 150;
  var pend = null;    // { opener, abort, timer, frame }
  var hand = null;    // a frame whose answer has landed, waiting for the sheet to open in its place
  function sheetRegion(el) { return !!el && REGIONS.indexOf(el.id) >= 0; }
  function busy(el, on) { if (!el) return; if (on) el.setAttribute("aria-busy", "true"); else el.removeAttribute("aria-busy"); }
  function anyOpen() { return !!document.querySelector('[data-slot="dialog-content"][data-open], [data-slot="alert-dialog-content"][data-open]'); }
  function reduced() { return matchMedia("(prefers-reduced-motion: reduce)").matches; }
  function frameOut(f) {
    if (!f) return;
    f.remove();
    if (!document.querySelector("[data-sheet-pending]")) document.documentElement.removeAttribute("data-with-pending-sheet");
  }
  function pending(opener, abort) {
    var frame = null, old = pend;
    pend = null;
    if (old) { clearTimeout(old.timer); busy(old.opener, false); frame = old.frame; old.frame = null; old.abort(); }
    var p = { opener: opener, abort: abort, timer: 0, frame: frame };
    pend = p;
    busy(opener, true);
    if (frame) titleFrame(frame, opener);
    else p.timer = setTimeout(function () { if (pend === p) present(p); }, PENDING_MS);
    return p;
  }
  function titleFrame(f, opener) {
    var t = f.querySelector("[data-sheet-pending-title]");
    if (t) t.textContent = (opener && opener.getAttribute("data-sheet-title")) || "";
  }
  function present(p) {
    var tpl = document.getElementById("sheet-pending");
    var f = tpl && tpl.content.firstElementChild && tpl.content.firstElementChild.cloneNode(true);
    if (!f) return;
    titleFrame(f, p.opener);
    // In <body>, beside the region, never in it: the answer's swap of the region would take the frame
    // away before the sheet opens in its place. Over an open sheet the focus stays on the opener there.
    var over = anyOpen();
    document.body.appendChild(f);
    p.frame = f;
    document.documentElement.setAttribute("data-with-pending-sheet", "");
    if (!over) f.focus({ preventScroll: true, focusVisible: false });
  }
  // The fetch ended. Deferred a task: a sheet that landed opens in the dialog runtime's microtasks and
  // takes the frame first. Anything else (an error's toast, a page, an abort) leaves the frame to go
  // here, the focus back on the opener if the frame held it.
  function unpend(p) {
    setTimeout(function () {
      if (pend === p) { pend = null; clearTimeout(p.timer); busy(p.opener, false); }
      else busy(p.opener, false);
      var f = p.frame;
      p.frame = null;
      if (hand && hand.frame === f) hand = null;
      if (!f || !f.isConnected) return;
      var had = f.contains(document.activeElement);
      frameOut(f);
      var o = had && focusable(p.opener);
      if (o) o.focus({ preventScroll: true, focusVisible: false });
    }, 0);
  }
  function cancelPending() {
    var p = pend;
    if (!p) return;
    pend = null;
    clearTimeout(p.timer);
    busy(p.opener, false);
    var f = p.frame;
    p.frame = null;
    p.abort();
    frameOut(f);
    var o = focusable(p.opener);
    if (o) o.focus({ preventScroll: true, focusVisible: false });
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
    frameOut(f);
  }
  // Only an open sheet's own leaving clears the marks: a sheet opened again by its trigger slides in.
  function unmark(el) {
    el.removeAttribute("data-instant");
    el.removeAttribute("data-detent");
    el.style.removeProperty("--sheet-detent-from");
    var ov = el.parentElement && el.parentElement.querySelector(':scope > [data-slot="dialog-overlay"]');
    if (ov) ov.removeAttribute("data-instant");
  }
  document.addEventListener("htmx:beforeRequest", function (e) {
    var d = e.detail, elt = d && d.elt;
    if (!elt || elt === region() || !sheetRegion(d.target)) return;
    if (d.requestConfig && d.requestConfig.verb && d.requestConfig.verb !== "get") return;
    pending(elt, function () { htmx.trigger(elt, "htmx:abort"); });
  });
  document.addEventListener("htmx:afterRequest", function (e) {
    var elt = e.detail && e.detail.elt;
    if (pend && elt && elt !== region() && pend.opener === elt) unpend(pend);
  });
  document.addEventListener("click", function (e) {
    if (e.target.closest && e.target.closest("[data-sheet-pending-cancel]")) { e.preventDefault(); cancelPending(); }
  });
  window.addEventListener("keydown", function (e) {
    if (e.key !== "Escape" || !pend || !pend.frame) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    cancelPending();
  }, true);

  function open(url, opener) {
    if (st.closing && !popup()) st.closing = false;
    // A sheet still leaving: this open runs once it has unmounted (dialog-close), the last one asked.
    if (st.closing) { st.queued = { url: url, opener: opener }; return; }
    if (dirty()) { ask(function () { st.base = null; open(url, opener); }); return; }
    var before = popup();
    var pressed = opener;
    if (before && opener && before.contains(opener)) opener = st.opener;   // opened from inside the dialog
    var token = ++st.seq;
    st.opening = true;
    st.pending = url;
    // One open on its way at a time: a second press aborts the first (pending), never waits behind it.
    var pd = pending(pressed, function () { htmx.trigger(region(), "htmx:abort"); });
    var done = function () { if (st.seq === token) st.opening = false; unpend(pd); };
    // The region is its own source: the request inherits nobody's hx-select, hx-include or hx-push-url,
    // and waits in nobody else's per-element queue (a request without a source is <body>'s).
    htmx.ajax("GET", url, { source: "#modal", target: "#modal", swap: "innerHTML" }).then(function () {
      done();
      if (st.seq !== token) return;
      var p = popup();
      if (!p || p === before) { st.pending = ""; if (!before) dropHash(); return; }   // an error toast, not a dialog
      st.opener = opener || null;
      st.url = url; st.base = null; st.closing = false; st.host = here();
      wrapPop();
      if (addressable(url) && hashURL() !== url) {
        whenSettled(function () {
          if (location.hash.indexOf(HASH) === 0) replace0.call(history, { modal: true }, "", HASH + url);
          else { push0.call(history, { modal: true }, "", HASH + url); st.pushed = true; }
          track();
        });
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
    records.forEach(function (r) {
      var el = r.target;
      if (!el.matches(LAYER)) return;
      var open = el.hasAttribute("data-open");
      if (open === shown.has(el)) return;
      if (!open) { shown.delete(el); dismissed(el); return; }
      shown.add(el);
      presented(el);
      var alert = el.matches('[data-slot="alert-dialog-content"]');
      if (alert) overSheet(el);
      else handOver(el);
      requestAnimationFrame(function () {
        requestAnimationFrame(function () {
          if (!el.hasAttribute("data-open")) return;
          // A phone's keyboard would cover a picker's list: a touch screen
          // keeps the focus on the sheet, its field a tap away.
          var field = alert ? null : el.querySelector("[autofocus]");
          if (field && window.matchMedia("(pointer: fine)").matches) { field.focus(); return; }
          // A form sheet's first field (the region's fresh-dialog rule below) keeps it; a button of
          // the bar (the focus manager's first tabbable, Cancel) does not.
          var a = document.activeElement;
          if (!alert && !field && el.contains(a) && a !== el && a.matches('input, textarea, select, [data-slot="select-trigger"]')) return;
          if (!el.hasAttribute("tabindex")) el.setAttribute("tabindex", "-1");
          el.focus({ preventScroll: true, focusVisible: false });
        });
      });
    });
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
    var n = pushedCount();
    if (!n && !hist.pending) return;
    e.preventDefault();
    st.base = null;   // saved: nothing to ask on leaving
    layers.forEach(function (l) { l.pushed = false; });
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

  // The baseline: the form as it landed, after settings.js's condition pass of the same settle.
  document.addEventListener("htmx:afterSettle", function (e) {
    var p = popup(), r = region();
    if (!p || !r || !(r.contains(e.target) || p.contains(e.target))) return;
    setTimeout(function () {
      var f = form();
      if (!f) return;
      if (st.base === null) st.base = ser(f);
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

  // A rejected save: show and focus the error. The region's sheet, or any open sheet the answer
  // landed in (an Add New hit's, whose form answers into its own error slot).
  document.addEventListener("htmx:afterSwap", function (e) {
    var p = popup();
    if (!p || !p.contains(e.target)) p = layerAround(e.target);
    if (!p || !p.hasAttribute("data-open")) return;
    var err = p.querySelector("[data-form-error]");
    if (!err) return;
    var b = p.querySelector("[data-modal-body]");
    if (b) b.scrollTop = 0;
    err.focus({ preventScroll: true });
  });

  // Escape, the X and Cancel all pass here (dialog.js requestOpenChange); a backdrop press never does.
  document.addEventListener("dialog-open-change", function (e) {
    if (e.target.id !== "modal-dialog" || !e.detail || e.detail.open !== false) return;
    if (dirty()) { e.preventDefault(); ask(force); return; }
    st.closing = true;
  });
  document.addEventListener("modal-close", force);   // the server's HX-Trigger
  document.addEventListener("dialog-close", function (e) {
    var el = e.target;
    if (!el.matches || !el.matches(LAYER)) return;
    unmark(el);
    // A dialog replaced by a new load fires this too (lifecycle destroy); only a real close cleans up.
    if (el.id === "modal-dialog") {
      if (!st.closing) return;
      region().replaceChildren();
      st.opener = null; st.url = ""; st.pending = ""; st.base = null; st.closing = false;
      dropHash();
    }
    comeHome(el);
    // An open asked for while this sheet left (open, st.queued) runs now that it is gone.
    if (el.id !== "modal-dialog" || !st.queued) return;
    var q = st.queued;
    st.queued = null;
    open(q.url, q.opener);
  });

  // An alert over a sheet takes a lighter scrim of its own (modal.css, [data-over-sheet]): a mark on
  // its scrim, never a rule on <html> reaching every [data-slot] of the page.
  function overSheet(el) {
    var ov = el.previousElementSibling;
    if (!ov || !ov.matches('[data-slot="alert-dialog-overlay"]')) return;
    ov.toggleAttribute("data-over-sheet", !!document.querySelector('[data-slot="dialog-content"][data-open]'));
  }

  // History. htmx restores the page on a popstate whose state is {htmx:true}; its handler is
  // window.onpopstate, set at its own start, and it runs before any listener added later, capture or
  // not (measured, Chromium 152). So that handler is wrapped. A pop that is ours (our own move, Back
  // leaving a layer's entry, or a step between a page's entry and a sheet entry of the same URL) is
  // not a navigation: htmx is not told, and clustarr.modal.ownsPop(e) says so to other listeners.
  var lastPop = null;
  function onPop(e) {
    var left = cur;
    track();
    var mine = handlePop(left);
    lastPop = { e: e, mine: mine };
    return mine;
  }
  function handlePop(left) {
    if (hist.pending) { hist.pending--; settled(); return true; }
    // Back left the top layer's entry (an alert over the region's sheet has one over the sheet's).
    var same = left.href === location.href, top = topPushed();
    if (top && left.sheet && same) { closeByBack(top); return true; }
    var p = popup(), h = hashURL();
    if (p && !st.closing && !h && addressable(st.url) && here() === st.host) {   // Back left the dialog's #modal= entry
      st.pushed = false;
      if (dirty()) ask(force, function () { whenSettled(function () { push0.call(history, { modal: true }, "", HASH + st.url); st.pushed = true; track(); }); });
      else force();
      return true;
    }
    if (!p && h) { st.pushed = true; open(h, null); return true; }   // Forward onto it
    // Forward onto a sheet's entry, or Back off one whose sheet is gone: the page stays as it is.
    if (same && (left.sheet || cur.sheet)) return true;
    return false;
  }
  function ownsPop(e) {
    if (lastPop && lastPop.e === e) return lastPop.mine;
    return hist.pending > 0 || isSheet(e && e.state) || (cur.sheet && cur.href === location.href);
  }
  function wrapPop() {
    var prev = window.onpopstate;
    if (prev && prev.__modal) return;
    var w = function (e) { if (!onPop(e) && prev) prev.call(window, e); };
    w.__modal = true;
    window.onpopstate = w;
  }
  window.addEventListener("beforeunload", function (e) { if (dirty()) { e.preventDefault(); e.returnValue = ""; } });

  // A dialog that lands by a load focuses its first field; on a touch screen that raises the keyboard
  // over a sheet nobody has read. The popup takes the focus there, as a dialog opened by its trigger does.
  document.addEventListener("focusin", function (e) {
    var p = popup();
    if (!p || !p.hasAttribute("data-modal-fresh") || !p.contains(e.target)) return;
    p.removeAttribute("data-modal-fresh");
    var coarse = matchMedia("(pointer: coarse)").matches;
    if (coarse && e.target.matches("input:not([type=checkbox]):not([type=radio]), textarea")) {
      p.focus({ preventScroll: true });
      return;
    }
    // The sheet's navigation bar is never where it starts (2026-11-28): the
    // first editable field takes the focus, or on a touch screen the sheet.
    if (e.target.closest("[data-sheet-bar]")) {
      var first = coarse ? null : p.querySelector('[data-modal-body] :is(input:not([type=hidden]):not([readonly]):not([disabled]):not([tabindex="-1"]), textarea:not([readonly]), [data-slot="select-trigger"]:not([disabled]))');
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
  window.clustarr.modal = { open: open, close: force, ownsPop: ownsPop };
  function start() { wrapPop(); track(); if (hashURL()) open(hashURL(), null); }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", start); else start();
})();
