// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
/*
 * The sidebar's pages, fetched once per navigation (2026-12-02; owner: "both
 * clicking and hovering over a nav element appears to call the htmx endpoint
 * for a page. I don't think we need both ... should dynamically load the
 * preloaded htmx when the navigation is clicked").
 *
 * A section page's row ([data-nav-preload], views.navAttrs; a boosted
 * link, boost.js) is fetched when the pointer rests on it for HOVER_MS, or
 * at once when it is pressed, and the answer is kept here, in the page, for
 * TTL_MS. The click's own request is then never sent: at htmx:beforeSend
 * its XMLHttpRequest is answered from that fetch -- still in flight or done
 * -- so htmx swaps, pushes the URL and raises its events exactly as for an
 * answer off the network. An answer serves one click; a fetch that failed
 * lets the click's request go after all.
 *
 * Until then the rows carried the htmx preload extension, which fetched on
 * hover into the browser's HTTP cache (the page's Cache-Control: private,
 * max-age=10) for the click to find there: a click after ten seconds, or a
 * touch whose click came before the preload had answered, fetched the page a
 * second time, and every row the pointer crossed for 100 ms was fetched.
 *
 * Nothing is fetched for the page shown, for the library tab library.js
 * keeps (window.clustarrKeptURL), or twice while an answer is kept. A
 * request that is not a GET (an action) forgets every answer, as it may
 * have changed them.
 */
