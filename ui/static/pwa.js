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
    },
    true,
  );
})();
