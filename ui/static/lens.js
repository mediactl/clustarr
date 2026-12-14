// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
/*
 * The navigation's lens glides (owner, 2026-12-08: "make the navigation
 * buttons use proper liquid glass transitions for every media type"). The
 * sidebar's rows, the section strip (Movies · TV · ...), the tablet's
 * sections capsule and the phone's tab bar each light one item -- the one
 * whose page is shown (aria-current="page") -- on the lens. When a link is
 * pressed the lens leaves the lit item at once and glides to the pressed
 * one, in a group's segment change (--dur-3 on --ease-spring, style guide
 * §12), stretching a little along its path; it waits there until the page
 * arrives, and keeps gliding across the swap that brings it. A group the
 * press was not in, whose lit item the new page changes (the capsule when a
 * sidebar row leaves the library), glides once the page is in. Under
 * reduced motion the lens moves at the press without the glide.
 *
 * The lens in flight is a span the group is rendered with (views.lensGlide,
 * hidden; [data-lens-glide] in input.css, below its items) painted as the
 * lit item's lens was, while the lit item's own lens is held off. The span
 * is never added or removed here: adding any element to a page restyles
 * all of it (about 95 ms on Movies). Before any swap, a history snapshot or
 * the kept library tab takes the page (library.js), the span is hidden and
 * the hold let go, and after it they are put back on the group then in the
 * document, the glide's clock unchanged: a swap brings a new group, and
 * the page kept or snapshotted is never one in flight. The clock starts at
 * the first frame that shows the lens; the glide is a transform alone,
 * which the compositor runs on while the swap holds the main thread.
 */
