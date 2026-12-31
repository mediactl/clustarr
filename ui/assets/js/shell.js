// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
/*
 * The shell's memory (2026-11-17). The server renders the sidebar as the
 * reader left it from two cookies (ui/shellstate.go), so nothing flashes at
 * a load or at an out-of-band swap of the menu; this keeps them written.
 *
 *  - sidebar_state is the sidebar component's own cookie (collapsed to its
 *    icon rail or not). The component writes it for seven days; it is
 *    rewritten here for a year whenever it exists or the reader toggles.
 *  - nav_closed lists the sidebar groups the reader closed, "."-separated.
 *
 * And a pushed page starts at its top with the keyboard's focus on the page
 * body, where a full navigation would have left both; and the sidebar takes
 * the state a fresh load gets whenever the window's width crosses a shell's.
 */
(function () {
  var YEAR = 60 * 60 * 24 * 365;

  function cookie(name) {
    var m = document.cookie.match(new RegExp("(?:^|; )" + name + "=([^;]*)"));
    return m ? m[1] : null;
  }
  function setCookie(name, value) {
    document.cookie = name + "=" + value + "; path=/; max-age=" + YEAR + "; SameSite=Lax";
  }

  function keepSidebar() {
    var v = cookie("sidebar_state");
    if (v !== null) setCookie("sidebar_state", v);
  }
  keepSidebar();
  document.addEventListener("click", function (e) {
    if (e.target.closest && e.target.closest("[data-templ-sidebar-trigger], [data-slot='sidebar-rail']")) setTimeout(keepSidebar, 0);
  });
  document.addEventListener("keydown", function (e) {
    if ((e.ctrlKey || e.metaKey) && e.key === "b") setTimeout(keepSidebar, 0);
  });

  // The event precedes the change, so the group that fired is taken from
  // the event and the others from their attributes.
  document.addEventListener("collapsible-open-change", function (e) {
    var group = e.target.closest ? e.target.closest("[data-nav-group]") : null;
    if (!group || !e.detail) return;
    var closed = [];
    document.querySelectorAll("[data-nav-group]").forEach(function (g) {
      var key = g.getAttribute("data-nav-group");
      var isClosed = g === group ? e.detail.open === false : g.hasAttribute("data-closed");
      if (isClosed && closed.indexOf(key) < 0) closed.push(key);
    });
    setCookie("nav_closed", closed.join("."));
  });

  // A push starts at the top (the designer, R1-content-B1, 2026-12-08: a
  // card, a Back capsule or a tab opened its page at the old page's scroll,
  // clamped; a cold load opens at 0). A #page-body swap that pushed a URL
  // (htmx pushes before it swaps) is at scrollY 0 before its first frame,
  // with the keyboard's focus on the page body. A swap that pushes nothing
  // (a filter, a pager, a poll, #page-refresh) keeps its scroll; a history
  // restore and library.js's kept tab keep their own and raise no swap. The
  // browser restores no scroll of its own over these.
  if ("scrollRestoration" in history) history.scrollRestoration = "manual";
  var pushed = false;
  document.addEventListener("htmx:pushedIntoHistory", function () {
    pushed = true;
    // The swap follows the push in the same task.
    queueMicrotask(function () {
      pushed = false;
    });
  });
  document.addEventListener("htmx:afterSwap", function (e) {
    var d = e.detail;
    if (!pushed || !d || !d.target || d.target.id !== "page-body") return;
    pushed = false;
    window.scrollTo({ top: 0, left: 0, behavior: "instant" });
    var body = document.getElementById("page-body");
    if (body) body.focus({ preventScroll: true });
  });

  // One owner of Back's scroll (the designer, R5-content-B1, 2026-12-14). A
  // history entry's scroll is the entry's own, not its URL's: htmx kept it
  // by URL, so an Activity tab whose ?tab= came by replaceState came back at
  // 0, and it read it at its snapshot, after the press had moved the page,
  // and applied it a timeout after the restored page's first frame (painted
  // at 0). It is written into history.state (pageScroll, merged as
  // library.js's noteScroll does) at the press that leaves the page -- a
  // pointerdown, click or Enter on a link or a form in #page-body, else the
  // request that will push -- and htmx's own {htmx: true} over the entry
  // keeps it (replaceState below). On a Back or Forward htmx restores, from
  // its cache or the server's answer, it is applied before the first frame
  // that shows the page, then again on each frame while the page is too
  // short to hold it, until it holds, 1,500 ms pass or the reader scrolls.
  // A library tab put back is library.js's (libraryScroll), never this.
  function entryState() {
    var s = history.state;
    return s && typeof s === "object" ? s : null;
  }
  function samePage(url) {
    if (url == null) return true;
    try {
      var u = new URL(url, location.href);
      return u.pathname === location.pathname && u.search === location.search;
    } catch (e) {
      return false;
    }
  }
  var replaceState0 = history.replaceState;
  history.replaceState = function (state, title, url) {
    var st = entryState();
    if (state && typeof state === "object" && state.htmx === true && !("pageScroll" in state) && st && typeof st.pageScroll === "number" && samePage(url)) {
      state = Object.assign({}, state, { pageScroll: st.pageScroll });
    }
    return replaceState0.call(history, state, title, url);
  };
  function notePageScroll() {
    var st = entryState();
    // A sheet's entry (modal.js) is not the page's.
    if (st && st.modal) return;
    var y = Math.round(window.scrollY);
    if (st && st.pageScroll === y) return;
    var next = {};
    for (var k in st) next[k] = st[k];
    next.pageScroll = y;
    try {
      history.replaceState(next, "");
    } catch (e) {
      /* a state the browser will not clone: the scroll is not kept */
    }
  }
  var pressAt = 0;
  function pressLeaves(e) {
    var t = e.target && e.target.closest ? e.target : null;
    var body = t && document.getElementById("page-body");
    if (!body || !body.contains(t) || !t.closest("a[href], form")) return false;
    pressAt = performance.now();
    notePageScroll();
    return true;
  }
  document.addEventListener("pointerdown", pressLeaves, true);
  // A press that became a scroll (a finger moving off a link) wrote early:
  // the next press, or the request, writes again.
  document.addEventListener("pointercancel", function () {
    pressAt = 0;
  }, true);
  document.addEventListener("click", function (e) {
    if (performance.now() - pressAt > 1000) pressLeaves(e);
  }, true);
  document.addEventListener("keydown", function (e) {
    if (e.key === "Enter") pressLeaves(e);
  }, true);
  document.addEventListener("htmx:beforeRequest", function (e) {
    if (e.defaultPrevented || !isNavigation(e.detail) || performance.now() - pressAt < 1000) return;
    notePageScroll();
  });
  var scrollHold = null;
  function holdScroll(y) {
    var h = (scrollHold = { y: y, at: performance.now(), late: false });
    function put() {
      if (Math.abs(window.scrollY - y) >= 1) window.scrollTo({ top: y, left: 0, behavior: "instant" });
    }
    put();
    // htmx scrolls a page from its cache to the place its URL was saved at,
    // in a timeout set before this; this one runs after it.
    setTimeout(function () {
      if (scrollHold !== h) return;
      h.late = true;
      put();
    }, 0);
    requestAnimationFrame(function frame() {
      if (scrollHold !== h) return;
      put();
      var tall = document.scrollingElement.scrollHeight >= y + window.innerHeight;
      if ((h.late && tall && Math.abs(window.scrollY - y) < 1) || performance.now() - h.at > 1500) {
        scrollHold = null;
        return;
      }
      requestAnimationFrame(frame);
    });
  }
  function dropHold() {
    scrollHold = null;
  }
  ["wheel", "touchstart", "keydown"].forEach(function (name) {
    window.addEventListener(name, dropHold, { passive: true, capture: true });
  });
  // A press on the window's scrollbar lands on <html>.
  window.addEventListener("pointerdown", function (e) {
    if (e.target === document.documentElement) dropHold();
  }, { passive: true, capture: true });
  document.addEventListener("htmx:historyRestore", function () {
    var st = entryState();
    if (!st || typeof st.pageScroll !== "number") return;
    if (typeof st.libraryScroll === "number" && document.querySelector("#page-body #library-page")) return;
    holdScroll(st.pageScroll);
  });

  // The installed app's resume point (layout.templ's appResume): this page
  // and its scroll, saved when it is left or has lived 10 s; and the scroll
  // a resume brought it back to.
  if (navigator.standalone === true || matchMedia("(display-mode: standalone)").matches) {
    var saveResume = function () {
      try {
        localStorage.setItem(
          "clustarr:resume",
          JSON.stringify({ url: location.pathname + location.search + location.hash, y: Math.round(window.scrollY), at: Date.now() }),
        );
      } catch (e) {}
    };
    setTimeout(saveResume, 10000);
    window.addEventListener("pagehide", saveResume);
    document.addEventListener("visibilitychange", function () {
      if (document.visibilityState === "hidden") saveResume();
    });
    try {
      var resumeY = sessionStorage.getItem("clustarr:resume-y");
      if (resumeY !== null) {
        sessionStorage.removeItem("clustarr:resume-y");
        window.addEventListener("load", function () {
          window.scrollTo(0, +resumeY);
        });
      }
    } catch (e) {}
  }

  // The Liquid Glass shell (2026-11-28). html[data-scrolled] fades the
  // scroll-edge layer in under the toolbar once the page has moved;
  // html[data-title-collapsed] shows the page's name in the toolbar once its
  // large title (the page's first h1) has scrolled under the bar.
  var root = document.documentElement;
  function onScroll() {
    root.toggleAttribute("data-scrolled", window.scrollY > 4);
  }
  window.addEventListener("scroll", onScroll, { passive: true });
  onScroll();
  var titleObserver = null;
  // watchTitle reads the page's large title where it stands now, in this
  // task, and then follows it. A page put back by Back (htmx's history, a
  // kept library tab) kept the last page's state until the observer's first
  // report, and an observer left on the last page's title, out of the
  // document, reported it scrolled away: Add restored at 0 showed its name
  // twice (R3-add-flow-1, 2026-12-09).
  function watchTitle() {
    if (titleObserver) titleObserver.disconnect();
    titleObserver = null;
    var h = document.querySelector("#page-body [data-shell-page] h1");
    if (!h || !("IntersectionObserver" in window)) {
      root.removeAttribute("data-title-collapsed");
      return;
    }
    var bar = document.querySelector("#page-body [data-topbar]") || document.querySelector("[data-topbar]");
    var top = bar ? bar.getBoundingClientRect().height : 52;
    // As the observer below reads it: out of the band under the bar, and
    // above it.
    root.toggleAttribute("data-title-collapsed", h.getBoundingClientRect().bottom < top);
    titleObserver = new IntersectionObserver(
      function (entries) {
        var e = entries[0];
        root.toggleAttribute("data-title-collapsed", !e.isIntersecting && e.boundingClientRect.top < top);
      },
      { rootMargin: "-" + top + "px 0px 0px 0px" },
    );
    titleObserver.observe(h);
  }

  // A hero's actions give way as their row slides under the chrome (the
  // designer, 2026-12-01: its gold capsule and circles glowed through the
  // bar, glass under glass): html's --chrome-top, measured, is where the
  // row's top edge crosses into the bar; it fades out there and back on the
  // way down (input.css, [data-under-chrome]).
  var heroObserver = null;
  function chromeTop() {
    var probe = document.createElement("div");
    probe.style.cssText = "position:fixed;top:0;height:var(--chrome-top);visibility:hidden;pointer-events:none";
    document.body.appendChild(probe);
    var h = probe.getBoundingClientRect().height;
    probe.remove();
    return h || 52;
  }
  function watchHeroActions() {
    if (heroObserver) heroObserver.disconnect();
    var row = document.querySelector("#page-body [data-hero] [data-action-bar]");
    if (!row || !("IntersectionObserver" in window)) return;
    var top = chromeTop();
    heroObserver = new IntersectionObserver(
      function (entries) {
        var e = entries[0];
        row.toggleAttribute("data-under-chrome", e.intersectionRatio < 1 && e.boundingClientRect.top < top);
      },
      { rootMargin: "-" + top + "px 0px 0px 0px", threshold: [1] },
    );
    heroObserver.observe(row);
  }
  var resizeQueued = false;
  window.addEventListener("resize", function () {
    if (resizeQueued) return;
    resizeQueued = true;
    requestAnimationFrame(function () {
      resizeQueued = false;
      watchHeroActions();
    });
  });

  // From 768 to 1023px the sidebar is an overlay: a press outside it or a
  // navigation from it hides it again, and opening or hiding it there does
  // not change what a wider window remembers (sidebar_state).
  var TABLET = "(min-width: 768px) and (max-width: 1023.98px)";
  function sidebarEl() {
    return document.querySelector('[data-templ-sidebar-id="app-sidebar"]');
  }
  // The drawer's close by a navigation from one of its rows: the page body
  // takes the focus, as any navigation's (the swap's focus fell on a page
  // still inert under the drawer).
  var navClose = false;
  function hideOverlay(byNavigation) {
    var sb = sidebarEl();
    if (!sb || sb.getAttribute("data-state") !== "expanded") return;
    var t = document.querySelector('[data-templ-sidebar-trigger="app-sidebar"]');
    // Read (and cleared) by syncSidebar, which runs after this task's
    // listeners, when the state change's record is delivered.
    navClose = !!byNavigation;
    if (t) t.click();
  }
  var savedState = null;
  document.addEventListener(
    "click",
    function (e) {
      if (!matchMedia(TABLET).matches) return;
      var t = e.target.closest ? e.target : null;
      if (!t) return;
      if (t.closest("[data-templ-sidebar-trigger]")) {
        savedState = cookie("sidebar_state");
        setTimeout(function () {
          if (savedState !== null) setCookie("sidebar_state", savedState);
        }, 0);
        return;
      }
      if (t.closest('[data-slot="sidebar-container"], [data-find-open-button], [data-slot="dropdown-menu-content"], #library-find-results')) return;
      hideOverlay();
    },
    true,
  );
  document.addEventListener("htmx:afterSettle", function (e) {
    if (!matchMedia(TABLET).matches) return;
    if (e.detail && e.detail.target && e.detail.target.id === "page-body") hideOverlay(true);
  });

  // The tablet's drawer takes a press outside it on a clear scrim
  // (input.css, the 48-64rem block: the sidebar wrapper's ::before, so the
  // press lands on the wrapper itself). The click above has hidden it; the
  // press goes no further. Escape closes it too, unless a popup or dialog of
  // its own is open, which Escape closes first. Either way the focus comes
  // back to the toolbar's "Show the sidebar" (syncSidebar).
  document.addEventListener(
    "click",
    function (e) {
      if (!matchMedia(TABLET).matches || !e.target.matches || !e.target.matches("[data-templ-sidebar-id]")) return;
      e.preventDefault();
      e.stopPropagation();
    },
    true,
  );
  document.addEventListener("keydown", function (e) {
    if (e.key !== "Escape" || e.defaultPrevented || !matchMedia(TABLET).matches) return;
    var sb = sidebarEl();
    if (!sb || sb.getAttribute("data-state") !== "expanded") return;
    if (document.querySelector('[data-slot$="-content"][data-open]')) return;
    hideOverlay();
  });

  // The sidebar's toggles keep the keyboard's focus (the designer, R4,
  // 2026-12-13; HIG Sidebars, Accessibility). Docked (64rem and wider):
  // "Hide the sidebar" hands the focus to the toolbar's "Show the sidebar"
  // and back, never to <body>; Ctrl+B does the same only when the focus was
  // in the sidebar or on a toggle, and otherwise leaves it where it is.
  // The tablet's drawer (48 to 64rem) is modal while it is open: its
  // trigger says so (aria-expanded, aria-controls), the focus moves to the
  // current page's row (else the first), the page behind is inert, Tab
  // cycles inside it and the page does not scroll -- modal.js's hold, the
  // one mechanism sheets use. Escape, the scrim and its own toggle close it
  // and give the focus back to the trigger; a row's navigation closes it
  // and the page body takes the focus. Under 48rem there is no drawer (the
  // phone's sheet is a dialog's), and docked it never inerts anything.
  var toggled = null;
  document.addEventListener(
    "click",
    function (e) {
      if (e.target.closest && e.target.closest("[data-templ-sidebar-trigger]")) toggled = "toggle";
    },
    true,
  );
  document.addEventListener(
    "keydown",
    function (e) {
      if (!(e.ctrlKey || e.metaKey) || (e.key || "").toLowerCase() !== "b") return;
      var a = document.activeElement;
      toggled = a && a.closest && a.closest('#app-sidebar, [data-templ-sidebar-trigger]') ? "toggle" : "key";
    },
    true,
  );
  function sidebarPanel() {
    return document.getElementById("app-sidebar");
  }
  function drawerTrigger() {
    return document.querySelector("#page-body [data-drawer-trigger]") || document.querySelector("[data-drawer-trigger]");
  }
  // The tablet top bar's Search circle opens the drawer with the caret in
  // its search field, and the drawer gives the focus back to that circle
  // when it closes (the designer, R5-shell-nav-3, 2026-12-14; find.js asks
  // through clustarr.openDrawer). "Show the sidebar" keeps round 4's: the
  // current page's row, and the trigger again on close.
  var openFocus = null, opener = null, heldOpener = null;
  function openDrawer(focus, from) {
    var sb = sidebarEl();
    var t = document.querySelector('[data-templ-sidebar-trigger="app-sidebar"]');
    if (!sb || !t || !matchMedia(TABLET).matches) return false;
    if (sb.getAttribute("data-state") !== "expanded") {
      openFocus = focus || null;
      opener = from || null;
      t.click();
    } else if (focus) {
      focus.focus({ preventScroll: true });
    }
    return true;
  }
  window.clustarr = window.clustarr || {};
  window.clustarr.openDrawer = openDrawer;
  function shown(list) {
    for (var i = 0; i < list.length; i++) if (list[i].getClientRects().length) return list[i];
    return null;
  }
  function focusRow(panel) {
    var row = panel.querySelector('[data-slot="sidebar-menu-button"][aria-current="page"]') || panel.querySelector('[data-slot="sidebar-menu-button"]');
    if (!row) return;
    row.focus({ preventScroll: true });
    // Its own scroller shows it; nothing else moves (the panel is sliding in).
    var sc = row.closest('[data-slot="sidebar-content"]');
    if (!sc) return;
    var r = row.getBoundingClientRect(), b = sc.getBoundingClientRect();
    if (r.top < b.top || r.bottom > b.bottom) sc.scrollTop += r.top - b.top - (b.height - r.height) / 2;
  }
  var held = null;
  function syncSidebar() {
    var sb = sidebarEl(), panel = sidebarPanel();
    var why = toggled, byNav = navClose, want = openFocus, from = opener;
    toggled = null;
    navClose = false;
    openFocus = opener = null;
    if (!sb || !panel) return;
    var open = sb.getAttribute("data-state") === "expanded";
    var drawer = open && matchMedia(TABLET).matches;
    var dt = drawerTrigger();
    if (dt) dt.setAttribute("aria-expanded", drawer ? "true" : "false");
    var modal = window.clustarr && window.clustarr.modal;
    if (drawer && !held) {
      held = panel;
      // A modal drawer is a modal dialog to assistive technology too.
      panel.setAttribute("role", "dialog");
      panel.setAttribute("aria-modal", "true");
      panel.setAttribute("aria-label", "Sidebar");
      if (modal && modal.hold) modal.hold(panel);
      heldOpener = from;
      if (want && panel.contains(want)) want.focus({ preventScroll: true });
      else focusRow(panel);
      return;
    }
    if (!drawer && held) {
      var was = held, a = document.activeElement, back = heldOpener;
      held = null;
      heldOpener = null;
      if (back && back.isConnected && back.getClientRects().length) dt = back;
      ["role", "aria-modal", "aria-label"].forEach(function (n) {
        was.removeAttribute(n);
      });
      if (modal && modal.release) modal.release(was);
      if (byNav) {
        var body = document.getElementById("page-body");
        if (body && (!a || a === document.body || was.contains(a))) body.focus({ preventScroll: true });
      } else if (dt && (!a || a === document.body || was.contains(a) || a === dt)) {
        dt.focus({ preventScroll: true });
      }
      return;
    }
    if (!WIDE.matches || why !== "toggle") return;
    var to = open ? document.querySelector("[data-sidebar-hide]") : shown(document.querySelectorAll("#page-body [data-sidebar-show]"));
    if (to) to.focus({ preventScroll: true });
  }
  // Back and Forward restore the whole <body> (htmx's history element), the
  // sidebar with it: the watch follows the sidebar now in the page.
  var sbWatch = new MutationObserver(syncSidebar), watched = null;
  function watchSidebar() {
    var sb = sidebarEl();
    if (sb === watched) return;
    sbWatch.disconnect();
    watched = sb;
    if (sb) sbWatch.observe(sb, { attributes: true, attributeFilter: ["data-state"] });
  }
  watchSidebar();
  // A row's navigation saves the page Back will restore before the drawer
  // closes (at afterSettle, above), so the snapshot carried the hold: the
  // page's inert, the panel's dialog role, the trigger's aria-expanded. Back
  // then restored a held page with no drawer to release it, and nothing
  // could be pressed (R4 hotfix, 2026-12-13). The drawer closes at the save,
  // at once, so the page saved is the page without it; a restore of a
  // snapshot saved before this fix sheds the panel's role and the trigger's
  // state the same way.
  document.addEventListener("htmx:beforeHistorySave", function () {
    if (!held) return;
    hideOverlay(true);
    syncSidebar();
  });
  // A library tab is kept at the #page-body swap that leaves it, not at a
  // snapshot (library.js's keepPage, with a copy of the shell: the tab bar,
  // the sidebar's rows, the search), so the drawer closes there too, at
  // once, before keepPage copies anything (capture, on the document): no
  // kept page holds an inert tab bar or a trigger saying aria-expanded=true
  // (R5-lens-input-3, the designer, 2026-12-14).
  function leavesPage(d) {
    if (!d || !d.target || d.target.id !== "page-body" || !d.shouldSwap) return false;
    var elt = d.requestConfig && d.requestConfig.elt;
    if (elt && elt.id === "page-refresh") return false;
    var sup = window.clustarr && window.clustarr.navSuperseded;
    return !(sup && sup(d));
  }
  document.addEventListener(
    "htmx:beforeSwap",
    function (e) {
      if (!held || !leavesPage(e.detail)) return;
      hideOverlay(true);
      syncSidebar();
    },
    true,
  );
  // A page put back (htmx's history, a kept library tab) with no drawer
  // held and no layer open has nothing inert in the shell and a closed
  // trigger: an inert an old snapshot or kept copy carried is taken off
  // the tab bar, the sidebar's rows and the search (modal.js never removes
  // an inert it did not set itself).
  function layerOpen() {
    return !!document.querySelector('[data-slot="dialog-content"][data-open], [data-slot="alert-dialog-content"][data-open], [data-sheet-pending]');
  }
  function shedHold() {
    if (held) return;
    var panel = sidebarPanel(), dt = drawerTrigger();
    if (panel && panel.getAttribute("aria-modal") === "true") {
      ["role", "aria-modal", "aria-label"].forEach(function (n) {
        panel.removeAttribute(n);
      });
    }
    if (dt) dt.setAttribute("aria-expanded", "false");
    if (layerOpen()) return;
    ["app-tabbar", "app-nav", "header-find"].forEach(function (id) {
      var el = document.getElementById(id);
      if (el && el.hasAttribute("inert")) el.removeAttribute("inert");
    });
  }
  // A page that takes no snapshot (hx-history="false": the Guide, Channels,
  // a library tab) raises no beforeHistorySave, so a Back from it with the
  // drawer open restored the page over a hold nothing released: the old
  // panel left the document still holding the page's scroll lock
  // (R5-carried-content-B5-regression-1, chaos seed 11). The restore lets
  // it go.
  function dropStaleHold() {
    if (!held) return;
    var sb = sidebarEl();
    if (held.isConnected && sb && sb.getAttribute("data-state") === "expanded") return;
    var was = held;
    held = null;
    heldOpener = null;
    ["role", "aria-modal", "aria-label"].forEach(function (n) {
      was.removeAttribute(n);
    });
    var modal = window.clustarr && window.clustarr.modal;
    if (modal && modal.release) modal.release(was);
  }
  document.addEventListener("htmx:historyRestore", function () {
    watchSidebar();
    dropStaleHold();
    shedHold();
  });
  // library.js raises it before it puts the kept tab's page and shell back.
  document.addEventListener("clustarr:navigation", function (e) {
    if (e.detail && e.detail.kept) queueMicrotask(shedHold);
  });

  // The sidebar follows the width (the designer, R1-content-B1, 2026-12-08:
  // a rotated iPad, a phone turned to landscape or a desktop window narrowed
  // below 64rem kept the docked sidebar over the page). When the width
  // crosses a shell's boundary the sidebar takes exactly the state a fresh
  // load gets there: at 1024 and over, the reader's sidebar_state (expanded
  // unless "false"); from 768 to 1023 hidden, as shellBoot starts it; under
  // 768 hidden with the phone's sheet closed. At once, with no slide, as
  // iPadOS changes it with the rotation; the cookie is never written. A
  // drawer's scrim goes with its state, and a sheet's inert with the sheet.
  var WIDE = matchMedia("(min-width: 1024px)");
  var MID = matchMedia(TABLET);
  function shellNow() {
    return WIDE.matches ? "wide" : MID.matches ? "tablet" : "phone";
  }
  var shell = shellNow();
  function followWidth() {
    var next = shellNow();
    if (next === shell) return;
    var was = shell;
    shell = next;
    var sb = sidebarEl();
    if (!sb) return;
    var open = next === "wide" && cookie("sidebar_state") !== "false";
    var mode = sb.getAttribute("data-templ-collapsible") || "offcanvas";
    var parts = sb.querySelectorAll('[data-slot="sidebar-gap"], [data-slot="sidebar-container"]');
    parts.forEach(function (p) {
      p.style.setProperty("transition", "none", "important");
    });
    sb.setAttribute("data-state", open ? "expanded" : "collapsed");
    sb.setAttribute("data-collapsible", open ? "" : mode);
    if (was === "phone") {
      if (window.clustarr && window.clustarr.endSearch) window.clustarr.endSearch();
      sb._templOpenMobile = false;
    }
    if (next === "phone" && window.templ && window.templ.sidebar) window.templ.sidebar.setOpenMobile(false, "app-sidebar");
    if (parts.length) parts[0].getBoundingClientRect();
    requestAnimationFrame(function () {
      requestAnimationFrame(function () {
        parts.forEach(function (p) {
          p.style.removeProperty("transition");
          if (!p.getAttribute("style")) p.removeAttribute("style");
        });
      });
    });
  }
  [WIDE, MID].forEach(function (q) {
    if (q.addEventListener) q.addEventListener("change", followWidth);
    else q.addListener(followWidth);
  });

  // One layer, and a navigation ends it (the designer, 2026-12-08). A
  // popup -- a menu, a select, a popover -- is closed by its component's
  // own API where it has one, else by the Escape its dismissal listens
  // for, innermost first, until none is open. #modal's dialog is modal.js's
  // and is never closed here.
  //  - closePopups(keep): every open popup outside keep (window.clustarr,
  //    for find.js, which closes them before the phone's search opens);
  //  - while the phone's search is open (html[data-search-mode]), a popup
  //    that opens outside its sheet is closed at once, and a dialog that
  //    opens ends the search (watchLayer);
  //  - a navigation's request (boosted, into #page-body or pushing a URL)
  //    and Back or Forward end the search and close every popup but the
  //    one the request came from (a menu's entry, a popover's control),
  //    which closes itself when its job is done;
  //  - after #page-body is swapped, a popup whose trigger left with the old
  //    page is closed (a press that opened it while the page was loading):
  //    gone, or kept out of sight with a library tab (#page-keep).
  var SLOTS = [
    "menubar-content", "menubar-sub-content", "dropdown-menu-content", "dropdown-menu-sub-content",
    "context-menu-content", "context-menu-sub-content", "select-content", "popover-content", "combobox-content",
  ];
  var POPUP = SLOTS.map(function (s) {
    return '[data-slot="' + s + '"]';
  }).join(", ");
  var POPUPS = SLOTS.map(function (s) {
    return '[data-slot="' + s + '"][data-open]';
  }).join(", ");
  function closePopup(p) {
    var api = window.templ && window.templ.popover;
    if (api && p.matches('[data-slot="popover-content"]')) {
      api.close(p);
      if (!p.hasAttribute("data-open")) return;
    }
    p.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", code: "Escape", bubbles: true, cancelable: true }));
  }
  function closePopups(keep, only) {
    for (var n = 0; n < 6; n++) {
      var open = Array.prototype.filter.call(document.querySelectorAll(POPUPS), function (p) {
        return !(keep && keep.contains(p)) && (!only || only(p));
      });
      if (!open.length) return;
      open.reverse().forEach(closePopup);
    }
  }
  window.clustarr = window.clustarr || {};
  window.clustarr.closePopups = closePopups;
  function endSearch() {
    if (window.clustarr.endSearch) window.clustarr.endSearch(true);
  }

  var layerWatch = null;
  function watchLayer() {
    var on = root.hasAttribute("data-search-mode");
    if (on && !layerWatch) {
      layerWatch = new MutationObserver(function (records) {
        var sheet = document.getElementById("app-sidebar-mobile");
        records.forEach(function (r) {
          var el = r.target;
          if (!el.hasAttribute("data-open") || (sheet && sheet.contains(el))) return;
          var slot = el.getAttribute("data-slot") || "";
          if (/^(dialog|alert-dialog)-content$/.test(slot)) endSearch();
          else if (el.matches(POPUPS)) closePopup(el);
        });
      });
      layerWatch.observe(document.body, { subtree: true, attributes: true, attributeFilter: ["data-open"] });
    } else if (!on && layerWatch) {
      layerWatch.disconnect();
      layerWatch = null;
    }
  }
  new MutationObserver(watchLayer).observe(root, { attributes: true, attributeFilter: ["data-search-mode"] });
  // A popup closed under the search hands focus back to its trigger, on
  // the page behind: the search's field takes it back. A dialog that is
  // opening keeps it (it ends the search).
  document.addEventListener("focusin", function (e) {
    if (!root.hasAttribute("data-search-mode")) return;
    var sheet = document.getElementById("app-sidebar-mobile");
    var t = e.target;
    var dialog = window.templ && window.templ.dialog;
    if (!sheet || !dialog || !dialog.isOpen(sheet)) return;
    if (!t || !t.closest || sheet.contains(t) || t.closest('[role="dialog"], [role="alertdialog"]')) return;
    var field = sheet.querySelector("[data-find-input]");
    if (field) field.focus({ preventScroll: true });
  });

  function isNavigation(d) {
    if (!d) return false;
    // A hover's preload (htmx's preload extension) is no navigation.
    var h = d.requestConfig && d.requestConfig.headers;
    if (h && h["HX-Preloaded"] === "true") return false;
    if (d.boosted || (d.target && d.target.id === "page-body")) return true;
    var elt = d.elt && d.elt.closest ? d.elt.closest("[hx-push-url]") : null;
    return !!elt && elt.getAttribute("hx-push-url") !== "false";
  }
  document.addEventListener("htmx:beforeRequest", function (e) {
    var d = e.detail;
    if (!isNavigation(d)) return;
    endSearch();
    closePopups(d.elt && d.elt.closest ? d.elt.closest(POPUP) : null);
  });
  window.addEventListener("popstate", function () {
    endSearch();
    closePopups();
  });
  function triggerOf(p) {
    var id = p.id;
    var by = id ? document.querySelector('[data-templ-controls="' + id + '"], [aria-controls="' + id + '"]') : null;
    var label = p.getAttribute("aria-labelledby");
    return by || (label ? document.getElementById(label) : null);
  }
  document.addEventListener("htmx:afterSwap", function (e) {
    if (!e.detail || !e.detail.target || e.detail.target.id !== "page-body") return;
    closePopups(null, function (p) {
      var t = triggerOf(p);
      return !t || !t.isConnected || !t.getClientRects().length;
    });
  });

  // A section strip shows its lit page whole, centred in it where it can be
  // (the designer, R4-carried-review-726-3, 2026-12-13): by the strip's own
  // scrollLeft only. scrollIntoView scrolled the page too, so a page put
  // back by Back jumped up to its strip and lost its place, and its
  // inline "center" left a segment cut at the strip's ends ("ownloads").
  function revealStrip() {
    var strip = document.querySelector("#page-body [data-section-strip] > [data-slot='tabs-list']");
    var lit = strip && strip.querySelector(":scope > [data-active]");
    if (!lit) return;
    var max = strip.scrollWidth - strip.clientWidth;
    var left = lit.offsetParent === strip ? lit.offsetLeft : strip.scrollLeft + lit.getBoundingClientRect().left - strip.getBoundingClientRect().left - strip.clientLeft;
    var x = left - (strip.clientWidth - lit.offsetWidth) / 2;
    strip.scrollLeft = Math.max(0, Math.min(x, max));
  }

  // An overview clamped to three lines offers "More" only when it is cut.
  function markClamps() {
    document.querySelectorAll("[data-clamp]").forEach(function (c) {
      var p = c.querySelector("[data-overview]");
      if (p) c.toggleAttribute("data-clamped", p.scrollHeight > p.clientHeight + 2);
    });
  }
  window.addEventListener("resize", markClamps);
  // Any other swap (a section's fragment) may bring an overview too.
  document.addEventListener("htmx:afterSettle", function (e) {
    if (!(e.detail && e.detail.target && e.detail.target.id === "page-body")) markClamps();
  });

  // A page's arrival (2026-12-09, the designer's round 3): the same work for
  // every way a page comes -- a navigation's swap of #page-body (and a kept
  // library tab put back, which raises its settle), and a page htmx's
  // history puts back, from its cache or (after the cache miss's swap) from
  // the server: both raise htmx:historyRestore. The scroll edge, the large
  // title's state, the hero's actions, the clamped overviews and the strip's
  // lit page are read from the page as it now stands. The compact title
  // takes its state at once, never fading from the last page's: its
  // transition is off (html[data-title-instant]) until the arrival's own
  // scroll is applied -- htmx restores a cached page's in a timeout,
  // library.js a kept tab's in this task -- and read again a frame after it.
  var instant = 0;
  function arrive() {
    root.setAttribute("data-title-instant", "");
    onScroll();
    watchTitle();
    watchHeroActions();
    markClamps();
    revealStrip();
    var token = ++instant;
    setTimeout(function () {
      requestAnimationFrame(function () {
        if (token !== instant) return;
        onScroll();
        watchTitle();
        requestAnimationFrame(function () {
          if (token === instant) root.removeAttribute("data-title-instant");
        });
      });
    }, 0);
  }
  arrive();
  document.addEventListener("htmx:afterSettle", function (e) {
    if (e.detail && e.detail.target && e.detail.target.id === "page-body") arrive();
  });
  document.addEventListener("htmx:historyRestore", arrive);
  document.addEventListener("click", function (e) {
    var more = e.target.closest && e.target.closest("[data-clamp-more]");
    if (more) {
      var clamp = more.closest("[data-clamp]");
      clamp.setAttribute("data-expanded", "");
      // The button leaves the page: the text it revealed keeps the focus.
      var text = clamp.querySelector("[data-overview]");
      if (text) {
        text.setAttribute("tabindex", "-1");
        text.focus({ preventScroll: true });
      }
    }
  });

  // A row's line that opens (an interactive search's rejections, a failed
  // grab's reason: the vendored trace, style guide §7.2). The search panel
  // swaps itself whole while a grab's outcome is awaited, and the server
  // renders every line closed, so the ones a person opened are kept here
  // and opened again once the new panel has settled. They go when no panel
  // is left.
  var openLines = {};
  // A line is known by its panel's id: the vendored collapsible gives its
  // root none.
  function linePanel(line) {
    return line.querySelector('[data-slot$="collapsible-content"]');
  }
  document.addEventListener("collapsible-open-change", function (e) {
    var line = e.target;
    if (!line || !line.matches || !line.matches("[data-row-line]")) return;
    var panel = linePanel(line);
    if (!panel || !panel.id) return;
    if (e.detail && e.detail.open) openLines[panel.id] = true;
    else delete openLines[panel.id];
  });
  document.addEventListener("htmx:afterSettle", function () {
    if (!document.querySelector("[data-search-panel]")) {
      openLines = {};
      return;
    }
    if (!(window.templ && window.templ.collapsible)) return;
    Object.keys(openLines).forEach(function (id) {
      var panel = document.getElementById(id);
      var line = panel && panel.closest("[data-row-line]");
      if (line && !line.hasAttribute("data-open")) window.templ.collapsible.setOpen(line, true);
    });
  });

  // A segmented filter that does not fit its row becomes a pull-down
  // (2026-11-28, the designer's round 2: a clipped "Ski…" or a hidden
  // Failed reads as broken): a native select of the same segments, which a
  // phone shows as its own picker; choosing one presses its segment. A
  // section strip (navigation) keeps scrolling instead.
  function segLabel(t) {
    var parts = [];
    t.childNodes.forEach(function (n) {
      var x = (n.textContent || "").replace(/\s+/g, " ").trim();
      if (x) parts.push(x);
    });
    return parts.join(" · ");
  }
  function fitSegments(list) {
    if (list.closest("[data-section-strip]")) return;
    var host = list.parentElement;
    if (!host) return;
    var triggers = list.querySelectorAll('[data-slot="tabs-trigger"]');
    if (triggers.length < 2) return;
    // The room is the host's content box: its padding is the strip's margin,
    // and a strip that ran into it was centred, so its first tab stood
    // clipped where no scroll reaches (a phone's Transcode activity).
    var pad = getComputedStyle(host);
    var room = host.clientWidth - (parseFloat(pad.paddingLeft) || 0) - (parseFloat(pad.paddingRight) || 0);
    var over = list.scrollWidth > room + 2;
    list.toggleAttribute("data-collapsed", over);
    var sel = host.querySelector(":scope > select[data-segment-select]");
    if (!over) {
      if (sel) sel.remove();
      return;
    }
    if (!sel) {
      sel = document.createElement("select");
      sel.setAttribute("data-segment-select", "");
      sel.setAttribute("aria-label", list.getAttribute("aria-label") || "Show");
      sel.addEventListener("change", function () {
        var t = list.querySelector('[data-slot="tabs-trigger"][data-templ-value="' + sel.value + '"]');
        if (t) t.click();
      });
      list.insertAdjacentElement("afterend", sel);
    }
    var html = "";
    triggers.forEach(function (t) {
      var v = t.getAttribute("data-templ-value") || "";
      html += '<option value="' + v.replace(/"/g, "&quot;") + '"' + (t.hasAttribute("data-active") ? " selected" : "") + ">" +
        segLabel(t).replace(/[&<>]/g, function (c) { return { "&": "&amp;", "<": "&lt;", ">": "&gt;" }[c]; }) + "</option>";
    });
    if (sel.innerHTML !== html) sel.innerHTML = html;
  }
  function fitAllSegments() {
    document.querySelectorAll('[data-slot="tabs-list"]').forEach(fitSegments);
  }
  if ("ResizeObserver" in window) {
    var segObserver = new ResizeObserver(function (entries) {
      entries.forEach(function (e) {
        var list = e.target.querySelector && e.target.querySelector(':scope > [data-slot="tabs-list"]');
        if (list) fitSegments(list);
      });
    });
    var observeSegments = function () {
      document.querySelectorAll('[data-slot="tabs-list"]').forEach(function (l) {
        if (l.parentElement) segObserver.observe(l.parentElement);
      });
      fitAllSegments();
    };
    observeSegments();
    document.addEventListener("htmx:afterSettle", observeSegments);
  }
  document.addEventListener("click", function (e) {
    var t = e.target.closest && e.target.closest('[data-slot="tabs-trigger"]');
    if (t) setTimeout(fitAllSegments, 0);
  });

  // A copy button copies its value and shows a check for a moment.
  document.addEventListener("click", function (e) {
    var b = e.target.closest && e.target.closest("[data-copy]");
    if (!b || !navigator.clipboard) return;
    navigator.clipboard.writeText(b.getAttribute("data-copy")).then(function () {
      b.setAttribute("data-copied", "");
      setTimeout(function () {
        b.removeAttribute("data-copied");
      }, 1500);
    });
  });
})();
