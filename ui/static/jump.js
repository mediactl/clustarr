/*
 * The A-Z bar's position thumb, its drag and its letter clicks (design
 * 2026-09-24, after Radarr's; one page since 2026-11-10, when the library
 * stopped paginating).
 *
 * The thumb is a thin mark along the strip whose place and length follow
 * the range of cards on screen over the whole grid -- not snapped to a
 * letter -- counting cards rather than pixels. The document's native
 * scrollbar hides while the bar is on the page.
 *
 * The thumb drags like a native scrollbar's: it follows the pointer from
 * where it was grabbed, and the grid follows the thumb -- the thumb's top
 * over the strip's height, times the cards, is the card to put under the
 * toolbar. The thumb is left where the pointer put it while it is held,
 * and returns to its measured place when let go.
 *
 * A letter scrolls to its first title's card, which its href names
 * (#<card id>; data-index is the card's place when the stream has since
 * replaced it), and puts that card's top 4 px under the toolbar every time:
 * after the instant scroll it re-reads the card on the next frame and
 * corrects by the difference, up to three passes (2026-12-08: the same
 * letter landed 2,600 px apart while off-screen cards had estimated
 * heights). A letter pressed while its card has not arrived yet (the grid
 * still filling) scrolls at once to the last card there is and waits,
 * marked data-pending, for library.js's clustarr:cards-placed; a wheel, a
 * touch drag, a scrolling key, the thumb or another letter cancels it, and
 * so does the end of the fill. The href is the fallback without JavaScript.
 *
 * Scrolling costs no script layout (2026-12-08: a querySelectorAll of every
 * card and a bisection of rect reads ran each frame): the card list is kept
 * and refreshed when library.js places cards or the grid's children change,
 * and the first row on screen is arithmetic over the first card's rect and
 * the row pitch, at most three rect reads a frame and no computed style.
 *
 * Under 64rem, where the bar is hidden, the same index is a handle on the
 * trailing edge (views.jumpHandle; owner, 2026-12-08, after the Plex app on
 * an iPhone; style guide §4.5.8). It rests where the page's scroll puts it,
 * shows while the page scrolls (data-shown) and fades after IDLE ms; held,
 * it drags like the thumb: it follows the finger from where it was
 * grabbed, and its place over its travel, times the rows the grid can
 * scroll through, is the row put under the navigation row -- the thumb's
 * mapping, counted in rows of cards (the tab's whole count, data-total,
 * so a drag while the grid fills never runs back: a row not placed yet
 * scrolls to the last one there and waits, as a letter does, marked
 * data-pending on the handle). The scroll is applied once a frame. While
 * held, the letter circle beside it shows the letter of the first title in
 * view (the bar's letters' indices, read once a page), and the handle's
 * aria-valuetext says it. The geometry (the track, the first card, the
 * last placed row for the pitch) is read in the same post-frame task as
 * the thumb's, three rects, and not again while the handle is held; a
 * drag frame reads one, its row's first card. Under 64rem a landing
 * measures from the track's top (under()), as a letter's does from the
 * chrome's foot. The handle is a Tab stop and a slider only on a grid long enough
 * to show it (reachable()).
 *
 * It binds to the window and the document once, so htmx swaps (a filter,
 * another tab) need nothing more.
 */
