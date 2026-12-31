/*
 * The web app's page side (ui/sw.go has the worker's record).
 *
 * 1. The service worker. A document that carries data-worker registers
 *    /sw.js, after load so it never competes with the page; one that does
 *    not (--service-worker=false) unregisters whatever the browser holds
 *    and deletes its caches.
 * 2. A kept copy. The worker answers a page from its cache only when the
 *    ui cannot be reached, and says when the copy was kept: in <html
 *    data-kept> for a document, in the Clustarr-Kept header for a page body
 *    htmx swaps in, which is written to <html data-kept> here. The banner
 *    (views.keptBanner) says so, Retry and the browser coming back online
 *    reload the page, and nothing is sent from it -- a kept page's buttons
 *    are as stale as its rows. A page body the ui itself answers clears it.
 * 3. A page that cannot be fetched. An htmx navigation that fails to send
 *    is asked for again as a document, which the worker can answer with a
 *    kept copy or the offline page.
 * 4. A roll under the page. Every answer names its build (Clustarr-Build);
 *    a page body of another build than the document's is not swapped into
 *    it, the document is loaded anew at that URL instead, so a new build's
 *    markup never meets an old build's scripts.
 * 5. A page answered from the kept copy first (Clustarr-Stale, ui/sw.js;
 *    2026-12-31). It is shown at once, and once it has settled the page is
 *    asked for again through #page-refresh, which goes to the network. The
 *    fresh answer is morphed in only while the reader is still on that URL
 *    and has not touched the page, with no sheet, dialog or popup open or
 *    pending, nothing selected, nothing typed and unsaved, and only when it
 *    differs from the kept one (the components' random ids aside); the
 *    scroll does not move. A library tab is never morphed: its live stream
 *    corrects its cards, and a morph would drop the filled grid. A
 *    revalidation that fails marks the document a kept copy (2); one
 *    answered by the sign-in goes there.
 */