(function () {
  "use strict";
  var HOVER_MS = 120;
  var TTL_MS = 10000;
  var MAX = 6;
  var answers = new Map(); // path -> { at, promise }

  function pathOf(url) {
    var a = document.createElement("a");
    a.href = url;
    return a.pathname + a.search;
  }
  function kept(path) {
    var e = answers.get(path);
    if (e && performance.now() - e.at < TTL_MS) return e;
    if (e) answers.delete(path);
    return null;
  }
  function fetchPage(path) {
    if (kept(path)) return;
    var entry = { at: performance.now(), promise: null };
    entry.promise = fetch(path, {
      credentials: "same-origin",
      // As htmx asks for a boosted row's page, target and all: the server
      // answers a boosted request the whole page (ui/series.go's isHTMX),
      // and the service worker keeps a page body by the target (ui/sw.js).
      headers: {
        "HX-Request": "true",
        "HX-Boosted": "true",
        "HX-Target": "page-body",
        "HX-Preloaded": "true",
        "HX-Current-URL": window.location.href,
      },
    }).then(function (r) {
      if (!r.ok) throw new Error("navcache: " + r.status);
      return r.text().then(function (text) {
        var headers = [];
        r.headers.forEach(function (v, k) {
          headers.push([k.toLowerCase(), v]);
        });
        return { status: r.status, text: text, url: r.url, headers: headers };
      });
    });
    entry.promise.catch(function () {
      if (answers.get(path) === entry) answers.delete(path);
    });
    answers.set(path, entry);
    while (answers.size > MAX) answers.delete(answers.keys().next().value);
  }
  // wanted is the path a row would fetch, or null when nothing should be.
  function wanted(target) {
    var row = target && target.closest ? target.closest("[data-nav-preload]") : null;
    var url = row && row.getAttribute("href");
    if (!url) return null;
    var path = pathOf(url);
    if (path === window.location.pathname + window.location.search) return null;
    if (window.clustarrKeptURL && window.clustarrKeptURL() === path) return null;
    return path;
  }

  var hoverRow = null;
  var hoverTimer = null;
  document.addEventListener(
    "mouseover",
    function (e) {
      var row = e.target.closest ? e.target.closest("[data-nav-preload]") : null;
      if (row === hoverRow) return;
      clearTimeout(hoverTimer);
      hoverRow = row;
      if (!row) return;
      hoverTimer = setTimeout(function () {
        var path = wanted(row);
        if (path) fetchPage(path);
      }, HOVER_MS);
    },
    { passive: true },
  );
  // A press (mouse, pen or touch) fetches at once: its click follows.
  document.addEventListener(
    "pointerdown",
    function (e) {
      var path = wanted(e.target);
      if (path) fetchPage(path);
    },
    { passive: true },
  );

  function define(o, props) {
    Object.keys(props).forEach(function (k) {
      Object.defineProperty(o, k, { value: props[k], configurable: true });
    });
  }
  // afterAFrame runs fn once the browser has drawn a frame (or after
  // FRAME_WAIT_MS, where it draws none: a hidden tab).
  var FRAME_WAIT_MS = 100;
  function afterAFrame(fn) {
    var done = false;
    function go() {
      if (done) return;
      done = true;
      fn();
    }
    requestAnimationFrame(function () {
      setTimeout(go, 0);
    });
    setTimeout(go, FRAME_WAIT_MS);
  }
  // answerFrom makes xhr's send answer from promise, or send it after all.
  // A kept answer is given after the next frame, not in the press's own
  // task: the press shows -- the lens leaving for the row (lens.js) --
  // before the swap holds the main thread, which the lens glides through.
  //
  // An abort (a later navigation, boost.js; htmx's hx-sync) drops the
  // answer: onload is never called for it. The request was never sent, so
  // the browser raises no abort of its own; it is raised here, at once, as
  // the browser does, so htmx ends the request (htmx:afterRequest,
  // htmx:sendAbort) and frees #page-body for the next one. Its loadend
  // follows, as the browser's would, after an abort and after an answer:
  // feedback.js ends the progress line at a navigation's loadend
  // (R5-shell-nav-4, 2026-12-14).
  function loadend(x) {
    try {
      x.dispatchEvent(new ProgressEvent("loadend"));
    } catch (e) {
      /* no listener can hear it: nothing waits on it */
    }
  }
  function answerFrom(xhr, promise) {
    var send = xhr.send;
    var abort = xhr.abort;
    var aborted = false;
    var sent = false; // the real request, after the fetch failed
    var done = false;
    xhr.abort = function () {
      if (aborted || done) return;
      aborted = true;
      if (sent) return abort.call(this);
      abort.call(this);
      if (typeof this.onabort === "function") this.onabort(new ProgressEvent("abort"));
      loadend(this);
    };
    xhr.send = function (body) {
      var x = this;
      promise.then(
        function (res) {
          afterAFrame(function () {
            if (!aborted) deliver(res);
          });
        },
        function () {
          if (aborted) return;
          sent = true;
          send.call(x, body);
        },
      );
      function deliver(res) {
        done = true;
        define(x, {
          readyState: 4,
          status: res.status,
          statusText: "OK",
          response: res.text,
          responseText: res.text,
          responseURL: res.url,
        });
        x.getResponseHeader = function (name) {
          var n = String(name).toLowerCase();
          for (var i = 0; i < res.headers.length; i++) {
            if (res.headers[i][0] === n) return res.headers[i][1];
          }
          return null;
        };
        x.getAllResponseHeaders = function () {
          return res.headers
            .map(function (h) {
              return h[0] + ": " + h[1];
            })
            .join("\r\n");
        };
        if (typeof x.onload === "function") x.onload(new ProgressEvent("load"));
        loadend(x);
      }
    };
  }
  document.addEventListener("htmx:beforeSend", function (e) {
    var d = e.detail;
    var rc = d && d.requestConfig;
    if (!rc || !d.xhr || !d.target || d.target.id !== "page-body") return;
    if (rc.verb !== "get" || (rc.headers && rc.headers["HX-Preloaded"] === "true")) return;
    var path = pathOf(rc.path);
    var entry = kept(path);
    if (!entry) return;
    answers.delete(path);
    answerFrom(d.xhr, entry.promise);
  });
  document.addEventListener("htmx:beforeRequest", function (e) {
    var rc = e.detail && e.detail.requestConfig;
    if (rc && rc.verb && rc.verb !== "get") answers.clear();
  });
})();
