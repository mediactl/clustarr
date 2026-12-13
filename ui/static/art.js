// The SSE `art` event (artwork design §B.8 as amended 2026-10-07): swap every
// image of the changed key to the new digest's URL. htmx's SSE extension
// dispatches htmx:sseMessage for every message it listens for on an
// sse-connect element; the library grid and the item page listen for `art`
// through hx-trigger="sse:art".
document.addEventListener("htmx:sseMessage", (e) => {
  if (!e.detail || e.detail.type !== "art") return;
  let msg;
  try { msg = JSON.parse(e.detail.data); } catch { return; }
  if (!msg || typeof msg.key !== "string" || typeof msg.v !== "string") return;
  document.querySelectorAll(`img[data-art="${CSS.escape(msg.key)}"]`).forEach((img) => {
    img.src = `/art/${msg.key}?v=${encodeURIComponent(msg.v)}`;
  });
});

// Artwork placeholders (style guide §7.5): a slot whose image is on its way
// holds shadcn-templ's Skeleton under the image, from the first paint, with
// no script: still, at full strength. This marks the slot once its image
// has landed (data-art-loaded: the Skeleton is hidden and still, and
// art with an alpha channel shows the page through) or failed
// (data-art-failed: the image is hidden, so the browser's broken-image glyph
// and alt text are never drawn, and the slot's tile and glyph show). An image
// that is its own slot (the hero's art, a thumbnail) carries the mark itself;
// so does a title logo, which gives way to the title when it fails. It never
// hides an image that loads. load and error do not bubble, so one listener
// captures them on the document for every image, a card the grid's fill adds
// and a kept tab's (#page-keep is in the document) included. A slot whose
// image is complete but unmarked is swept: the images complete when this
// runs, the swapped part after every settle (a kept tab put back, a history
// restore), every slot a wait check passes, and any slot a morph strips of
// its mark (idiomorph syncs a card's attributes to the server's, which carry
// none; the image it keeps answers no second load). The swap above keeps its
// slot's mark until the new image answers.
//
// The pulse is for a wait someone sees: a second after the page last
// settled or scrolled, a slot on screen whose image has still not landed is
// marked data-art-wait, and only then does its Skeleton pulse (input.css),
// for at most 30 s. A title logo is marked on the same wait, and while it
// waits the title in type stands in its box (R3-item-video-6, 2026-12-09;
// input.css). An image that lands within the second never pulses, and
// a scroll through a library tab starts no pulse on the band of cards each
// step renders (QA, 2026-12-08: a pulse on every rendered card started
// 1,099 in a 12-step scroll of Movies and cost the scroll 57% more style).
// A card content-visibility skips is passed over unread
// (checkVisibility), so the check never renders the grid.
(() => {
  const WRAP = "[data-art-slot], [data-card-poster]";
  const SELF = "img[data-art-slot], [data-hero-banner] > img, [data-hero-art] > img, img[data-hero-logo]";
  const MARKS = ["data-art-loaded", "data-art-failed"];
  const UNMARKED =
    ":is([data-art-slot], [data-card-poster]):not(img, [data-art-loaded], [data-art-failed]) > img, " +
    ":is(img[data-art-slot], [data-hero-banner] > img, [data-hero-art] > img, img[data-hero-logo]):not([data-art-loaded], [data-art-failed])";
  const WAIT_AFTER = 1000;
  const slotOf = (img) => {
    if (img.matches(SELF)) return img;
    const slot = img.parentElement;
    return slot && slot.matches(WRAP) ? slot : null;
  };
  const set = (slot, ok) => {
    slot.toggleAttribute("data-art-loaded", ok);
    slot.toggleAttribute("data-art-failed", !ok);
  };
  // A failure is marked at once (the tile and glyph replace the broken
  // image). Landings are marked together, once the page is idle or within
  // half a second: under opaque art the still Skeleton is not seen, and a
  // mark per image cost a scroll through Movies a style pass per landing
  // (QA, 2026-12-08; 102 passes to the base's 62, +11% style).
  const landed = new Set();
  let flushing = 0;
  const flush = () => {
    flushing = 0;
    for (const img of landed) {
      const slot = slotOf(img);
      if (slot && img.complete && img.naturalWidth > 0) set(slot, true);
    }
    landed.clear();
  };
  const later = window.requestIdleCallback
    ? (f) => window.requestIdleCallback(f, { timeout: 500 })
    : (f) => setTimeout(f, 200);
  // A title logo is marked at once too: while it waits the title in type
  // stands in its place, and goes as soon as it lands (one image a page).
  const mark = (img, ok) => {
    const slot = slotOf(img);
    if (!slot) return;
    if (!ok || img.matches("[data-hero-logo]")) return set(slot, ok);
    landed.add(img);
    if (!flushing) flushing = later(flush);
  };
  const settled = (img) => {
    if (img.complete && img.getAttribute("src")) mark(img, img.naturalWidth > 0);
  };
  const sweep = (root) => {
    if (root && root.querySelectorAll) root.querySelectorAll(UNMARKED).forEach(settled);
  };
  const onScreen = (el) => {
    if (el.checkVisibility && !el.checkVisibility({ contentVisibilityAuto: true, visibilityProperty: true })) return false;
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.bottom > 0 && r.top < innerHeight && r.right > 0 && r.left < innerWidth;
  };
  let timer = 0;
  // A title logo's box is its size from the first frame (detail.templ), so
  // it is on screen as any slot is; the one a width does not draw (the
  // banner's on a wide hero, the wide one on a phone) is display: none.
  const check = () => {
    timer = 0;
    document.querySelectorAll(UNMARKED).forEach((img) => {
      if (img.complete && img.getAttribute("src")) return settled(img);
      const slot = slotOf(img);
      if (slot && !slot.hasAttribute("data-art-wait") && onScreen(slot)) {
        slot.setAttribute("data-art-wait", "");
      }
    });
  };
  const soon = () => {
    clearTimeout(timer);
    timer = setTimeout(check, WAIT_AFTER);
  };
  const on = (ok) => (e) => {
    if (e.target instanceof HTMLImageElement) mark(e.target, ok);
  };
  document.addEventListener("load", on(true), true);
  document.addEventListener("error", on(false), true);
  sweep(document);
  soon();
  document.addEventListener("htmx:afterSettle", (e) => {
    sweep((e.detail && e.detail.target) || document);
    soon();
  });
  document.addEventListener("htmx:historyRestore", () => {
    sweep(document);
    soon();
  });
  document.addEventListener("scroll", soon, { capture: true, passive: true });
  new MutationObserver((records) => {
    for (const r of records) {
      const slot = r.target;
      if (r.oldValue === null || MARKS.some((m) => slot.hasAttribute(m))) continue;
      const img = slot instanceof HTMLImageElement ? slot : slot.querySelector(":scope > img");
      if (img) settled(img);
    }
  }).observe(document.documentElement, { subtree: true, attributes: true, attributeFilter: MARKS, attributeOldValue: true });
})();
