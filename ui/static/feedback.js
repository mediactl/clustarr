// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
/*
 * What a request is doing, and how it went, for every page (2026-11-17).
 *
 *  - A navigation in flight (a request whose target is #page-body) sets
 *    data-navigating on <html> after 150ms, or as soon as its swap begins,
 *    which draws the gold line along the top bar's foot, and aria-busy on
 *    the page body, until the new page has settled: most of a large
 *    page's switch is the browser building it after the answer came
 *    (2026-12-02: Movies answered in 84 ms and painted at 1,040 ms), and
 *    the line had gone at the answer. A library tab filling its grid
 *    (library.js) sets the line to the share of cards that have arrived
 *    (window.clustarrProgress, data-progress) and ends it when the grid is
 *    whole. The line runs to the end and fades (data-nav-done). A poll or
 *    an action never targets #page-body, so nothing flashes for them.
 *  - A request that failed says so in a toast (a sheet's save in the sheet,
 *    sheetFailure): htmx swaps no error status,
 *    so a failed poll or fragment was silent everywhere. One toast, updated
 *    in place, however many requests fail.
 *  - #page-refresh, which redraws the page body after an action changed
 *    what it shows (HX-Trigger: page-changed), asks as a navigation would:
 *    some page URLs answer htmx a fragment, and the preload cache must not
 *    answer.
 *  - Polls pause in a hidden tab (views.pollTrigger) and are woken here when
 *    the tab shows again.
 *
 * Every listener ignores a preload: the preload extension cancels those
 * after the DOM listeners ran, and no afterRequest follows.
 */
