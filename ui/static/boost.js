// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
/*
 * Every link swaps the page body in place (owner, 2026-12-08: "turn on
 * hx-boost once for the whole UI, with the same swap settings the section
 * rows use"). <body hx-boost="true"> boosts each same-origin link; this
 * script points a boosted link where the sidebar's section rows point
 * (views.navAttrs): #page-body selected out of the whole page and swapped
 * outerHTML, with the shell's live parts out of band so the lit row and the
 * search follow. The settings live on the link itself, never on <body>,
 * where every other htmx element would inherit them.
 *
 * htmx's boosted link listens for its own click and ignores a click another
 * script has prevented -- a card tapped while selecting (library.js), a
 * link a dialog opens (modal.js), the A-Z bar, a dashboard pager -- so a
 * boosted link here is triggered by clustarr:navigate instead, raised from
 * the window once the click has gone through every handler, and only for a
 * click nobody prevented: the rule the browser follows for a link. A
 * modified or middle click, a download and a jump within the page are left
 * to the browser.
 *
 * An answer that is not a page of this shell (no #page-body: the join page,
 * a file) or an error status is loaded whole instead, as is a request that
 * never answered; a dialog's own URL answers a boosted request with
 * HX-Redirect (ui/modal.go). The server answers a boosted request the page
 * a navigation gets (isHTMX is false for it, ui/series.go).
 *
 * Forms are not boosted: an action posts as it did. A link inside a form is.
 *
 * One navigation at a time: the last press wins (the designer, R1-content-B1,
 * 2026-12-08: two taps 0 to 200 ms apart ended on the first page about half
 * the time, or with the URL and title of one page over the body of the
 * other). Every #page-body navigation takes a number -- a boosted link, a
 * section row, a subNavAttrs button (views), library.js's kept tab put back
 * (clustarr:navigation) -- and the one on the wire is aborted. A link and a
 * subNavAttrs button sync on #page-body (hx-sync replace), so htmx aborts
 * the older request itself; navcache.js's answered requests honour the
 * abort; and an answer that is not the latest navigation's is never swapped
 * (no body, title, URL or out-of-band part), whatever let it through.
 */
