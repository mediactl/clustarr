// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// The TV Guide's clock (the direct-tuners and ui design 2026-10-27 §5.6):
// the grid is placed from the guide's first instant (data-from) at 7.5 px a
// minute, server-side and timezone-free; here the browser scrolls it to now
// less 30 minutes, moves the now line every 15 seconds, dims past programmes,
// fills the live one's progress bar, and labels hours and days in its own
// zone ("Today", "Tomorrow", a weekday).
(function () {
  "use strict";

  var PX_PER_MINUTE = 7.5;

  var guide = function () {
    return document.querySelector("[data-guide]");
  };
  var pxAt = function (g, t) {
    return ((t - Date.parse(g.getAttribute("data-from"))) / 60000) * PX_PER_MINUTE;
  };

  var dayLabel = function (d) {
    var today = new Date();
    today.setHours(0, 0, 0, 0);
    var day = new Date(d.getTime());
    day.setHours(0, 0, 0, 0);
    var diff = Math.round((day - today) / 86400000);
    if (diff === 0) return "Today";
    if (diff === 1) return "Tomorrow";
    if (diff === -1) return "Yesterday";
    return d.toLocaleDateString([], { weekday: "short" });
  };

  // One formatter per shape, made once: toLocaleTimeString builds one per
  // call, and a guide holds nineteen thousand <time> elements.
  var hourFmt = new Intl.DateTimeFormat([], { hour: "numeric" });
  var timeFmt = new Intl.DateTimeFormat([], { hour: "numeric", minute: "2-digit" });

  // label fills the <time> elements not yet labelled (data-done): every
  // settle used to re-label all of them, about 4 s for one programme click.
  var label = function (root) {
    root.querySelectorAll('time[data-local="hour"]:not([data-done])').forEach(function (t) {
      t.setAttribute("data-done", "");
      var d = new Date(t.getAttribute("datetime"));
      if (isNaN(d)) return;
      var text = hourFmt.format(d);
      var first = t.closest("[data-window]");
      if (d.getHours() === 0 || (first && first.querySelector('time[data-local="hour"]') === t)) {
        text = dayLabel(d) + " " + text;
      }
      t.textContent = text;
    });
    root.querySelectorAll('time[data-local="time"]:not([data-done])').forEach(function (t) {
      t.setAttribute("data-done", "");
      var d = new Date(t.getAttribute("datetime"));
      if (!isNaN(d)) t.textContent = timeFmt.format(d);
    });
    // A programme's times are its own data-start and data-stop: two <time>
    // elements a programme were a fifth of its markup (R3-content-B2).
    root.querySelectorAll("[data-programme-time]:not([data-done])").forEach(function (el) {
      el.setAttribute("data-done", "");
      var p = el.closest("[data-programme]");
      if (!p) return;
      var a = new Date(p.getAttribute("data-start"));
      var z = new Date(p.getAttribute("data-stop"));
      if (!isNaN(a) && !isNaN(z)) el.textContent = timeFmt.format(a) + " \u2013 " + timeFmt.format(z);
    });
  };

  // line moves the now line; cells dims the programmes that are over and
  // fills the live ones' progress, a walk of every cell, so it runs once a
  // minute and when the guide itself gained cells, not every second.
  // Both take the guide they work on (the placer's, which may be the one a
  // swap is putting in beside the one it replaces), else the page's.
  var line = function (g) {
    g = g || guide();
    var el = g && g.querySelector("#guide-now");
    if (!g || !el) return;
    var x = pxAt(g, Date.now());
    el.style.left = x + "px";
    // The capsule is in the hours' strip, centred on the 2 px line.
    var tag = g.querySelector("#guide-now-label");
    if (tag) {
      tag.style.left = x + 1 + "px";
      var text = timeFmt.format(new Date());
      if (tag.textContent !== text) tag.textContent = text;
    }
  };
  var cells = function (root) {
    var g = root || guide();
    if (!g) return;
    var now = Date.now();
    g.querySelectorAll("[data-programme]").forEach(function (b) {
      var start = Date.parse(b.getAttribute("data-start"));
      var stop = Date.parse(b.getAttribute("data-stop"));
      if (stop <= now) {
        if (!b.hasAttribute("data-past")) b.setAttribute("data-past", "");
      } else if (b.hasAttribute("data-past")) {
        b.removeAttribute("data-past");
      }
      // The bar is made here for the programme airing, not sent with each.
      var live = start <= now && now < stop;
      var bar = b.querySelector(":scope > [data-progress]");
      if (!bar) {
        if (!live) return;
        bar = document.createElement("div");
        bar.setAttribute("data-progress", "");
        b.appendChild(bar);
      }
      var width = live ? ((now - start) / (stop - start)) * 100 + "%" : "0";
      if (bar.style.width !== width) bar.style.width = width;
    });
  };
  var tick = function () {
    line();
    cells();
  };

  // place opens the guide on now: the now line a fifth of the way into what
  // is on screen (at least 8rem, so its time clears the hour's label at the
  // edge), and never more than half an hour of the past before it (a fixed
  // half hour put the line at or past a phone's right edge, the guide
  // opening on what was over). force is the Now button's.
  var nowLeft = function (g, scroller) {
    var lead = Math.min(pxAt(g, Date.now()) - pxAt(g, Date.now() - 30 * 60000), Math.max(scroller.clientWidth * 0.2, 128));
    return Math.max(0, pxAt(g, Date.now()) - lead);
  };
  var place = function (force, g) {
    g = g || guide();
    var scroller = g && g.querySelector("#guide-scroll");
    if (!g || !scroller || (!force && scroller.hasAttribute("data-placed"))) return;
    var left = nowLeft(g, scroller);
    if (force && scroller.scrollTo) scroller.scrollTo({ left: left, behavior: "smooth" });
    else scroller.scrollLeft = left;
    // Where the guide was put on now, so a guide left there is not a
    // place to come back to: Back puts it on now again (noteLeft).
    scroller.__nowLeft = Math.round(Math.min(left, scroller.scrollWidth - scroller.clientWidth));
    scroller.setAttribute("data-placed", "");
  };
  document.addEventListener("click", function (e) {
    var now = e.target.closest && e.target.closest("[data-guide-jump-now]");
    if (now && now.getAttribute("aria-disabled") !== "true") place(true);
  });
  // The Now button is aria-disabled while #guide-body holds no guide (not
  // built, or a filter that left no channel: livetv_guide.templ guideNone);
  // the form, and the button, stay as the guide body is swapped under them.
  var nowState = function () {
    var b = document.querySelector("[data-guide-jump-now]");
    if (!b) return;
    if (guide()) b.removeAttribute("aria-disabled");
    else b.setAttribute("aria-disabled", "true");
  };
  // Clear Search (guideNone) empties the field and asks again at once, the
  // provider and group kept: a change on the field is the form's own
  // trigger (no 300 ms typing delay). A pointer screen keeps the focus in
  // the field the swap would otherwise drop with the button; a touch
  // screen raises no keyboard.
  document.addEventListener("click", function (e) {
    if (!(e.target.closest && e.target.closest("[data-guide-clear]"))) return;
    var q = document.getElementById("guide-q");
    if (!q) return;
    q.value = "";
    q.dispatchEvent(new Event("change", { bubbles: true }));
    if (window.matchMedia && window.matchMedia("(pointer: fine)").matches) q.focus({ preventScroll: true });
  });

  // A programme that began off screen shows its title from the guide's
  // leading edge by the theme alone (input.css, [data-programme-text]: a
  // sticky text block in a cell that clips without scrolling), final in the
  // first frame (R4-content-B3). A script that padded the straddling cell
  // a frame after each scroll moved its text 9 px sideways: CLS 0.09 on
  // arriving, 0.39 over a fling on a phone.
  var ROW_PX = 90;
  // The guide is tiles, one six-hour window by twenty channels
  // (livetv_guide.templ, the owner's crash report of 2026-12-01): a tile's
  // programmes are fetched as it nears the view -- with the tile before it
  // in its band, which holds what began in the window before and airs on
  // into the view -- and dropped once it is far away, so the page holds the
  // programmes around the view, never the guide's 8,949 (1.8 GB on a
  // phone). Which tiles is arithmetic on the two scrolls (the guide's own
  // sideways, the page's down): an IntersectionObserver sees one of them,
  // since the guide's scroller clips what its margins would reach.
  //
  // A tile not drawn shows the guide's placeholder (input.css), so a fast
  // scroll is never blank; the tiles on screen are fetched first, then the
  // ring around them, at most MAX_LOADS at once, and a tile that leaves
  // the ring while it loads is abandoned (2026-12-08: every tile near the
  // view was asked for at once, and the ones on screen waited behind the
  // rest for up to 6.8 s). Nothing is asked for while the guide is flung:
  // a tile on screen once both scrolls have rested IDLE_MS or it has been
  // on screen DWELL_MS, one near it once they have rested and it has been
  // near DWELL_MS, and none near it while one on screen is still to come,
  // so the server renders the screen's tiles alone (an abandoned request
  // is still rendered by the server, and the tiles where a fling stopped
  // waited 2 s behind them). A tile's programmes and data-loaded arrive in one
  // task, and unload drops data-loaded first: no frame without either.
  var WINDOW_PX = 6 * 60 * PX_PER_MINUTE;
  var BAND_PX = 20 * ROW_PX;
  var MAX_LOADS = 4;
  var IDLE_MS = 100;
  var DWELL_MS = 300;
  var lastScroll = 0;
  var loads = [];
  var queue = [];
  var wanted = {};
  var seen = {};
  var pumpTimer = 0;
  var grid = { canvas: null, at: {}, open: {} };
  var tileAt = function (canvas, k, b) {
    if (grid.canvas !== canvas) {
      loads.slice().forEach(abandon);
      grid = { canvas: canvas, at: {}, open: {} };
      canvas.querySelectorAll("[data-guide-tile]").forEach(function (t) {
        grid.at[t.getAttribute("data-k") + "," + t.getAttribute("data-b")] = t;
        grid.open[t.getAttribute("data-b")] = true;
      });
    }
    return grid.at[k + "," + b] || null;
  };
  // The page carries its first bands' tiles; a band below is a strip, one
  // placeholder across the band (livetv_guide.templ, R3-content-B2). A band
  // near the view is given its tiles, each a placeholder as the server
  // draws one, in the strip's place and task, so no frame is without
  // either; a far band none of whose tiles is loaded or loading is folded
  // back to its strip, so the canvas holds the tiles of a few bands.
  var WINDOWS = 28;
  var bandLen = function (canvas, b) {
    return Math.min(20, +canvas.getAttribute("data-rows") - b * 20);
  };
  var expand = function (canvas, strip) {
    var b = +strip.getAttribute("data-b");
    var q = canvas.getAttribute("data-tile-query") || "";
    var n = +canvas.getAttribute("data-windows") || WINDOWS;
    var frag = document.createDocumentFragment();
    for (var k = 0; k < n; k++) {
      var t = document.createElement("div");
      t.setAttribute("data-guide-tile", "");
      t.setAttribute("data-k", k);
      t.setAttribute("data-b", b);
      t.setAttribute("data-src", "/livetv/guide/tile?k=" + k + "&b=" + b + (q ? "&" + q : ""));
      t.className = "absolute";
      t.style.cssText = "left:" + k * WINDOW_PX + "px;top:" + b * BAND_PX + "px;width:" + WINDOW_PX + "px;height:" + bandLen(canvas, b) * ROW_PX + "px";
      grid.at[k + "," + b] = t;
      frag.appendChild(t);
    }
    grid.open[b] = true;
    strip.replaceWith(frag);
  };
  var fold = function (canvas, b) {
    var n = +canvas.getAttribute("data-windows") || WINDOWS;
    var first = grid.at["0," + b];
    if (!first) return;
    for (var k = 0; k < n; k++) {
      var t = grid.at[k + "," + b];
      if (t && (t.hasAttribute("data-loaded") || t.hasAttribute("data-loading"))) return;
    }
    var strip = document.createElement("div");
    strip.setAttribute("data-guide-strip", "");
    strip.setAttribute("data-b", b);
    strip.className = "absolute";
    strip.style.cssText = "left:0;top:" + b * BAND_PX + "px;width:100%;height:" + bandLen(canvas, b) * ROW_PX + "px";
    first.before(strip);
    for (var j = 0; j < n; j++) {
      var u = grid.at[j + "," + b];
      if (u) u.remove();
      delete grid.at[j + "," + b];
    }
    delete grid.open[b];
  };
  // A band's slot in the channel column (data-guide-band): its heads come
  // with the first of its tiles asked for (heads=1, in a <template> ahead
  // of the programmes), and go when the band is far, as its tiles do.
  var slotOf = function (b) {
    return document.querySelector('[data-guide-channels] > [data-guide-band="' + b + '"]');
  };
  var takeHeads = function (t) {
    var tpl = t.querySelector(":scope > template[data-guide-heads]");
    if (!tpl) return;
    var slot = slotOf(tpl.getAttribute("data-b"));
    if (slot && !slot.hasAttribute("data-loaded")) {
      slot.replaceChildren(tpl.content);
      slot.setAttribute("data-loaded", "");
      logoBands = "";
    }
    tpl.remove();
  };
  // An abandoned load keeps its slot until its request has ended, so no
  // more than MAX_LOADS are ever in flight.
  var abandon = function (job) {
    if (job.gone) return;
    job.gone = true;
    if (job.ctl) job.ctl.abort();
    job.t.removeAttribute("data-loading");
    if (job.slot) job.slot.removeAttribute("data-heads-loading");
  };
  var start = function (item) {
    var t = item.t;
    var job = { t: t, view: item.view, ctl: window.AbortController ? new AbortController() : null, gone: false, slot: null };
    var src = t.getAttribute("data-src");
    var slot = slotOf(t.getAttribute("data-b"));
    if (slot && !slot.hasAttribute("data-loaded") && !slot.hasAttribute("data-heads-loading")) {
      job.slot = slot;
      slot.setAttribute("data-heads-loading", "");
      src += "&heads=1";
    }
    loads.push(job);
    t.setAttribute("data-loading", "");
    fetch(src, { credentials: "same-origin", headers: { "HX-Request": "true" }, signal: job.ctl ? job.ctl.signal : undefined })
      .then(function (r) {
        if (!r.ok) throw new Error("tile " + r.status);
        return r.text();
      })
      .then(function (html) {
        if (job.gone || !t.isConnected) return;
        t.innerHTML = html;
        t.setAttribute("data-loaded", "");
        takeHeads(t);
        // The tile after it drew what airs on from this one (the page's
        // carry): this tile holds the same programmes whole.
        var next = grid.at[+t.getAttribute("data-k") + 1 + "," + t.getAttribute("data-b")];
        var carry = next && next.querySelector(":scope > [data-guide-carry]");
        if (carry) carry.remove();
        if (window.htmx) htmx.process(t);
        label(t);
        cells(t);
        queueTiles(!!job.slot);
      })
      .catch(function () {})
      .then(function () {
        var i = loads.indexOf(job);
        if (i >= 0) loads.splice(i, 1);
        if (!job.gone) t.removeAttribute("data-loading");
        if (job.slot) job.slot.removeAttribute("data-heads-loading");
        job.gone = true;
        pump();
      });
  };
  var pump = function () {
    var now = performance.now();
    var rest = IDLE_MS - (now - lastScroll);
    var onScreen = loads.some(function (j) {
      return j.view && !j.gone;
    }) || queue.some(function (q) {
      return q.view;
    });
    var due = function (q) {
      if (q.view) return Math.min(rest, DWELL_MS - (now - q.viewSince));
      return onScreen ? Infinity : Math.max(rest, DWELL_MS - (now - q.since));
    };
    var ready = queue.filter(function (q) {
      return due(q) <= 0 && !q.t.hasAttribute("data-loading") && !q.t.hasAttribute("data-loaded");
    });
    // A tile on screen never waits behind one off it.
    if (ready.length && ready[0].view && loads.length >= MAX_LOADS) {
      var off = loads.filter(function (j) {
        return !j.view && !j.gone;
      })[0];
      if (off) abandon(off);
    }
    while (loads.length < MAX_LOADS && ready.length) {
      var q = ready.shift();
      queue.splice(queue.indexOf(q), 1);
      start(q);
    }
    // The rest of the queue is asked for again once it has dwelt.
    clearTimeout(pumpTimer);
    var wait = Infinity;
    queue.forEach(function (q) {
      wait = Math.min(wait, due(q));
    });
    if (wait < Infinity) pumpTimer = setTimeout(pump, Math.max(16, wait));
  };
  var unload = function (t) {
    if (!t.hasAttribute("data-loaded")) return;
    t.removeAttribute("data-loaded");
    t.textContent = "";
  };
  var span = function (a0, a1, size, pad) {
    return [Math.floor((a0 - pad) / size), Math.floor((a1 + pad) / size)];
  };
  var within = function (v, r) {
    return v >= r[0] && v <= r[1];
  };
  var away = function (v, r) {
    return v < r[0] ? r[0] - v : v > r[1] ? v - r[1] : 0;
  };
  var logoBands = "";
  var tiles = function (force) {
    var scroller = document.getElementById("guide-scroll");
    var canvas = document.getElementById("guide-canvas");
    if (!scroller || !canvas) return;
    var top = canvas.getBoundingClientRect().top;
    var x0 = scroller.scrollLeft;
    var x1 = x0 + scroller.clientWidth;
    var y0 = -top;
    var y1 = window.innerHeight - top;
    var viewK = span(x0, x1, WINDOW_PX, 0);
    var viewB = span(y0, y1, BAND_PX, 0);
    var nearK = span(x0, x1, WINDOW_PX, WINDOW_PX / 3);
    nearK[0] -= 1;
    var nearB = span(y0, y1, BAND_PX, BAND_PX / 2);
    var farK = span(x0, x1, WINDOW_PX, WINDOW_PX * 1.5);
    farK[0] -= 1;
    var farB = span(y0, y1, BAND_PX, BAND_PX * 1.5);
    tileAt(canvas, 0, 0);
    canvas.querySelectorAll(":scope > [data-guide-strip]").forEach(function (s) {
      if (within(+s.getAttribute("data-b"), farB)) expand(canvas, s);
    });
    canvas.querySelectorAll("[data-guide-tile][data-loaded]").forEach(function (t) {
      if (!within(+t.getAttribute("data-k"), farK) || !within(+t.getAttribute("data-b"), farB)) unload(t);
    });
    loads.slice().forEach(function (j) {
      var k = +j.t.getAttribute("data-k");
      var b = +j.t.getAttribute("data-b");
      if (!within(k, nearK) || !within(b, nearB)) abandon(j);
      else j.view = within(k, viewK) && within(b, viewB);
    });
    Object.keys(grid.open).forEach(function (b) {
      if (!within(+b, farB)) fold(canvas, +b);
    });
    document.querySelectorAll("[data-guide-channels] > [data-guide-band][data-loaded]").forEach(function (slot) {
      if (within(+slot.getAttribute("data-guide-band"), farB)) return;
      slot.removeAttribute("data-loaded");
      slot.textContent = "";
    });
    var now = performance.now();
    var still = {};
    var shown = {};
    var next = [];
    for (var b = Math.max(0, nearB[0]); b <= nearB[1]; b++) {
      for (var k = Math.max(0, nearK[0]); k <= nearK[1]; k++) {
        var t = tileAt(canvas, k, b);
        if (!t || t.hasAttribute("data-loaded") || t.hasAttribute("data-loading")) continue;
        var view = within(k, viewK) && within(b, viewB);
        var key = k + "," + b;
        still[key] = wanted[key] || now;
        if (view) shown[key] = seen[key] || now;
        next.push({ t: t, view: view, since: still[key], viewSince: shown[key] || now, d: away(k, viewK) + away(b, viewB) + (view ? 0 : 1) });
      }
    }
    wanted = still;
    seen = shown;
    next.sort(function (a, c) {
      return a.d - c.d;
    });
    queue = next;
    pump();
    // The channel column's logos by band, as the tiles: a far band's
    // logos drop their source, and the decoded image with it; its tile
    // stands in until a near band's image is decoded again.
    var bands = nearB.join() + "/" + farB.join();
    if (bands === logoBands && !force) return;
    logoBands = bands;
    document.querySelectorAll("[data-guide-channels] img[data-logo-src]").forEach(function (img) {
      if (img.hasAttribute("data-logo-failed")) return;
      var b = +img.getAttribute("data-b");
      if (within(b, nearB)) reveal(img);
      else if (!within(b, farB) && img.hasAttribute("src")) {
        var tile = img.nextElementSibling;
        if (tile && tile.hasAttribute("data-logo-tile")) tile.hidden = false;
        img.hidden = true;
        img.removeAttribute("src");
      }
    });
  };
  // reveal gives a logo its source and shows it, in its tile's place, once
  // it is decoded: an image shown before then drew nothing.
  var reveal = function (img) {
    if (!img.hasAttribute("src")) img.setAttribute("src", img.getAttribute("data-logo-src"));
    if (!img.hidden || img.hasAttribute("data-decoding")) return;
    var src = img.getAttribute("src");
    var shown = function () {
      img.removeAttribute("data-decoding");
      if (img.getAttribute("src") !== src || img.hasAttribute("data-logo-failed")) return;
      if (!img.complete || img.naturalWidth === 0) return;
      img.hidden = false;
      var tile = img.nextElementSibling;
      if (tile && tile.hasAttribute("data-logo-tile")) tile.hidden = true;
    };
    img.setAttribute("data-decoding", "");
    if (img.decode) img.decode().then(shown, function () {
      img.removeAttribute("data-decoding");
    });
    else img.addEventListener("load", shown, { once: true });
  };

  var tilesQueued = false;
  var logosDue = false;
  var queueTiles = function (force) {
    if (force === true) logosDue = true;
    if (tilesQueued) return;
    tilesQueued = true;
    requestAnimationFrame(function () {
      tilesQueued = false;
      var f = logosDue;
      logosDue = false;
      tiles(f);
      fade();
    });
  };

  // The hours' strip follows the guide sideways in the scroll's own task:
  // its clip is scrolled (overflow hidden), so no layout and every hour's
  // label still sticks to the leading edge.
  var syncHours = function (g) {
    g = g || guide();
    var scroller = g && g.querySelector("#guide-scroll");
    var clip = g && g.querySelector("[data-guide-hours-clip]");
    if (scroller && clip && clip.scrollLeft !== scroller.scrollLeft) clip.scrollLeft = scroller.scrollLeft;
  };

  // A programme that began before the guide's leading edge shows its text
  // from that edge (the sticky block, input.css), so the block runs past
  // the cell's end by what is off screen, and its ellipsis with it: a long
  // title was cut through a glyph at the cell's clip (R4-content-B3
  // departure c). While a straddling cell's text runs past its end, the
  // cell fades out over its last 24 px ([data-overrun], input.css;
  // R5-carried-review-00e-10). Which cells straddle is arithmetic on the
  // scroll and each cell's own left and width; whether their text overruns
  // is the text's own width, read for those few cells only, all reads
  // before any write. Run by the placer and in each scroll's frame.
  var overrun = [];
  var range = document.createRange();
  var fade = function (g) {
    g = g || guide();
    var scroller = g && g.querySelector("#guide-scroll");
    var canvas = g && g.querySelector("#guide-canvas");
    var hits = [];
    if (scroller && canvas) {
      var x0 = scroller.scrollLeft;
      var k0 = Math.floor(x0 / WINDOW_PX);
      canvas.querySelectorAll(":scope > [data-guide-tile][data-loaded]").forEach(function (t) {
        var k = +t.getAttribute("data-k");
        // A programme belongs to the tile of the window it starts in: one
        // that straddles the edge began in this window or the two before.
        if (k > k0 || k < k0 - 2) return;
        t.querySelectorAll("[data-programme]").forEach(function (p) {
          var start = k * WINDOW_PX + (parseFloat(p.style.left) || 0);
          var end = start + (parseFloat(p.style.width) || 0);
          if (start < x0 && x0 < end) hits.push({ p: p, end: end });
        });
      });
      // The text starts 8 px in from the edge (its padding) and the cell
      // clips 1 px inside its end (its border).
      hits = hits.filter(function (h) {
        var p = h.p;
        var title = p.querySelector("[data-programme-title]");
        var head = title ? title.scrollWidth : 0;
        p.querySelectorAll("[data-guide-pill]").forEach(function (pill) {
          head += pill.offsetWidth + 4;
        });
        // The sub and time lines are blocks as wide as the cell: their own
        // width says nothing, their text's laid-out width does (a Range's box
        // is the whole run, ellipsised or not).
        var w = head;
        p.querySelectorAll("[data-programme-sub], [data-programme-time]").forEach(function (line) {
          range.selectNodeContents(line);
          w = Math.max(w, range.getBoundingClientRect().width);
        });
        return x0 + 8 + w > h.end - 1;
      });
    }
    var on = hits.map(function (h) {
      return h.p;
    });
    overrun.forEach(function (p) {
      if (on.indexOf(p) < 0) p.removeAttribute("data-overrun");
    });
    on.forEach(function (p) {
      if (!p.hasAttribute("data-overrun")) p.setAttribute("data-overrun", "");
    });
    overrun = on;
  };

  // Back to the guide puts it where it was left (R5-livetv-1). Its
  // scrollLeft is written into its history entry as it is scrolled
  // (guideScrollLeft), and taken away while the guide stands where it was
  // put on now, so a guide left on now comes back on now. htmx writes
  // {htmx: true} over the entry it leaves, and again over the one Back
  // lands on before restoring it; the wrapper below keeps the left through
  // both, as shell.js keeps pageScroll. A guide takes no snapshot
  // (#guide-body[hx-history=false]), so a Back always asks the server again
  // and the placer puts the left back on the page it answers.
  var memoWrite = false;
  var replaceState0 = history.replaceState;
  history.replaceState = function (state, title, url) {
    var st = history.state;
    if (!memoWrite && state && typeof state === "object" && !("guideScrollLeft" in state) && st && typeof st === "object" && typeof st.guideScrollLeft === "number" && samePage(url)) {
      state = Object.assign({}, state, { guideScrollLeft: st.guideScrollLeft });
    }
    return arguments.length > 2 ? replaceState0.call(history, state, title, url) : replaceState0.call(history, state, title);
  };
  function samePage(url) {
    if (url == null) return true;
    try {
      var u = new URL(url, location.href);
      return u.pathname === location.pathname && u.search === location.search;
    } catch (e) {
      return false;
    }
  }
  var noteLeft = function () {
    var g = guide();
    var scroller = g && g.querySelector("#guide-scroll");
    if (!scroller || !scroller.hasAttribute("data-placed")) return;
    var st = history.state && typeof history.state === "object" ? history.state : {};
    // A sheet's entry (modal.js) is not the guide's.
    if (st.modal) return;
    var left = Math.round(scroller.scrollLeft);
    var keep = typeof scroller.__nowLeft === "number" && Math.abs(left - scroller.__nowLeft) <= 2 ? null : left;
    var had = typeof st.guideScrollLeft === "number" ? st.guideScrollLeft : null;
    if (had === keep) return;
    var next = {};
    for (var k in st) if (k !== "guideScrollLeft") next[k] = st[k];
    if (keep !== null) next.guideScrollLeft = keep;
    memoWrite = true;
    try {
      history.replaceState(next, "");
    } catch (e) {
      /* a state the browser will not clone: the place is not kept */
    } finally {
      memoWrite = false;
    }
  };
  var noteTimer = 0;
  // A restore's left: the entry's, as Back found it (popstate's own state;
  // htmx writes the entry over before it restores), or a cold load's that
  // the browser's Back made (a reload is not a return: it opens on now).
  var restoreLeft = null;
  window.addEventListener("popstate", function (e) {
    restoreLeft = e.state && typeof e.state.guideScrollLeft === "number" ? e.state.guideScrollLeft : null;
  });
  (function () {
    var nav = performance.getEntriesByType && performance.getEntriesByType("navigation")[0];
    var st = history.state;
    if (nav && nav.type === "back_forward" && st && typeof st.guideScrollLeft === "number") restoreLeft = st.guideScrollLeft;
  })();

  // The placer (the designer's ruling R5-content-B5, 2026-12-14): a guide
  // is right from its first frame. It writes the hours and every programme
  // time in the viewer's zone and clock, places the now line and the
  // progress, scrolls the timeline to now (or to the place a Back returns
  // to), syncs the hours, fades the cells whose text overruns, and marks
  // the guide [data-guide-placed]: until then the theme draws its hours
  // and programmes hidden (input.css), so a paint before it shows the
  // panel, never a UTC time or the guide's first hour. It runs in the
  // swap's own task on a boosted arrival, a filter's swap and a history
  // restore: the inline script after the grid (livetv_guide.templ
  // guideBody), as htmx inserts it; and again, a no-op by then, at
  // htmx:afterSwap and htmx:historyRestore. On a cold load the inline call
  // finds no placer: this file is part of the page's one deferred script
  // (input.js, 2026-12-31), no longer a head script that blocks the parse,
  // and the guide is placed as this file runs (its last lines), once the
  // page is parsed.
  var placeGuide = function (root) {
    var g = root && root.matches && root.matches("[data-guide]") ? root : (root && root.querySelector ? root : document).querySelector("[data-guide]");
    nowState();
    // A guide placed once is kept by the clock, the tiles and the scroll.
    if (!g || !g.isConnected || g.hasAttribute("data-guide-placed")) return;
    var scroller = g.querySelector("#guide-scroll");
    if (!scroller) return;
    label(g);
    line(g);
    cells(g);
    if (!scroller.hasAttribute("data-placed")) {
      place(false, g);
      if (restoreLeft !== null) {
        scroller.scrollLeft = restoreLeft;
        restoreLeft = null;
      }
    }
    syncHours(g);
    fade(g);
    if (!g.hasAttribute("data-guide-placed")) g.setAttribute("data-guide-placed", "");
  };
  window.clustarr = window.clustarr || {};
  window.clustarr.guide = { place: placeGuide };

  // A programme's tap leaves the guide still (2026-12-08: opening one moved
  // the guide sideways by up to 483 px and the page by 72, the focus given
  // to the sheet and back to the cell scrolling it into view). The two
  // scrolls are noted at the press and put back if opening or closing the
  // sheet moved them; the hold ends 250 ms after the sheet closes (its
  // focus back on the cell), or at the reader's own next scroll.
  var hold = null;
  var note = function () {
    var scroller = document.getElementById("guide-scroll");
    if (!scroller) return null;
    return { left: scroller.scrollLeft, y: window.scrollY, until: 0, armed: false };
  };
  var arm = function (h) {
    if (!h) return;
    h.armed = true;
    h.until = performance.now() + 1500;
    hold = h;
    keep();
  };
  // A presented layer is a sheet or the pending frame that stands for one
  // (feedback.js's layer facts; R6-closeout-review-3): a cell's sheet that
  // takes over 150 ms keeps the hold through its frame. A sheet leaving
  // is not one (modal.js's leaving fact is the foot's alone).
  var dialogOpen = function () {
    var root = document.documentElement;
    return root.hasAttribute("data-with-dialog") || root.hasAttribute("data-with-pending-sheet");
  };
  var keep = function () {
    if (!hold || !hold.armed) return;
    if (!dialogOpen() && performance.now() > hold.until) {
      hold = null;
      return;
    }
    var scroller = document.getElementById("guide-scroll");
    if (scroller && Math.abs(scroller.scrollLeft - hold.left) >= 1) scroller.scrollLeft = hold.left;
    if (Math.abs(window.scrollY - hold.y) >= 1) window.scrollTo(window.scrollX, hold.y);
  };
  var pressed = null;
  document.addEventListener(
    "pointerdown",
    function (e) {
      var cell = e.target.closest && e.target.closest("#guide-scroll [data-programme]");
      pressed = cell ? note() : null;
      if (!cell && hold && !dialogOpen()) hold = null;
    },
    true,
  );
  // A drag that became a scroll is the reader's: no click follows it.
  document.addEventListener(
    "pointercancel",
    function () {
      pressed = null;
    },
    true,
  );
  document.addEventListener(
    "click",
    function (e) {
      if (!(e.target.closest && e.target.closest("#guide-scroll [data-programme]"))) return;
      arm(pressed || note());
      pressed = null;
    },
    true,
  );
  document.addEventListener(
    "keydown",
    function (e) {
      if ((e.key === "Enter" || e.key === " ") && e.target.closest && e.target.closest("#guide-scroll [data-programme]")) arm(note());
      else if (hold && !dialogOpen() && /^(Arrow|Page|Home|End| )/.test(e.key)) hold = null;
    },
    true,
  );
  document.addEventListener(
    "wheel",
    function () {
      if (hold && !dialogOpen()) hold = null;
    },
    { passive: true, capture: true },
  );
  // The sheet's close gives focus back to the cell: hold on a little past
  // it. The flags are the layout's (views/layout.templ, data-with-dialog)
  // and modal.js's (data-with-pending-sheet).
  new MutationObserver(function () {
    if (!hold) return;
    if (dialogOpen()) hold.until = Infinity;
    else {
      hold.until = performance.now() + 250;
      keep();
      requestAnimationFrame(keep);
    }
  }).observe(document.documentElement, { attributes: true, attributeFilter: ["data-with-dialog", "data-with-pending-sheet"] });
  document.addEventListener(
    "focusin",
    function (e) {
      if (hold && e.target.closest && e.target.closest("#guide-scroll [data-programme]")) {
        Promise.resolve().then(keep);
        requestAnimationFrame(keep);
      }
    },
    true,
  );

  // Capture: #guide-scroll's own scroll does not bubble to the document.
  document.addEventListener(
    "scroll",
    function (e) {
      if (hold) keep();
      lastScroll = performance.now();
      if (e.target && e.target.id === "guide-scroll") {
        syncHours();
        clearTimeout(noteTimer);
        noteTimer = setTimeout(noteLeft, 150);
      }
      queueTiles();
    },
    { passive: true, capture: true },
  );
  window.addEventListener("resize", function () {
    syncHours();
    queueTiles();
  });

  // The guide was placed as this file ran; this is the same call, a no-op
  // once placed, for a page still being parsed then.
  document.addEventListener("DOMContentLoaded", function () {
    placeGuide(document);
    restoreLeft = null;
    queueTiles(true);
  });
  // A swap that brought the guide in is placed in the swap's own task,
  // before the first paint, never at its settle. A swap that took the
  // guide away (a filter with no channel) leaves nothing here to place:
  // the Now button is disabled.
  document.addEventListener("htmx:afterSwap", function () {
    placeGuide(document);
  });
  // A navigation is not a return: only Back's restore puts a left back.
  document.addEventListener("htmx:beforeRequest", function () {
    restoreLeft = null;
  });
  // The page being left keeps where its guide was (its history entry).
  document.addEventListener("htmx:beforeHistoryUpdate", function () {
    clearTimeout(noteTimer);
    noteLeft();
  });
  // Back or Forward onto the guide: htmx asks the server (the guide takes
  // no snapshot) and swaps the page in with no swap or settle event.
  document.addEventListener("htmx:historyRestore", function () {
    placeGuide(document);
    restoreLeft = null;
    if (guide()) queueTiles(true);
  });
  // The whole document: a programme's dialog is moved to <body> before
  // htmx settles it (ui/assets/js/portals.js).
  document.addEventListener("htmx:afterSettle", function (e) {
    // Not the guide's page: nothing here to label, and every settle of a
    // long page (a page of Channels rows) walked it for nothing.
    if (!guide()) return;
    label(document);
    syncHours();
    var t = e.target;
    if (t && t.closest && t.closest("[data-guide]")) tick();
    if (hold) keep();
    queueTiles(!!(t && t.querySelector && t.querySelector("[data-guide-channels]")));
  });
  setInterval(line, 15000);
  setInterval(function () {
    cells();
  }, 60000);
  // A cold load: the page is parsed and its inline call found no placer.
  if (document.readyState !== "loading") placeGuide(document);
})();
