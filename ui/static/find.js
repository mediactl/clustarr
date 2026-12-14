/*
 * The top bar search's keys (2026-10-01, after Sonarr's and Radarr's
 * header search). htmx fills #library-find-results from the box as the
 * reader types, and #library-find-count out of band; this moves a
 * highlight through its links with the arrow keys, opens the highlighted
 * one (or the first) with Enter, and closes the dropdown with Escape, a
 * click outside it or an emptied box. Nothing here fetches.
 */
(function () {
  "use strict";

  function parts(el) {
    var root = el && el.closest ? el.closest("[data-find]") : null;
    if (!root) return null;
    return {
      root: root,
      input: root.querySelector("[data-find-input]"),
      group: root.querySelector('[data-slot="input-group"]'),
      results: root.querySelector("#library-find-results"),
      count: root.querySelector("#library-find-count"),
    };
  }

  function options(p) {
    return Array.prototype.slice.call(p.results.querySelectorAll("[data-find-ref]"));
  }

  function activeIndex(opts) {
    for (var i = 0; i < opts.length; i++) {
      if (opts[i].hasAttribute("data-find-active")) return i;
    }
    return -1;
  }

  // highlight marks option i and tells the box which one it is
  // (aria-activedescendant), so a screen reader announces the highlighted
  // match; i < 0 clears it.
  function highlight(opts, i, input) {
    opts.forEach(function (o, j) {
      if (!o.id) o.id = "find-opt-" + j;
      if (j === i) {
        o.setAttribute("data-find-active", "");
        o.setAttribute("aria-selected", "true");
        o.scrollIntoView({ block: "nearest" });
      } else {
        o.removeAttribute("data-find-active");
        o.removeAttribute("aria-selected");
      }
    });
    if (!input) return;
    if (i >= 0 && opts[i]) input.setAttribute("aria-activedescendant", opts[i].id);
    else input.removeAttribute("aria-activedescendant");
  }

  // place puts the dropdown under the input group. It is position: fixed so
  // no ancestor's overflow can clip it, which means following the box by
  // hand: at least 320px wide, never wider than the window less a gutter,
  // the window's whole width under 640px, never above the top bar's foot,
  // and no taller than the room under it (2026-11-17: it ran off a phone's
  // right edge and widened the page, and a landscape phone's foot cut it).
  function place(p) {
    var row = p.input.closest("#app-sidebar-mobile");
    if (row && searching()) {
      placeAbove(p, row);
      return;
    }
    p.results.style.bottom = "";
    var r = (p.group || p.input).getBoundingClientRect();
    var vw = document.documentElement.clientWidth;
    var w = Math.min(Math.max(r.width, 320), vw - 16);
    var left = Math.min(Math.max(r.left, 8), vw - 8 - w);
    if (vw < 640) {
      left = 8;
      w = vw - 16;
    }
    var top = r.bottom + 6;
    var vh = window.visualViewport ? window.visualViewport.height : window.innerHeight;
    p.results.style.top = top + "px";
    p.results.style.left = left + "px";
    p.results.style.width = w + "px";
    p.results.style.setProperty("--find-max-h", Math.max(160, vh - top - 12) + "px");
  }

  // The phone's search (the designer, 2026-12-08, after iOS 26's Search
  // tab): the field takes the tab bar's place at the screen's foot, so its
  // results stand above it -- above the scope strip when that shows -- as
  // wide as the row, from 8 above it up to 8 under the status bar, the best
  // match on top. Until then the list opened under the field, off the
  // screen.
  var safeTop = 0;
  function measureSafeTop() {
    var probe = document.createElement("div");
    probe.style.cssText = "position:fixed;top:0;padding-top:env(safe-area-inset-top);visibility:hidden;pointer-events:none";
    document.body.appendChild(probe);
    safeTop = probe.getBoundingClientRect().height;
    probe.remove();
  }
  function placeAbove(p, row) {
    var de = document.documentElement;
    var r = row.getBoundingClientRect();
    var top = r.top;
    var sc = p.root.querySelector("[data-search-scope]");
    var s = sc ? sc.getBoundingClientRect() : null;
    if (s && s.height) top = Math.min(top, s.top);
    var vv = window.visualViewport;
    var ceiling = (vv ? vv.offsetTop : 0) + safeTop + 8;
    p.results.style.top = "auto";
    p.results.style.bottom = de.clientHeight - top + 8 + "px";
    p.results.style.left = r.left + "px";
    p.results.style.width = r.width + "px";
    p.results.style.setProperty("--find-max-h", Math.max(0, top - 8 - ceiling) + "px");
  }

  // --kb is how much of the layout viewport the keyboard covers: the row
  // rides 8 above it. It is set on the sheet, its one reader, so a change
  // restyles the sheet alone; 0 (no keyboard, or no visualViewport) is no
  // property at all.
  var kb = 0;
  function measureKeyboard() {
    var sheet = document.getElementById("app-sidebar-mobile");
    var vv = window.visualViewport;
    var next = vv && searching() ? Math.max(0, Math.round(window.innerHeight - vv.height - vv.offsetTop)) : 0;
    if (!sheet || next === kb) return;
    kb = next;
    if (kb) sheet.style.setProperty("--kb", kb + "px");
    else sheet.style.removeProperty("--kb");
  }

  function close(p) {
    p.results.innerHTML = "";
    p.input.setAttribute("aria-expanded", "false");
    p.input.removeAttribute("aria-activedescendant");
  }

  // The search lives in the sidebar (the Liquid Glass shell, 2026-11-28):
  // where the sidebar is hidden -- a tablet's overlay, a phone's sheet, a
  // desktop that hid it -- a search button opens it and focuses the box in
  // the same gesture (iOS raises the keyboard only inside one).
  function input() {
    return document.querySelector("#header-find [data-find-input]");
  }
  // A wide shell (style guide §4.4, after Apple Music on a landscape iPad)
  // puts the search in the content's top row: this one element moves into
  // [data-search-slot], outside #page-body so no page swap takes it,
  // and back into the sidebar where the sidebar carries it.
  var wide = window.matchMedia("(min-width: 64rem)");
  function home() {
    var box = document.getElementById("header-find");
    var slot = document.querySelector("[data-search-slot]");
    var nest = document.querySelector("[data-header-find-home]");
    if (!box || !slot || !nest) return;
    var to = wide.matches ? slot : nest;
    if (box.parentElement !== to) to.appendChild(box);
  }
  home();
  if (wide.addEventListener) wide.addEventListener("change", home);
  // A child page's search is collapsed to a circle; opening it expands the
  // capsule over the title until it is left empty.
  function childPage() {
    return !!document.querySelector("#page-body [data-topbar] [data-back]:not([data-root-back])");
  }
  function collapse() {
    document.documentElement.removeAttribute("data-find-expanded");
  }
  document.addEventListener("focusout", function (e) {
    var box = document.getElementById("header-find");
    if (!box || !box.contains(e.target)) return;
    setTimeout(function () {
      var i = input();
      if (box.contains(document.activeElement) || (i && i.value)) return;
      collapse();
    }, 0);
  });

  // The scope: Library asks the find handler; Add New offers the kind's Add
  // page with what was typed.
  function scopeOf(el) {
    var box = el && el.closest ? el.closest("[data-find]") : null;
    var sc = box ? box.querySelector("[data-search-scope]") : null;
    var on = sc ? sc.querySelector("[data-scope][data-active]") : null;
    return { el: sc, mode: on ? on.getAttribute("data-scope") : "library" };
  }
  function addRow(p) {
    var sc = scopeOf(p.input);
    var q = p.input.value.trim();
    if (!q || !sc.el) {
      close(p);
      return;
    }
    var a = document.createElement("a");
    a.setAttribute("role", "option");
    a.setAttribute("data-find-ref", "add");
    a.setAttribute("href", sc.el.getAttribute("data-add-href") + "?q=" + encodeURIComponent(q));
    a.className = "flex items-center gap-2 px-3 py-2";
    a.textContent = "Search for \u201c" + q + "\u201d to add";
    p.results.replaceChildren(a);
    p.input.setAttribute("aria-expanded", "true");
    place(p);
  }
  // choose makes b the scope: checked, the group's one tab stop (a roving
  // tabindex), and the find follows it. A press takes the focus back to
  // the field (the phone's keyboard stays up); a key (Space, Enter, an
  // arrow) leaves it on the radio, as a radio group does (2026-12-13,
  // R3-lens-input-5: Space sent the focus to the field).
  function choose(b, keep) {
    carried = false;
    var sc = b.closest("[data-search-scope]");
    sc.querySelectorAll("[data-scope]").forEach(function (x) {
      var on = x === b;
      x.toggleAttribute("data-active", on);
      x.setAttribute("aria-checked", on ? "true" : "false");
      x.setAttribute("tabindex", on ? "0" : "-1");
    });
    if (keep) b.focus({ preventScroll: true });
    var p = parts(b);
    if (!p) return;
    if (!keep) p.input.focus({ preventScroll: true });
    if (b.getAttribute("data-scope") === "add") addRow(p);
    else if (p.input.value.trim()) htmx.trigger(p.input, "search");
  }
  document.addEventListener("click", function (e) {
    var b = e.target.closest && e.target.closest("[data-search-scope] [data-scope]");
    if (!b) return;
    // detail 0: the button's own Space or Enter.
    choose(b, e.detail === 0);
  });
  document.addEventListener("keydown", function (e) {
    var b = e.target.closest && e.target.closest("[data-search-scope] [data-scope]");
    if (!b || e.altKey || e.ctrlKey || e.metaKey) return;
    var step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
    if (!step) return;
    e.preventDefault();
    var all = Array.prototype.slice.call(b.closest("[data-search-scope]").querySelectorAll("[data-scope]"));
    var next = all[(all.indexOf(b) + step + all.length) % all.length];
    if (next) choose(next, true);
  });
  document.addEventListener("htmx:beforeRequest", function (e) {
    var el = e.detail && e.detail.elt;
    if (!el || !el.matches || !el.matches("[data-find-input]")) return;
    // A query a rotation carried in waits for the reader (carryQuery).
    if (carried) {
      e.preventDefault();
      return;
    }
    if (scopeOf(el).mode !== "add") return;
    e.preventDefault();
    var p = parts(el);
    if (p) addRow(p);
  });

  function openPhone(from) {
    var i = input();
    if (!i) return null;
    if (wide.matches) {
      home();
      if (childPage()) document.documentElement.setAttribute("data-find-expanded", "");
      i.focus();
      return i;
    }
    if (phone.matches) return openSearch(i);
    // A tablet's overlay sidebar carries the search: open it and focus the
    // box in the same gesture, so iOS raises the keyboard. The drawer takes
    // the focus to the box, not its first row, and gives it back to the
    // Search circle that opened it (shell.js openDrawer; R5-shell-nav-3).
    var shell = window.clustarr || {};
    if (!(shell.openDrawer && shell.openDrawer(i, from)) && (i.offsetParent === null || i.getBoundingClientRect().right <= 0)) {
      var t = document.querySelector('[data-templ-sidebar-trigger="app-sidebar"]');
      if (t) t.click();
    }
    i.focus({ preventScroll: true });
    return i;
  }
  function closePhone() {
    var i = input();
    var p = i ? parts(i) : null;
    if (p) close(p);
  }

  // A phone's search circle opens the sidebar's sheet as the search alone
  // (input.css: html[data-search-mode] hides the tab bar, the sheet's own
  // data-search-row makes it the row, so the switch restyles only the
  // sheet): one layer, so a menu that is open
  // closes first and an open dialog refuses it; the field takes focus in
  // the press's own task, so iOS raises the keyboard, and the page behind
  // does not move. It ends with its sheet (dialog-close below): Escape, the
  // close circle, a press on the scrim, or a navigation (shell.js).
  var phone = window.matchMedia("(max-width: 767.98px)");
  var opened = null; // { y }: where the page stood when the search opened
  var leaving = false; // the search ends with a navigation: focus stays put
  var carry = null; // the query a rotation keeps (carryQuery), or null
  var ended = null; // { q, at }: the query the phone's search ended with, and when
  function searching() {
    return document.documentElement.hasAttribute("data-search-mode");
  }
  function sheetEl() {
    return document.getElementById("app-sidebar-mobile");
  }
  function closeCircle(sheet) {
    return sheet ? sheet.querySelector('[data-sidebar="header"] [data-templ-dialog-close]') : null;
  }
  function openSearch(i) {
    var dialog = window.templ && window.templ.dialog;
    var sheet = sheetEl();
    if (searching() && sheet && dialog && dialog.isOpen(sheet)) {
      i.focus({ preventScroll: true });
      return i;
    }
    if (document.querySelector('[data-slot="dialog-content"][data-open], [data-slot="alert-dialog-content"][data-open]')) return null;
    var shell = window.clustarr || {};
    if (shell.closePopups) shell.closePopups();
    opened = { y: window.scrollY };
    leaving = false;
    measureSafeTop();
    document.documentElement.setAttribute("data-search-mode", "");
    if (sheet) sheet.setAttribute("data-search-row", "");
    measureKeyboard();
    var x = closeCircle(sheet);
    if (x) x.setAttribute("aria-label", "Close Search");
    if (window.templ && window.templ.sidebar) window.templ.sidebar.setOpenMobile(true, "app-sidebar");
    i.focus({ preventScroll: true });
    // The sheet's focus manager queues its first tabbable (the close
    // circle) for the next frame; queued after it, this cancels it.
    queueMicrotask(function () {
      var fm = window.templ && window.templ.focusManager;
      if (fm && fm.enqueueFocus && searching()) fm.enqueueFocus(i, { preventScroll: true, sync: true });
    });
    if (window.scrollY !== opened.y) window.scrollTo(0, opened.y);
    return i;
  }
  // endSearch closes the search's sheet; the search itself ends once the
  // sheet has gone (finishSearch). nav: a navigation ends it, so focus is
  // the new page's, not the search circle's.
  function endSearch(nav) {
    if (!searching()) return;
    if (nav) leaving = true;
    var dialog = window.templ && window.templ.dialog;
    var sheet = sheetEl();
    if (sheet && dialog && dialog.isOpen(sheet)) {
      if (window.templ.sidebar) window.templ.sidebar.setOpenMobile(false, "app-sidebar");
      else dialog.close(sheet);
    } else {
      finishSearch();
    }
  }
  function finishSearch() {
    if (!searching()) return;
    document.documentElement.removeAttribute("data-search-mode");
    measureKeyboard();
    var sheet = sheetEl();
    if (sheet) sheet.removeAttribute("data-search-row");
    var x = closeCircle(sheet);
    if (x) x.setAttribute("aria-label", "Close");
    var i = input();
    var p = i ? parts(i) : null;
    if (p) {
      ended = { q: p.input.value, at: performance.now() };
      close(p);
      // A rotation to a width that shows another search field keeps the
      // typed query in it (carryQuery); any other end empties the box.
      p.input.value = carry === null ? "" : carry;
      carry = null;
      if (p.count) p.count.textContent = "";
      p.results.style.bottom = "";
    }
    var was = opened;
    opened = null;
    if (leaving) {
      leaving = false;
      return;
    }
    // After the focus manager's own return (a microtask): focus comes home
    // to the tab bar's search circle, and the page is where it was. A jump
    // of half a screen or more is put back; a smaller move is the browser's
    // scroll anchoring keeping the view still while a grid still filling
    // grew above it, and putting that back would move the view.
    setTimeout(function () {
      var circle = document.querySelector("[data-tabbar] [data-find-open-button]");
      if (circle) circle.focus({ preventScroll: true });
      if (was && Math.abs(window.scrollY - was.y) >= window.innerHeight / 2) window.scrollTo(0, was.y);
    }, 0);
  }
  // Rotating to a width the phone's search does not serve (the media query
  // stops matching) ends the search; the query typed so far goes into the
  // field the new width shows -- the tablet shell's, else the sidebar's, one
  // element that stands in the sheet only on a phone -- not focused, with no
  // results open. Rotating back does not reopen the phone's search.
  //
  // The carry sets the value only (2026-12-13, R3-carried-overlay-B5-regression-1):
  // a find the typing had queued (hx-trigger's delay) still fired after the
  // rotation, and its answer opened the results under a field the new
  // width had moved off screen, where Escape (which the field alone heard)
  // could not close them. carried holds every find of the field until the
  // reader types in it again, and the results of the field left close.
  var carried = false;
  function carryQuery() {
    var i = input();
    if (!i) return;
    carried = true;
    // An answer still on its way would open the results under the new field.
    if (window.htmx) window.htmx.trigger(i, "htmx:abort");
    document.querySelectorAll("[data-find]").forEach(function (root) {
      var p = parts(root);
      if (p && p.results) close(p);
    });
    if (searching()) {
      // finishSearch puts the query back when the sheet has gone.
      carry = i.value;
      endSearch();
    } else if (ended && performance.now() - ended.at < 500) {
      // The sheet closed with the width before the query was seen.
      i.value = ended.q;
    }
    ended = null;
  }
  if (phone.addEventListener) {
    phone.addEventListener("change", function (e) {
      if (!e.matches) carryQuery();
    });
  }
  document.addEventListener("dialog-close", function (e) {
    if (e.target && e.target.id === "app-sidebar-mobile") finishSearch();
  });
  window.clustarr = window.clustarr || {};
  window.clustarr.endSearch = endSearch;

  // An emptied box answers nothing (the handler sends no count), so the
  // count is cleared here.
  document.addEventListener("input", function (e) {
    if (!e.target.matches || !e.target.matches("[data-find-input]")) return;
    // The reader typed: the field finds again.
    if (e.isTrusted) carried = false;
    var p = parts(e.target);
    if (p && p.count && e.target.value.trim() === "") p.count.textContent = "";
  });

  // Escape closes an open results list wherever the focus stands (2026-12-13,
  // R3-carried-overlay-B5-regression-1): a list a rotation left open had
  // nothing that heard the key. The field's own Escape is below.
  document.addEventListener("keydown", function (e) {
    if (e.key !== "Escape" || (e.target.matches && e.target.matches("[data-find-input]"))) return;
    document.querySelectorAll("[data-find]").forEach(function (root) {
      var p = parts(root);
      if (p && p.results && p.results.children.length) close(p);
    });
  });

  document.addEventListener("keydown", function (e) {
    if (!e.target.matches || !e.target.matches("[data-find-input]")) return;
    // A key in the field is the reader's: a carried query finds again.
    if (e.isTrusted && e.key !== "Escape" && e.key !== "Tab") carried = false;
    var p = parts(e.target);
    if (!p) return;
    var opts = options(p);
    var i = activeIndex(opts);
    switch (e.key) {
      case "ArrowDown":
        if (!opts.length) return;
        e.preventDefault();
        highlight(opts, (i + 1) % opts.length, p.input);
        break;
      case "ArrowUp":
        if (!opts.length) return;
        e.preventDefault();
        highlight(opts, i <= 0 ? opts.length - 1 : i - 1, p.input);
        break;
      case "Enter":
        if (!opts.length) return;
        e.preventDefault();
        // A click, so htmx's boost takes it as a tap on the row would be:
        // a navigation in place, which ends the phone's search (shell.js).
        opts[Math.max(i, 0)].click();
        break;
      case "Escape":
        if (searching()) {
          endSearch();
          break;
        }
        if (e.target.value === "") {
          closePhone();
          collapse();
          e.target.blur();
        }
        close(p);
        break;
    }
  });

  // A new dropdown starts with nothing highlighted and marks the box open.
  document.addEventListener("htmx:afterSwap", function (e) {
    var p = parts(e.target);
    if (!p || e.target !== p.results) return;
    p.input.setAttribute("aria-expanded", p.results.children.length ? "true" : "false");
    place(p);
  });

  function placeAll() {
    document.querySelectorAll("[data-find]").forEach(function (root) {
      var p = parts(root);
      if (p.results.children.length) place(p);
    });
  }
  window.addEventListener("resize", placeAll);
  window.addEventListener("scroll", placeAll, true);

  // The keyboard moves the visual viewport: the phone's row rides it, and
  // its results follow.
  function followViewport() {
    if (searching()) measureKeyboard();
    placeAll();
  }
  if (window.visualViewport) {
    window.visualViewport.addEventListener("resize", followViewport);
    window.visualViewport.addEventListener("scroll", followViewport);
  }

  document.addEventListener("click", function (e) {
    var t = e.target && e.target.closest ? e.target : null;
    if (t && t.closest("[data-find-open-button]")) {
      openPhone(t.closest("[data-find-open-button]"));
      return;
    }
    if (t && t.closest("[data-find-cancel]")) {
      closePhone();
      return;
    }
    document.querySelectorAll("[data-find]").forEach(function (root) {
      if (!root.contains(e.target)) close(parts(root));
    });
  });

  // Nothing transient rides into history (the designer, R5-shell-nav-2,
  // 2026-12-14). htmx snapshots the whole <body> -- the search's results
  // with it -- before the swap that leaves a page, and library.js keeps a
  // library tab's shell at that swap: Back to the Dashboard showed ten
  // stale results under an empty box. The results close at the snapshot
  // and at a #page-body swap that leaves the page (capture, on the
  // document, so before library.js's keepPage), with any find still on
  // its way; a restore closes any an older snapshot carried. Closed is the
  // box's aria-expanded false, no options and no count.
  function shut(p) {
    if (!p || !p.results || !p.input) return;
    if (p.results.children.length || p.input.getAttribute("aria-expanded") === "true") close(p);
    if (p.count && p.count.textContent) p.count.textContent = "";
  }
  function shutAll(abort) {
    document.querySelectorAll("[data-find]").forEach(function (root) {
      var p = parts(root);
      if (!p) return;
      if (abort && window.htmx && p.input && p.input.classList.contains("htmx-request")) window.htmx.trigger(p.input, "htmx:abort");
      shut(p);
    });
  }
  document.addEventListener("htmx:beforeHistorySave", function () {
    shutAll(true);
  });
  document.addEventListener(
    "htmx:beforeSwap",
    function (e) {
      var d = e.detail;
      if (!d || !d.target || d.target.id !== "page-body" || !d.shouldSwap) return;
      var elt = d.requestConfig && d.requestConfig.elt;
      if (elt && elt.id === "page-refresh") return;
      shutAll(true);
    },
    true,
  );
  document.addEventListener("htmx:historyRestore", function () {
    shutAll(false);
  });

  // A page swap ends the phone's search.
  document.addEventListener("htmx:afterSettle", function (e) {
    if (e.detail && e.detail.target && e.detail.target.id === "page-body") {
      closePhone();
      collapse();
      endSearch(true);
    }
    home();
  });

  // "/" focuses the search from anywhere a key is not being typed and no
  // dialog is open; on a phone it opens the search first.
  document.addEventListener("keydown", function (e) {
    if (e.key !== "/" || e.ctrlKey || e.metaKey || e.altKey) return;
    var a = document.activeElement;
    if (a && (a.matches("input, textarea, select") || a.isContentEditable)) return;
    // An open dialog, not a mounted one: the phone's sheet is a dialog
    // whose portal hides it, and it matched ":not([hidden])" always.
    if (document.querySelector('[role="dialog"][data-open], [role="alertdialog"][data-open]')) return;
    var box = input();
    if (!box) return;
    e.preventDefault();
    box = openPhone();
    if (box) box.select();
  });
})();