(function () {
  "use strict";
  // The groups, by a key that names one across a swap (which brings a new
  // element). The sidebar's scrolling rows outlive a swap (their #app-nav
  // is swapped); the rest do not. Settings, at the sidebar's foot, is no
  // item of a group: the lens does not glide to or from it.
  var GROUPS = {
    sidebar: '#app-sidebar [data-slot="sidebar-content"]',
    strip: '[data-section-strip] > [data-slot="tabs-list"]',
    toptabs: "[data-toptabs]",
    tabbar: "[data-tabbar] > nav",
  };
  // ROOTS are where each group lives, by id: the shell's sidebar and tab
  // bar, and the page body for the strip and the tablet's sections (the
  // R5 ruling "the kept tab costs nothing", 2026-12-14). A group is looked
  // for under its root alone, never in the document: a kept library tab
  // (#page-keep, 22,000 nodes for Movies) holds a copy of the page body's
  // groups, and a document-wide query walked all of it at every press and
  // every swap. #page-body itself is never kept, only its children.
  var ROOTS = { sidebar: "app-sidebar", strip: "page-body", toptabs: "page-body", tabbar: "app-tabbar" };
  var SCOPED = {
    sidebar: '[data-slot="sidebar-content"]',
    strip: '[data-section-strip] > [data-slot="tabs-list"]',
    toptabs: "[data-toptabs]",
    tabbar: ":scope > nav",
  };
  var LIT = 'a[aria-current="page"]';
  // The stretch along the path, as a share of the distance and at most of
  // the lens's own length, and the squeeze across it, at the glide's middle.
  var STRETCH = 0.1;
  var MAX_STRETCH = 0.2;
  var SQUEEZE = 0.97;

  var reduce = window.matchMedia("(prefers-reduced-motion: reduce)");
  function token(name) {
    return getComputedStyle(document.documentElement).getPropertyValue(name).replace(/\s+/g, " ").trim();
  }
  // millis reads a time token, which the built stylesheet may write in
  // seconds (.28s).
  function millis(v) {
    var n = parseFloat(v);
    if (!isFinite(n)) return 0;
    return /ms$/.test(v) ? n : /s$/.test(v) ? n * 1000 : n;
  }
  var timing = null;
  function glideTiming() {
    if (!timing) {
      timing = { dur: millis(token("--dur-3")), ease: token("--ease-spring") || token("--ease-out") || "ease-out" };
      try {
        document.createElement("span").animate([{ opacity: 1 }, { opacity: 1 }], { duration: 1, easing: timing.ease }).cancel();
      } catch (e) {
        timing.ease = token("--ease-out") || "ease-out";
      }
    }
    return { dur: reduce.matches ? 0 : timing.dur, ease: timing.ease };
  }

  function shown(el) {
    return !el.closest("#page-keep") && el.getClientRects().length > 0;
  }
  function groupOf(key) {
    var root = document.getElementById(ROOTS[key]);
    if (!root) return null;
    var all = root.querySelectorAll(SCOPED[key]);
    for (var i = 0; i < all.length; i++) if (shown(all[i])) return all[i];
    return null;
  }
  function keyOf(el) {
    for (var key in GROUPS) {
      var g = el.closest(GROUPS[key]);
      if (g && shown(g)) return key;
    }
    return null;
  }
  function pathOf(a) {
    return a.pathname + a.search;
  }
  function itemFor(group, path) {
    var links = group.querySelectorAll("a[href]");
    for (var i = 0; i < links.length; i++) if (pathOf(links[i]) === path) return links[i];
    return null;
  }
  // box is el's border box in group's own coordinates: where a span of the
  // group's at left 0, top 0 must move to cover it, the group's scroll in.
  function box(el, group) {
    var r = el.getBoundingClientRect();
    var g = group.getBoundingClientRect();
    return {
      x: r.left - g.left - group.clientLeft + group.scrollLeft,
      y: r.top - g.top - group.clientTop + group.scrollTop,
      w: r.width,
      h: r.height,
    };
  }
  function lookOf(item) {
    var cs = getComputedStyle(item);
    return { bg: cs.backgroundColor, img: cs.backgroundImage, shadow: cs.boxShadow, radius: cs.borderRadius };
  }

  // frame is a box as a transform of a span the size of to: the glide is a
  // transform alone, which the compositor runs on while the page's own work
  // (the swap, the new page settling) holds the main thread.
  function frame(b, to) {
    return { transform: "translate(" + b.x + "px," + b.y + "px) scale(" + b.w / to.w + "," + b.h / to.h + ")" };
  }
  // frames run from a to b through a middle stretched along the path.
  function frames(a, b) {
    var ax = a.x + a.w / 2;
    var ay = a.y + a.h / 2;
    var dx = b.x + b.w / 2 - ax;
    var dy = b.y + b.h / 2 - ay;
    var w = (a.w + b.w) / 2;
    var h = (a.h + b.h) / 2;
    if (Math.abs(dx) >= Math.abs(dy)) {
      w += Math.min(Math.abs(dx) * STRETCH, w * MAX_STRETCH);
      h *= SQUEEZE;
    } else {
      h += Math.min(Math.abs(dy) * STRETCH, h * MAX_STRETCH);
      w *= SQUEEZE;
    }
    var mid = frame({ x: ax + dx / 2 - w / 2, y: ay + dy / 2 - h / 2, w: w, h: h }, b);
    mid.offset = 0.5;
    return [frame(a, b), mid, frame(b, b)];
  }

  // glides are the lenses in flight, by group key: from (a box), to (the
  // destination's path), look, t0 and timing, and shown once a frame has
  // drawn one; span, anim, group and held while they are in the document.
  var glides = {};
  // press is what a press found before its page: its link, and each shown
  // group's lit item (path, box, look), for the groups it was not in.
  var press = null;

  function hold(g, item) {
    var s = item.style;
    s.setProperty("transition", "none", "important");
    s.setProperty("background", "none", "important");
    s.setProperty("box-shadow", "none", "important");
    g.held = item;
  }
  function release(g) {
    var item = g.held;
    g.held = null;
    if (!item) return;
    item.style.removeProperty("background");
    item.style.removeProperty("box-shadow");
    // Its own lens back while transitions are still off, so it does not
    // fade in under the span leaving it.
    getComputedStyle(item).backgroundColor;
    item.style.removeProperty("transition");
    if (!item.getAttribute("style")) item.removeAttribute("style");
  }
  function takeOut(g) {
    if (g.anim) g.anim.cancel();
    if (g.span) {
      g.span.hidden = true;
      g.span.removeAttribute("style");
    }
    g.anim = g.span = g.group = null;
    release(g);
  }
  function end(key) {
    var g = glides[key];
    if (!g) return;
    takeOut(g);
    delete glides[key];
  }
  function takeOutAll() {
    for (var key in glides) takeOut(glides[key]);
  }

  // putBack puts each glide into the document as it is now, its clock
  // running on. final is a navigation's page come in: each lens then heads
  // for the item that page lit, and a group the press was not in glides if
  // its lit item changed.
  function putBack(final) {
    var now = performance.now();
    if (final && press) {
      var was = press.lit;
      press = null;
      for (var key in was) {
        if (glides[key]) continue;
        var group = groupOf(key);
        var lit = group && group.querySelector(LIT);
        if (!lit || pathOf(lit) === was[key].path || !itemFor(group, was[key].path)) continue;
        var t = glideTiming();
        glides[key] = { from: was[key].box, to: pathOf(lit), look: was[key].look, t0: now, dur: t.dur, ease: t.ease };
      }
    }
    for (var k in glides) place(k, final, now);
  }
  function place(key, final, now) {
    var g = glides[key];
    if (g.span && g.span.isConnected && !g.span.hidden) return;
    takeOut(g);
    var group = groupOf(key);
    var span = group && group.querySelector(":scope > [data-lens-glide]");
    if (!span) return end(key);
    var lit = group.querySelector(LIT);
    if (final) {
      if (!lit) return end(key);
      g.to = pathOf(lit);
    }
    var item = itemFor(group, g.to);
    if (!item) return end(key);
    // The clock runs from the first frame that shows the lens: a page
    // answered from navcache.js swaps in the press's own task, before any.
    if (!g.shown) g.t0 = now;
    var elapsed = now - g.t0;
    if (elapsed >= g.dur && item === lit) return end(key);
    span.style.backgroundColor = g.look.bg;
    span.style.backgroundImage = g.look.img;
    span.style.boxShadow = g.look.shadow;
    span.style.borderRadius = g.look.radius;
    var to = box(item, group);
    span.style.width = to.w + "px";
    span.style.height = to.h + "px";
    span.hidden = false;
    if (lit) hold(g, lit);
    var anim = span.animate(frames(g.from, to), { duration: g.dur, easing: g.ease, fill: "forwards" });
    anim.currentTime = Math.min(elapsed, g.dur);
    g.span = span;
    g.anim = anim;
    g.group = group;
    if (!g.shown) {
      requestAnimationFrame(function () {
        if (g.span === span) g.shown = true;
      });
    }
    anim.onfinish = function () {
      // Arrived: the page it lit is in, or the lens waits there for it.
      if (glides[key] === g && g.anim === anim && group.querySelector(LIT) === item) end(key);
    };
  }

  // A press of a boosted link (boost.js raises clustarr:navigate on it once
  // the click has gone through), caught on the way down: before htmx sends
  // the request, and before library.js puts a kept tab back in its stead.
  document.addEventListener(
    "clustarr:navigate",
    function (e) {
      var link = e.target;
      if (!link || !link.closest) return;
      var lit = {};
      for (var key in GROUPS) {
        var group = groupOf(key);
        var item = group && group.querySelector(LIT);
        if (!item) continue;
        var g = glides[key];
        if (g && g.span && g.group === group) {
          // A press while a lens is in flight: it leaves from where it is.
          lit[key] = { path: g.to, box: box(g.span, group), look: g.look };
        } else {
          lit[key] = { path: pathOf(item), box: box(item, group), look: lookOf(item) };
        }
      }
      press = { link: link, lit: lit };
      var pressed = keyOf(link);
      if (pressed && lit[pressed] && lit[pressed].path !== pathOf(link)) {
        end(pressed);
        var t = glideTiming();
        var from = lit[pressed];
        glides[pressed] = { from: from.box, to: pathOf(link), look: from.look, t0: performance.now(), dur: t.dur, ease: t.ease };
        delete lit[pressed];
        // Once htmx has sent the request, or put the kept tab back.
        queueMicrotask(function () {
          putBack(false);
        });
      }
    },
    true,
  );

  function isNav(e) {
    var d = e.detail;
    return !!(d && d.target && d.target.id === "page-body");
  }
  // finalSwap is whether a page-body swap brings a navigation's page: a
  // boosted link's, or the pressed link's kept tab (library.js).
  function finalSwap(e) {
    var rc = e.detail && e.detail.requestConfig;
    return !!(rc && (rc.boosted || (press && rc.elt === press.link)));
  }
  // Out before a swap (library.js keeps a tab's page at its own
  // htmx:beforeSwap, after this one) and back after it.
  document.addEventListener("htmx:beforeSwap", function (e) {
    if (isNav(e)) takeOutAll();
  });
  document.addEventListener("htmx:afterSwap", function (e) {
    if (isNav(e)) putBack(finalSwap(e));
  });
  // A kept tab put back (library.js) raises only htmx:afterSettle.
  document.addEventListener("htmx:afterSettle", function (e) {
    if (isNav(e)) putBack(finalSwap(e));
  });
  document.addEventListener("htmx:beforeHistorySave", function () {
    takeOutAll();
    queueMicrotask(function () {
      putBack(false);
    });
  });
  // A navigation that failed leaves the lens where it was. One a later
  // press replaced (boost.js aborts it, or drops its answer) is no failure:
  // the lens is gliding to that press, never back (the last press wins).
  function forget() {
    press = null;
    for (var key in glides) end(key);
  }
  function superseded(e) {
    var c = window.clustarr;
    return !!(c && c.navSuperseded && c.navSuperseded(e.detail));
  }
  document.addEventListener("htmx:afterRequest", function (e) {
    if (isNav(e) && !(e.detail && e.detail.successful) && !superseded(e)) forget();
  });
  document.addEventListener("htmx:historyRestore", forget);
})();
