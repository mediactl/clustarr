// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// A phone sheet's grabber drags to dismiss, as on iOS (the owner, 2026-12-14; the designer's ruling
// R6-overlay-B3; style guide §4.5.4, Dragging). Under 40rem with a coarse pointer, the topmost open
// sheet ([data-slot=dialog-content]) or the pending frame follows a finger that starts on its
// grabber strip (its top 24 px) or its bar ([data-sheet-bar]), or in its body ([data-modal-body])
// when the body stands at its top and the finger first moves down. Down it follows 1:1, up it
// rubber-bands, and its scrim fades with it. Released past --sheet-drag-distance or
// --sheet-drag-fraction of its height (whichever is less), or flicked at --sheet-drag-velocity
// (px per ms, over the last 80 ms), it closes by its own word: the bar's Cancel or Done, the one
// modal.js's scrim presses, or the frame's Cancel. So the guard, the history entry, the focus home,
// the exit motion and the leaving fact are those of every dismissal. A sheet still open after that
// (a changed form asked "Discard changes?") and one released short spring back. A touch becomes a
// drag past --sheet-drag-slop of vertical travel, more vertical than across; under it a button is a
// tap. The four tokens are input.css's (:root), read at each gesture, so they can be tuned.
//
// Nothing here closes, guards or remembers a sheet: modal.js does, behind the word pressed.
(function () {
  "use strict";
  var WHERE = "(width < 40rem) and (pointer: coarse)";
  var SHEET = '[data-slot="dialog-content"]';
  var FRAME = "[data-sheet-pending-frame]";
  // Where a touch never drags: a field, a switch, a slider, a link.
  var NEVER = 'input, textarea, select, [data-slot="select-trigger"], [role="switch"], [role="slider"], a[href], [contenteditable]';
  // The sheet's word, the one modal.js's scrim presses.
  var WORD = "[data-sheet-bar] > [data-sheet-cancel], [data-sheet-bar] > [data-sheet-done], [data-sheet-bar] > :first-child[data-templ-dialog-close]";
  // A pop-up open over the sheet takes the touch as its outside press: no drag then.
  var POPUP = '[data-slot="select-content"][data-open], [data-slot="popover-content"][data-open], [data-slot$="menu-content"][data-open], [data-slot$="menu-sub-content"][data-open]';
  var STRIP = 24, WINDOW_MS = 80, RUBBER = 0.55;

  var g = null;                 // the gesture under way
  var quiet = 0, quietIn = null; // a click inside a dragged sheet right after it is none
  var springs = new WeakMap();  // element -> its spring-back's clean-up timer

  function reduced() { return matchMedia("(prefers-reduced-motion: reduce)").matches; }
  function px(cs, name, dflt) { var v = parseFloat(cs.getPropertyValue(name)); return isFinite(v) ? v : dflt; }
  function dur3() { return px(getComputedStyle(document.documentElement), "--dur-3", 280); }
  function scrimOf(el, frame) {
    var p = el.parentElement;
    if (!p) return null;
    return p.querySelector(frame ? ":scope > [data-sheet-pending-scrim]" : ':scope > [data-slot="dialog-overlay"]');
  }
  // The body hands the drag over only at its top: no scroller between the finger and the sheet is
  // scrolled away from its top (the body, or a list inside it).
  function atTop(t, el) {
    for (var n = t; n && n !== el; n = n.parentElement) if (n.scrollTop > 0) return false;
    return true;
  }
  function pointOf(list) {
    for (var i = 0; list && i < list.length; i++) if (list[i].identifier === g.id) return list[i];
    return null;
  }
  function set(el, prop, value) { if (el) el.style.setProperty(prop, value, "important"); }
  function unset(el, prop) { if (el) el.style.removeProperty(prop); }

  function start(e) {
    if (g) { if (g.drag) release(false); else stop(); return; }   // a second finger ends it
    quiet = 0; quietIn = null;   // a new touch: what follows is its own
    if (e.touches.length !== 1 || !matchMedia(WHERE).matches) return;
    var t = e.target;
    if (!t || !t.closest || t.closest(NEVER)) return;
    if (document.querySelector('[data-slot="alert-dialog-content"][data-open]') || document.querySelector(POPUP)) return;
    var frame = t.closest(FRAME), el = frame || t.closest(SHEET);
    if (!el) return;
    if (!frame && (!el.hasAttribute("data-open") || el.hasAttribute("data-starting-style") || el.hasAttribute("data-ending-style"))) return;
    // Over a sheet only the pending frame is the top.
    if (!frame && document.querySelector("[data-sheet-pending]")) return;
    var p = e.touches[0], r = el.getBoundingClientRect();
    var strip = p.clientY - r.top < STRIP || !!t.closest("[data-sheet-bar]");
    var body = !strip && !frame && !!t.closest("[data-modal-body]");
    if (!strip && !(body && atTop(t, el))) return;
    // The tokens, at each gesture (inherited from :root, so a sheet may carry its own).
    var cs = getComputedStyle(el);
    g = {
      el: el, frame: !!frame, scrim: scrimOf(el, !!frame), body: body, id: p.identifier,
      x0: p.clientX, y0: p.clientY, h: r.height, room: Math.max(1, Math.min(r.height, r.top)),
      distance: px(cs, "--sheet-drag-distance", 140), fraction: px(cs, "--sheet-drag-fraction", 0.35),
      velocity: px(cs, "--sheet-drag-velocity", 0.5), slop: px(cs, "--sheet-drag-slop", 6),
      drag: false, off: 0, samples: [],
    };
    // Non-passive only for a gesture that may become a drag, and only until it ends.
    document.addEventListener("touchmove", move, { capture: true, passive: false });
  }
  function stop() {
    document.removeEventListener("touchmove", move, { capture: true, passive: false });
    g = null;
  }

  function move(e) {
    if (!g) return;
    var p = pointOf(e.touches);
    if (!p) return;
    var dx = p.clientX - g.x0, dy = p.clientY - g.y0;
    if (!g.drag) {
      // The body's finger that first moves up, or across, is the body's own scroll.
      if (g.body && dy <= -1) { stop(); return; }
      if (Math.abs(dy) < g.slop || Math.abs(dy) <= Math.abs(dx)) {
        if (Math.abs(dx) >= g.slop && Math.abs(dx) > Math.abs(dy)) stop();
        else if (g.body && dy > 0 && e.cancelable) e.preventDefault();   // the body at its top holds still
        return;
      }
      begin();
    }
    if (e.cancelable) e.preventDefault();
    follow(dy, e.timeStamp);
  }
  function begin() {
    g.drag = true;
    var t = springs.get(g.el);
    if (t) { clearTimeout(t); springs.delete(g.el); }
    set(g.el, "transition", "none");
    set(g.scrim, "transition", "none");
  }
  // Down 1:1; up a rubber band that never takes the sheet off the screen's top.
  function follow(dy, at) {
    var off = dy >= 0 ? dy : -g.room * (1 - 1 / (RUBBER * -dy / g.room + 1));
    g.off = off;
    g.samples.push({ t: at, off: off });
    while (g.samples.length > 2 && at - g.samples[1].t > WINDOW_MS) g.samples.shift();
    g.el.style.setProperty("transform", "translateY(" + off.toFixed(2) + "px)");
    if (g.scrim) set(g.scrim, "opacity", String(off > 0 ? 1 - Math.min(1, off / g.h) : 1));
  }
  // Downward speed over the last 80 ms, px per ms (a finger held still before it lifts has none).
  function speed(G, at) {
    var s = G.samples;
    if (!s.length) return 0;
    var last = { t: at, off: G.off };
    var first = null;
    for (var i = 0; i < s.length; i++) if (last.t - s[i].t <= WINDOW_MS) { first = s[i]; break; }
    if (!first || last.t - first.t <= 0) first = s.length > 1 ? s[s.length - 2] : null;
    if (!first || last.t - first.t <= 0) return 0;
    return (last.off - first.off) / (last.t - first.t);
  }

  function end(e) {
    if (!g) return;
    if (e.type === "touchend" && !pointOf(e.changedTouches)) return;
    if (!g.drag) { stop(); return; }
    // No click, no compat mouse events: the drag was no tap.
    if (e.cancelable) e.preventDefault();
    release(e.type === "touchend", e.timeStamp);
  }
  function release(lifted, at) {
    var G = g;
    stop();
    quiet = performance.now() + 500;
    quietIn = G.el;
    var v = lifted ? speed(G, at) : 0;
    var go = lifted && G.off > 0 && (G.off >= Math.min(G.distance, G.fraction * G.h) || v >= G.velocity);
    if (go) dismiss(G); else spring(G);
  }

  // Close by the sheet's own word, its exit running from where it stands.
  function dismiss(G) {
    var el = G.el, sc = G.scrim;
    // A sheet whose verb is on its way stays, as on the scrim.
    if (!G.frame && el.querySelector('[data-sheet-bar] [type="submit"][aria-busy="true"]')) { spring(G); return; }
    var word = G.frame ? el.querySelector("[data-sheet-pending-cancel]") : el.querySelector(WORD);
    if (reduced()) {
      // Reduce Motion: the existing opacity exit, from where it stands; no transform moves.
      el.style.setProperty("transform", "translateY(" + G.off.toFixed(2) + "px)", "important");
      unset(el, "transition");
      unset(sc, "transition");
      unset(sc, "opacity");
    } else {
      // The style the exit transitions from is the dragged one: flush it, then let the exit's own
      // off state (input.css, --dur-3 on --ease-sheet) take over in the same task as the word.
      void getComputedStyle(el).transform;
      if (sc) void getComputedStyle(sc).opacity;
      unset(el, "transform"); unset(el, "transition");
      unset(sc, "opacity"); unset(sc, "transition");
    }
    if (word) word.click();
    else if (!G.frame && window.templ && window.templ.dialog) window.templ.dialog.toggle(el);
    if (G.frame) return;   // the frame is gone with its request
    // Still open (a changed form asked first, a close refused): back to rest under the alert.
    if (el.hasAttribute("data-open")) { spring(G); return; }
    requestAnimationFrame(function () { if (el.hasAttribute("data-open") && !el.hasAttribute("data-ending-style")) spring(G); });
  }
  // Back to rest over --dur-3 on --ease-sheet, the scrim back to 1; at once under Reduce Motion.
  function spring(G) {
    var el = G.el, sc = G.scrim, instant = reduced();
    var tr = instant ? "none" : "transform var(--dur-3) var(--ease-sheet)";
    set(el, "transition", tr);
    set(sc, "transition", instant ? "none" : "opacity var(--dur-3) var(--ease-sheet)");
    unset(el, "transform");
    unset(sc, "opacity");
    var t = setTimeout(function () {
      springs.delete(el);
      unset(el, "transition");
      unset(sc, "transition");
    }, (instant ? 0 : dur3()) + 60);
    springs.set(el, t);
  }
  // Whatever closed it, it leaves no drag behind (the next open starts at rest).
  function clear(el) {
    var t = springs.get(el);
    if (t) { clearTimeout(t); springs.delete(el); }
    unset(el, "transform"); unset(el, "transition");
    var sc = scrimOf(el, false);
    unset(sc, "opacity"); unset(sc, "transition");
  }
  document.addEventListener("dialog-close", function (e) {
    var el = e.target;
    if (el && el.matches && el.matches(SHEET)) clear(el);
  });

  document.addEventListener("touchstart", start, { capture: true, passive: true });
  document.addEventListener("touchend", end, { capture: true, passive: false });
  document.addEventListener("touchcancel", end, { capture: true, passive: true });
  // A drag's lift is no press: a click it raised anyway inside the sheet is dropped.
  window.addEventListener("click", function (e) {
    if (!e.isTrusted || performance.now() > quiet || !quietIn || !quietIn.contains(e.target)) return;
    quiet = 0; quietIn = null;
    e.preventDefault();
    e.stopImmediatePropagation();
  }, true);
})();
