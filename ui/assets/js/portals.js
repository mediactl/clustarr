// A dialog htmx swaps in -- the episode, book and season-search modals,
// open by default -- is moved to <body> by shadcn-templ's portal
// (components/baseui/portal.js) when its lifecycle MutationObserver opens it,
// a microtask after the swap and before htmx settles it. htmx then processes
// only the portal's owner, left empty where the dialog was declared, so
// nothing inside the dialog was wired: an interactive search's panel never
// polled and read "Searching indexers…" for good (2026-10-19). htmx:load
// fires on that owner once the swap settles; process every portaled node it
// owns. htmx.process leaves a node it has already wired alone, so a dialog
// that moves only after htmx has processed it is unaffected.
document.addEventListener("htmx:load", (e) => {
  const portal = window.templ?.portal;
  if (!portal) return;
  document.querySelectorAll("[data-base-ui-portal]").forEach((node) => {
    if (e.target.contains(portal.treeParent(node))) htmx.process(node);
  });
});

// The safe frame (style guide §5.9, 2026-12-08). Every anchored popup --
// select, menu, context menu, popover, tooltip -- is placed by the vendored
// useAnchorPositioning, whose collision padding defaults to 5 px on every
// edge: a pop-up went under the status bar, over the tab bar and into the
// home indicator. The components stay vendored; this wraps the function they
// call. A caller that names no collisionPadding (none does) gets the frame:
// top sat + 8, left and right max(8, sal / sar), bottom 8 + the larger of sab
// and the height of whichever bar (tab bar, bottom bar, bulk bar) is showing.
// It is measured at each call and again after every position: when it moved
// (a rotation, a sheet hiding the bars) the positioning starts over with the
// new frame. The caller's fallbackAxisSide stands, so a popup flips to the
// roomier side and the size middleware caps --available-height to the frame.
// And a popup whose anchor has left the screen (the page scrolled it away)
// closes by an Escape, never left open off screen.
(() => {
  const EDGE = 8;
  let probe = null;
  function insets() {
    if (!probe || !probe.isConnected) {
      probe = document.createElement("div");
      probe.setAttribute("aria-hidden", "true");
      probe.style.cssText =
        "position:fixed;top:0;left:0;width:0;height:0;visibility:hidden;pointer-events:none;" +
        "padding:env(safe-area-inset-top,0px) env(safe-area-inset-right,0px) env(safe-area-inset-bottom,0px) env(safe-area-inset-left,0px)";
      document.body.appendChild(probe);
    }
    const cs = getComputedStyle(probe);
    return {
      top: parseFloat(cs.paddingTop) || 0,
      right: parseFloat(cs.paddingRight) || 0,
      bottom: parseFloat(cs.paddingBottom) || 0,
      left: parseFloat(cs.paddingLeft) || 0,
    };
  }
  function shows(bar) {
    if (bar.checkVisibility) return bar.checkVisibility({ visibilityProperty: true, opacityProperty: true });
    const cs = getComputedStyle(bar);
    return cs.display !== "none" && cs.visibility !== "hidden";
  }
  function frame() {
    const i = insets();
    const h = document.documentElement.clientHeight;
    let top = h;
    document.querySelectorAll("[data-tabbar], [data-bottom-bar], [data-bulk-bar]").forEach((bar) => {
      const r = bar.getBoundingClientRect();
      if (r.width === 0 || r.height === 0 || r.top >= h || r.bottom <= 0 || !shows(bar)) return;
      top = Math.min(top, r.top);
    });
    return {
      top: i.top + EDGE,
      right: Math.max(EDGE, i.right),
      bottom: EDGE + Math.max(i.bottom, h - top),
      left: Math.max(EDGE, i.left),
    };
  }
  const same = (a, b) => ["top", "right", "bottom", "left"].every((k) => Math.abs(a[k] - b[k]) < 0.5);

  // A popover capped by the frame scrolls inside itself and keeps its
  // scroll (overscroll contain, input.css). One that fits marks nothing: a
  // scroll container with contain swallows the wheel even with nothing to
  // scroll, and the page under a small popover would not move at all.
  function overflows(positioner) {
    const pop = positioner.querySelector(':scope > [data-slot="popover-content"]');
    if (pop) pop.toggleAttribute("data-overflows", pop.scrollHeight > pop.clientHeight + 1);
  }

  function stranded(anchor) {
    const r = anchor?.getBoundingClientRect?.();
    if (!r || (r.width === 0 && r.height === 0 && r.x === 0 && r.y === 0)) return false;
    return r.bottom < 0 || r.top > document.documentElement.clientHeight;
  }

  function wrap() {
    const ap = window.templ?.anchorPositioning;
    if (!ap || ap.useAnchorPositioning.__safeFrame) return !!ap;
    const inner = ap.useAnchorPositioning;
    const safe = (options) => {
      if (options.collisionPadding != null) return inner(options);
      let anchor = options.anchor;
      let used = frame();
      let current = null;
      let restart = 0;
      let stopped = false;
      let dismissed = false;
      const start = () =>
        inner({
          ...options,
          anchor,
          collisionPadding: used,
          onPosition(result, side) {
            options.onPosition?.(result, side);
            if (stopped) return;
            overflows(options.positioner);
            if (!dismissed && stranded(anchor)) {
              dismissed = true;
              const target = options.positioner.querySelector("[data-base-ui-focusable]") || options.positioner;
              target.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
              return;
            }
            const next = frame();
            if (same(next, used) || restart) return;
            restart = requestAnimationFrame(() => {
              restart = 0;
              if (stopped) return;
              used = frame();
              current.cleanup();
              current = start();
            });
          },
        });
      current = start();
      return {
        positioned: current.positioned,
        update: () => current.update(),
        setAnchor(next) {
          anchor = next;
          current.setAnchor(next);
        },
        cleanup() {
          stopped = true;
          cancelAnimationFrame(restart);
          current.cleanup();
        },
      };
    };
    safe.__safeFrame = true;
    ap.useAnchorPositioning = safe;
    return true;
  }

  // An open popup holds the page still at every input; the touch that closes
  // it moves nothing (style guide §5.9; the designer's ruling R5-lens-bottom-1,
  // 2026-12-14). The vendored useAnchoredPopupScrollLock locks a menu, a
  // select or a context menu opened by a mouse, but skips a touch open
  // unless the popup is nearly the screen's width, so on iOS a swipe beside
  // an open Sort menu scrolled the page 335 to 1,159 px and closed the menu
  // in the same gesture. The wrap below asks it for a mouse open's lock.
  // The popover has no lock of its own: on a coarse pointer it takes the
  // same lock while it is open (data-open on its popup); a fine pointer's
  // popover keeps closing as the page scrolls. A lock let go while a finger
  // is still down waits for the lift, so the rest of the swipe that closed
  // the popup does not scroll the page under it; nothing here listens other
  // than passively, so the long-press menu still consumes its own lift.
  let touching = 0;
  let waiting = [];
  // After the lift the lock stays 150 ms more: a swipe's fling runs on past
  // the lift, and a lock let go at the lift gave it 10 to 12 px of the page
  // (the guide's select, 3 of 3 in Chromium; none at 150 or 300).
  const LIFT_HOLD = 150;
  function flush() {
    const list = waiting;
    waiting = [];
    list.forEach((release) => release());
  }
  function lifted(e) {
    touching = e.touches.length;
    if (!touching && waiting.length) setTimeout(() => { if (!touching) flush(); }, LIFT_HOLD);
  }
  document.addEventListener(
    "touchstart",
    (e) => {
      // A gesture whose lift went unheard ends here: the next touch starts
      // on a page that is free.
      if (waiting.length && e.touches.length === 1) flush();
      touching = e.touches.length;
      // A touch's end goes to the node it began on, even once that node has
      // left the document (a menu's backdrop, removed as the swipe closed
      // the menu), where the document never hears it: hear it there too.
      const at = e.target;
      if (!at?.addEventListener) return;
      const end = (ev) => {
        at.removeEventListener("touchend", end);
        at.removeEventListener("touchcancel", end);
        if (!at.isConnected) lifted(ev);
      };
      at.addEventListener("touchend", end, { passive: true });
      at.addEventListener("touchcancel", end, { passive: true });
    },
    { capture: true, passive: true },
  );
  ["touchend", "touchcancel"].forEach((t) => document.addEventListener(t, lifted, { capture: true, passive: true }));
  function untilLift(release) {
    let done = false;
    return () => {
      if (done) return;
      done = true;
      if (touching) waiting.push(release);
      else release();
    };
  }
  function wrapLock() {
    const sl = window.templ?.scrollLock;
    if (!sl) return false;
    if (sl.anchoredPopup.__touchLocks) return true;
    const inner = sl.anchoredPopup;
    const locks = (enabled, touchOpen, positioner, reference) => untilLift(inner(enabled, false, positioner, reference));
    locks.__touchLocks = true;
    sl.anchoredPopup = locks;
    return true;
  }
  const coarse = window.matchMedia ? window.matchMedia("(pointer: coarse)") : null;
  const POPOVER = '[data-slot="popover-content"]';
  const popoverLocks = new Map();
  function popoverLock(popup) {
    if (popoverLocks.has(popup) || !coarse?.matches) return;
    const sl = window.templ?.scrollLock;
    if (!sl) return;
    const trigger = popup.id ? document.querySelector('[data-templ-controls="' + CSS.escape(popup.id) + '"]') : null;
    popoverLocks.set(popup, untilLift(sl.acquire(trigger || popup)));
  }
  function popoverLocksCheck() {
    popoverLocks.forEach((release, popup) => {
      if (popup.isConnected && popup.hasAttribute("data-open")) return;
      popoverLocks.delete(popup);
      release();
    });
  }
  function watchPopovers() {
    if (watchPopovers.on || !document.body || !window.MutationObserver) return;
    watchPopovers.on = true;
    // data-open alone, anywhere (a popover's portal moves it to <body>), and
    // <body>'s own children: a portal removed with its popup open (a poll's
    // redraw, a history restore) lets its lock go.
    new MutationObserver((records) => {
      records.forEach((r) => {
        if (r.type === "attributes" && r.target.matches?.(POPOVER) && r.target.hasAttribute("data-open")) popoverLock(r.target);
      });
      popoverLocksCheck();
    }).observe(document.body, { subtree: true, attributes: true, attributeFilter: ["data-open"] });
    new MutationObserver(popoverLocksCheck).observe(document.body, { childList: true });
  }

  // Menubar arrows land on a row (the designer's ruling R6-lens-input-4,
  // 2026-12-14; WAI-ARIA's menubar, which HIG Keyboard follows): ArrowRight
  // or ArrowLeft from an open menu opens the next one with the focus on its
  // container, so no row showed focused. Two frames after such a key, a
  // menubar menu holding the focus itself gives it to its first enabled row,
  // with a ring. A menu opened by a pointer is never touched.
  const MENUBAR_ROW = '[role^="menuitem"]:not([data-disabled]):not([aria-disabled="true"])';
  window.addEventListener(
    "keydown",
    (e) => {
      if (!e.isTrusted || e.defaultPrevented || (e.key !== "ArrowRight" && e.key !== "ArrowLeft")) return;
      if (!e.target?.closest?.('[data-slot="menubar-content"]')) return;
      requestAnimationFrame(() =>
        requestAnimationFrame(() => {
          const menu = document.activeElement;
          if (!menu?.matches?.('[data-slot="menubar-content"]')) return;
          menu.querySelector(MENUBAR_ROW)?.focus({ focusVisible: true });
        }),
      );
    },
    true,
  );

  // The component bundle loads after this script (deferred, in order): wrap
  // once it has, and at the first press in case anything came later.
  function lazily() {
    watchPopovers();
    const locked = wrapLock();
    if (wrap() && locked) ["pointerdown", "keydown", "contextmenu"].forEach((t) => document.removeEventListener(t, lazily, true));
  }
  ["pointerdown", "keydown", "contextmenu"].forEach((t) => document.addEventListener(t, lazily, true));
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", lazily);
  else lazily();
})();
