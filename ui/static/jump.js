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

  // drag is the thumb's grab while it is held: the pointer that holds it
  // and how far below the thumb's top it took hold.
  var drag = null;
  var lastScrollbar = null;
  var lastThumb = '';

  function update() {
    var b = bar();
    var want = b ? 'hidden' : null;
    if (want !== lastScrollbar) {
      lastScrollbar = want;
      if (want) document.documentElement.setAttribute('data-scrollbar', want);
      else document.documentElement.removeAttribute('data-scrollbar');
    }
    if (!b) return;
    var thumb = b.querySelector('[data-jump-thumb]');
    if (!thumb || drag) return;
    var all = cards();
    var total = all.length;
    if (!total) {
      thumb.style.display = 'none';
      lastThumb = '';
      return;
    }
    var n = countCols(all);
    // Three reads: the strip, the first card, the second row's first card.
    var box = b.getBoundingClientRect();
    var r0 = all[0].getBoundingClientRect();
    var pitch = total > n ? all[n].getBoundingClientRect().top - r0.top : 0;
    var viewBottom = window.innerHeight;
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
    var key = Math.round(top) + ':' + Math.round(len);
    if (key === lastThumb) return;
    lastThumb = key;
    thumb.style.display = '';
    thumb.style.top = top + 'px';
    thumb.style.height = len + 'px';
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

  // offset is how far under the strip's top a landed card's top sits.
  var OFFSET = 4;
  function under() {
    var b = bar();
    return b ? b.getBoundingClientRect().top : 0;
  }
  function scrollInstant(y) {
    window.scrollTo({ top: Math.max(0, y), left: 0, behavior: 'instant' });
  }
  // Scroll so el sits just under the top bar, the breadcrumb row and the
  // toolbar (where the A-Z bar begins).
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
    var el = id ? document.getElementById(id) : null;
    if (el && el.closest('#page-body')) return el;
    var all = cards();
    return index >= 0 && index < all.length ? all[index] : null;
  }

  // A letter click.
  document.addEventListener('click', function (e) {
    var a = e.target && e.target.closest ? e.target.closest('[data-jump-bar] [data-jump][data-index]') : null;
    if (!a || !rows()) return;
    e.preventDefault();
    cancelAll();
    var id = (a.getAttribute('href') || '').replace(/^#/, '');
    var index = parseInt(a.getAttribute('data-index') || '0', 10);
    var el = targetOf(id, index);
    if (el) {
      land(el);
      return;
    }
    // Not here yet: as far as the grid goes now, and the rest on arrival.
    var all = cards();
    if (all.length) scrollToCard(all[all.length - 1]);
    a.setAttribute('data-pending', '');
    pending = { a: a, id: id, index: index };
  });

  // library.js raises this on the grid after each slice of cards it puts
  // in place, and with detail.done when the grid is whole.
  document.addEventListener('clustarr:cards-placed', function (e) {
    dirty = true;
    if (pending && !pending.a.closest('#page-body')) cancelPending();
    if (pending) {
      var el = targetOf(pending.id, pending.index);
      if (el) {
        cancelPending();
        land(el);
      } else if (e.detail && e.detail.done) {
        cancelPending();
      }
    }
    schedule();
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
    thumb.style.top = top + 'px';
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
    if (drag && e.pointerId === drag.id) dragTo(e.clientY);
  });
  function release(e) {
    if (!drag || e.pointerId !== drag.id) return;
    drag = null;
    var thumb = document.querySelector('[data-jump-thumb]');
    if (thumb) thumb.removeAttribute('data-dragging');
    lastThumb = '';
    schedule();
  }
  document.addEventListener('pointerup', release);
  document.addEventListener('pointercancel', release);

  // A new page, a resize or a stream frame: read the cards and the row
  // again, then place the thumb.
  function refresh() {
    dirty = true;
    lastThumb = '';
    schedule();
  }
  window.addEventListener('scroll', schedule, { passive: true });
  window.addEventListener('resize', refresh);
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