(function () {
  function preloaded(e) {
    var h = e.detail && e.detail.requestConfig && e.detail.requestConfig.headers;
    return !!h && h["HX-Preloaded"] === "true";
  }
  function isNav(e) {
    return e.detail && e.detail.target && e.detail.target.id === "page-body";
  }

  var root = document.documentElement;
  var timer = null;
  var finishing = null;
  var navInFlight = false;
  function show() {
    clearTimeout(timer);
    timer = null;
    clearTimeout(finishing);
    root.removeAttribute("data-nav-done");
    root.setAttribute("data-navigating", "");
    var body = document.getElementById("page-body");
    if (body) body.setAttribute("aria-busy", "true");
  }
  function done() {
    clearTimeout(timer);
    timer = null;
    var body = document.getElementById("page-body");
    if (body) body.removeAttribute("aria-busy");
    if (!root.hasAttribute("data-navigating")) return;
    root.removeAttribute("data-navigating");
    root.removeAttribute("data-progress");
    root.setAttribute("data-nav-done", "");
    finishing = setTimeout(function () {
      root.removeAttribute("data-nav-done");
    }, 450);
  }
  window.clustarrProgress = {
    // set shows a fraction of the work done, now.
    set: function (fraction) {
      show();
      var f = Math.min(Math.max(fraction, 0), 1);
      // On the line itself, never <html>: an inherited custom property
      // changed there restyles the whole document (about 115 ms on Movies'
      // 20,000 nodes), and a fill moves it at every slice (2026-12-08).
      var line = document.getElementById("nav-progress");
      (line || root).style.setProperty("--nav-progress", String(0.1 + 0.85 * f));
      if (!root.hasAttribute("data-progress")) root.setAttribute("data-progress", "");
    },
    // fillDone ends a fill's line unless a navigation has started since.
    fillDone: function () {
      if (!navInFlight) done();
    },
  };
  document.addEventListener("htmx:beforeRequest", function (e) {
    // A navigation library.js answers from its kept tab is never sent.
    if (e.defaultPrevented || preloaded(e) || !isNav(e)) return;
    navInFlight = true;
    clearTimeout(timer);
    timer = setTimeout(show, 150);
  });
  // The answer is in: building the page is the rest of the wait.
  document.addEventListener("htmx:beforeSwap", function (e) {
    if (isNav(e) && navInFlight && timer !== null) show();
  });
  document.addEventListener("htmx:afterRequest", function (e) {
    // A failed or empty answer swaps nothing: the navigation ends here.
    if (isNav(e) && !(e.detail && e.detail.successful)) {
      navInFlight = false;
      done();
    }
  });
  // The page a navigation brings fades in (#page-body[data-entering], its
  // content); a redraw of the same page after an action (#page-refresh)
  // does not.
  document.addEventListener("htmx:afterSwap", function (e) {
    if (!isNav(e)) return;
    var elt = e.detail.requestConfig && e.detail.requestConfig.elt;
    if (elt && elt.id === "page-refresh") return;
    var body = document.getElementById("page-body");
    if (!body) return;
    body.setAttribute("data-entering", "");
    // The content's fade (input.css): not another animation in the page.
    body.addEventListener("animationend", function entered(ev) {
      if (ev.animationName !== "page-enter") return;
      body.removeEventListener("animationend", entered);
      body.removeAttribute("data-entering");
    });
  });
  document.addEventListener("htmx:afterSettle", function (e) {
    if (!isNav(e)) return;
    navInFlight = false;
    // A library tab filling its grid keeps the line (library.js).
    if (document.querySelector("#page-body [data-filling]")) return;
    done();
  });

  // quiet is a request whose element says its own failure
  // (data-feedback="none", the Hubs reorder handle: R2-content-B3).
  function quiet(e) {
    var elt = e.detail && e.detail.elt;
    return !!(elt && elt.closest && elt.closest('[data-feedback="none"]'));
  }
  function fail(title, description) {
    if (!window.templ || !window.templ.toast) return;
    window.templ.toast.add({ id: "request-error", type: "error", timeout: 12000, title: title, description: description || "" });
  }
  // A region that says its own failure: a target marked data-failed-template="<a template's id>"
  // takes that <template>'s content when its request fails with no answer to swap (an error
  // status, no connection, a timeout), in place of the toast. Add New's results show "Search
  // Failed" with Try Again; an Add New hit's sheet its error at the top of its body, focused
  // (2026-12-08, R1-add-flow-8 and the designer's ruling R2-overlay-B3).
  function ownFailure(e) {
    var t = e.detail && e.detail.target;
    var id = t && t.getAttribute && t.getAttribute("data-failed-template");
    if (preloaded(e) || !id) return false;
    var tpl = document.getElementById(id);
    if (!tpl || tpl.tagName !== "TEMPLATE") return false;
    t.replaceChildren(tpl.content.cloneNode(true));
    if (window.htmx) window.htmx.process(t);
    var err = t.querySelector("[data-form-error]");
    if (err) {
      var b = err.closest("[data-modal-body]");
      if (b) b.scrollTop = 0;
      err.focus({ preventScroll: true });
    }
    return true;
  }
  // A failed save lands in its sheet (the designer's ruling R3-overlay-B2, 2026-12-08; style guide
  // §4.5.4, Closing): a form, or the form's verb, inside an open sheet whose request failed with no
  // answer to swap, and whose target has no template of its own (Add New's keeps its own), fills
  // the sheet's error slot (views.sheetError, [data-sheet-error]) from the slot's <template>, says
  // why, scrolls the body to the top and focuses the slot. No toast covers the fields being
  // corrected; the sheet and every value stay.
  var LAYER = '[data-slot="dialog-content"][data-open]';
  function why(e) {
    var xhr = e.detail && e.detail.xhr;
    var status = xhr ? xhr.status : 0;
    if (e.type === "htmx:timeout") return "Clustarr did not answer in time.";
    if (e.type === "htmx:sendError" || !status) return "Could not reach Clustarr.";
    var title = "Clustarr answered " + status + ".";
    if (status === 403) title = "Not allowed.";
    else if (status === 404) title = "Not found.";
    else if (status === 409) title = "It changed in the meantime.";
    var text = "";
    if (/^text\/plain/.test(xhr.getResponseHeader("Content-Type") || "") && xhr.responseText.length < 300) text = xhr.responseText.trim();
    return text ? title + " " + text : title;
  }
  function sheetFailure(e) {
    var elt = e.detail && e.detail.elt;
    if (preloaded(e) || !elt || !elt.closest) return false;
    var t = e.detail.target;
    if (t && t.getAttribute && t.getAttribute("data-failed-template")) return false;
    if (!(elt.tagName === "FORM" || elt.matches('[type="submit"]'))) return false;
    var sheet = elt.closest(LAYER);
    if (!sheet && elt.form) sheet = elt.form.closest(LAYER);
    var slot = sheet && sheet.querySelector("[data-sheet-error][data-failed-template]");
    if (!slot) return false;
    // The slot's own template, its sibling in the sheet: never a document-wide lookup by id.
    var id = slot.getAttribute("data-failed-template");
    var tpl = null;
    for (var n = slot.nextElementSibling; n; n = n.nextElementSibling) if (n.tagName === "TEMPLATE" && n.id === id) { tpl = n; break; }
    if (!tpl) return false;
    slot.replaceChildren(tpl.content.cloneNode(true));
    var d = slot.querySelector('[data-slot="alert-description"]');
    if (d) d.textContent = "It was not saved. " + why(e);
    var b = slot.closest("[data-modal-body]");
    if (b) b.scrollTop = 0;
    slot.focus({ preventScroll: true });
    return true;
  }
  // The slot speaks of the last try only: a new request from its sheet empties it.
  document.addEventListener("htmx:beforeRequest", function (e) {
    var elt = e.detail && e.detail.elt;
    if (e.defaultPrevented || preloaded(e) || !elt || !elt.closest || !(elt.tagName === "FORM" || elt.matches('[type="submit"]'))) return;
    var sheet = elt.closest(LAYER) || (elt.form && elt.form.closest(LAYER));
    var slot = sheet && sheet.querySelector("[data-sheet-error]");
    if (slot && slot.firstChild) slot.replaceChildren();
  });
  document.addEventListener("htmx:timeout", function (e) {
    if (ownFailure(e)) return;
    if (!quiet(e)) sheetFailure(e);
  });
  // A field whose results are in the page (Add New's search, data-history-value) writes what was
  // typed into its value attribute before htmx snapshots the page, so Back shows the query beside
  // the results it found, never an empty box over them (R1-add-flow-6).
  document.addEventListener("htmx:beforeHistorySave", function () {
    document.querySelectorAll("input[data-history-value]").forEach(function (i) { i.setAttribute("value", i.value); });
  });
  document.addEventListener("htmx:responseError", function (e) {
    if (ownFailure(e)) return;
    if (preloaded(e) || quiet(e)) return;
    if (sheetFailure(e)) return;
    var xhr = e.detail && e.detail.xhr;
    var status = xhr ? xhr.status : 0;
    var title = "Clustarr answered " + status;
    if (status === 404) title = "Not found";
    else if (status === 403) title = "Not allowed";
    else if (status === 409) title = "It changed in the meantime";
    var text = "";
    if (xhr && /^text\/plain/.test(xhr.getResponseHeader("Content-Type") || "") && xhr.responseText.length < 300) text = xhr.responseText.trim();
    fail(title, text);
  });
  document.addEventListener("htmx:sendError", function (e) {
    if (ownFailure(e)) return;
    if (preloaded(e) || quiet(e)) return;
    if (sheetFailure(e)) return;
    fail("Could not reach Clustarr", "");
  });

  document.addEventListener("htmx:configRequest", function (e) {
    if (!e.detail || !e.detail.elt || e.detail.elt.id !== "page-refresh") return;
    e.detail.path = window.location.pathname + window.location.search;
    e.detail.headers["HX-Request"] = "false";
    e.detail.headers["Cache-Control"] = "no-cache";
  });

  document.addEventListener("visibilitychange", function () {
    if (!document.hidden && window.htmx) window.htmx.trigger(document.body, "shell:visible");
  });
})();