(function () {
  var root = document.documentElement;
  var build = root.getAttribute("data-build");
  function isKept() {
    return root.hasAttribute("data-kept");
  }

  if ("serviceWorker" in navigator) {
    if (root.hasAttribute("data-worker")) {
      window.addEventListener("load", function () {
        navigator.serviceWorker.register("/sw.js", { updateViaCache: "none" }).catch(function () {});
      });
    } else {
      // The worker goes, and its caches: at each page, since the worker
      // this page is still under opens them again as it answers.
      navigator.serviceWorker
        .getRegistrations()
        .then(function (regs) {
          regs.forEach(function (r) {
            r.unregister();
          });
        })
        .catch(function () {});
      if (window.caches) {
        caches
          .keys()
          .then(function (keys) {
            keys.forEach(function (k) {
              if (/^(static|pages|bodies|art)-/.test(k)) caches.delete(k);
            });
          })
          .catch(function () {});
      }
    }
  }

  function pageNav(e) {
    var d = e.detail;
    var cfg = d && d.requestConfig;
    return !!(d && d.target && d.target.id === "page-body" && cfg && String(cfg.verb).toLowerCase() === "get");
  }
  function pathOf(e) {
    var d = e.detail;
    return (d.pathInfo && (d.pathInfo.finalRequestPath || d.pathInfo.requestPath)) || (d.requestConfig && d.requestConfig.path) || "";
  }
  function local(path) {
    return typeof path === "string" && path.charAt(0) === "/" && path.charAt(1) !== "/";
  }

  // Retry, on the banner and on the offline page, asks for the page again;
  // so does the browser coming back online while either shows.
  document.addEventListener("click", function (e) {
    if (e.target.closest && e.target.closest("[data-kept-retry]")) location.reload();
  });
  window.addEventListener("online", function () {
    if (isKept() || document.querySelector("[data-offline]")) location.reload();
  });

  var banner = document.getElementById("kept-banner");
  // say writes when the copy was kept into the banner.
  function say() {
    var at = root.getAttribute("data-kept");
    var when = new Date(at);
    var time = banner && banner.querySelector("[data-kept-time]");
    if (!time || !at || isNaN(when)) return;
    time.setAttribute("datetime", at);
    var today = when.toDateString() === new Date().toDateString();
    time.textContent =
      "at " + when.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" }) + (today ? "" : " on " + when.toLocaleDateString([], { month: "short", day: "numeric" }));
  }
  function nudge() {
    if (!banner) return;
    banner.removeAttribute("data-nudge");
    void banner.offsetWidth;
    banner.setAttribute("data-nudge", "");
  }
  if (isKept()) say();

  // Nothing is sent from a kept copy: an action through htmx, or a form the
  // browser would post itself.
  document.addEventListener(
    "htmx:beforeRequest",
    function (e) {
      var cfg = e.detail && e.detail.requestConfig;
      if (!isKept() || !cfg || String(cfg.verb).toLowerCase() === "get") return;
      e.preventDefault();
      nudge();
    },
    true,
  );
  document.addEventListener(
    "submit",
    function (e) {
      var f = e.target;
      if (!isKept() || !f || String(f.method).toLowerCase() !== "post") return;
      e.preventDefault();
      nudge();
    },
    true,
  );

  document.addEventListener("htmx:sendError", function (e) {
    var path = pathOf(e);
    if (pageNav(e) && local(path)) location.assign(path);
  });

  // A page body about to be swapped in, in the capture phase, before
  // library.js would keep the page being left: one of another build than
  // the document's is loaded as a document instead; a kept one marks the
  // document kept, and one the ui answered clears that.
  document.addEventListener(
    "htmx:beforeSwap",
    function (e) {
      if (!pageNav(e) || !e.detail.shouldSwap) return;
      var xhr = e.detail.xhr;
      var header = function (name) {
        return (xhr && xhr.getResponseHeader && xhr.getResponseHeader(name)) || "";
      };
      var theirs = header("Clustarr-Build");
      var path = pathOf(e);
      if (build && theirs && theirs !== build && local(path)) {
        e.detail.shouldSwap = false;
        location.assign(path);
        return;
      }
      var at = header("Clustarr-Kept").replace(/[^0-9TZ:.-]/g, "");
      if (at) {
        root.setAttribute("data-kept", at);
        say();
      } else if (theirs) {
        root.removeAttribute("data-kept");
      }
      if (fresh && xhr === fresh.xhr) {
        // The worker had only its kept copy: the page shows it already.
        if (at) e.detail.shouldSwap = false;
        else revalidated(e.detail);
        return;
      }
      if (e.detail.requestConfig.elt && e.detail.requestConfig.elt.id === "page-refresh") return;
      // Another page: whatever was being asked for again is past.
      fresh = null;
      var when = header("Clustarr-Stale").replace(/[^0-9TZ:.-]/g, "");
      stale = when ? { xhr: xhr, text: e.detail.serverResponse, at: when } : null;
    },
    true,
  );

  // 5. A page answered kept first. stale is the one just swapped in; fresh
  // the request for it anew: its path, the kept text, when that was kept,
  // and whether the reader has since touched the page.
  var stale = null;
  var fresh = null;
  var sending = false;
  var LIBRARY_TAB = /^\/library\/(movies|tv|anime|music|books|comics|audiobooks)$/;
  var RANDOM_ID = /id-[A-Z2-7]{26}/g; // the components' ids, new at every render
  // What holds a morph off (the marks and layers pullrefresh.js asks of).
  var BUSY = ["data-with-dialog", "data-with-leaving-sheet", "data-with-pending-sheet", "data-search-mode", "data-navigating", "data-pulling", "data-selecting-rows", "data-with-bulk-bar"];
  var LAYERS = '[data-slot="dialog-content"][data-open], [data-slot="alert-dialog-content"][data-open], [data-sheet-pending], [data-slot="select-content"][data-open], [data-slot="popover-content"][data-open], [data-slot$="menu-content"][data-open], [data-slot$="menu-sub-content"][data-open], #app-sidebar[aria-modal="true"], #page-body [data-selecting]';

  function here() {
    return location.pathname + location.search;
  }
  function typing(el) {
    return !!el && (el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.tagName === "SELECT" || el.isContentEditable);
  }
  // unsaved is whether a field of the page holds what the server did not put there.
  function unsaved() {
    var body = document.getElementById("page-body");
    var fields = body ? body.querySelectorAll("input, textarea, select") : [];
    for (var i = 0; i < fields.length; i++) {
      var f = fields[i];
      if (f.type === "hidden" || f.type === "submit" || f.type === "button") continue;
      if (f.type === "checkbox" || f.type === "radio") {
        if (f.checked !== f.defaultChecked) return true;
      } else if (f.tagName === "SELECT") {
        var chosen = 0;
        for (var j = 0; j < f.options.length; j++) if (f.options[j].defaultSelected) chosen = j;
        if (f.selectedIndex !== chosen) return true;
      } else if (f.value !== f.defaultValue) return true;
    }
    return false;
  }
  function free() {
    for (var i = 0; i < BUSY.length; i++) if (root.hasAttribute(BUSY[i])) return false;
    return !document.querySelector(LAYERS) && !typing(document.activeElement) && !unsaved();
  }
  function markKept(at) {
    root.setAttribute("data-kept", at);
    say();
  }
  // aligned is the fresh answer to morph in place of the kept one, or null
  // when its page body says nothing new. Its components' ids are given the
  // ones on screen, in order, so the morph pairs the elements that carry
  // them instead of replacing them.
  function aligned(kept, text) {
    var blank = function (s) {
      return s.replace(RANDOM_ID, "id-");
    };
    if (blank(kept) === blank(text)) return null;
    var parse = function (s) {
      var body = new DOMParser().parseFromString(s, "text/html").getElementById("page-body");
      return body ? body.outerHTML : "";
    };
    var was = parse(kept);
    var is = parse(text);
    if (!is || blank(was) === blank(is)) return null;
    var ids = function (s) {
      return Array.from(new Set(s.match(RANDOM_ID) || []));
    };
    var old = ids(was);
    var map = new Map();
    ids(is).forEach(function (id, i) {
      if (old[i]) map.set(id, old[i]);
    });
    return text.replace(RANDOM_ID, function (id) {
      return map.get(id) || id;
    });
  }
  // revalidated rules on the fresh answer, before htmx swaps it.
  function revalidated(d) {
    var f = fresh;
    var at = d.xhr.responseURL ? new URL(d.xhr.responseURL, location.href).pathname : "";
    if (at.indexOf("/auth/") === 0) {
      // Signed out: the kept page leaves for the sign-in.
      d.shouldSwap = false;
      location.assign(d.xhr.responseURL);
      return;
    }
    if (d.xhr.status >= 400) {
      d.shouldSwap = false;
      markKept(f.at);
      return;
    }
    if (d.serverResponse.indexOf('id="page-body"') < 0) {
      d.shouldSwap = false;
      location.assign(f.path);
      return;
    }
    var next = null;
    if (!f.touched && here() === f.path && !LIBRARY_TAB.test(location.pathname) && free()) next = aligned(f.text, d.serverResponse);
    if (next === null) {
      d.shouldSwap = false;
      return;
    }
    d.serverResponse = next;
    f.scroll = [window.scrollX, window.scrollY];
  }
  function revalidate(kept) {
    var el = document.getElementById("page-refresh");
    // A redraw already on the wire brings the page anew.
    if (!el || !window.htmx || el.classList.contains("htmx-request")) return;
    fresh = { path: here(), text: kept.text, at: kept.at, xhr: null, touched: false, scroll: null };
    sending = true;
    var done = window.htmx.ajax("GET", fresh.path, { source: el, target: "#page-body", select: "#page-body", swap: "morph:outerHTML" });
    sending = false;
    if (done && done.catch) done.catch(function () {});
  }
  document.addEventListener("htmx:beforeSend", function (e) {
    if (sending && fresh && e.detail) fresh.xhr = e.detail.xhr;
  });
  function keepScroll(e) {
    if (fresh && fresh.scroll && e.detail && e.detail.xhr === fresh.xhr) window.scrollTo({ left: fresh.scroll[0], top: fresh.scroll[1], behavior: "instant" });
  }
  document.addEventListener("htmx:afterSwap", keepScroll);
  document.addEventListener("htmx:afterSettle", function (e) {
    keepScroll(e);
    var d = e.detail;
    if (fresh && d && d.xhr === fresh.xhr) fresh = null;
    if (!stale || !d || d.xhr !== stale.xhr) return;
    var kept = stale;
    stale = null;
    revalidate(kept);
  });
  // A revalidation that got no page: the page shown is a kept copy now, said
  // by the banner, and by nothing else (no toast, no load of the document).
  ["htmx:sendError", "htmx:timeout", "htmx:responseError"].forEach(function (name) {
    document.addEventListener(
      name,
      function (e) {
        if (!fresh || !e.detail || e.detail.xhr !== fresh.xhr) return;
        e.stopPropagation();
        markKept(fresh.at);
        fresh = null;
      },
      true,
    );
  });
  // A page the reader has used is not redrawn under them, and after an action
  // the answer on the wire may be older than the action's own redraw.
  function touched(e) {
    var body = document.getElementById("page-body");
    if (fresh && body && body.contains(e.target)) fresh.touched = true;
  }
  ["click", "input", "change"].forEach(function (name) {
    document.addEventListener(name, touched, true);
  });
  document.addEventListener("htmx:beforeRequest", function (e) {
    var cfg = e.detail && e.detail.requestConfig;
    if (fresh && cfg && String(cfg.verb).toLowerCase() !== "get") fresh.touched = true;
  });
  // A page put back without a request (a kept library tab, a Back) is not the
  // one being asked for.
  ["clustarr:navigation", "htmx:historyRestore"].forEach(function (name) {
    document.addEventListener(name, function () {
      stale = null;
      fresh = null;
    });
  });
})();