(function () {
  "use strict";
  var EVENT = "clustarr:navigate";
  var AIM = {
    "hx-target": "#page-body",
    "hx-select": "#page-body",
    "hx-select-oob": "#app-nav,#app-nav-foot,#app-tabbar,#header-find", // views.ShellOOB
    "hx-swap": "outerHTML",
    "hx-sync": "#page-body:replace", // views.subNavAttrs
  };
  var VERBS = ["hx-get", "hx-post", "hx-put", "hx-patch", "hx-delete"];
  // FORM_MARK is this script's own hx-boost="false" on a form, which a link
  // inside it does not take for the markup's.
  var FORM_MARK = "data-boost-form";

  // intended is whether the markup boosts el: the nearest hx-boost, this
  // script's marks on forms aside.
  function intended(el) {
    for (var n = el; n && n.nodeType === 1; n = n.parentElement) {
      if (n.hasAttribute("hx-boost") && !n.hasAttribute(FORM_MARK)) return n.getAttribute("hx-boost") === "true";
    }
    return false;
  }

  // boostable is whether htmx boosts link a: an anchor with no request of
  // its own, to this host, in this window, not a fragment of the page.
  function boostable(a) {
    if (a.tagName !== "A" || !intended(a)) return false;
    var href = a.getAttribute("href");
    if (!href || href.charAt(0) === "#") return false;
    if (a.hostname !== window.location.hostname) return false;
    if (a.target && a.target !== "_self") return false;
    for (var i = 0; i < VERBS.length; i++) if (a.hasAttribute(VERBS[i])) return false;
    return !a.hasAttribute("hx-trigger") || a.getAttribute("hx-trigger") === EVENT;
  }

  function aim(a) {
    for (var k in AIM) if (!a.hasAttribute(k)) a.setAttribute(k, AIM[k]);
  }

  function prepareLink(a) {
    if (!boostable(a)) return;
    aim(a);
    a.setAttribute("hx-trigger", EVENT);
    // A link inside an opted-out form keeps the boost the markup gave it.
    var near = a.parentElement && a.parentElement.closest("[hx-boost]");
    if (near && near.hasAttribute(FORM_MARK)) a.setAttribute("hx-boost", "true");
  }

  function prepareForm(f) {
    if (f.hasAttribute("hx-boost")) return;
    f.setAttribute("hx-boost", "false");
    f.setAttribute(FORM_MARK, "");
  }

  // prepare readies el and what it holds before htmx reads them: forms
  // first, so the links inside one see its mark.
  function prepare(el) {
    if (!el || el.nodeType !== 1) return;
    if (el.tagName === "FORM") prepareForm(el);
    var forms = el.querySelectorAll("form");
    for (var i = 0; i < forms.length; i++) prepareForm(forms[i]);
    if (el.tagName === "A") prepareLink(el);
    var links = el.querySelectorAll("a[href]");
    for (var j = 0; j < links.length; j++) prepareLink(links[j]);
  }

  // htmx raises htmx:beforeProcessNode on a node before it reads the node's
  // trigger and boost: on <body> at the start (so every link is readied at
  // once) and on each node a swap brings.
  document.addEventListener("htmx:beforeProcessNode", function (e) {
    prepare(e.target);
  });

  // samePage is whether a's URL is this page's with a fragment: a jump the
  // browser scrolls to.
  function samePage(a) {
    return !!a.hash && a.pathname === window.location.pathname && a.search === window.location.search;
  }

  // A link is a boosted navigation from the moment it is in the document,
  // not from its settle (R6-shell-nav-1, the designer, 2026-12-14): htmx
  // processes the nodes a swap brings -- in #page-body or out of band in
  // #app-tabbar, #app-nav, #header-find -- only at settle, 90 to 150 ms
  // after the swap on a heavy page, and a press in between was followed by
  // the browser as a document load. A link not yet readied is readied and
  // processed here, before its press; htmx's own process of it at settle
  // then finds the same attributes (its initHash) and binds nothing again.
  window.addEventListener("click", function (e) {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    var a = e.target && e.target.closest ? e.target.closest("a[href]") : null;
    if (!a) return;
    if (a.getAttribute("hx-trigger") !== EVENT) {
      if (!boostable(a)) return;
      prepareLink(a);
      window.htmx.process(a);
    }
    if (a.hasAttribute("download") || samePage(a)) return;
    e.preventDefault();
    aim(a); // again: a morph keeps only the server's attributes
    window.htmx.trigger(a, EVENT);
  });

  // ours is whether an htmx event is a boosted link's request.
  function ours(d) {
    var c = d && d.requestConfig;
    return !!(c && c.boosted && c.verb === "get");
  }

  // The navigations' numbers. latest is the last navigation's; numbers
  // holds each #page-body request's (an XMLHttpRequest to its number);
  // wire is the #page-body request in flight, { xhr, nav }; pending is a
  // navigation numbered at htmx:confirm, which its htmx:beforeRequest takes.
  // A navigation is numbered at htmx:confirm, before hx-sync aborts the one
  // it replaces, so the aborted one's htmx:afterRequest already reads as
  // superseded (lens.js keeps the glide to the new press).
  var latest = 0;
  var numbers = new WeakMap();
  var wire = null;
  var pending = null;
  // numbered holds each element a navigation was numbered for, with its
  // number: once another navigation takes a number, a superseded one's
  // request class goes (R3-lens-chaos-3, the designer, 2026-12-09), though
  // htmx's own count for it ends only with its abort.
  var numbered = [];
  function requestClass() {
    return (window.htmx && window.htmx.config && window.htmx.config.requestClass) || "htmx-request";
  }
  function track(elt, n) {
    if (!elt || !elt.classList) return;
    for (var i = 0; i < numbered.length; i++) {
      if (numbered[i].elt === elt) {
        numbered[i].n = n;
        return;
      }
    }
    numbered.push({ elt: elt, n: n });
  }
  // clearSuperseded takes the request class off every element numbered for
  // a navigation that is not the latest; the latest's keeps it, and an
  // element of a request that is no navigation was never numbered.
  function clearSuperseded() {
    var cls = requestClass();
    var keep = [];
    numbered.forEach(function (t) {
      if (t.n === latest) {
        keep.push(t);
        return;
      }
      if (t.elt.classList.contains(cls)) t.elt.classList.remove(cls);
    });
    numbered = keep;
  }
  // number numbers a navigation that sends no request of its own (a Back,
  // a Forward, a kept tab put back): the one on the wire is aborted, and
  // nothing pressed before it shows as pending.
  function number() {
    latest++;
    pending = null;
    abortWire();
    clearSuperseded();
  }
  function preloaded(headers) {
    return !!headers && headers["HX-Preloaded"] === "true";
  }
  // navigation is whether a #page-body GET from elt is a navigation: boosted,
  // a section row, or one that pushes its URL. #page-refresh redraws the
  // page shown in place (feedback.js) and is not.
  function navigation(elt, boosted) {
    if (boosted) return true;
    if (!elt || !elt.closest) return false;
    if (elt.hasAttribute("data-nav-link") || elt.getAttribute("hx-trigger") === EVENT) return true;
    var push = elt.closest("[hx-push-url]");
    return !!push && push.getAttribute("hx-push-url") !== "false";
  }
  function pageGet(target, verb) {
    return !!target && target.id === "page-body" && String(verb).toLowerCase() === "get";
  }
  function abortWire() {
    var w = wire;
    wire = null;
    if (w && w.xhr.readyState !== 4) w.xhr.abort();
  }
  // superseded is whether an htmx event's request is a #page-body request
  // another navigation has replaced (window.clustarr.navSuperseded).
  function superseded(d) {
    return !!(d && d.xhr && numbers.has(d.xhr) && numbers.get(d.xhr) !== latest);
  }
  window.clustarr = window.clustarr || {};
  window.clustarr.navSuperseded = superseded;

  // A preload (htmx's preload extension, on a card's hover or touch) asks
  // through the link, whose hx-sync would abort the navigation on the wire:
  // that abort is stopped before htmx's own listener on <body> acts on it.
  var preloading = false;
  document.addEventListener(
    "htmx:abort",
    function (e) {
      if (preloading) e.stopImmediatePropagation();
    },
    true,
  );
  document.addEventListener("htmx:confirm", function (e) {
    var d = e.detail;
    if (!d || !pageGet(d.target, d.verb)) return;
    if (preloaded(d.etc && d.etc.headers)) {
      preloading = true;
      queueMicrotask(function () {
        preloading = false;
      });
      return;
    }
    if (!navigation(d.elt, false)) return;
    latest++;
    pending = { elt: d.elt, n: latest };
    track(d.elt, latest);
    clearSuperseded();
  });
  document.addEventListener("htmx:beforeRequest", function (e) {
    var d = e.detail;
    var rc = d && d.requestConfig;
    if (!rc || !d.xhr) return;
    if (preloaded(rc.headers)) {
      preloading = false;
      return;
    }
    if (!pageGet(d.target, rc.verb)) return;
    if (navigation(d.elt, rc.boosted)) {
      var n = pending && pending.elt === d.elt ? pending.n : ++latest;
      pending = null;
      numbers.set(d.xhr, n);
      if (wire && wire.xhr !== d.xhr) abortWire();
      track(d.elt, n);
      clearSuperseded();
      return;
    }
    // A redraw while a navigation is on the wire would bring the page
    // being left: the navigation brings a fresh one.
    if (wire && wire.nav) {
      e.preventDefault();
      return;
    }
    numbers.set(d.xhr, latest);
  });
  document.addEventListener("htmx:beforeSend", function (e) {
    var d = e.detail;
    if (d && d.xhr && numbers.get(d.xhr) === latest) wire = { xhr: d.xhr, nav: navigation(d.elt, d.requestConfig && d.requestConfig.boosted) };
    if (d && d.xhr) quietAbort(d.xhr);
  });
  // An abort this script (or hx-sync) meant to make is no product error.
  // htmx writes "htmx:sendAbort" to console.error from the request's
  // onabort, before it raises the event (so no listener can stop it): the
  // onabort of a request another navigation has replaced runs with the log
  // of htmx's own messages held back. An abort nobody meant still logs.
  var quiet = 0;
  var consoleError = console.error;
  console.error = function () {
    if (quiet > 0 && typeof arguments[0] === "string" && arguments[0].indexOf("htmx:") === 0) return;
    if (streamDrop(arguments)) return;
    return consoleError.apply(this, arguments);
  };
  // streamDrop is the one shape a stream's drop logs (R6-guide-console-event,
  // the designer, 2026-12-14): htmx-ext-sse's source.onerror raises
  // htmx:sseError, which htmx logs as the bare Event, when a page's
  // EventSource (the library's, an item's art, Import Lists') drops as the
  // page is left by a document load. htmx:sseError still fires; anything
  // else still logs.
  function streamDrop(args) {
    var ev = args.length === 1 ? args[0] : null;
    return typeof Event === "function" && typeof EventSource === "function" && ev instanceof Event && ev.target instanceof EventSource;
  }
  function quietAbort(xhr) {
    var onabort = xhr.onabort;
    if (typeof onabort !== "function") return;
    xhr.onabort = function () {
      var held = superseded({ xhr: xhr });
      if (held) quiet++;
      try {
        return onabort.apply(this, arguments);
      } finally {
        if (held) quiet--;
      }
    };
  }
  document.addEventListener("htmx:afterRequest", function (e) {
    var d = e.detail;
    if (wire && d && wire.xhr === d.xhr) wire = null;
  });
  // library.js puts a kept library tab back without a request.
  document.addEventListener("clustarr:navigation", function (e) {
    number();
    if (e.detail && e.detail.url) shown = e.detail.url;
  });
  // A pop is a navigation too (R3-shell-nav-1, the designer, 2026-12-09):
  // Back pressed while a pressed page is still on the wire took the page
  // back from htmx's history, and the pressed page's answer, still the
  // latest, then gave the document its title. A pop that moves to another
  // page takes a number like a press, whichever runs first of this and
  // htmx's window.onpopstate; a sheet's entry (modal.js) and a pop that
  // stays on the page shown (a sheet closing, a #modal= entry) do not.
  // shown is the page shown's path, which a pop has already moved past. A
  // history restore does not move it: htmx restores a cached page inside
  // its own onpopstate, which may run before this listener, and the pop
  // would then read as one that stays on the page shown.
  function here() {
    return window.location.pathname + window.location.search;
  }
  var shown = here();
  ["htmx:pushedIntoHistory", "htmx:replacedInHistory"].forEach(function (name) {
    document.addEventListener(name, function () {
      shown = here();
    });
  });
  window.addEventListener("popstate", function (e) {
    var st = e.state;
    if (st && st.modal) return;
    var m = window.clustarr && window.clustarr.modal;
    if (m && typeof m.ownsPop === "function" && m.ownsPop(e)) return;
    var to = here();
    if (to === shown) return;
    shown = to;
    number();
  });
  // A disclosure names its panel open or closed (R4-lens-input-8): the
  // vendored collapsible.js takes aria-controls from a trigger as it
  // closes (Base UI unmounts a closed panel), but our panels stay in the
  // document, hidden, under a stable id (views.disclosureTrigger; series.templ
  // expandTrigger's rows too). The
  // toggle's event comes before collapsible.js applies it, so the name is
  // written back in a microtask, once the close has taken it.
  document.addEventListener("collapsible-open-change", function (e) {
    var root = e.target;
    if (!root || !root.querySelectorAll) return;
    Promise.resolve().then(function () {
      root.querySelectorAll(":is([data-disclosure], [data-disclosure-row])[data-templ-controls]").forEach(function (t) {
        var id = t.getAttribute("data-templ-controls");
        if (document.getElementById(id) && t.getAttribute("aria-controls") !== id) t.setAttribute("aria-controls", id);
      });
    });
  });
  // A Back or Forward htmx must ask the server for (its snapshot gone)
  // replaces the whole body: the server answers htmx's history restore
  // (HX-History-Restore-Request) with the whole page, as a navigation
  // (ui/series.go isHTMX; R4-carried-review-726-10).
  // detached is whether an answer's #page-body target has left the
  // document: a history restore redrew the body under it.
  function detached(d) {
    return !!(d && d.target && d.target.id === "page-body" && d.target.isConnected === false);
  }
  // Only the latest navigation's answer is swapped, before any other
  // listener sees it (lens.js, library.js): no body, no title, no history
  // entry, no out-of-band part. Nor is an answer whose #page-body is no
  // longer in the document, whatever its number.
  document.addEventListener(
    "htmx:beforeSwap",
    function (e) {
      if (!superseded(e.detail) && !detached(e.detail)) return;
      e.detail.shouldSwap = false;
      e.preventDefault();
      e.stopImmediatePropagation();
    },
    true,
  );

  // A boosted answer that is not one of the shell's pages, or an error, is
  // loaded whole: the browser shows it as a navigation would.
  document.addEventListener("htmx:beforeSwap", function (e) {
    var d = e.detail;
    if (!ours(d)) return;
    var xhr = d.xhr;
    if (xhr.status < 400 && (!d.shouldSwap || d.serverResponse.indexOf('id="page-body"') >= 0)) return;
    d.shouldSwap = false;
    window.location.assign(xhr.responseURL || d.requestConfig.path);
  });
  // So is one that never answered, unless another navigation replaced it.
  ["htmx:sendError", "htmx:timeout"].forEach(function (name) {
    document.addEventListener(name, function (e) {
      if (ours(e.detail) && !superseded(e.detail)) window.location.assign(e.detail.requestConfig.path);
    });
  });
})();
