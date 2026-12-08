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
 */
(function () {
  "use strict";
  var EVENT = "clustarr:navigate";
  var AIM = {
    "hx-target": "#page-body",
    "hx-select": "#page-body",
    "hx-select-oob": "#app-nav,#app-nav-foot,#app-tabbar,#header-find", // views.ShellOOB
    "hx-swap": "outerHTML",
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

  window.addEventListener("click", function (e) {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    var a = e.target && e.target.closest ? e.target.closest("a[href]") : null;
    if (!a || a.getAttribute("hx-trigger") !== EVENT) return;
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
  ["htmx:sendError", "htmx:timeout"].forEach(function (name) {
    document.addEventListener(name, function (e) {
      if (ours(e.detail)) window.location.assign(e.detail.requestConfig.path);
    });
  });
})();
