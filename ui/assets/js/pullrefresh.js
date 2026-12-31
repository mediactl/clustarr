// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// Pull to refresh (the owner, 2026-12-30: "scrolling up past the top of the page refreshes the page
// without pulling the background down past the top bar"; the designer's ruling of that day; style
// guide §4.3, Pull to refresh). The root does not rubber-band (input.css: overscroll-behavior-y on
// html), so nothing of the chrome moves: the navigation row, the backdrop, the status bar's tint
// and the tab bar stay where they are. On a coarse pointer a finger that starts in the page at its
// top and moves down opens a gap under the navigation row instead: a spacer ([data-pull-space])
// right after [data-topbar] in #page-body, so the page's content, from its large title down, moves
// by layout and no ancestor of a fixed or sticky bar is ever transformed. The gap holds the
// spinner (#pull-refresh, views.pullRefresh), which fades in and turns with the pull.
//
// The gap is half the finger's travel up to ARM, then a rubber band that tops out at MAX (the
// sheet's, sheetdrag.js). Released at ARM or more, the gap settles at HOLD, the spinner spins and
// the page shown is asked for again through #page-refresh (feedback.js: the page's own path,
// no-cache), the redraw every action's page-changed makes: in place, nothing pushed to history,
// and a page body of another build loads the document anew (pwa.js). It holds MIN_SPIN at least,
// then the gap closes. Released short, it closes.
//
// Nothing starts while a layer or a popup is open, a navigation is on the wire, a list is
// selecting, on the TV Guide, on a page that holds an editor (a refresh would drop what was typed,
// and a pull asks no "Discard?"), in a field, in a strip that scrolls across, or anywhere a
// scroller between the finger and the page is away from its top.
//
// The touch's touchmove listener is passive (2026-12-31; owner: "Make the scroll start passive"):
// a non-passive one made every scroll that began at a page's top wait for script before its first
// frame, and it was non-passive only to stop iOS's rubber band, which the root's
// overscroll-behavior-y (input.css) stops already (Safari since 16). No test here can see that
// band, so the script corrects itself: if a touch that started passive ever moves the page -- the
// scroll goes negative, or the visual viewport's offset moves more than BOUNCE -- the listener is
// non-passive (and preventDefaults, as before) for that touch's rest, for the session, and on later
// loads of the same build (localStorage, BOUNCE_KEY holds the build). One bad gesture is the most a
// device sees per build; a new build tries passive again. An engine without overscroll-behavior is
// non-passive from the start.
(function () {
  "use strict";
  var BOUNCE = 4, BOUNCE_KEY = "clustarr.pull.bounced";
  var WHERE = "(pointer: coarse)";
  var SLOP = 10, ARM = 64, HOLD = 48, MAX = 96, RUBBER = 0.55, MIN_SPIN = 400, GIVE_UP = 20000, SIZE = 24;
  // Where a touch never pulls: a field, a slider, a strip that scrolls across, the chrome.
  var NEVER = 'input, textarea, select, [contenteditable], [data-slot="select-trigger"], [role="slider"], [data-section-strip], .scroll-fade-x, [data-topbar], [data-tablet-bar], [data-tabbar], [data-bottom-bar], [data-bulk-bar], [data-jump-handle]';
  // A layer or a popup open over the page takes the touch as its own.
  var LAYERS = '[data-slot="dialog-content"][data-open], [data-slot="alert-dialog-content"][data-open], [data-sheet-pending], [data-slot="select-content"][data-open], [data-slot="popover-content"][data-open], [data-slot$="menu-content"][data-open], [data-slot$="menu-sub-content"][data-open], #app-sidebar[aria-modal="true"]';
  var HTML_BUSY = ["data-with-dialog", "data-with-leaving-sheet", "data-with-pending-sheet", "data-search-mode", "data-navigating"];
  // A page that holds an editor: a posting form with a field a person types or chooses in.
  var EDITOR = '#page-body [data-settings-form], #page-body form[method="post" i] :is(input:not([type="hidden"], [type="file"], [type="submit"], [type="button"], [type="checkbox"], [type="radio"]), textarea, select, [data-slot="select-trigger"])';

  var root = document.documentElement;
  var g = null;          // the gesture under way
  var busy = null;       // the refresh under way: { t0, timer }
  var closing = 0;       // the gap's closing clean-up timer
  var bounced = false;   // a passive touch moved the page, this session
  var build = root.getAttribute("data-build") || "";

  // Whether a touch may start with a passive listener.
  function mayBePassive() {
    if (bounced) return false;
    if (!window.CSS || !CSS.supports || !CSS.supports("overscroll-behavior-y", "none")) return false;
    try { return localStorage.getItem(BOUNCE_KEY) !== build; } catch (e) { return true; }
  }
  function viewTop() { var v = window.visualViewport; return v ? v.offsetTop : 0; }
  // Whether the page has moved under the finger: the root rubber-banded after all.
  function bouncing() {
    if ((window.scrollY || 0) < -1) return true;
    var v = window.visualViewport;
    // A pinched page moves its visual viewport for its own reasons.
    return !!v && Math.abs(v.scale - 1) < 0.01 && Math.abs(v.offsetTop - g.viewTop) > BOUNCE;
  }
  // A passive touch that moved the page is remembered, and the touch's rest is non-passive.
  function watch() {
    if (!g || !g.passive || !bouncing()) return;
    bounced = true;
    try { localStorage.setItem(BOUNCE_KEY, build); } catch (e) { /* no storage: this session only */ }
    unlisten();
    g.passive = false;
    listen();
  }
  function listen() {
    document.addEventListener("touchmove", move, { capture: true, passive: g.passive });
    if (g.passive) window.addEventListener("scroll", watch, { passive: true });
  }
  function unlisten() {
    document.removeEventListener("touchmove", move, { capture: true });
    window.removeEventListener("scroll", watch, { passive: true });
  }

  function reduced() { return matchMedia("(prefers-reduced-motion: reduce)").matches; }
  function dur(name, dflt) { var v = parseFloat(getComputedStyle(root).getPropertyValue(name)); return isFinite(v) ? v : dflt; }
  function body() { return document.getElementById("page-body"); }
  function mark() { return document.getElementById("pull-refresh"); }
  function space() { var b = body(); return b && b.querySelector(":scope > [data-pull-space]"); }
  // The gap: made right after the navigation row, once.
  function open() {
    var s = space();
    if (s) return s;
    var b = body();
    var bar = b && b.querySelector(":scope > [data-topbar]");
    if (!bar) return null;
    s = document.createElement("div");
    s.setAttribute("data-pull-space", "");
    s.setAttribute("aria-hidden", "true");
    bar.insertAdjacentElement("afterend", s);
    return s;
  }
  function blocked(t) {
    if (!t || !t.closest || !t.closest("#page-body") || t.closest(NEVER)) return true;
    for (var i = 0; i < HTML_BUSY.length; i++) if (root.hasAttribute(HTML_BUSY[i])) return true;
    if (document.querySelector(LAYERS)) return true;
    var b = body();
    if (!b || b.querySelector("#guide-body, [data-selecting]") || document.querySelector(EDITOR)) return true;
    // A scroller between the finger and the page: one that scrolls across, or one away from its top.
    for (var n = t; n && n !== b; n = n.parentElement) {
      if (n.scrollTop > 0) return true;
      if (n.scrollWidth > n.clientWidth + 1) {
        var cs = getComputedStyle(n);
        if (cs.overflowX === "auto" || cs.overflowX === "scroll") return true;
        if (cs.touchAction === "none") return true;
      }
    }
    return false;
  }
  function pointOf(list) {
    for (var i = 0; list && i < list.length; i++) if (list[i].identifier === g.id) return list[i];
    return null;
  }

  function start(e) {
    if (g) { if (g.pull) release(false); else stop(); return; }   // a second finger ends it
    if (busy || e.touches.length !== 1 || !matchMedia(WHERE).matches) return;
    if ((window.scrollY || root.scrollTop) > 0 || blocked(e.target)) return;
    var p = e.touches[0];
    g = { id: p.identifier, x0: p.clientX, y0: p.clientY, pull: false, off: 0, armed: false, passive: mayBePassive(), viewTop: viewTop() };
    // Only for a touch that may become a pull, and only until it ends.
    listen();
  }
  function stop() {
    unlisten();
    g = null;
  }
  function move(e) {
    if (!g) return;
    // As this event was dispatched: one that finds the page moved came to the passive listener.
    var blocking = !g.passive && e.cancelable;
    watch();
    var p = pointOf(e.touches);
    if (!p) return;
    var dx = p.clientX - g.x0, dy = p.clientY - g.y0;
    if (!g.pull) {
      // A finger that first moves up, or across, is the page's own scroll or a tap.
      if (dy <= -1 || (window.scrollY || root.scrollTop) > 0) { stop(); return; }
      if (Math.abs(dx) >= SLOP && Math.abs(dx) > Math.abs(dy)) { stop(); return; }
      if (dy < SLOP || dy <= Math.abs(dx)) {
        // The page at its top holds still under a finger moving down (an iOS with no overscroll-behavior).
        if (dy > 2 && dy > Math.abs(dx) && blocking) e.preventDefault();
        return;
      }
      if (!begin()) { stop(); return; }
    }
    // A passive pull that turned back up is the page's own scroll now: the gap goes.
    if (g.passive && (window.scrollY || root.scrollTop) > 0) { release(false); return; }
    if (blocking) e.preventDefault();
    follow(Math.max(0, dy - SLOP));
  }
  function begin() {
    var s = open(), m = mark(), b = body();
    if (!s || !m || !b) return false;
    clearTimeout(closing);
    var page = b.querySelector(":scope > [data-shell-page]") || b;
    var r = page.getBoundingClientRect();
    g.pull = true;
    g.top = s.getBoundingClientRect().top;
    s.style.transition = "none";
    m.style.transition = "none";
    m.style.left = (r.left + r.width / 2).toFixed(1) + "px";
    m.removeAttribute("data-refreshing");
    m.removeAttribute("data-armed");
    m.hidden = false;
    root.setAttribute("data-pulling", "");
    return true;
  }
  // Half the finger's travel to ARM, then the sheet's rubber band, which tops out at MAX.
  function follow(dy) {
    var off = dy <= 2 * ARM ? dy / 2 : ARM + (MAX - ARM) * (1 - 1 / ((RUBBER * (dy - 2 * ARM)) / (MAX - ARM) + 1));
    g.off = off;
    place(off, Math.min(1, off / ARM), false);
    var armed = off >= ARM;
    if (armed !== g.armed) {
      g.armed = armed;
      var m = mark();
      if (m) m.toggleAttribute("data-armed", armed);
    }
  }
  // The gap at off, and the spinner at its middle: p is how far the pull is toward armed.
  function place(off, p, eased) {
    var s = space(), m = mark();
    var tr = eased && !reduced();
    if (s) {
      s.style.transition = tr ? "height var(--dur-3) var(--ease-sheet)" : "none";
      s.style.height = off.toFixed(2) + "px";
    }
    if (m) {
      m.style.transition = tr ? "top var(--dur-3) var(--ease-sheet), opacity var(--dur-2) var(--ease-out)" : "none";
      m.style.top = ((g ? g.top : top0) + off / 2 - SIZE / 2).toFixed(2) + "px";
      m.style.opacity = String(p);
      m.style.setProperty("--pull-turn", (p * 270).toFixed(1) + "deg");
    }
  }
  var top0 = 0; // the gap's top, kept past the gesture for the hold and the close

  function end(e) {
    if (!g) return;
    if (e.type === "touchend" && !pointOf(e.changedTouches)) return;
    watch();
    if (!g.pull) { stop(); return; }
    // No click, no compat mouse events: the pull was no tap.
    if (e.cancelable) e.preventDefault();
    release(e.type === "touchend");
  }
  function release(lifted) {
    var G = g;
    stop();
    top0 = G.top;
    if (lifted && G.armed) refresh(); else close(false);
  }
  // The gap closes: over --dur-3 on --ease-sheet, at once under Reduce Motion; the spinner fades.
  function close(spun) {
    var m = mark();
    place(0, 0, true);
    if (m && spun && reduced()) m.style.transition = "opacity var(--dur-2) var(--ease-out)";
    clearTimeout(closing);
    closing = setTimeout(function () {
      var s = space(), mk = mark();
      if (s) s.remove();
      if (mk) {
        mk.hidden = true;
        mk.removeAttribute("data-refreshing");
        mk.removeAttribute("data-armed");
        mk.setAttribute("aria-hidden", "true");
        mk.style.removeProperty("transition");
      }
      root.removeAttribute("data-pulling");
    }, Math.max(reduced() ? 0 : dur("--dur-3", 280), dur("--dur-2", 180)) + 60);
  }
  function refresh() {
    var el = document.getElementById("page-refresh"), m = mark();
    if (!el || !window.htmx) { close(false); return; }
    place(HOLD, 1, true);
    if (m) {
      m.setAttribute("data-refreshing", "");
      m.removeAttribute("aria-hidden");
    }
    busy = { t0: performance.now(), timer: setTimeout(done, GIVE_UP) };
    window.htmx.trigger(el, "pull-refresh");
  }
  // The answer is in (or is not coming): the spinner has shown MIN_SPIN at least, then the gap closes.
  function done() {
    if (!busy) return;
    var b = busy;
    clearTimeout(b.timer);
    b.timer = setTimeout(function () {
      if (busy !== b) return;
      busy = null;
      close(true);
    }, Math.max(0, MIN_SPIN - (performance.now() - b.t0)));
  }
  function ours(e) {
    var d = e.detail;
    var elt = d && ((d.requestConfig && d.requestConfig.elt) || d.elt);
    return !!busy && !!elt && elt.id === "page-refresh";
  }
  // The redrawn body has no gap: it keeps the hold until the gap closes.
  document.addEventListener("htmx:afterSwap", function (e) {
    if (!ours(e)) return;
    var s = open();
    if (!s) return;
    s.style.transition = "none";
    s.style.height = HOLD + "px";
  });
  ["htmx:afterSettle", "htmx:responseError", "htmx:sendError", "htmx:timeout", "htmx:abort", "htmx:swapError"].forEach(function (name) {
    document.addEventListener(name, function (e) { if (ours(e)) done(); });
  });
  // A redraw that was never sent (dropped for a navigation, refused by a kept copy) ends the same way.
  document.addEventListener("htmx:afterRequest", function (e) {
    if (ours(e) && e.detail && !e.detail.successful) done();
  });
  // A page left mid-pull comes back at rest (the back-forward cache keeps the document).
  window.addEventListener("pagehide", function () {
    if (g) stop();
    if (busy) { clearTimeout(busy.timer); busy = null; }
    clearTimeout(closing);
    var s = space(), m = mark();
    if (s) s.remove();
    if (m) { m.hidden = true; m.removeAttribute("data-refreshing"); m.removeAttribute("data-armed"); }
    root.removeAttribute("data-pulling");
  });

  document.addEventListener("touchstart", start, { capture: true, passive: true });
  document.addEventListener("touchend", end, { capture: true, passive: false });
  document.addEventListener("touchcancel", end, { capture: true, passive: true });
})();
