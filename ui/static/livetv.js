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
  // Channels (2026-11-28, after Mail and Music; design spec §6.19): Select
  // shows the rows' circles; one Edit edits whatever is selected, a
  // channel's sheet for one and the bulk sheet for many. A row opens its
  // sheet; its actions are its context menu; the filter circle opens the
  // filter panel; + shows the playlist inspector.
  function channelBoxes() {
    return Array.prototype.slice.call(document.querySelectorAll("#channels-table [data-channel-select]"));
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
    var n = on.length;
    document.querySelectorAll("[data-channels-selected]").forEach(function (el) {
      var text = n + " Selected";
      if (el.textContent !== text) el.textContent = text;
      el.toggleAttribute("data-some", n > 0);
    });
    var head = document.querySelector("[data-channel-select-all]");
    if (head) head.setAttribute("aria-checked", n === 0 ? "false" : n === boxes.length ? "true" : "mixed");
    var href = "#";
    if (n === 1) {
      var row = on[0].closest("[data-channel-row]");
      href = row ? row.getAttribute("data-edit-href") : "#";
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
    var all = n > 0 && n === boxes.length;
    document.querySelectorAll("[data-select-all-button]").forEach(function (b) {
      var sw = b.querySelector("[data-select-all-word]"), dw = b.querySelector("[data-deselect-all-word]");
      if (sw) sw.hidden = all;
      if (dw) dw.hidden = !all;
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
  function selectAll(turnOn) {
    clickAll(channelBoxes().filter(function (box) {
      return isOn(box) !== turnOn;
    }));
    setTimeout(tallyChannels, 0);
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
      var boxes = channelBoxes();
      selectAll(!(boxes.length && boxes.every(isOn)));
      return;
    }
    var head = t.closest("[data-channel-select-all]");
    if (head && selecting()) {
      var all = channelBoxes();
      selectAll(!all.every(isOn));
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
    if (ev.key === "Escape" && selecting() && !document.querySelector('[role="dialog"]:not([hidden])')) setSelecting(false);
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

  // The filter panel: the circle opens it, Done, Esc or a click outside
  // closes it; its fields post with the search as they change. Where it is
  // a sheet (input.css, under 64rem) it slides up and back down as a
  // dialog's sheet does: a close sets data-closing and hides the panel
  // when the slide ends. It takes focus as it opens, and Done or Esc gives
  // it back to the circle that opened it (style guide §4.5.4).
  var panelOpener = null;
  function panel() {
    return document.getElementById("channels-filter-panel");
  }
  function isOpen(p) {
    return !!p && !p.hidden && !p.hasAttribute("data-closing");
  }
  function finishClose(p) {
    if (!p.hasAttribute("data-closing")) return;
    p.removeAttribute("data-closing");
    p.hidden = true;
  }
  function showPanel(on, opener, refocus) {
    var p = panel();
    if (!p || isOpen(p) === on) return;
    document.querySelectorAll("[data-bottom-filter]").forEach(function (b) {
      b.setAttribute("aria-expanded", on ? "true" : "false");
    });
    document.documentElement.toggleAttribute("data-filter-open", on);
    if (on) {
      p.removeAttribute("data-closing");
      p.hidden = false;
      panelOpener = opener || null;
      if (!p.hasAttribute("tabindex")) p.setAttribute("tabindex", "-1");
      p.focus({ preventScroll: true });
      return;
    }
    p.setAttribute("data-closing", "");
    // No slide where it is a popover (64rem and up): hide it at once.
    var slides = p.getAnimations ? p.getAnimations().some(function (a) {
      return a.animationName === "sheet-down" || a.animationName === "sheet-fade-out";
    }) : false;
    // animationend hides it; the timer only if that event never comes.
    var closing = (p._closing = {});
    if (slides) {
      setTimeout(function () {
        if (p._closing === closing) finishClose(p);
      }, 600);
    } else finishClose(p);
    if (refocus) {
      var to = panelOpener && panelOpener.isConnected && panelOpener.getClientRects().length ? panelOpener : null;
      if (!to) {
        to = Array.prototype.find.call(document.querySelectorAll("[data-bottom-filter]"), function (b) {
          return b.getClientRects().length > 0;
        });
      }
      if (to) to.focus({ preventScroll: true });
    }
    panelOpener = null;
  }
  document.addEventListener("animationend", function (ev) {
    var p = panel();
    if (p && ev.target === p && (ev.animationName === "sheet-down" || ev.animationName === "sheet-fade-out")) finishClose(p);
  });
  document.addEventListener("click", function (ev) {
    if (!ev.target.closest) return;
    var opener = ev.target.closest("[data-bottom-filter]");
    if (opener) {
      showPanel(!isOpen(panel()), opener, true);
      return;
    }
    if (ev.target.closest("[data-filter-done]")) {
      showPanel(false, null, true);
      return;
    }
    // A select's list is portaled to <body>: a click in it is the panel's.
    if (isOpen(panel()) && !ev.target.closest("#channels-filter-panel, [data-slot='select-content'], [data-base-ui-portal]")) showPanel(false);
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape" && isOpen(panel())) showPanel(false, null, true);
  });
  // The filter's answer replaces the table; the circle's state follows its
  // count.
  document.addEventListener("htmx:afterSettle", function () {
    var c = document.getElementById("channels-filter-count");
    document.querySelectorAll("[data-bottom-filter]").forEach(function (b) {
      b.toggleAttribute("data-on", !!c && !c.hidden);
    });
  });

  // The playlist inspector: + shows it (a trailing panel on a desktop, a
  // sheet on touch); at 1800px it stands beside the table unless hidden,
  // remembered in a cookie as the sidebar's state is. Where it is a sheet
  // (under 48rem) it rises with sheet-up and its close mirrors it: the
  // close sets data-inspector-closing, which plays sheet-down (input.css),
  // and the sheet goes when the slide ends (R2-content-B3, 2026-12-08:
  // style guide §12, a sheet's exit mirrors its entrance).
  function inspectorEl() {
    return document.querySelector("[data-channels-inspector]");
  }
  function finishInspector() {
    var root = document.documentElement;
    if (!root.hasAttribute("data-inspector-closing")) return;
    root.removeAttribute("data-inspector-closing");
    root.removeAttribute("data-inspector-open");
  }
  function closeInspector() {
    var root = document.documentElement;
    root.setAttribute("data-inspector-closing", "");
    var el = inspectorEl();
    var slides = !!el && !!el.getAnimations && el.getAnimations().some(function (a) {
      return a.animationName === "sheet-down" || a.animationName === "sheet-fade-out";
    });
    if (!slides) {
      finishInspector();
      return;
    }
    var closing = (root._inspectorClosing = {});
    setTimeout(function () {
      if (root._inspectorClosing === closing) finishInspector();
    }, 600);
  }
  document.addEventListener("animationend", function (ev) {
    var el = inspectorEl();
    if (el && ev.target === el && (ev.animationName === "sheet-down" || ev.animationName === "sheet-fade-out")) finishInspector();
  });
  document.addEventListener("click", function (ev) {
    var t = ev.target.closest && ev.target.closest("[data-inspector-toggle], [data-inspector-close]");
    if (!t) return;
    var root = document.documentElement;
    var wide = window.matchMedia("(min-width: 1800px)").matches;
    var open;
    if (wide) {
      open = root.hasAttribute("data-inspector-hidden");
      root.toggleAttribute("data-inspector-hidden", !open);
      document.cookie = "channels_inspector=" + (open ? "shown" : "hidden") + "; path=/; max-age=31536000; samesite=lax";
    } else {
      var shown = root.hasAttribute("data-inspector-open") && !root.hasAttribute("data-inspector-closing");
      open = !!t.closest("[data-inspector-toggle]") && !shown;
      if (open) {
        root.removeAttribute("data-inspector-closing");
        root.setAttribute("data-inspector-open", "");
      } else if (shown) closeInspector();
    }
    document.querySelectorAll("[data-inspector-toggle]").forEach(function (b) {
      b.setAttribute("aria-pressed", open ? "true" : "false");
    });
  });
  if (/(?:^|;\s*)channels_inspector=hidden/.test(document.cookie)) document.documentElement.setAttribute("data-inspector-hidden", "");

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
      // The filter panel leaves with its page: its fact must not hide the
      // next page's tab bar.
      document.documentElement.removeAttribute("data-filter-open");
      panelOpener = null;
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
    sweep(document);
  });
  // The whole document, not the swap's target: a dialog htmx swaps in is
  // moved to <body> before htmx settles it (ui/static/portals.js).
  document.addEventListener("htmx:afterSettle", function () {
    localise(document);
    sweep(document);
  });
})();
