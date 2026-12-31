// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// Edit mode (2026-11-28, the Liquid Glass redesign, after the Music app's
// Library > Edit): an [data-edit-toggle] turns its [data-edit-scope] into
// Edit mode (data-editing) and reads Done; the theme shows the scope's
// [data-edit-only] parts and hides its [data-edit-hide] ones.
//
// The Hubs page's reorder handles ([data-hub-handle], views.hubHandle): a
// drag moves the row under the pointer and, dropped somewhere new, posts
// the move; ArrowUp and ArrowDown post a move of one place. Either is
// answered like every hub edit, the toast and, out of band, the library's
// rows as written; focus goes back to the moved hub's handle.
(function () {
  "use strict";

  document.addEventListener("click", function (e) {
    var t = e.target.closest && e.target.closest("[data-edit-toggle]");
    if (!t) return;
    var scope = t.closest("[data-edit-scope]");
    if (!scope) return;
    var on = !scope.hasAttribute("data-editing");
    scope.toggleAttribute("data-editing", on);
    t.setAttribute("aria-pressed", on ? "true" : "false");
    var ew = t.querySelector("[data-edit-word]"), dw = t.querySelector("[data-done-word]");
    if (ew) ew.hidden = on;
    if (dw) dw.hidden = !on;
  });

  var refocus = "";
  // move posts a move from the handle itself, so the request's events are
  // the handle's: a refusal is said once, here (the handle's
  // data-feedback="none" keeps feedback.js's own toast out of it), and a
  // drag's undo puts the row back.
  var FAILS = ["htmx:responseError", "htmx:sendError", "htmx:timeout"];
  var move = function (h, to, undo) {
    refocus = h.getAttribute("data-hub-key");
    var failed = false;
    var fail = function (ev) {
      if (failed || !ev.detail || ev.detail.elt !== h) return;
      failed = true;
      refocus = "";
      if (undo) undo();
      say(ev);
    };
    FAILS.forEach(function (n) {
      h.addEventListener(n, fail);
    });
    var forget = function () {
      FAILS.forEach(function (n) {
        h.removeEventListener(n, fail);
      });
    };
    var req = htmx.ajax("POST", h.getAttribute("data-hub-path"), {
      source: h,
      target: "#action-status",
      swap: "innerHTML",
      values: { library: h.getAttribute("data-hub-library"), op: "move", hub: refocus, to: String(to) },
    });
    if (req && req.then) req.then(forget, forget);
  };
  document.addEventListener("htmx:afterSettle", function () {
    if (!refocus) return;
    var key = refocus;
    refocus = "";
    document.querySelectorAll("[data-hub-handle]").forEach(function (h) {
      if (h.getAttribute("data-hub-key") === key && h.offsetParent) h.focus();
    });
  });

  document.addEventListener("keydown", function (e) {
    var h = e.target.closest && e.target.closest("[data-hub-handle]");
    if (!h || (e.key !== "ArrowUp" && e.key !== "ArrowDown")) return;
    e.preventDefault();
    var row = h.closest("tr");
    var last = row.parentElement.children.length - 1;
    var i = parseInt(h.getAttribute("data-hub-index"), 10);
    var to = e.key === "ArrowUp" ? i - 1 : i + 1;
    if (to < 0 || to > last) return;
    move(h, to);
  });

  // A drag (R2-content-B3, 2026-12-08, after Reminders' and Music's
  // reorder): the row lifts under the finger (data-dragging: an opaque
  // --platter-solid fill, scale 1.02, --shadow-3, above its siblings;
  // input.css) and follows it by transform;
  // the rows it passes make room by its height over --dur-3 on the spring.
  // Near the top or the foot of what is visible (on a phone the tab bar's
  // top) the page scrolls, faster the deeper the finger. The DOM order
  // changes once, at the drop: the row settles into its slot and the move
  // is posted; a refused move slides it back to where it was, and one
  // toast says why. Reduced motion: no scale, no slide.
  var BAND = 64;
  var MAX_SPEED = 12;
  var drag = null;
  var reduced = window.matchMedia ? window.matchMedia("(prefers-reduced-motion: reduce)") : { matches: false };
  function rowsOf(body) {
    return Array.prototype.slice.call(body.children);
  }
  // visible is the band the page shows rows in: under the top bar, over
  // the tab bar where a phone has one.
  function visible() {
    var top = 0, bottom = window.innerHeight;
    var bar = document.querySelector("[data-topbar]");
    if (bar) {
      var r = bar.getBoundingClientRect();
      if (r.height && r.top <= 0.5) top = Math.max(top, r.bottom);
    }
    var tab = document.querySelector("[data-tabbar]");
    if (tab && tab.getClientRects().length) {
      var t = tab.getBoundingClientRect();
      if (t.height && t.top < bottom) bottom = t.top;
    }
    return { top: top, bottom: bottom };
  }
  // target is the index the dragged row's centre stands over, from the
  // rows' places at the start (document coordinates).
  function target(d) {
    var mid = d.mids[d.from] + d.dy;
    var to = d.from;
    for (var i = 0; i < d.rows.length; i++) {
      if (i === d.from) continue;
      if (i < d.from && mid < d.mids[i]) {
        to = i;
        break;
      }
      if (i > d.from && mid > d.mids[i]) to = i;
    }
    return to;
  }
  function place(d) {
    d.dy = d.y - d.y0 + (window.scrollY - d.scroll0);
    var scale = reduced.matches ? "" : " scale(1.02)";
    d.row.style.transform = "translateY(" + d.dy + "px)" + scale;
    var to = target(d);
    if (to === d.to) return;
    d.to = to;
    // Reduced motion: the rows it passes do not move; the drop puts the
    // row in its slot at once.
    if (reduced.matches) return;
    d.rows.forEach(function (r, i) {
      if (r === d.row) return;
      var shift = 0;
      if (d.from < to && i > d.from && i <= to) shift = -d.ht;
      else if (d.from > to && i >= to && i < d.from) shift = d.ht;
      r.style.transform = shift ? "translateY(" + shift + "px)" : "";
    });
  }
  function scrollLoop() {
    var d = drag;
    if (!d) return;
    d.raf = 0;
    var v = visible();
    var speed = 0;
    if (d.y > v.bottom - BAND) speed = Math.min(MAX_SPEED, (MAX_SPEED * Math.min(BAND, d.y - (v.bottom - BAND))) / BAND);
    else if (d.y < v.top + BAND) speed = -Math.min(MAX_SPEED, (MAX_SPEED * Math.min(BAND, v.top + BAND - d.y)) / BAND);
    if (!speed) return;
    var before = window.scrollY;
    window.scrollBy(0, speed);
    if (window.scrollY !== before) place(d);
    d.raf = requestAnimationFrame(scrollLoop);
  }
  function autoScroll(d) {
    if (!d.raf) d.raf = requestAnimationFrame(scrollLoop);
  }
  // settle eases rows from where they are drawn to where they stand: each
  // is given the transform that keeps it in place, then let go on the
  // spring (none under reduced motion).
  function settle(rows, from, lifted) {
    rows.forEach(function (r) {
      var was = from.get(r);
      if (!was) return;
      r.style.transition = "none";
      var now = r.getBoundingClientRect();
      var dy = was.top + was.height / 2 - (now.top + now.height / 2);
      var scale = r === lifted && !reduced.matches ? " scale(1.02)" : "";
      r.style.transform = dy || scale ? "translateY(" + dy + "px)" + scale : "";
    });
    if (reduced.matches) {
      rows.forEach(function (r) {
        r.style.transform = "";
        r.style.transition = "";
      });
      return;
    }
    void document.body.offsetHeight;
    rows.forEach(function (r) {
      r.style.transition = "";
      r.style.transform = "";
    });
  }
  function drawn(rows) {
    var at = new Map();
    rows.forEach(function (r) {
      at.set(r, r.getBoundingClientRect());
    });
    return at;
  }
  // back puts a row at index i of its body again, sliding.
  function back(row, body, i) {
    if (!row.isConnected || row.parentElement !== body) return;
    var rows = rowsOf(body);
    var from = drawn(rows);
    rows.forEach(function (r) {
      r.style.transition = "none";
      r.style.transform = "";
    });
    var rest = rows.filter(function (r) {
      return r !== row;
    });
    body.insertBefore(row, rest[i] || null);
    settle(rows, from);
  }
  document.addEventListener("pointerdown", function (e) {
    var h = e.target.closest && e.target.closest("[data-hub-handle]");
    if (!h || e.button !== 0 || drag) return;
    var row = h.closest("tr");
    if (!row) return;
    e.preventDefault();
    h.setPointerCapture(e.pointerId);
    var body = row.parentElement;
    var rows = rowsOf(body);
    var mids = rows.map(function (r) {
      var b = r.getBoundingClientRect();
      return b.top + b.height / 2 + window.scrollY;
    });
    var from = rows.indexOf(row);
    drag = {
      row: row,
      body: body,
      rows: rows,
      mids: mids,
      from: from,
      to: from,
      ht: row.getBoundingClientRect().height,
      handle: h,
      id: e.pointerId,
      y0: e.clientY,
      y: e.clientY,
      scroll0: window.scrollY,
      dy: 0,
      raf: 0,
    };
    body.setAttribute("data-reordering", "");
    row.setAttribute("data-dragging", "");
    place(drag);
  });
  document.addEventListener("pointermove", function (e) {
    var d = drag;
    if (!d || e.pointerId !== d.id) return;
    d.y = e.clientY;
    place(d);
    autoScroll(d);
  });
  // drop ends a drag: a pointerup posts the move, a cancel puts the row
  // back where it was.
  var drop = function (e) {
    var d = drag;
    if (!d || e.pointerId !== d.id) return;
    drag = null;
    if (d.raf) cancelAnimationFrame(d.raf);
    var to = e.type === "pointercancel" ? d.from : target(d);
    var from = drawn(d.rows);
    d.row.removeAttribute("data-dragging");
    d.rows.forEach(function (r) {
      r.style.transition = "none";
      r.style.transform = "";
    });
    if (to !== d.from) {
      var rest = d.rows.filter(function (r) {
        return r !== d.row;
      });
      d.body.insertBefore(d.row, rest[to] || null);
    }
    settle(d.rows, from, d.row);
    setTimeout(function () {
      d.body.removeAttribute("data-reordering");
    }, 600);
    if (to === d.from) return;
    move(d.handle, to, function () {
      d.body.setAttribute("data-reordering", "");
      back(d.row, d.body, d.from);
      setTimeout(function () {
        d.body.removeAttribute("data-reordering");
      }, 600);
    });
  };
  // say is a refused move's one toast: a 4xx is "Not allowed" and the
  // server's reason when it gives one; a 5xx, a timeout or no answer is
  // that Clustarr cannot be reached.
  function say(ev) {
    if (!window.templ || !window.templ.toast) return;
    var xhr = ev.detail && ev.detail.xhr;
    var status = ev.type === "htmx:responseError" && xhr ? xhr.status : 0;
    var title = "Clustarr cannot be reached.";
    var text = "";
    if (status >= 400 && status < 500) {
      title = "Not allowed";
      if (/^text\/plain/.test(xhr.getResponseHeader("Content-Type") || "") && xhr.responseText.length < 300) text = xhr.responseText.trim();
    }
    window.templ.toast.add({ id: "request-error", type: "error", timeout: 12000, title: title, description: text });
  }
  document.addEventListener("pointerup", drop);
  document.addEventListener("pointercancel", drop);
})();
