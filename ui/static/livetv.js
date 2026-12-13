// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// The Live TV pages' small behaviours (the direct-tuners and ui design
// 2026-10-27): a [data-copy] button writes its value to the clipboard and
// says so; a channel logo that will not load gives way to its number tile;
// a <time data-local="datetime"> reads in the browser's zone. Delegated on
// the document, so rows htmx swaps in need nothing more. (A bulk delete's
// question is an alert dialog since 2026-11-04, whose Cancel is its own.)
(function () {
  // A picker's search over choices it already holds (the category
  // picker): rows whose words miss the query hide.
  document.addEventListener("input", function (e) {
    var q = e.target && e.target.closest && e.target.closest("[data-picker-filter]");
    if (!q) return;
    var list = document.getElementById(q.getAttribute("data-picker-filter"));
    if (!list) return;
    var needle = q.value.trim().toLowerCase();
    list.querySelectorAll("[data-picker-row]").forEach(function (row) {
      row.hidden = needle !== "" && row.textContent.toLowerCase().indexOf(needle) < 0;
    });
  });

  "use strict";

  document.addEventListener("click", function (ev) {
    var btn = ev.target.closest("[data-copy]");
    if (!btn || !btn.getAttribute("data-copy")) {
      return;
    }
    ev.preventDefault();
    var value = btn.getAttribute("data-copy");
    var done = function () {
      var before = btn.getAttribute("title") || "";
      btn.setAttribute("title", "Copied");
      btn.setAttribute("data-copied", "");
      setTimeout(function () {
        btn.setAttribute("title", before);
        btn.removeAttribute("data-copied");
      }, 1500);
    };
    if (navigator.clipboard && window.isSecureContext) {
      navigator.clipboard.writeText(value).then(done, function () {});
      return;
    }
    // Plain http behind an ingress: the old way.
    var ta = document.createElement("textarea");
    ta.value = value;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    try {
      document.execCommand("copy");
      done();
    } catch (e) {}
    document.body.removeChild(ta);
  });

  // A logo the tuner has not stored yet answers 404: show the tile. An
  // image may fail before this script runs (it is deferred), so the
  // ones already broken are swept at load and after every swap too.
  var toTile = function (img) {
    // data-logo-failed: the guide's column (guide.js) never asks again.
    img.setAttribute("data-logo-failed", "");
    img.hidden = true;
    var tile = img.nextElementSibling;
    if (tile && tile.hasAttribute("data-logo-tile")) {
      tile.hidden = false;
    }
  };
  document.addEventListener(
    "error",
    function (ev) {
      var img = ev.target;
      if (img && img.tagName === "IMG" && img.hasAttribute("data-logo")) {
        toTile(img);
      }
    },
    true
  );
  var sweep = function (root) {
    // Only an image with a source: the guide's column leaves a far band's
    // logos without one (guide.js), which is not a failure.
    root.querySelectorAll("img[data-logo][src]").forEach(function (img) {
      if (img.complete && img.naturalWidth === 0) {
        toTile(img);
      }
    });
  };

  var localise = function (root) {
    root.querySelectorAll('time[data-local="datetime"]').forEach(function (t) {
      var d = new Date(t.getAttribute("datetime"));
      if (!isNaN(d)) {
        t.textContent = d.toLocaleString([], { dateStyle: "medium", timeStyle: "short" });
      }
    });
  };
  // Relative times are the client's (R3-content-B2, 2026-12-13): a streamed
  // fragment that said "next in 14m" was a new frame every minute with
  // nothing changed, so the server writes the instant and this writes the
  // words, rounded down as the server's were: "just now", "5m ago", "3h
  // ago" (under 48 h), "2d ago"; with data-relative-next, "any moment"
  // (within a minute, or past), "in 14m", "in 3h", "in 2d". Every 30 s,
  // and after a swap, in its own task so no frame shows the instant.
  var relativeWords = function (ms, next) {
    var m = 60000;
    var h = 60 * m;
    if (next) {
      if (ms <= m) return "any moment";
      if (ms < h) return "in " + Math.floor(ms / m) + "m";
      if (ms < 48 * h) return "in " + Math.floor(ms / h) + "h";
      return "in " + Math.floor(ms / (24 * h)) + "d";
    }
    if (ms < m) return "just now";
    if (ms < h) return Math.floor(ms / m) + "m ago";
    if (ms < 48 * h) return Math.floor(ms / h) + "h ago";
    return Math.floor(ms / (24 * h)) + "d ago";
  };
  var relative = function (root) {
    var now = Date.now();
    root.querySelectorAll('time[data-local="relative"]').forEach(function (t) {
      var at = Date.parse(t.getAttribute("datetime"));
      if (isNaN(at)) return;
      var next = t.hasAttribute("data-relative-next");
      var words = relativeWords(next ? at - now : now - at, next);
      if (t.textContent !== words) t.textContent = words;
    });
  };
  setInterval(function () {
    relative(document);
  }, 30000);
  // Channels (2026-11-28, after Mail and Music; design spec §6.19): Select
  // shows the rows' circles; one Edit edits whatever is selected, a
  // channel's sheet for one and the bulk sheet for many. A row opens its
  // sheet; its actions are its context menu; the filter circle opens the
  // filter panel; + shows the playlist inspector.
  function channelBoxes() {
    return Array.prototype.slice.call(document.querySelectorAll("#channels-table [data-channel-select]"));
  }
  // Select All is the filter's whole set, on the server (R3-content-B2,
  // 2026-12-13): the table holds a page of rows at a time, so it is a fact
  // (everyMode), not a tick on each row. Rows unticked after it are its
  // exceptions, by namespace/name; rows that land later come ticked. The
  // bulk sheet and its forms post all=1, the filter (#channels-table's
  // data-filter) and except=, never an item per row.
  var everyMode = false;
  var except = {};
  var exceptN = 0;
  function table() {
    return document.getElementById("channels-table");
  }
  function total() {
    var t = table();
    return t ? +t.getAttribute("data-total") || 0 : 0;
  }
  function refOf(box) {
    var input = box.nextElementSibling;
    var v = input && input.value ? input.value : "";
    return v.split("@")[0];
  }
  function clearEvery() {
    everyMode = false;
    except = {};
    exceptN = 0;
  }
  function setExcept(ref, out) {
    if (!ref || !!except[ref] === out) return;
    if (out) except[ref] = true;
    else delete except[ref];
    exceptN += out ? 1 : -1;
  }
  function everyHref() {
    var t = table();
    var q = "all=1&filter=" + encodeURIComponent(t ? t.getAttribute("data-filter") || "" : "");
    Object.keys(except).forEach(function (ref) {
      q += "&except=" + encodeURIComponent(ref);
    });
    return "/livetv/channels/bulk/edit?" + q;
  }
  // A circle's state is its hidden input's: a bulk toggle sets every input
  // at once and paints the circles after (paintMarks).
  function isOn(box) {
    var input = box.nextElementSibling;
    if (input && input.type === "checkbox") return input.checked;
    return box.getAttribute("aria-checked") === "true";
  }
  function scope() {
    return document.querySelector("[data-channels-scope]");
  }
  function selecting() {
    var s = scope();
    return !!s && s.hasAttribute("data-selecting");
  }
  function tallyChannels() {
    // Only the Channels page's; a configuration list's select mode is
    // listselect.js's.
    if (!scope()) return;
    var boxes = channelBoxes();
    var on = boxes.filter(isOn);
    var all = total();
    // After Select All the count is the filter's, less the rows unticked.
    var n = everyMode ? Math.max(0, all - exceptN) : on.length;
    document.querySelectorAll("[data-channels-selected]").forEach(function (el) {
      var text = n + " Selected";
      if (el.textContent !== text) el.textContent = text;
      el.toggleAttribute("data-some", n > 0);
    });
    var head = document.querySelector("[data-channel-select-all]");
    if (head) head.setAttribute("aria-checked", n === 0 ? "false" : n === all ? "true" : "mixed");
    var href = "#";
    if (n === 1 && on.length === 1) {
      var row = on[0].closest("[data-channel-row]");
      href = row ? row.getAttribute("data-edit-href") : "#";
    } else if (everyMode && n > 0) {
      href = everyHref();
    } else if (n > 1) {
      href = "/livetv/channels/bulk/edit?" + on.map(function (b) {
        // The checkbox is a span; its value rides the hidden input it
        // toggles through.
        var input = b.nextElementSibling;
        return "item=" + encodeURIComponent(input ? input.value : "");
      }).join("&");
    }
    document.querySelectorAll("[data-selection-edit]").forEach(function (el) {
      el.setAttribute("href", href);
      el.setAttribute("aria-disabled", n === 0 ? "true" : "false");
      el.textContent = n > 1 ? "Edit " + n + " Channels" : "Edit";
    });
    var every = n > 0 && n === all;
    document.querySelectorAll("[data-select-all-button]").forEach(function (b) {
      var sw = b.querySelector("[data-select-all-word]"), dw = b.querySelector("[data-deselect-all-word]");
      if (sw) sw.hidden = every;
      if (dw) dw.hidden = !every;
    });
  }
  // nearRows are the rows between top and bottom (by default those on
  // screen, under the top bar), found by halving: the rows are in document
  // order, top to bottom. Only the rows are measured, never what is in
  // them: a phone's rows off screen are skipped (content-visibility), and
  // measuring inside one lays it out.
  function nearRows(top, bottom) {
    var rows = document.querySelectorAll("#channels-table tr[data-channel-row]");
    var n = rows.length;
    if (!n) return [];
    if (top === undefined) {
      var bar = document.querySelector("[data-topbar]");
      top = bar ? Math.max(0, bar.getBoundingClientRect().bottom) : 0;
      bottom = innerHeight;
    }
    var lo = 0, hi = n;
    while (lo < hi) {
      var mid = (lo + hi) >> 1;
      if (rows[mid].getBoundingClientRect().bottom <= top) lo = mid + 1;
      else hi = mid;
    }
    var out = [];
    for (var i = lo; i < n; i++) {
      var r = rows[i].getBoundingClientRect();
      if (r.top >= bottom) break;
      if (r.height) out.push(rows[i]);
    }
    return out;
  }
  // Select and Done change no row's geometry (input.css, Channels): the
  // circle and the switch cross-fade in the Active cell, and a phone's
  // logo and words slide over by transform. Only the rows on screen take
  // the transition (data-select-near); the rest change at once, unseen.
  var near = [];
  function setSelecting(on) {
    var s = scope();
    if (!s) return;
    if (s.hasAttribute("data-selecting") === on) return;
    var rows = nearRows();
    near.forEach(function (r) {
      if (rows.indexOf(r) < 0) r.removeAttribute("data-select-near");
    });
    rows.forEach(function (r) {
      r.setAttribute("data-select-near", "");
    });
    // They keep the mark until the next toggle: a transition only runs
    // when what it eases changes, and taking the mark off costs a restyle.
    near = rows;
    s.toggleAttribute("data-selecting", on);
    document.documentElement.toggleAttribute("data-selecting-rows", on);
    restMarks();
    document.querySelectorAll("[data-channels-select-toggle]").forEach(function (t) {
      t.setAttribute("aria-pressed", on ? "true" : "false");
    });
    if (!on) {
      clearEvery();
      clickAll(channelBoxes().filter(isOn));
    }
    setTimeout(tallyChannels, 0);
  }
  // clickAll toggles many circles at once and counts once. A circle's own
  // click is four events through every document listener on the page (the
  // checkbox's click, its input's click and change, each running listselect,
  // find and settings), about 11 ms a circle: Select All over 750 rows held
  // the page for eight seconds. So a bulk toggle sets the hidden inputs,
  // paints the circles on screen at once as the checkbox's sync does
  // (components/checkbox) with no event, and the rest 120 a frame: restyling
  // all 750 circles in one go is a 300 ms task. tallyChannels counts once,
  // from the inputs.
  var bulk = false;
  var unpainted = [];
  function paint(box) {
    var input = box.nextElementSibling;
    var on = input.checked;
    if ((box.getAttribute("aria-checked") === "true") === on) return;
    box.setAttribute("aria-checked", String(on));
    box.removeAttribute("data-indeterminate");
    box.toggleAttribute("data-checked", on);
    box.toggleAttribute("data-unchecked", !on);
    var indicator = box.querySelector('[data-slot="checkbox-indicator"]');
    if (indicator) {
      indicator.hidden = !on;
      indicator.removeAttribute("data-indeterminate");
      indicator.toggleAttribute("data-checked", on);
      indicator.toggleAttribute("data-unchecked", !on);
    }
  }
  // A frame's chunk is 60 circles (R2-content-B3: 120 made tasks of 60 to
  // 211 ms on a busy machine). Setting the attributes is cheap; what costs
  // is the style they ask for, two elements a circle, paid in the frame.
  function paintMarks() {
    unpainted.splice(0, 60).forEach(paint);
    if (unpainted.length) requestAnimationFrame(paintMarks);
  }
  function clickAll(boxes) {
    bulk = true;
    try {
      var near = [], far = [];
      // Measure first, and only the rows: a rect read after an input
      // changes restyles again, and one inside a phone's skipped row lays
      // it out (Select All took 1.5 s there).
      var close = nearRows(-innerHeight, 2 * innerHeight);
      boxes = boxes.filter(function (box) {
        var input = box.nextElementSibling;
        if (input && input.type === "checkbox") return true;
        box.click();
        return false;
      });
      boxes.forEach(function (box) {
        var row = box.closest("[data-channel-row]");
        (row && close.indexOf(row) >= 0 ? near : far).push(box);
      });
      boxes.forEach(function (box) {
        var input = box.nextElementSibling;
        input.checked = !input.checked;
        input.indeterminate = false;
      });
      near.forEach(paint);
      var waiting = !!unpainted.length;
      unpainted = unpainted.concat(far);
      if (unpainted.length && !waiting) requestAnimationFrame(paintMarks);
    } finally {
      bulk = false;
    }
  }
  // selectAll ticks or unticks every row the filter shows: the loaded ones
  // here, the rest on the server (everyMode).
  function selectAll(turnOn) {
    clearEvery();
    everyMode = turnOn;
    clickAll(channelBoxes().filter(function (box) {
      return isOn(box) !== turnOn;
    }));
    setTimeout(tallyChannels, 0);
  }
  // Every row the filter shows is selected, with no exception.
  function allSelected() {
    if (everyMode) return exceptN === 0;
    var boxes = channelBoxes();
    return boxes.length > 0 && boxes.length === total() && boxes.every(isOn);
  }
  // A row ticked or unticked by itself after Select All is an exception
  // (its input's change: a bulk toggle raises none).
  document.addEventListener("change", function (ev) {
    var input = ev.target;
    if (!everyMode || !input || input.name !== "item" || input.getAttribute("form") !== "channels-bulk") return;
    var box = input.previousElementSibling;
    if (box && box.hasAttribute("data-channel-select")) setExcept(refOf(box), !input.checked);
  });
  // A page of rows that lands while everything is selected comes ticked,
  // but for the rows unticked before.
  function tickArrived(rows) {
    if (!everyMode) return;
    var boxes = [];
    rows.forEach(function (row) {
      var box = row.querySelector("[data-channel-select]");
      if (box && !isOn(box) && !except[refOf(box)]) boxes.push(box);
    });
    if (boxes.length) clickAll(boxes);
  }
  // An Edit with nothing selected does nothing (modal.js opens a link).
  document.addEventListener("click", function (ev) {
    var e = ev.target.closest && ev.target.closest('[data-selection-edit][aria-disabled="true"]');
    if (e) {
      ev.preventDefault();
      ev.stopImmediatePropagation();
    }
  }, true);
  document.addEventListener("click", function (ev) {
    if (!ev.target.closest) return;
    var t = ev.target;
    if (t.closest("[data-channels-select-toggle]")) {
      setSelecting(!selecting());
      return;
    }
    if (t.closest("[data-channels-select-done]")) {
      setSelecting(false);
      return;
    }
    if (t.closest("[data-select-all-button]")) {
      selectAll(!allSelected());
      return;
    }
    var head = t.closest("[data-channel-select-all]");
    if (head && selecting()) {
      selectAll(!allSelected());
      return;
    }
    var row = t.closest("[data-channel-row]");
    if (row) {
      // Cmd/Ctrl/Shift-click selects, as macOS does (entering select mode).
      var box = row.querySelector("[data-channel-select]");
      // Not a control's own click: the switch, a picker, the checkbox or the
      // hidden input it toggles through.
      // In select mode the faded switch is the row's too (input.css).
      var own = t.matches("input") || t.closest("[data-picker-link], [data-channel-select]") || (!selecting() && t.closest("[data-slot='switch']"));
      if (box && (selecting() || ev.metaKey || ev.ctrlKey || ev.shiftKey) && !own) {
        ev.preventDefault();
        ev.stopImmediatePropagation();
        if (!selecting()) setSelecting(true);
        box.click();
      }
    }
    if (!bulk && t.closest("#channels-table")) setTimeout(tallyChannels, 0);
  }, true);
  document.addEventListener("keyup", function (ev) {
    if (ev.target.closest && ev.target.closest("#channels-table")) setTimeout(tallyChannels, 0);
  });
  document.addEventListener("keydown", function (ev) {
    if (!scope()) return;
    // An Escape that a sheet, an alert or the filter popover takes (the focus is in it, or one is
    // still up) is theirs, not select mode's.
    var layer = '[data-slot="dialog-content"], [data-slot="alert-dialog-content"], [data-filter-panel]';
    var inLayer = ev.target && ev.target.closest && ev.target.closest(layer);
    if (ev.key === "Escape" && selecting() && !inLayer && !document.querySelector('[data-slot="dialog-content"][data-open], [data-filter-panel]:not([hidden])')) setSelecting(false);
    var a = document.activeElement;
    var typing = a && (a.matches("input, textarea, select") || a.isContentEditable);
    if ((ev.metaKey || ev.ctrlKey) && ev.key === "a" && selecting() && !typing) {
      ev.preventDefault();
      selectAll(true);
    }
  });
  document.addEventListener("htmx:afterSettle", tallyChannels);
  // A row's circle is out of the tab order: it is faded and inert at rest,
  // not hidden (input.css, Channels: hiding 750 of them cost a frame's
  // worth of style), and its row's link selects it while selecting, from
  // the keyboard as from a press.
  // The head's mark is in the tab order only while selecting.
  var restMarks = function () {
    document.querySelectorAll('#channels-table [data-channel-select][tabindex="0"]').forEach(function (b) {
      b.setAttribute("tabindex", "-1");
    });
    var head = document.querySelector("#channels-table [data-channel-select-all]");
    if (head) head.setAttribute("tabindex", selecting() ? "0" : "-1");
  };
  document.addEventListener("DOMContentLoaded", restMarks);
  document.addEventListener("htmx:afterSettle", restMarks);

  // The table's pages (R3-content-B2, 2026-12-13): the page carries the
  // filter's first 100 rows and a stand-in for the rest
  // (tr[data-rows-pending], views channelsPending), as tall as the rows to
  // come. Within 1500 px of the view it asks for the next page (htmx's own
  // intersect takes no margin, so it is told here: rows-near), which takes
  // its place with the next stand-in. Each stand-in is sized at the pitch
  // of the rows already drawn (--row-pitch, on it alone), in the task that
  // brought them, so the page's height holds as they land.
  var nearObserver = null;
  function watchPending() {
    var t = table();
    if (!t || !window.IntersectionObserver) return;
    if (!nearObserver) {
      nearObserver = new IntersectionObserver(
        function (entries) {
          entries.forEach(function (e) {
            if (!e.isIntersecting) return;
            nearObserver.unobserve(e.target);
            if (window.htmx && e.target.isConnected) htmx.trigger(e.target, "rows-near");
          });
        },
        { rootMargin: "1500px 0px" }
      );
    }
    t.querySelectorAll("tr[data-rows-pending]:not([data-watched])").forEach(function (p) {
      p.setAttribute("data-watched", "");
      nearObserver.observe(p);
    });
  }
  function sizePending() {
    var t = table();
    var pend = t && t.querySelector("tr[data-rows-pending]");
    if (!pend) return;
    var rows = t.querySelectorAll("tr[data-channel-row]");
    if (rows.length < 2) return;
    var pitch = (rows[rows.length - 1].getBoundingClientRect().bottom - rows[0].getBoundingClientRect().top) / rows.length;
    if (pitch > 20) pend.style.setProperty("--row-pitch", pitch.toFixed(2) + "px");
  }
  var arrivedAfter = null;
  document.addEventListener("htmx:beforeSwap", function (e) {
    var t = e.detail && e.detail.target;
    arrivedAfter = null;
    if (!t || !t.matches) return;
    if (t.matches("#channels-table tr[data-rows-pending]")) arrivedAfter = t.previousElementSibling;
    // A new table (a filter, a channels-changed) or page is a new set:
    // Select All was the old one's.
    else if (t.id === "channels-table" || t.id === "page-body") clearEvery();
  });
  document.addEventListener("htmx:afterSwap", function (e) {
    var t = e.detail && e.detail.target;
    if (t && t.id === "channels-table") sizePending();
    // The history step that names a page left comes before its swap.
    if (t && t.id === "page-body") leftChannels = null;
    if (!arrivedAfter) return;
    var rows = [];
    for (var n = arrivedAfter.nextElementSibling; n && n.hasAttribute("data-channel-row"); n = n.nextElementSibling) rows.push(n);
    arrivedAfter = null;
    sizePending();
    tickArrived(rows);
    restMarks();
  });
  document.addEventListener("DOMContentLoaded", function () {
    sizePending();
    watchPending();
  });
  document.addEventListener("htmx:afterSettle", function () {
    watchPending();
    applyChannelsScroll();
  });

  // Back to Channels (R3-content-B2). The page takes no history snapshot
  // (#channels-page[hx-history=false]: 8 MB of it overflowed htmx's
  // storage at every departure), so Back asks the server for its first
  // page. The scroll it was left at is written into its history entry as it
  // is left (channelsScroll), and put back when it returns: at once within
  // the rows that came with it, else again as each page lands, until rows
  // cover the view; the reader's own scroll meanwhile cancels it.
  var leftChannels = null;
  var pendingY = null;
  document.addEventListener("htmx:beforeSwap", function (e) {
    var d = e.detail;
    if (!d || !d.target || d.target.id !== "page-body" || !d.shouldSwap) return;
    leftChannels = document.getElementById("channels-page") ? Math.round(window.scrollY) : null;
    pendingY = null;
  });
  document.addEventListener("htmx:beforeHistoryUpdate", function () {
    if (leftChannels === null) return;
    try {
      var st = history.state && typeof history.state === "object" ? history.state : {};
      var next = {};
      for (var k in st) next[k] = st[k];
      next.channelsScroll = leftChannels;
      history.replaceState(next, "");
    } catch (err) {
      /* a state the browser will not clone: the scroll is not kept */
    }
    leftChannels = null;
  });
  function applyChannelsScroll() {
    if (pendingY === null) return;
    if (!document.getElementById("channels-page")) {
      pendingY = null;
      return;
    }
    if (Math.abs(window.scrollY - pendingY) >= 1) window.scrollTo({ top: pendingY, left: 0, behavior: "instant" });
    var pend = document.querySelector("#channels-table tr[data-rows-pending]");
    if (!pend || pend.getBoundingClientRect().top >= window.innerHeight) pendingY = null;
  }
  // The entry's state as Back found it: htmx's own popstate handler, which
  // runs first, writes the entry's state over ({htmx: true}) before its
  // restore, so history.state has lost the scroll by then; the event's
  // state has not.
  var poppedScroll = null;
  window.addEventListener("popstate", function (e) {
    poppedScroll = e.state && typeof e.state.channelsScroll === "number" ? e.state.channelsScroll : null;
  });
  // A history restore raises no settle: the stand-in is watched here.
  document.addEventListener("htmx:historyRestore", function () {
    var st = history.state;
    var y = poppedScroll !== null ? poppedScroll : st && typeof st.channelsScroll === "number" ? st.channelsScroll : null;
    poppedScroll = null;
    if (!document.getElementById("channels-page")) return;
    sizePending();
    watchPending();
    if (y === null) return;
    pendingY = y;
    applyChannelsScroll();
    // The shell's arrival, a listener after this one, brings the section
    // strip into view (shell.js revealStrip, block "nearest"), which on a
    // page scrolled down scrolls it back up to the strip: the scroll is put
    // back once every listener has run, in the same task, before a paint.
    Promise.resolve().then(function () {
      if (document.getElementById("channels-page") && Math.abs(window.scrollY - y) >= 1) window.scrollTo({ top: y, left: 0, behavior: "instant" });
    });
  });
  ["wheel", "touchmove"].forEach(function (name) {
    window.addEventListener(
      name,
      function () {
        pendingY = null;
      },
      { passive: true }
    );
  });
  document.addEventListener("keydown", function (ev) {
    if (pendingY !== null && /^(Arrow|Page|Home|End| )/.test(ev.key)) pendingY = null;
  });

  // The filter and the inspector under their sheet widths (style guide §4.5.4, "Other bottom
  // surfaces"; R3-overlay-B5, 2026-12-08) are views.Sheet dialogs (channelsBottomSheets): the
  // dialog gives them the frame, the scrim, the scroll lock, the focus trap, Escape, and modal.js
  // the history entry and the focus home. This script only moves the page's one set of filter
  // fields, or the playlist pane, between its wide home and the sheet's body, as placePageSearch
  // moves the search form: no id exists twice.
  var filterWide = window.matchMedia("(min-width: 64rem)");
  var inspectorWide = window.matchMedia("(min-width: 48rem)");
  function sheetEl(id) {
    var el = document.getElementById(id);
    return el && el.matches('[data-slot="dialog-content"]') ? el : null;
  }
  function sheetBody(el) {
    return el ? el.querySelector(":scope > [data-modal-body]") : null;
  }
  function sheetOpen(el) {
    return !!el && !!window.templ && !!window.templ.dialog && window.templ.dialog.isOpen(el);
  }
  function openSheet(el, opener) {
    if (el && window.templ && window.templ.dialog) window.templ.dialog.open(el, opener);
  }
  function closeSheet(el) {
    if (el && window.templ && window.templ.dialog) window.templ.dialog.close(el);
  }

  // The filter: from 64rem the circle's popover ([data-filter-panel]); under it the Filter sheet.
  // Its fields name the form (form="channels-filter"; the select's hidden input is given it here),
  // so they post with the search from either place; a change in the sheet, which is portaled out
  // of the form, is the form's change.
  var panelOpener = null;
  function panel() {
    return document.getElementById("channels-filter-panel");
  }
  function filterSheet() {
    return sheetEl("channels-filter-sheet");
  }
  function filterForm() {
    return document.getElementById("channels-filter");
  }
  function filterFields() {
    var s = sheetBody(filterSheet()), p = panel();
    return (s && s.querySelector(":scope > [data-filter-fields]")) || (p && p.querySelector(":scope > [data-filter-fields]"));
  }
  function placeFilter() {
    var f = filterFields(), p = panel(), sheet = filterSheet(), body = sheetBody(sheet);
    if (!f || !p) return;
    f.querySelectorAll("input[name], select[name], textarea[name]").forEach(function (el) {
      if (!el.hasAttribute("form")) el.setAttribute("form", "channels-filter");
    });
    if (filterWide.matches) {
      if (sheetOpen(sheet)) closeSheet(sheet);
      if (f.parentElement !== p) p.appendChild(f);
    } else {
      if (isOpen(p)) showPanel(false);
      if (body && f.parentElement !== body) body.appendChild(f);
    }
    // The circle names the surface it opens at this width.
    var controls = filterWide.matches || !sheet ? p.id : sheet.id;
    document.querySelectorAll("[data-bottom-filter]").forEach(function (b) {
      b.setAttribute("aria-controls", controls);
    });
  }
  function setExpanded(on) {
    document.querySelectorAll("[data-bottom-filter]").forEach(function (b) {
      b.setAttribute("aria-expanded", on ? "true" : "false");
    });
  }
  function isOpen(p) {
    return !!p && !p.hidden;
  }
  // The popover: the circle opens it, Esc or a press outside closes it, the focus going back to
  // the circle on Esc.
  function showPanel(on, opener, refocus) {
    var p = panel();
    if (!p || isOpen(p) === on) return;
    setExpanded(on);
    document.documentElement.toggleAttribute("data-filter-open", on);
    p.hidden = !on;
    if (on) {
      panelOpener = opener || null;
      if (!p.hasAttribute("tabindex")) p.setAttribute("tabindex", "-1");
      p.focus({ preventScroll: true });
      return;
    }
    if (refocus && panelOpener && panelOpener.isConnected && panelOpener.getClientRects().length) panelOpener.focus({ preventScroll: true });
    panelOpener = null;
  }
  document.addEventListener("click", function (ev) {
    // A click a key raised (detail 0) began no press.
    var from = ev.detail && pressStart && pressStart.isConnected ? pressStart : ev.target;
    pressStart = null;
    if (!ev.target.closest) return;
    var opener = ev.target.closest("[data-bottom-filter]");
    if (opener) {
      placeFilter();
      if (filterWide.matches) showPanel(!isOpen(panel()), opener, true);
      else if (filterSheet() && !sheetOpen(filterSheet())) {
        holdHistory(true);
        openSheet(filterSheet(), opener);
        setExpanded(true);
      }
      return;
    }
    // A select's list is portaled to <body>: a click in it is the panel's. So is a click that a
    // press inside began: a select opens its list at the press, and the click then lands on <body>.
    if (isOpen(panel()) && !panelOwns(ev.target) && !panelOwns(from)) showPanel(false);
  });
  var pressStart = null;
  function panelOwns(el) {
    return !!(el && el.closest && el.closest("#channels-filter-panel, [data-slot='select-content'], [data-base-ui-portal]"));
  }
  document.addEventListener("pointerdown", function (ev) {
    pressStart = ev.target;
  }, true);
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape" && isOpen(panel())) showPanel(false, null, true);
  });
  var resetting = false;
  // A reset's own changes reach no one: it asks once, after.
  document.addEventListener("change", function (ev) {
    if (resetting) ev.stopPropagation();
  }, true);
  document.addEventListener("change", function (ev) {
    var f = filterForm(), el = ev.target;
    if (!f || !el || el.form !== f || f.contains(el) || !window.htmx) return;
    htmx.trigger(f, "change");
  });
  // Reset Filters clears the filters where they stand, as any other change does: the popover or
  // the sheet stays up and the table follows (the link's href is the fallback without script). As a
  // link it navigated, which took the sheet away under its own history entry.
  document.addEventListener("click", function (ev) {
    var a = ev.target.closest && ev.target.closest("[data-filter-reset]");
    var f = filterForm(), fields = filterFields();
    if (!a || !f || !fields || !window.htmx || ev.button > 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
    ev.preventDefault();
    resetting = true;
    try {
      fields.querySelectorAll('input[type="radio"]').forEach(function (r) {
        r.checked = r.value === "";
      });
      fields.querySelectorAll('input[type="checkbox"]').forEach(function (c) {
        c.checked = false;
      });
      fields.querySelectorAll('[data-slot="select-trigger"]').forEach(function (t) {
        if (window.templ && window.templ.select) window.templ.select.setValue(t, "");
      });
    } finally {
      resetting = false;
    }
    // The row goes with the answer: the focus stays in the surface.
    var home = a.closest('[data-slot="dialog-content"]') || panel();
    if (home) home.focus({ preventScroll: true });
    htmx.trigger(f, "change");
  });

  // History while the Filter sheet is up (R3-overlay-B5). The sheet has a history entry of the page's
  // own URL (modal.js), so Back closes it and the page stays. A change pushed from under it lost
  // that entry's mark (htmx's snapshot replaces the entry's state first), and the sheet's close then
  // popped the filtered URL: the table filtered under the unfiltered URL, and Back moved the URL
  // without closing the sheet. So its changes push nothing while it is up, and once it has closed
  // and modal.js's pop has landed, the filter's URL is pushed as one step, as the popover's changes
  // are: Back after it is the page before the filter. htmx keeps a page's snapshot under the URL it
  // last set itself: until its next own history step the form carries hx-history="false", so the
  // filtered page is never kept under the unfiltered URL (a Back to it asks the server).
  var held = null, inflight = 0, settleOnIdle = false, session = false;
  function holdHistory(on) {
    var f = filterForm();
    if (!f) return;
    if (on) {
      session = true;
      if (held === null) held = f.getAttribute("hx-push-url");
      f.setAttribute("hx-push-url", "false");
      return;
    }
    if (held === null) return;
    // A request on its way reads hx-push-url as its answer lands: it keeps the hold.
    if (inflight > 0) {
      settleOnIdle = true;
      return;
    }
    f.setAttribute("hx-push-url", held);
    held = null;
  }
  function filterURL(f) {
    var q = new URLSearchParams(new FormData(f)).toString();
    return (f.getAttribute("hx-get") || location.pathname) + (q ? "?" + q : "");
  }
  // A query's filters, its empty values dropped: "?q=&state=" filters as "".
  function filtersOf(search) {
    var p = new URLSearchParams(search), out = [];
    p.forEach(function (v, k) {
      if (v !== "") out.push(k + "=" + v);
    });
    return out.sort().join("&");
  }
  function settleURL() {
    var f = filterForm();
    if (!f) return;
    var to = filterURL(f);
    if (filtersOf(to.split("?")[1] || "") === filtersOf(location.search)) return;
    history.pushState({ htmx: true }, "", to);
    f.setAttribute("hx-history", "false");
  }
  function onSheetEntry() {
    return !!(history.state && history.state.modal === "sheet");
  }
  function filterClosed() {
    // Only the close of a sheet this page opened, still in its page (a swap that took the page
    // away closes it too, and the URL is the new page's then).
    var f = filterForm();
    if (!session || !f || !f.isConnected) return;
    session = false;
    holdHistory(false);
    if (!onSheetEntry()) {
      settleURL();
      return;
    }
    // Done, Escape or the scrim: modal.js steps back off the sheet's entry; the URL follows after.
    var done = false;
    function after() {
      if (done) return;
      done = true;
      window.removeEventListener("popstate", landed);
      if (!onSheetEntry()) settleURL();
    }
    function landed() {
      setTimeout(after, 0);
    }
    window.addEventListener("popstate", landed);
    setTimeout(after, 2000);
  }
  document.addEventListener("htmx:beforeRequest", function (ev) {
    if (ev.detail && ev.detail.elt === filterForm()) inflight++;
  });
  document.addEventListener("htmx:afterRequest", function (ev) {
    if (!ev.detail || ev.detail.elt !== filterForm() || inflight === 0) return;
    inflight--;
    if (inflight === 0 && settleOnIdle && !sheetOpen(filterSheet())) {
      settleOnIdle = false;
      holdHistory(false);
    }
  });
  // htmx's own history step names the page again: its snapshots may be kept.
  ["htmx:pushedIntoHistory", "htmx:replacedInHistory", "htmx:historyRestore"].forEach(function (name) {
    document.addEventListener(name, function () {
      var f = filterForm();
      if (f) f.removeAttribute("hx-history");
    });
  });
  // The filter's answer replaces the table; the circle's state follows its count.
  document.addEventListener("htmx:afterSettle", function () {
    var c = document.getElementById("channels-filter-count");
    document.querySelectorAll("[data-bottom-filter]").forEach(function (b) {
      b.toggleAttribute("data-on", !!c && !c.hidden);
    });
  });

  // The playlist inspector: + shows it. At 1800px it stands beside the table unless hidden,
  // remembered in a cookie as the sidebar's state is; from 48rem it is the trailing panel
  // (html[data-inspector-open]); under 48rem the Add Channels sheet, holding #playlist-pane while
  // it is open.
  function inspectorEl() {
    return document.querySelector("[data-channels-inspector]");
  }
  function inspectorSheet() {
    return sheetEl("channels-inspector-sheet");
  }
  function paneHome() {
    var s = sheetBody(inspectorSheet()), pane = s && s.querySelector(":scope > #playlist-pane"), aside = inspectorEl();
    if (pane && aside) aside.appendChild(pane);
  }
  function pressed(on) {
    document.querySelectorAll("[data-inspector-toggle]").forEach(function (b) {
      b.setAttribute("aria-pressed", on ? "true" : "false");
    });
  }
  function clearInspector() {
    var root = document.documentElement;
    root.removeAttribute("data-inspector-open");
    root.removeAttribute("data-inspector-closing");
  }
  document.addEventListener("click", function (ev) {
    var t = ev.target.closest && ev.target.closest("[data-inspector-toggle], [data-inspector-close]");
    if (!t) return;
    var root = document.documentElement;
    var open;
    if (window.matchMedia("(min-width: 1800px)").matches) {
      open = root.hasAttribute("data-inspector-hidden");
      root.toggleAttribute("data-inspector-hidden", !open);
      document.cookie = "channels_inspector=" + (open ? "shown" : "hidden") + "; path=/; max-age=31536000; samesite=lax";
    } else if (inspectorWide.matches) {
      open = !!t.closest("[data-inspector-toggle]") && !root.hasAttribute("data-inspector-open");
      root.toggleAttribute("data-inspector-open", open);
      // Its Done takes itself away: the focus goes back to the + that showed it, not to <body>.
      if (!open && t.closest("[data-inspector-close]")) {
        var plus = Array.prototype.find.call(document.querySelectorAll("[data-inspector-toggle]"), function (b) {
          return b.getClientRects().length > 0;
        });
        if (plus) plus.focus({ preventScroll: true, focusVisible: ev.detail === 0 });
      }
    } else {
      var sheet = inspectorSheet(), body = sheetBody(sheet);
      var aside = inspectorEl(), pane = aside && aside.querySelector(":scope > #playlist-pane");
      if (!sheet || !body) return;
      if (pane) body.appendChild(pane);
      open = true;
      openSheet(sheet, t);
    }
    pressed(open);
  });
  // A sheet's close (Done, Escape, Back, the scrim): the pane goes home, the opener's state with it.
  document.addEventListener("dialog-close", function (ev) {
    var el = ev.target;
    if (el === inspectorSheet()) {
      paneHome();
      pressed(false);
    } else if (el === filterSheet()) {
      setExpanded(false);
      filterClosed();
    }
  });
  function placeInspector() {
    var sheet = inspectorSheet();
    if (inspectorWide.matches && sheetOpen(sheet)) closeSheet(sheet);
    if (!inspectorWide.matches && document.documentElement.hasAttribute("data-inspector-open")) {
      clearInspector();
      pressed(false);
    }
  }
  if (/(?:^|;\s*)channels_inspector=hidden/.test(document.cookie)) document.documentElement.setAttribute("data-inspector-hidden", "");
  document.addEventListener("DOMContentLoaded", placeFilter);
  document.addEventListener("htmx:afterSettle", placeFilter);
  if (filterWide.addEventListener) filterWide.addEventListener("change", placeFilter);
  if (inspectorWide.addEventListener) inspectorWide.addEventListener("change", placeInspector);

  // A wide shell's page search stands in the top row (style guide §4.4):
  // the page's filter form moves into the toolbar's sticky slot, outside
  // #page-body, and is taken away when the page is.
  var wideShell = window.matchMedia("(min-width: 64rem)");
  function placePageSearch() {
    var form = document.querySelector("form[data-page-search]");
    var slot = document.querySelector("[data-search-slot]");
    var home = document.querySelector("[data-page-search-home]");
    if (!form || !slot || !home) return;
    var to = wideShell.matches ? slot : home;
    if (form.parentElement !== to) to.appendChild(form);
  }
  document.addEventListener("htmx:beforeSwap", function (ev) {
    var t = ev.detail && ev.detail.target;
    if (t && t.id === "page-body") {
      document.querySelectorAll("[data-search-slot] > form[data-page-search]").forEach(function (f) {
        f.remove();
      });
      // The filter panel and the inspector leave with their page: their
      // facts must not outlive it (tablet-app kept data-inspector-open
      // across a move to the Guide).
      document.documentElement.removeAttribute("data-filter-open");
      clearInspector();
      panelOpener = null;
      session = false;
      held = null;
      inflight = 0;
      settleOnIdle = false;
    }
  });
  document.addEventListener("DOMContentLoaded", placePageSearch);
  document.addEventListener("htmx:afterSettle", placePageSearch);
  if (wideShell.addEventListener) wideShell.addEventListener("change", placePageSearch);

  // The rows' context menu: a long press on touch, a secondary click with a
  // pointer. Copy Stream URL, Edit…, Delete… (asked first).
  var menuRow = null;
  function menu() {
    return document.getElementById("channel-context");
  }
  function openMenu(row, x, y) {
    var m = menu();
    if (!m) return;
    menuRow = row;
    m.hidden = false;
    var w = m.offsetWidth, h = m.offsetHeight;
    var vw = document.documentElement.clientWidth, vh = window.innerHeight;
    m.style.left = Math.max(8, Math.min(x, vw - w - 8)) + "px";
    m.style.top = Math.max(8, Math.min(y, vh - h - 8)) + "px";
    var first = m.querySelector("[role='menuitem']");
    if (first) first.focus();
  }
  function closeMenu() {
    var m = menu();
    if (m) m.hidden = true;
    menuRow = null;
  }
  document.addEventListener("contextmenu", function (ev) {
    var row = ev.target.closest && ev.target.closest("[data-channel-row]");
    if (!row || selecting()) return;
    ev.preventDefault();
    openMenu(row, ev.clientX, ev.clientY);
  });
  var press = null;
  document.addEventListener("touchstart", function (ev) {
    var row = ev.target.closest && ev.target.closest("[data-channel-row]");
    if (!row || selecting() || ev.target.closest("[data-slot='switch']")) return;
    var tp = ev.touches[0];
    press = setTimeout(function () {
      press = null;
      openMenu(row, tp.clientX, tp.clientY);
    }, 500);
  }, { passive: true });
  ["touchend", "touchmove", "touchcancel"].forEach(function (n) {
    document.addEventListener(n, function () {
      if (press) clearTimeout(press);
      press = null;
    }, { passive: true });
  });
  document.addEventListener("click", function (ev) {
    var m = menu();
    if (!m || m.hidden) return;
    var item = ev.target.closest && ev.target.closest("#channel-context [data-context]");
    if (!item) {
      closeMenu();
      return;
    }
    ev.preventDefault();
    var row = menuRow;
    closeMenu();
    if (!row) return;
    switch (item.getAttribute("data-context")) {
      case "copy":
        var v = row.getAttribute("data-stream");
        if (v && navigator.clipboard) navigator.clipboard.writeText(v);
        break;
      case "edit":
        var link = row.querySelector("[data-row-link]");
        if (link) link.click();
        break;
      case "delete":
        var go = function () {
          htmx.ajax("POST", row.getAttribute("data-delete-href"), { target: "#" + row.id, swap: "outerHTML" });
        };
        var label = row.getAttribute("data-label") || "this channel";
        if (window.clustarr && window.clustarr.confirm) {
          window.clustarr.confirm({ title: "Delete " + label + "?", text: "Its number, name and guide mapping go with it.", action: "Delete", variant: "destructive" }, go);
        } else {
          go();
        }
        break;
    }
  }, true);
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape" && menu() && !menu().hidden) closeMenu();
  });
  window.addEventListener("scroll", closeMenu, true);

  document.addEventListener("DOMContentLoaded", function () {
    localise(document);
    relative(document);
    sweep(document);
  });
  // A swapped fragment's relative times are worded in the swap's task: the
  // document's, since an outerHTML or morph swap's target may be the old
  // element.
  document.addEventListener("htmx:afterSwap", function () {
    relative(document);
  });
  // The whole document, not the swap's target: a dialog htmx swaps in is
  // moved to <body> before htmx settles it (ui/static/portals.js).
  document.addEventListener("htmx:afterSettle", function () {
    localise(document);
    relative(document);
    sweep(document);
  });
})();