(function () {
  function rows() {
    // The page shown, never a tab library.js keeps (#page-keep).
    return document.querySelector('#page-body #library-rows');
  }
  function gridOf(r) {
    return r ? r.querySelector('[data-library-grid]') : null;
  }
  function bar() {
    return document.querySelector('#page-body [data-jump-bar]');
  }

  // The cards, kept: list for the grid it was read from, cols the cards in
  // its first row. dirty asks for a fresh read at the next use.
  var list = [];
  var listGrid = null;
  var cols = 1;
  var dirty = true;
  var watcher = null;
  function watch(g) {
    if (!window.MutationObserver) return;
    if (!watcher) {
      watcher = new MutationObserver(function () {
        dirty = true;
      });
    }
    watcher.disconnect();
    if (g) watcher.observe(g, { childList: true });
  }
  function cards() {
    var g = gridOf(rows());
    if (g !== listGrid) {
      listGrid = g;
      dirty = true;
      watch(g);
    }
    if (!dirty) return list;
    dirty = false;
    list = g ? Array.prototype.slice.call(g.children).filter(function (el) {
      return el.hasAttribute('data-ref');
    }) : [];
    cols = 0; // counted at the next measure
    return list;
  }
  // countCols is how many cards share the first row: read once a refresh,
  // never a frame.
  function countCols(all) {
    if (cols) return cols;
    if (all.length < 2) return (cols = 1);
    var top = all[0].getBoundingClientRect().top;
    var n = 1;
    while (n < all.length && n < 64 && Math.abs(all[n].getBoundingClientRect().top - top) < 1) n++;
    return (cols = n);
  }

  // wide is the bar's width; under it the handle is the index.
  var WIDE = window.matchMedia ? window.matchMedia('(min-width: 64rem)') : null;
  function wide() {
    return !WIDE || WIDE.matches;
  }

  // drag is the thumb's grab while it is held: the pointer that holds it
  // and how far below the thumb's top it took hold.
  var drag = null;
  var lastScrollbar = null;
  var lastThumb = '';

  // The document's native scrollbar hides while the bar is drawn, and is
  // back where a short grid has none.
  function syncScrollbar(b) {
    var want = b && !b.hasAttribute('data-short') ? 'hidden' : null;
    if (want !== lastScrollbar) {
      lastScrollbar = want;
      if (want) document.documentElement.setAttribute('data-scrollbar', want);
      else document.documentElement.removeAttribute('data-scrollbar');
    }
  }
  // A grid under three screens tall has no bar (2026-12-14,
  // R5-grids-other-6; style guide §4.5.8), the handle's own rule (measure's
  // g.long), counted in the tab's rows (data-total), so a grid still filling
  // keeps it: data-short hides it (input.css), out of the Tab order with it.
  function setShort(b, on) {
    if (b.hasAttribute('data-short') === on) return;
    if (on && b.contains(document.activeElement)) document.activeElement.blur();
    b.toggleAttribute('data-short', on);
    syncScrollbar(b);
  }
  function update() {
    var b = bar();
    syncScrollbar(b);
    if (!wide()) {
      updateHandle();
      return;
    }
    if (!b) return;
    var thumb = b.querySelector('[data-jump-thumb]');
    if (!thumb || drag) return;
    var all = cards();
    if (!all.length) {
      thumb.style.display = 'none';
      lastThumb = '';
      setShort(b, true);
      return;
    }
    // The thumb maps the whole tab, the rows still to come included (the
    // page is that tall from the first paint), so a slice moves it not.
    var total = totalCards(all.length);
    var n = countCols(all);
    // Three reads: the strip, the first card, the second row's first card.
    var r0 = all[0].getBoundingClientRect();
    var pitch = all.length > n ? all[n].getBoundingClientRect().top - r0.top : 0;
    var viewBottom = window.innerHeight;
    setShort(b, !(pitch > 0 && Math.ceil(totalCards(total) / n) * pitch > 3 * viewBottom));
    if (b.hasAttribute('data-short')) return;
    var box = b.getBoundingClientRect();
    var first = 0, last = total - 1;
    if (pitch > 0) {
      var rowsAll = Math.ceil(total / n);
      // The first row whose bottom is below the strip's top, the last whose
      // top is above the screen's foot.
      var rFirst = Math.max(0, Math.floor((box.top - r0.top - r0.height) / pitch) + 1);
      var rLast = Math.ceil((viewBottom - r0.top) / pitch) - 1;
      rFirst = Math.min(rFirst, rowsAll - 1);
      rLast = Math.max(rFirst, Math.min(rLast, rowsAll - 1));
      first = rFirst * n;
      last = Math.min(total - 1, (rLast + 1) * n - 1);
    }
    var height = box.height;
    var top = height * first / total;
    var len = Math.max(16, height * (last - first + 1) / total);
    if (top + len > height) top = Math.max(0, height - len);
    roveTo(b, first);
    var key = Math.round(top) + ':' + Math.round(len);
    if (key === lastThumb) return;
    lastThumb = key;
    thumb.style.display = '';
    placeThumb(thumb, top);
    thumb.style.height = len + 'px';
  }
  // placeThumb moves the thumb by a transform, never its top (2026-12-09,
  // the designer's round 3): a top that moves at every scroll is a layout
  // shift each time; a transform moves its paint alone.
  function placeThumb(thumb, top) {
    thumb.style.transform = 'translateY(' + Math.round(top * 100) / 100 + 'px)';
  }

  // The thumb is placed in a task posted right after a frame, when the
  // frame's layout is done and reading a rect costs nothing; inside
  // requestAnimationFrame each read laid out the cards the scroll had just
  // brought into view, ahead of the frame.
  var queued = false;
  function schedule() {
    if (queued) return;
    queued = true;
    window.requestAnimationFrame(function () {
      var ch = new MessageChannel();
      ch.port1.onmessage = function () {
        ch.port1.close();
        queued = false;
        update();
      };
      ch.port2.postMessage(null);
    });
  }

  // offset is how far under the chrome's foot a landed card's top sits.
  // Under 64rem the bar is display:none (its rect is 0) and the strip is
  // the handle's track (2026-12-08: landed against the bar, a release put
  // the row under the navigation row, a navigation row's height on).
  var OFFSET = 4;
  function under() {
    if (!wide()) {
      var h = handleParts();
      return h ? h.scrub.getBoundingClientRect().top : 0;
    }
    // The chrome's foot: the top bar, and the toolbar where it stands in
    // or under it (2026-12-13, R4-lens-input-4: since the toolbar moved
    // into the top bar's row, the bar's own top, 7.5rem, landed a letter's
    // card 68 px under the chrome). Two rects; the bar's top without them.
    var top = document.querySelector('#page-body [data-topbar]') || document.querySelector('[data-topbar]');
    var tb = document.querySelector('#page-body #library-page [data-toolbar]');
    var y = top ? top.getBoundingClientRect().bottom : 0;
    if (tb) {
      var r = tb.getBoundingClientRect();
      if (r.height && r.top <= y + 1 && r.bottom > y) y = r.bottom;
    }
    if (y > 0) return y;
    var b = bar();
    return b ? b.getBoundingClientRect().top : 0;
  }
  function scrollInstant(y) {
    window.scrollTo({ top: Math.max(0, y), left: 0, behavior: 'instant' });
  }
  // Scroll so el sits just under the top bar and the toolbar.
  function scrollToCard(el) {
    if (!el) return false;
    scrollInstant(el.getBoundingClientRect().top + window.scrollY - under() - OFFSET);
    return true;
  }

  // landing is the card a letter put under the toolbar, corrected on the
  // next frames until it sits there within a pixel (off-screen cards were
  // laid out at their estimate until the scroll rendered them).
  // Each check runs after a frame has painted: the cards the scroll
  // brought into view are rendered in that frame's layout, and only then
  // do the rows above the card take their real heights. It stops at two
  // checks in a row within a pixel, or after three corrections.
  var landing = null;
  function afterFrame(fn) {
    window.requestAnimationFrame(function () {
      var ch = new MessageChannel();
      ch.port1.onmessage = function () {
        ch.port1.close();
        fn();
      };
      ch.port2.postMessage(null);
    });
  }
  function land(el) {
    if (!scrollToCard(el)) return false;
    var token = (landing = { el: el, passes: 0, still: 0 });
    var step = function () {
      if (landing !== token || !el.isConnected) return;
      var delta = el.getBoundingClientRect().top - (under() + OFFSET);
      if (Math.abs(delta) <= 1) {
        if (++token.still >= 2) landing = null;
        else afterFrame(step);
        return;
      }
      token.still = 0;
      if (++token.passes > 3) {
        landing = null;
        return;
      }
      scrollInstant(window.scrollY + delta);
      afterFrame(step);
    };
    afterFrame(step);
    return true;
  }

  // pending is a letter whose card has not arrived: its link, the card's
  // id and its index.
  var pending = null;
  function cancelPending() {
    if (!pending) return;
    pending.a.removeAttribute('data-pending');
    pending = null;
  }
  function cancelAll() {
    cancelPending();
    landing = null;
  }
  function targetOf(id, index) {
    // The page shown's card, never the kept tab's copy (#page-keep).
    var el = id ? document.getElementById(id) : null;
    if (el && !el.closest('#page-body')) {
      var r = rows();
      el = r ? r.querySelector('#' + CSS.escape(id)) : null;
    }
    if (el) return el;
    var all = cards();
    return index >= 0 && index < all.length ? all[index] : null;
  }

  // The bar is one Tab stop (2026-12-13, R4-lens-input-4; views.jumpBar):
  // a roving tabindex, 0 on the letter at the scroll's place (the letter
  // the first card on screen files under), else the first, -1 on the rest.
  // It does not move while focus is in the bar: the arrows move it then.
  function letters(b) {
    return b ? b.querySelectorAll('[data-jump][data-index]') : [];
  }
  function rove(b, a) {
    if (!a || a.getAttribute('tabindex') === '0') return;
    var all = letters(b);
    for (var i = 0; i < all.length; i++) {
      if (all[i] !== a && all[i].getAttribute('tabindex') !== '-1') all[i].setAttribute('tabindex', '-1');
    }
    a.setAttribute('tabindex', '0');
  }
  function roveTo(b, index) {
    if (b.contains(document.activeElement)) return;
    var all = letters(b);
    var at = all.length ? all[0] : null;
    for (var i = 1; i < all.length; i++) {
      if (parseInt(all[i].getAttribute('data-index') || '0', 10) > index) break;
      at = all[i];
    }
    rove(b, at);
  }
  // The arrows move focus along the letters, Home and End to the first and
  // the last; Space jumps as Enter (the link's own click) does.
  document.addEventListener('keydown', function (e) {
    var a = e.target && e.target.closest ? e.target.closest('[data-jump-bar] [data-jump][data-index]') : null;
    if (!a || e.altKey || e.ctrlKey || e.metaKey) return;
    if (e.key === ' ') {
      e.preventDefault();
      if (!e.repeat) a.click();
      return;
    }
    var b = a.closest('[data-jump-bar]');
    var all = Array.prototype.slice.call(letters(b));
    var i = all.indexOf(a);
    var to = null;
    if (e.key === 'ArrowDown') to = all[i + 1];
    else if (e.key === 'ArrowUp') to = all[i - 1];
    else if (e.key === 'Home') to = all[0];
    else if (e.key === 'End') to = all[all.length - 1];
    else return;
    e.preventDefault();
    if (!to) return;
    rove(b, to);
    to.focus();
  });
  // After a keyboard jump, focus goes to the card the letter landed on, so
  // Tab goes on from there; the jump has scrolled already.
  function focusCard(el) {
    var link = el && el.querySelector('[data-card-link]');
    if (link) link.focus({ preventScroll: true });
  }

  // A letter click.
  document.addEventListener('click', function (e) {
    var a = e.target && e.target.closest ? e.target.closest('[data-jump-bar] [data-jump][data-index]') : null;
    if (!a || !rows()) return;
    e.preventDefault();
    cancelAll();
    // A click the keyboard made (Enter on the link, or Space above) has
    // no pointer press behind it.
    var byKey = e.detail === 0;
    rove(a.closest('[data-jump-bar]'), a);
    var id = (a.getAttribute('href') || '').replace(/^#/, '');
    var index = parseInt(a.getAttribute('data-index') || '0', 10);
    var el = targetOf(id, index);
    if (el) {
      land(el);
      if (byKey) focusCard(el);
      return;
    }
    // Not here yet: as far as the grid goes now, and the rest on arrival.
    var all = cards();
    if (all.length) scrollToCard(all[all.length - 1]);
    a.setAttribute('data-pending', '');
    pending = { a: a, id: id, index: index, byKey: byKey };
  });

  // library.js raises this on the grid after each slice of cards it puts
  // in place, and with detail.done when the grid is whole. A slice only
  // marks the cards stale and looks for a waiting letter's card: the bar is
  // placed again when the grid is whole, or when the page scrolls (a slice
  // read and wrote the thumb each time, R6-grids-video-2).
  document.addEventListener('clustarr:cards-placed', function (e) {
    dirty = true;
    var done = !!(e.detail && e.detail.done);
    if (pending && !pending.a.closest('#page-body')) cancelPending();
    if (pending) {
      var el = targetOf(pending.id, pending.index);
      if (el) {
        var byKey = pending.byKey;
        cancelPending();
        land(el);
        if (byKey) focusCard(el);
      } else if (done) {
        cancelPending();
      }
    }
    if (done) schedule();
  });

  // The reader's own scrolling cancels a letter that waits or still lands.
  var SCROLL_KEYS = { ArrowUp: 1, ArrowDown: 1, PageUp: 1, PageDown: 1, Home: 1, End: 1, ' ': 1 };
  window.addEventListener('wheel', cancelAll, { passive: true });
  window.addEventListener('touchmove', cancelAll, { passive: true });
  document.addEventListener('keydown', function (e) {
    if (SCROLL_KEYS[e.key]) cancelAll();
  });

  // The drag.
  function dragTo(y) {
    var b = bar();
    var thumb = b && b.querySelector('[data-jump-thumb]');
    if (!b || !thumb) return;
    var box = b.getBoundingClientRect();
    var len = thumb.getBoundingClientRect().height;
    var top = Math.min(Math.max(0, y - box.top - drag.grab), Math.max(0, box.height - len));
    placeThumb(thumb, top);
    var all = cards();
    if (!all.length || !box.height) return;
    scrollToCard(all[Math.min(all.length - 1, Math.max(0, Math.round(top / box.height * all.length)))]);
  }
  document.addEventListener('pointerdown', function (e) {
    var thumb = e.target && e.target.closest ? e.target.closest('[data-jump-bar] [data-jump-thumb]') : null;
    if (!thumb || (e.button && e.button !== 0)) return;
    e.preventDefault();
    cancelAll();
    drag = { id: e.pointerId, grab: e.clientY - thumb.getBoundingClientRect().top };
    thumb.setAttribute('data-dragging', '');
    try {
      thumb.setPointerCapture(e.pointerId);
    } catch (err) {
      // A pointer the browser is not tracking (a synthetic event) has
      // nothing to capture; the document listeners still follow it.
    }
  });
  document.addEventListener('pointermove', function (e) {
    if (drag && !drag.handle && e.pointerId === drag.id) dragTo(e.clientY);
  });
  function release(e) {
    if (!drag || drag.handle || e.pointerId !== drag.id) return;
    drag = null;
    var thumb = document.querySelector('#page-body [data-jump-thumb]');
    if (thumb) thumb.removeAttribute('data-dragging');
    lastThumb = '';
    schedule();
  }
  document.addEventListener('pointerup', release);
  document.addEventListener('pointercancel', release);

  // --- The handle (under 64rem) ---------------------------------------
  // hp are the handle's parts on the page shown; hl the letters, each
  // {l: letter, i: its first card's index}, in order; hg the geometry the
  // last post-frame task measured.
  var IDLE = 1500;
  var hp = null;
  var hl = [];
  var hg = null;
  function handleParts() {
    if (hp && hp.scrub.isConnected) return hp;
    hp = null;
    hg = null;
    var sc = document.querySelector('#page-body [data-jump-scrub]');
    if (!sc) return null;
    hp = {
      scrub: sc,
      knob: sc.querySelector('[data-jump-knob]'),
      handle: sc.querySelector('[data-jump-handle]'),
      circle: sc.querySelector('[data-jump-circle]'),
      top: -1,
      letter: null,
      now: -1,
      text: null,
      size: 0,
    };
    hl = [];
    var b = bar();
    var links = b ? b.querySelectorAll('[data-jump][data-index]') : [];
    for (var i = 0; i < links.length; i++) {
      hl.push({ l: links[i].getAttribute('data-jump'), i: parseInt(links[i].getAttribute('data-index') || '0', 10) });
    }
    return hp;
  }
  // letterAt is the letter the card at index files under: the last letter
  // whose first card is at or before it.
  function letterAt(index) {
    var out = hl.length ? hl[0].l : '';
    for (var i = 0; i < hl.length && hl[i].i <= index; i++) out = hl[i].l;
    return out;
  }
  function totalCards(placed) {
    var r = rows();
    var t = r ? parseInt(r.getAttribute('data-total') || '0', 10) : 0;
    return Math.max(t || 0, placed);
  }
  // measure reads the track, the first card and the last placed row's first
  // card: where the cards land (the track's top + OFFSET), the row pitch
  // over the whole placed grid (a skipped card's estimate differs from a
  // drawn one's by a hundredth of a pixel, 18 px over 400 rows), and the
  // scroll range of the whole tab, the rows still to come included.
  function measure(h, all) {
    var n = countCols(all);
    var placed = all.length;
    var box = h.scrub.getBoundingClientRect();
    var r0 = all[0].getBoundingClientRect();
    var placedRows = Math.ceil(placed / n);
    var pitch = r0.height;
    if (placedRows > 1) {
      pitch = (all[(placedRows - 1) * n].getBoundingClientRect().top - r0.top) / (placedRows - 1);
    }
    if (!(pitch > 0)) return null;
    if (ring < 0) ring = parseFloat(getComputedStyle(all[0]).paddingBottom) || 0;
    var total = totalCards(placed);
    var rowsAll = Math.ceil(total / n);
    var sy = window.scrollY;
    var maxDoc = Math.max(0, document.documentElement.scrollHeight - window.innerHeight);
    // While the grid fills, library.js holds the rows still to come in one
    // Skeleton after the last card (data-grid-pending): the page is the
    // whole tab's height already, and those rows are not added again.
    var last = all[placed - 1];
    var spacer = last && last.nextElementSibling;
    var reserved = !!(spacer && spacer.hasAttribute('data-grid-pending'));
    var g = {
      n: n,
      placed: placed,
      total: total,
      pitch: pitch,
      cardBottom: r0.height - ring,
      trackTop: box.top,
      travel: Math.max(0, box.height - (h.size || (h.size = h.handle.offsetHeight))),
      gridTop: r0.top + sy,
      maxDoc: maxDoc,
      yEnd: reserved ? maxDoc : maxDoc + Math.max(0, rowsAll - placedRows) * pitch,
      reserved: reserved,
    };
    g.y0 = Math.max(0, g.gridTop - g.trackTop - OFFSET);
    // A grid shorter than three screens is a swipe or two: no handle.
    g.long = rowsAll * pitch > 3 * window.innerHeight && g.yEnd > g.y0 && g.travel > 0;
    return g;
  }
  var ring = -1;
  // firstRowAt is the first row in view at scroll y: the first whose
  // content (the card less its focus ring's room) ends below the track's
  // top.
  function firstRowAt(y) {
    return Math.max(0, Math.floor((y + hg.trackTop - hg.gridTop - hg.cardBottom) / hg.pitch) + 1);
  }
  function placeKnob(h, top) {
    top = Math.round(top);
    if (top === h.top) return;
    h.top = top;
    h.knob.style.transform = 'translate3d(0,' + top + 'px,0)';
  }
  // say writes the handle's value and the circle's letter, only on change.
  function say(h, f, index) {
    var now = Math.round(f * 100);
    var letter = hl.length ? letterAt(index) : '';
    if (now !== h.now) {
      h.now = now;
      h.handle.setAttribute('aria-valuenow', String(now));
    }
    var text = letter || now + '%';
    if (text !== h.text) {
      h.text = text;
      h.handle.setAttribute('aria-valuetext', text);
    }
    if (h.circle && letter !== h.letter) {
      h.letter = letter;
      h.circle.textContent = letter;
    }
  }
  function updateHandle() {
    var h = handleParts();
    if (!h || !h.knob || !h.handle) return;
    // A held handle has its geometry from the grab; it is read again only
    // while its row waits for the fill (the grid grows under it).
    if (drag && drag.handle && !drag.waiting) return;
    var all = cards();
    hg = all.length ? measure(h, all) : null;
    reachable(h, !!(hg && hg.long));
    if (!hg || !hg.long) {
      hide(h, true);
      return;
    }
    if (drag) {
      // Cards arrived under a held handle that waits for its row: go on.
      if (drag.handle && drag.waiting) handleTo(handleY);
      return;
    }
    var sy = window.scrollY;
    var f = Math.min(1, Math.max(0, (sy - hg.y0) / (hg.yEnd - hg.y0)));
    placeKnob(h, f * hg.travel);
    say(h, f, firstRowAt(sy) * hg.n);
  }

  // reachable makes the handle a Tab stop and a slider in the accessibility
  // tree only on a grid long enough to have one: views.jumpHandle renders
  // it tabindex=-1 and aria-hidden (without the script, or on a short grid,
  // it is never shown, so it must not be found either; QA, 2026-12-08:
  // Books' invisible slider took a Tab).
  function reachable(h, on) {
    if (h.reachable === on) return;
    h.reachable = on;
    h.handle.setAttribute('tabindex', on ? '0' : '-1');
    if (on) {
      h.handle.removeAttribute('aria-hidden');
    } else {
      if (document.activeElement === h.handle) h.handle.blur();
      h.handle.setAttribute('aria-hidden', 'true');
    }
  }

  // Shown while the page scrolls, held or focused from the keyboard; it
  // fades IDLE ms after the last of them. While it fades
  // (data-fading, --dur-3) it still takes a grab: what can be seen can be
  // held, and a grab shows it again.
  var lastActive = 0;
  var idleTimer = 0;
  var fadeTimer = 0;
  function show(h) {
    lastActive = Date.now();
    if (fadeTimer) {
      window.clearTimeout(fadeTimer);
      fadeTimer = 0;
      h.scrub.removeAttribute('data-fading');
    }
    if (!h.scrub.hasAttribute('data-shown')) h.scrub.setAttribute('data-shown', '');
    if (!idleTimer) idleTimer = window.setTimeout(idle, IDLE);
  }
  function idle() {
    idleTimer = 0;
    var h = hp;
    if (!h || !h.scrub.isConnected) return;
    if (drag || document.activeElement === h.handle) return;
    var left = IDLE - (Date.now() - lastActive);
    if (left > 0) {
      idleTimer = window.setTimeout(idle, left);
      return;
    }
    hide(h, false);
  }
  function hide(h, now) {
    if (drag && !now) return;
    if (fadeTimer) {
      window.clearTimeout(fadeTimer);
      fadeTimer = 0;
    }
    if (now || !h.scrub.hasAttribute('data-shown')) {
      h.scrub.removeAttribute('data-fading');
      h.scrub.removeAttribute('data-shown');
      return;
    }
    // The fade ends at the knob's opacity transitionend (at 0, not a frame
    // before it), or, where no transition runs, at its length (--dur-3,
    // read once a fade, never a frame) and a little more.
    var ms = (parseFloat(getComputedStyle(h.knob).transitionDuration) || 0) * 1000;
    h.scrub.setAttribute('data-fading', '');
    h.scrub.removeAttribute('data-shown');
    fadeTimer = window.setTimeout(faded, ms + 150);
  }
  function faded() {
    if (fadeTimer) window.clearTimeout(fadeTimer);
    fadeTimer = 0;
    if (hp) hp.scrub.removeAttribute('data-fading');
  }
  document.addEventListener('transitionend', function (e) {
    if (fadeTimer && hp && e.target === hp.knob && e.propertyName === 'opacity' && !hp.scrub.hasAttribute('data-shown')) faded();
  });
  window.addEventListener('scroll', function () {
    if (wide()) return;
    var h = handleParts();
    if (h && hg && hg.long) show(h);
  }, { passive: true });

  // The handle's drag: the finger's last y, applied once a frame.
  var handleY = 0;
  var handleQueued = false;
  function handleFrame() {
    handleQueued = false;
    if (drag && drag.handle) handleTo(handleY);
  }
  function handleTo(clientY) {
    var h = hp;
    if (!h || !hg) return;
    var top = Math.min(Math.max(0, clientY - hg.trackTop - drag.grab), hg.travel);
    placeKnob(h, top);
    var f = hg.travel ? top / hg.travel : 0;
    var row = Math.round(f * (hg.yEnd - hg.y0) / hg.pitch);
    drag.waiting = scrollToRow(h, row, f).waiting;
  }
  // scrollToRow puts row under the navigation row, or the page's foot when
  // the row is past it; a row not placed yet scrolls to its place in the
  // held rows (or, with none held, as far as the grid goes) and waits for
  // it. It returns the row's first card's index.
  function scrollToRow(h, row, f) {
    var all = cards();
    var rowsAll = Math.ceil(hg.total / hg.n);
    row = Math.min(Math.max(0, row), rowsAll - 1);
    var index = row * hg.n;
    var waiting = index >= all.length;
    var first = row;
    var clamped = false;
    if (waiting) {
      // Into the held rows, where the row will land, when the Skeleton
      // holds them; else as far as the grid goes.
      scrollInstant(hg.reserved ? hg.gridTop + row * hg.pitch - hg.trackTop - OFFSET : hg.maxDoc);
      h.handle.setAttribute('data-pending', '');
    } else {
      // One rect, the row's own: an arithmetic place drifts a few pixels
      // over a few hundred rows (a drawn card and a skipped one's estimate
      // differ in the third decimal).
      var sy = window.scrollY;
      var top = all[index].getBoundingClientRect().top;
      var want = top + sy - hg.trackTop - OFFSET;
      scrollInstant(want);
      var now = window.scrollY;
      clamped = now < want - 1;
      if (clamped) {
        // At the page's foot: the first row whose content ends below the
        // track's top, counted up from this one where it now stands.
        var at = top - (now - sy);
        first = Math.max(0, row - (Math.ceil((at + hg.cardBottom - hg.trackTop) / hg.pitch) - 1));
      }
      h.handle.removeAttribute('data-pending');
    }
    say(h, f, first * hg.n);
    return { index: index, waiting: waiting, clamped: clamped };
  }
  document.addEventListener('pointerdown', function (e) {
    var el = e.target && e.target.closest ? e.target.closest('[data-jump-scrub] [data-jump-handle]') : null;
    if (!el || wide() || (e.button && e.button !== 0)) return;
    var h = handleParts();
    if (!h || h.handle !== el || !hg || !hg.long) return;
    e.preventDefault();
    cancelAll();
    drag = { id: e.pointerId, handle: true, grab: e.clientY - h.knob.getBoundingClientRect().top, waiting: false };
    handleY = e.clientY;
    h.scrub.setAttribute('data-dragging', '');
    show(h);
    try {
      el.setPointerCapture(e.pointerId);
    } catch (err) {
      // As the thumb's: a synthetic pointer has nothing to capture.
    }
  });
  document.addEventListener('pointermove', function (e) {
    if (!drag || !drag.handle || e.pointerId !== drag.id) return;
    handleY = e.clientY;
    drag.moved = true;
    if (!handleQueued) {
      handleQueued = true;
      window.requestAnimationFrame(handleFrame);
    }
  });
  function releaseHandle(e) {
    if (!drag || !drag.handle || e.pointerId !== drag.id) return;
    var h = hp;
    var moved = drag.moved;
    drag = null;
    handleQueued = false;
    if (!h || !h.scrub.isConnected) return;
    h.scrub.removeAttribute('data-dragging');
    show(h);
    // A press that never moved leaves the page where it was.
    if (!hg || !moved) return;
    // Settle where the finger left it: a placed row is landed (corrected
    // after paint); one still to come waits for the fill, as a letter does.
    var top = Math.max(0, h.top);
    var f = hg.travel ? top / hg.travel : 0;
    var at = scrollToRow(h, Math.round(f * (hg.yEnd - hg.y0) / hg.pitch), f);
    if (at.waiting) {
      pending = { a: h.handle, id: '', index: at.index };
    } else if (!at.clamped) {
      land(cards()[at.index]);
    }
    schedule();
  }
  document.addEventListener('pointerup', releaseHandle);
  document.addEventListener('pointercancel', releaseHandle);

  // The keyboard, where there is one: the arrows step a letter (a screen
  // without letters), Page Up and Down a screen, Home and End the ends.
  // A key held on the handle goes no further: the page's own key scrolling
  // and the letters' cancel stay out of it.
  document.addEventListener('keydown', function (e) {
    var h = hp;
    if (!h || e.target !== h.handle || !hg || !hg.long || drag) return;
    var cur = firstRowAt(window.scrollY);
    var screen = Math.max(1, Math.floor((window.innerHeight - hg.trackTop) / hg.pitch) - 1);
    var lastRow = Math.ceil((hg.yEnd - hg.y0) / hg.pitch);
    var row = null;
    var i;
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      if (hl.length) {
        // A letter's row is the first that starts at or after its first
        // card: there the first title in view is that letter's.
        if (e.key === 'ArrowDown') {
          for (i = 0; i < hl.length && row === null; i++) if (Math.ceil(hl[i].i / hg.n) > cur) row = Math.ceil(hl[i].i / hg.n);
          if (row === null) row = lastRow;
        } else {
          for (i = hl.length - 1; i >= 0 && row === null; i--) if (Math.ceil(hl[i].i / hg.n) < cur) row = Math.ceil(hl[i].i / hg.n);
          if (row === null) row = 0;
        }
      } else {
        row = cur + (e.key === 'ArrowDown' ? screen : -screen);
      }
    } else if (e.key === 'PageDown') row = cur + screen;
    else if (e.key === 'PageUp') row = cur - screen;
    else if (e.key === 'Home') row = 0;
    else if (e.key === 'End') row = lastRow;
    if (row === null) return;
    e.preventDefault();
    e.stopPropagation();
    cancelAll();
    row = Math.min(Math.max(0, row), lastRow);
    var f = lastRow ? row / lastRow : 0;
    var res = scrollToRow(h, row, f);
    if (res.waiting) pending = { a: h.handle, id: '', index: res.index };
    else if (!res.clamped) land(cards()[res.index]);
    show(h);
  }, true);
  document.addEventListener('focusin', function (e) {
    var h = hp;
    if (!h || e.target !== h.handle || !hg || !hg.long) return;
    var visible = false;
    try {
      visible = h.handle.matches(':focus-visible');
    } catch (err) {
      visible = true;
    }
    if (visible) show(h);
  });
  document.addEventListener('focusout', function (e) {
    var h = hp;
    if (h && e.target === h.handle) show(h);
  });

  // A new page, a resize or a stream frame: read the cards and the row
  // again, then place the thumb.
  function refresh() {
    dirty = true;
    lastThumb = '';
    ring = -1;
    if (hp) hp.size = 0;
    schedule();
  }
  window.addEventListener('scroll', schedule, { passive: true });
  window.addEventListener('resize', refresh);
  // A poster size or Show Details changes the grid's columns and rows with
  // no card added and no resize (library.js raises it on the grid): the
  // handle maps rows of the live column count, never the last one
  // (2026-12-13, R3-grids-other-2: a phone's sizes are 4, 3 and 2 columns).
  document.addEventListener('clustarr:grid-layout', refresh);
  document.addEventListener('htmx:afterSettle', function () {
    // A letter waits only on the page it was pressed on.
    if (pending && !pending.a.closest('#page-body')) cancelAll();
    refresh();
  });
  document.addEventListener('htmx:historyRestore', refresh);
  document.addEventListener('clustarr:navigation', cancelAll);
  document.addEventListener('htmx:sseMessage', refresh);
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', update);
  } else {
    update();
  }
})();
