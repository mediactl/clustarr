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

  // This file is the only writer of html[data-navigating], [data-progress]
  // and [data-nav-done], and of #page-body[aria-busy] (2026-12-13,
  // R4-shell-nav-1: library.js wrote them for a Back it waited on, and a
  // fill a cache-hit Back abandoned left the line on the page returned to).
  // The line belongs to one of three owners at a time: a navigation in
  // flight (navInFlight), a Back or Forward htmx asks the server for
  // (popPending, library.js's start()), or a library tab's fill
  // (fillHeld, set()). Each owner's end ends it unless another holds it.
  var root = document.documentElement;
  var timer = null;
  var finishing = null;
  var navInFlight = false;
  var popPending = false;
  var fillHeld = false;
  // show writes <html> and #page-body only on a change: a fill calls it at
  // every slice (set), and a write of the value already held is still a
  // mutation and an invalidation of the root (R6-closeout-review-9).
  function show() {
    clearTimeout(timer);
    timer = null;
    clearTimeout(finishing);
    if (root.hasAttribute("data-nav-done")) root.removeAttribute("data-nav-done");
    if (!root.hasAttribute("data-navigating")) root.setAttribute("data-navigating", "");
    var body = document.getElementById("page-body");
    if (body && body.getAttribute("aria-busy") !== "true") body.setAttribute("aria-busy", "true");
  }
  function done() {
    clearTimeout(timer);
    timer = null;
    fillHeld = false;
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
  // indeterminate gives the line back to a navigation or a pop pending:
  // no fraction, the running line.
  function indeterminate() {
    fillHeld = false;
    root.removeAttribute("data-progress");
  }
  // fillGone ends the fill's hold: the line stays a pending navigation's
  // or pop's, else it ends now.
  function fillGone() {
    if (navInFlight || popPending) indeterminate();
    else done();
  }
  window.clustarrProgress = {
    // start shows a navigation's line for a Back or Forward that htmx asks
    // the server for (library.js), after 150 ms as a press's; end ends it.
    start: function () {
      popPending = true;
      clearTimeout(timer);
      timer = setTimeout(show, 150);
    },
    // end is the pop's answer in, or the pop dropped (a press, a later
    // pop, a kept tab put back, no answer): its line ends unless a
    // navigation or a fill holds it.
    end: function () {
      if (!popPending) return;
      popPending = false;
      if (navInFlight) return;
      if (fillHeld && document.querySelector("#page-body [data-filling]")) {
        clearTimeout(timer);
        timer = null;
        return;
      }
      done();
    },
    // set shows a fraction of the work done, now: a fill of the page shown
    // (library.js never calls it for a kept tab's).
    set: function (fraction) {
      show();
      fillHeld = true;
      var f = Math.min(Math.max(fraction, 0), 1);
      // On the line itself, never <html>: an inherited custom property
      // changed there restyles the whole document (about 115 ms on Movies'
      // 20,000 nodes), and a fill moves it at every slice (2026-12-08).
      var line = document.getElementById("nav-progress");
      (line || root).style.setProperty("--nav-progress", String(0.1 + 0.85 * f));
      if (!root.hasAttribute("data-progress")) root.setAttribute("data-progress", "");
    },
    // fillDone ends a fill's line unless a navigation or a pop has started
    // since, whose indeterminate line it becomes.
    fillDone: fillGone,
    // release is the fill giving the line up unfinished (its tab kept, or
    // left by a Back): the same end.
    release: fillGone,
  };
  // The line is tied to its navigation's request (the designer, R5-shell-nav-4, 2026-12-14).
  // navXhr is the #page-body request on the wire. Whatever ends it -- an abort (a later press, a
  // Back), a send abort, a timeout, an error -- ends the line at that xhr's loadend, which the xhr
  // raises however it ends: htmx raises its own events on the request's element, and a Back that
  // redrew the body under a request had taken that element (and the page body its settle names)
  // out of the document, where nothing here heard them, so the line stood for good. An answer that
  // came keeps the line until its page settles. navEnd is the line's end for a navigation that
  // brought no page: a pop's or a fill's line goes on, else it ends.
  var navXhr = null;
  function navEnd() {
    navInFlight = false;
    if (popPending) indeterminate();
    else if (fillHeld && document.querySelector("#page-body [data-filling]")) {
      clearTimeout(timer);
      timer = null;
    } else done();
  }
  function onNavLoadend(e) {
    var xhr = e.target;
    if (xhr !== navXhr) return;
    navXhr = null;
    if (xhr.status >= 200 && xhr.status < 400) return;
    navEnd();
  }
  document.addEventListener("htmx:beforeRequest", function (e) {
    // A navigation library.js answers from its kept tab is never sent.
    if (e.defaultPrevented || preloaded(e) || !isNav(e)) return;
    navInFlight = true;
    clearTimeout(timer);
    timer = setTimeout(show, 150);
  });
  // Sent: a request another listener stopped at htmx:beforeRequest never is, and holds nothing.
  document.addEventListener("htmx:beforeSend", function (e) {
    var xhr = e.detail && e.detail.xhr;
    if (preloaded(e) || !isNav(e) || !navInFlight || !xhr || !xhr.addEventListener) return;
    navXhr = xhr;
    xhr.addEventListener("loadend", onNavLoadend);
  });
  // The answer is in: building the page is the rest of the wait.
  document.addEventListener("htmx:beforeSwap", function (e) {
    if (isNav(e) && navInFlight && timer !== null) show();
  });
  document.addEventListener("htmx:afterRequest", function (e) {
    // A failed or empty answer swaps nothing: the navigation ends here (when it is the one the
    // line is for: a press that replaced it has the line now).
    var xhr = e.detail && e.detail.xhr;
    if (isNav(e) && !(e.detail && e.detail.successful) && (!navXhr || xhr === navXhr)) {
      navXhr = null;
      navEnd();
    }
  });
  // A Back or Forward with no #page-body request on the wire ends the line a navigation held:
  // its page's settle, if it was still to come, went with the page the pop replaced. A sheet's
  // own entry (modal.js) is no navigation.
  window.addEventListener("popstate", function (e) {
    if (e.state && e.state.modal) return;
    if (navXhr && navXhr.readyState !== 4) return;
    navXhr = null;
    if (navInFlight) navEnd();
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
  // A Back or Forward htmx restored (from its cache in the pop's task, or
  // the server's answer): the line ends unless a navigation is in flight
  // or the restored page's grid fills (library.js, earlier in this event,
  // has taken its manifest and set the line).
  document.addEventListener("htmx:historyRestore", function () {
    popPending = false;
    // Only a request still on the wire holds the line past a restore; a navigation whose answer
    // was swapped into the page the restore replaced settles nowhere.
    if (navXhr && navXhr.readyState !== 4) return;
    navXhr = null;
    navInFlight = false;
    if (fillHeld && document.querySelector("#page-body [data-filling]")) return;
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
    if (gone(t)) return goneFailure(e, t);
    holdFrame(t);
    t.replaceChildren(tpl.content.cloneNode(true));
    if (window.htmx) window.htmx.process(t);
    // Add New's search says "Search Failed" to a screen reader too (its status line, in the page shown).
    var line = id === "add-search-failed" && (document.getElementById("page-body") || document).querySelector("#add-status");
    if (line) line.textContent = "Search Failed";
    var err = t.querySelector("[data-form-error]");
    if (err) {
      toTop(err.closest("[data-modal-body]"));
      err.focus({ preventScroll: true });
    }
    return true;
  }
  // A presented sheet's frame holds when its error slot fills (the designer's ruling R5-add-flow-1,
  // 2026-12-14; style guide §4.5.4, "A failure lands in the sheet"). A sheet is as tall as its
  // content, so an error put above the form grew it upward: the bar, Cancel and the verb rose 106 px
  // under the finger that had pressed Add. Just before anything fills a [data-sheet-error] or
  // [data-add-error] slot in an open sheet (the server's FormError retargeted into it, or a no-answer
  // fill here), the sheet takes its present height in px (data-frame-held), so the body scrolls
  // under a bar that stays where it is. Its close and its next open let the frame go.
  var SLOT = "[data-sheet-error], [data-add-error]";
  // gone: the slot is in a sheet that is no longer open (the person left it while the request was
  // in flight): its answer is a toast (the designer's ruling R6-add-flow-2, 2026-12-14).
  function gone(el) {
    var slot = el && el.closest && el.closest(SLOT);
    var sheet = slot && slot.closest('[data-slot="dialog-content"]');
    return !!sheet && !sheet.hasAttribute("data-open");
  }
  // goneFailure: the sheet left before the failure came: a toast, and the slot stays empty. The
  // no-answer sentence is the status's own: "Not allowed." for a 403, else the connection's.
  function goneFailure(e, slot) {
    var st = e.detail.xhr ? e.detail.xhr.status : 0;
    slot.replaceChildren();
    fail(failTitle(e) || "Not Saved", st === 403 ? "Not allowed." : "Check your connection and try again.");
    return true;
  }
  function holdFrame(el) {
    var slot = el && el.closest && el.closest(SLOT);
    var sheet = slot && slot.closest('[data-slot="dialog-content"][data-open]');
    if (!sheet) return;
    // The laid-out height, not a transform's: a sheet still scaling in reads smaller on screen.
    var r = sheet.getBoundingClientRect().height;
    var h = Math.abs(r - sheet.offsetHeight) < 1 ? r : sheet.offsetHeight;
    if (!h) return;
    sheet.style.height = h + "px";
    sheet.setAttribute("data-frame-held", "");
  }
  function releaseFrame(sheet) {
    if (!sheet || !sheet.hasAttribute || !sheet.hasAttribute("data-frame-held")) return;
    sheet.style.removeProperty("height");
    sheet.removeAttribute("data-frame-held");
  }
  document.addEventListener("htmx:beforeSwap", function (e) {
    var d = e.detail;
    if (!d || !d.shouldSwap || !gone(d.target)) return;
    // The refusal the server wrote for a sheet that has left: its reason is the toast's text.
    var doc = document.createElement("template");
    doc.innerHTML = d.serverResponse || "";
    var why = doc.content.querySelector('[data-form-error] [data-slot="alert-description"]');
    var form = d.target.closest("[data-fail-title]");
    d.shouldSwap = false;
    d.target.replaceChildren();
    fail((form && form.getAttribute("data-fail-title")) || "Not Saved", why ? why.textContent.trim() : "");
  });
  document.addEventListener("htmx:beforeSwap", function (e) {
    if (e.detail && e.detail.shouldSwap) holdFrame(e.detail.target);
  });
  document.addEventListener("dialog-close", function (e) { releaseFrame(e.target); });
  document.addEventListener("dialog-open-change", function (e) {
    if (e.detail && e.detail.open) releaseFrame(e.target);
  });
  // The error is read from the body's top: scrolled there smoothly, at once under reduced motion.
  function toTop(b) {
    if (!b) return;
    var still = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (b.scrollTo) b.scrollTo({ top: 0, behavior: still ? "auto" : "smooth" });
    else b.scrollTop = 0;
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
    holdFrame(slot);
    slot.replaceChildren(tpl.content.cloneNode(true));
    var d = slot.querySelector('[data-slot="alert-description"]');
    if (d) d.textContent = "It was not saved. " + why(e);
    toTop(slot.closest("[data-modal-body]"));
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
  // A form that names its failure (data-fail-title, the Delete alert's "Not Deleted"): its toast
  // takes that title, and the description is why ("Not allowed." for a 403 with no body), as the
  // server's own refusal reads (R4-carried-item-video-2).
  function failTitle(e) {
    var elt = e.detail && e.detail.elt;
    var f = elt && elt.closest && elt.closest("[data-fail-title]");
    return f ? f.getAttribute("data-fail-title") : "";
  }
  document.addEventListener("htmx:responseError", function (e) {
    if (ownFailure(e)) return;
    if (preloaded(e) || quiet(e)) return;
    if (sheetFailure(e)) return;
    var own = failTitle(e);
    if (own) { fail(own, why(e)); return; }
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
    var own = failTitle(e);
    fail(own || "Could not reach Clustarr", own ? why(e) : "");
  });

  // A form whose request makes another control busy (data-busy-for, a selector: the Delete alert's
  // form names the page's "…", [data-act-more], [data-act-overflow]): every visible match takes the
  // one busy look, modal.css's [data-opening] with aria-busy, from the request to its answer, and a
  // failure (no answer, or an answer that is a refusal, [data-action-error]) puts the focus back on
  // the visible one (R4-carried-review-726-9: it was inline script in the view and a second dim).
  // Looked up in the page shown, never a kept tab's copy.
  function busyFor(e) {
    var elt = e.detail && e.detail.elt;
    var f = elt && elt.closest && elt.closest("[data-busy-for]");
    if (!f) return [];
    var scope = document.getElementById("page-body") || document;
    var out = [];
    scope.querySelectorAll(f.getAttribute("data-busy-for")).forEach(function (el) {
      if (el.getClientRects().length) out.push(el);
    });
    return out;
  }
  document.addEventListener("htmx:beforeRequest", function (e) {
    if (e.defaultPrevented || preloaded(e)) return;
    busyFor(e).forEach(function (el) {
      el.setAttribute("data-opening", "");
      el.setAttribute("aria-busy", "true");
    });
  });
  document.addEventListener("htmx:afterRequest", function (e) {
    if (preloaded(e)) return;
    var els = busyFor(e);
    var elt = e.detail && e.detail.elt;
    var f = elt && elt.closest && elt.closest("[data-busy-for]");
    if (f) {
      // Every match, shown or not: a width change while it was on its way cannot leave one dim.
      var scope = document.getElementById("page-body") || document;
      scope.querySelectorAll(f.getAttribute("data-busy-for")).forEach(function (el) {
        el.removeAttribute("data-opening");
        el.removeAttribute("aria-busy");
      });
    }
    var t = e.detail && e.detail.target;
    var refused = !(e.detail && e.detail.successful) || !!(t && t.querySelector && t.querySelector("[data-action-error]"));
    if (refused && els.length) els[0].focus({ preventScroll: true });
  });

  // The focus stays with the pressed control (the designer's ruling R6-item-video-2, 2026-12-14).
  // A request that disables or replaces the control that was pressed leaves the focus on <body>, and
  // the next Tab started from the page's top. At htmx:beforeRequest the focused control is noted (the
  // request's element, inside it, or the form's submitter), with whether it showed :focus-visible;
  // when the request ends (answered, refused, no answer) and two frames have passed, it is focused
  // again if the focus is still on <body>, no layer opened meanwhile and the page did not navigate:
  // the control itself, else its replacement (the same id, else the form's same name and value or
  // data-action, else the form's first button), else a menu's trigger. A sheet's requests (modal.js
  // homes those, and a FormError takes the focus there) and navigations are not noted.
  var held = new WeakMap();
  var LAYERS = '[data-slot="dialog-content"][data-open], [data-slot="alert-dialog-content"][data-open], [data-sheet-pending]';
  function seen(el) { return !!(el && el.getClientRects && el.getClientRects().length && !el.disabled); }
  function keepFocus(e) {
    var elt = e.detail && e.detail.elt;
    var t = e.detail && e.detail.target;
    var ae = document.activeElement;
    if (e.defaultPrevented || preloaded(e) || !elt || !elt.closest || !ae || ae === document.body) return;
    if (isNav(e) || (t && t.closest && t.closest("#modal, [data-sheet-error], [data-add-error]"))) return;
    if (elt.closest('[data-slot="dialog-content"], [data-slot="alert-dialog-content"], #modal')) return;
    var rc = e.detail.requestConfig;
    var ev = rc && rc.triggeringEvent;
    var sub = ev && ev.submitter;
    if (!(ae === elt || elt.contains(ae) || ae === sub)) return;
    var form = ae.form || ae.closest("form");
    var menu = ae.closest && ae.closest('[role="menu"]');
    var fv = false;
    try { fv = ae.matches(":focus-visible"); } catch (_) { /* old engines: no ring */ }
    held.set(elt, {
      el: ae, id: ae.id, formId: form ? form.id : "", name: ae.getAttribute("name"), value: ae.getAttribute("value"),
      action: ae.getAttribute("data-action"), menuId: menu ? menu.id : "", fv: fv,
      href: location.href, layers: document.querySelectorAll(LAYERS).length,
    });
  }
  function replacement(n) {
    if (n.el.isConnected && seen(n.el)) return n.el;
    var scope = document.getElementById("page-body") || document;
    if (n.menuId) {
      var trig = scope.querySelector('[aria-controls="' + n.menuId + '"], [data-templ-controls="' + n.menuId + '"]') ||
        document.querySelector('[aria-controls="' + n.menuId + '"], [data-templ-controls="' + n.menuId + '"]');
      if (seen(trig)) return trig;
    }
    var el = n.id ? scope.querySelector("#" + CSS.escape(n.id)) : null;
    if (seen(el)) return el;
    var f = n.formId ? scope.querySelector("#" + CSS.escape(n.formId)) : null;
    if (!f) return null;
    var sel = [];
    if (n.name && n.value !== null) sel.push('[name="' + CSS.escape(n.name) + '"][value="' + CSS.escape(n.value) + '"]');
    if (n.action) sel.push('[data-action="' + CSS.escape(n.action) + '"]');
    for (var i = 0; i < sel.length; i++) {
      var m = f.querySelector(sel[i]);
      if (seen(m)) return m;
    }
    var b = Array.prototype.find.call(f.querySelectorAll("button"), seen);
    return b || null;
  }
  function restoreFocus(e) {
    var elt = e.detail && e.detail.elt;
    var n = elt && held.get(elt);
    if (!n) return;
    held.delete(elt);
    requestAnimationFrame(function () {
      requestAnimationFrame(function () {
        var ae = document.activeElement;
        if (ae && ae !== document.body) return;
        if (location.href !== n.href || document.querySelectorAll(LAYERS).length > n.layers) return;
        var to = replacement(n);
        if (to) to.focus({ preventScroll: true, focusVisible: n.fv });
      });
    });
  }
  document.addEventListener("htmx:beforeRequest", keepFocus);
  ["htmx:afterRequest", "htmx:sendError", "htmx:timeout", "htmx:abort"].forEach(function (name) {
    document.addEventListener(name, restoreFocus);
  });

  // Presenting a sheet, an alert or a pending frame closes the toasts on screen, through the
  // toast's own close (R4-lens-bottom-3: a refusal's toast stood over a sheet's lower fields). A
  // sheet is html[data-with-dialog] (the page facts) and a pending frame
  // html[data-with-pending-sheet] (modal.js) going on; an alert is the dialog runtime's open. A
  // toast raised while a layer is up shows as usual.
  // A toast closed by a layer fades where it stands (the designer's ruling
  // R5-carried-overlay-B2-regression-1, 2026-12-14): its own exit is a slide
  // down at full opacity, and at z 85 it crossed the rising sheet's fields for
  // half a second. Each open toast is marked data-layer-dismissed, with the
  // transform it has now (--toast-held-transform), before the vendored close;
  // input.css fades it over --dur-1 in place. A toast closed by its timeout,
  // its swipe or its own close keeps the component's exit.
  //
  // Where it stands includes the viewport's foot: on a phone the layer's fact moves --foot-clear from
  // the tab bar to the home indicator (input.css), which would drop the fading toast 46 px. The fact
  // is already on when its observer runs, so the viewport's foot is noted while a toast shows and no
  // layer is up (at the toast's arrival, a foot bar's fact, a resize) and held, inline, until the
  // dismissed toasts have left; a toast raised over the layer stands at the layer's foot after that.
  var stand = "";
  function viewport() { return document.querySelector('[data-slot="toast-viewport"]'); }
  function layerUp() { return LAYER_FACTS.some(function (a) { return root.hasAttribute(a); }); }
  function noteStand() {
    var v = viewport();
    if (!v || v.hasAttribute("data-foot-held") || layerUp()) return;
    stand = v.querySelector('[data-slot="toast"]') ? getComputedStyle(v).bottom : "";
  }
  function holdStand(v) {
    if (!v || !stand || v.hasAttribute("data-foot-held")) return;
    v.style.bottom = stand;
    v.setAttribute("data-foot-held", "");
    var gone = new MutationObserver(function () {
      if (v.querySelector("[data-layer-dismissed]")) return;
      gone.disconnect();
      v.style.removeProperty("bottom");
      v.removeAttribute("data-foot-held");
    });
    gone.observe(v, { childList: true });
  }
  function closeToasts() {
    if (!window.templ || !window.templ.toast) return;
    var open = document.querySelectorAll('[data-slot="toast"]:not([data-ending-style])');
    open.forEach(function (t) {
      var m = getComputedStyle(t).transform;
      t.style.setProperty("--toast-held-transform", m && m !== "none" ? m : "none");
      t.setAttribute("data-layer-dismissed", "");
    });
    if (open.length) holdStand(viewport());
    window.templ.toast.close();
  }
  var LAYER_FACTS = ["data-with-dialog", "data-with-pending-sheet"];
  var FOOT_FACTS = ["data-with-bottom-bar", "data-with-bulk-bar", "data-with-selection-bar"];
  var factsOn = LAYER_FACTS.map(function (a) { return root.hasAttribute(a); });
  new MutationObserver(function () {
    var now = LAYER_FACTS.map(function (a) { return root.hasAttribute(a); });
    var rose = now.some(function (on, i) { return on && !factsOn[i]; });
    factsOn = now;
    if (rose) closeToasts();
    else noteStand();
  }).observe(root, { attributes: true, attributeFilter: LAYER_FACTS.concat(FOOT_FACTS) });
  window.addEventListener("resize", noteStand, { passive: true });
  // A toast's arrival: the component's add, wrapped once it has loaded (it loads after this file).
  function wrapToast() {
    var api = window.templ && window.templ.toast;
    if (!api || !api.add || api.add.__noted) return;
    var add = api.add;
    api.add = function () {
      var id = add.apply(this, arguments);
      requestAnimationFrame(noteStand);
      return id;
    };
    api.add.__noted = true;
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", wrapToast);
  else wrapToast();
  window.addEventListener("load", wrapToast);
  document.addEventListener("dialog-open-change", function (e) {
    var t = e.target;
    if (e.defaultPrevented || !(e.detail && e.detail.open) || !t || !t.matches || !t.matches('[role="alertdialog"]')) return;
    // After the runtime's own handling of the request: only an alert that did open.
    setTimeout(function () { if (t.hasAttribute("data-open")) closeToasts(); }, 0);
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
