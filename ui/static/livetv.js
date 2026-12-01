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
  function isOn(box) {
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
        var input = b.parentElement && b.parentElement.querySelector("input[name='item']");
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
  function setSelecting(on) {
    var s = scope();
    if (!s) return;
    s.toggleAttribute("data-selecting", on);
    document.documentElement.toggleAttribute("data-selecting-rows", on);
    document.querySelectorAll("[data-channels-select-toggle]").forEach(function (t) {
      t.setAttribute("aria-pressed", on ? "true" : "false");
    });
    if (!on) {
      channelBoxes().forEach(function (box) {
        if (isOn(box)) box.click();
      });
    }
    setTimeout(tallyChannels, 0);
  }
  function selectAll(turnOn) {
    channelBoxes().forEach(function (box) {
      if (isOn(box) !== turnOn) box.click();
    });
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
    if (head) {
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
      var own = t.matches("input") || t.closest("[data-slot='switch'], [data-picker-link], [data-channel-select], td:has(> [data-channel-select])");
      if (box && (selecting() || ev.metaKey || ev.ctrlKey || ev.shiftKey) && !own) {
        ev.preventDefault();
        ev.stopImmediatePropagation();
        if (!selecting()) setSelecting(true);
        box.click();
      }
    }
    if (t.closest("#channels-table")) setTimeout(tallyChannels, 0);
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

  // The filter panel: the circle opens it, Done, Esc or a click outside
  // closes it; its fields post with the search as they change.
  function panel() {
    return document.getElementById("channels-filter-panel");
  }
  function showPanel(on) {
    var p = panel();
    if (!p) return;
    p.hidden = !on;
    document.querySelectorAll("[data-bottom-filter]").forEach(function (b) {
      b.setAttribute("aria-expanded", on ? "true" : "false");
    });
    document.documentElement.toggleAttribute("data-filter-open", on);
  }
  document.addEventListener("click", function (ev) {
    if (!ev.target.closest) return;
    if (ev.target.closest("[data-bottom-filter]")) {
      var p = panel();
      showPanel(!!p && p.hidden);
      return;
    }
    if (ev.target.closest("[data-filter-done]")) {
      showPanel(false);
      return;
    }
    var p2 = panel();
    // A select's list is portaled to <body>: a click in it is the panel's.
    if (p2 && !p2.hidden && !ev.target.closest("#channels-filter-panel, [data-slot='select-content'], [data-base-ui-portal]")) showPanel(false);
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape" && panel() && !panel().hidden) showPanel(false);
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
  // remembered in a cookie as the sidebar's state is.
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
      open = t.closest("[data-inspector-toggle]") && !root.hasAttribute("data-inspector-open");
      root.toggleAttribute("data-inspector-open", !!open);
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
