/*
 * The library page's mass editor and Options (2026-10-06, after Sonarr's).
 *
 * - [data-action="select-toggle"] turns selecting on and off: it toggles
 *   data-selecting on #library-page, whose group variants swap the
 *   toolbar's label and show the cards' marks, Select All and the bulk bar.
 *   While selecting, a click on a card ([data-ref]) selects it instead of
 *   opening it (data-selected="true"); [data-action="select-all"] selects every
 *   card the view keeps, filled or empty. The selection is kept here, by
 *   item, and re-applied whenever a card is filled or the live stream
 *   replaces it -- the stream morphs
 *   them (idiomorph, 2026-10-21), which still syncs every attribute to the
 *   frame's markup and so strips data-selected. Turning selecting off,
 *   or a view change that replaces #library-page, clears it.
 * - A [data-bulk-form] submits the selection as repeated "item" fields,
 *   namespace/kind/name, read from each card's data-ref and data-kind;
 *   [data-bulk-action] buttons and "…" rows are disabled while nothing is
 *   selected (the "…" itself, [data-bulk-more], never: Select All is in it),
 *   and every [data-selected-count] shows how many are.
 * - A card's own Delete ([data-card-delete], 2026-10-06) opens the same
 *   delete dialog for that item alone: the dialog then names it, and its
 *   form posts it instead of the selection; the bulk bar's Delete goes back
 *   to the selection. #action-status, where a card's other actions answer,
 *   is cleared a few seconds after each answer.
 * - The cards' actions are one bar ([data-card-actions], 2026-11-10), moved
 *   into the card under the pointer or holding focus, and parked back in
 *   [data-card-actions-home] before a card it sits in is morphed or
 *   removed; its buttons post to the card's own route, put in place of the
 *   placeholder at htmx:configRequest.
 * - The stream's library-manifest event (2026-11-10, the library no longer
 *   paginates) lists the cards the view keeps, in order, each with its
 *   fingerprint; the grid's card roots are made to match, and only the cards
 *   near the viewport hold their insides ("The cards in view", below).
 * - Saved custom filters are the reader's own, per tab, in localStorage
 *   (clustarr.library.filters): the Filter menu lists them
 *   ([data-saved-filters], from its template), the save dialog adds the
 *   page's view under a name, an entry's x forgets it. [data-open-dialog]
 *   opens a dialog by id; [data-filter-remove] drops a builder row.
 * - The Options menu's poster size ([data-poster-size] radio items) and
 *   "Show details" ([data-library-option="details"]) are the reader's own:
 *   kept in localStorage and applied to <html> as --library-poster-width
 *   (from 40rem), --library-cols (a phone's column count) and
 *   data-library-details="hidden", so they outlast every swap.
 *
 * Bound once by delegation.
 */
(function () {
  "use strict";
  // selected is the page shown's selection. A selection belongs to its page
  // (2026-12-09, the designer's round 3): a kept tab takes its own with it
  // (keepPage, kept.selected) and gets it back (restoreKept), as Photos
  // keeps each tab's, and the page that comes next starts with none.
  var selected = new Set();
  // single is the item a card's Delete opened the dialog for, else null.
  var single = null;

  // The library page shown, never the kept tab's (#page-keep).
  function page() {
    return document.querySelector("#page-body #library-page");
  }
  // shown is whether el belongs to the page shown or to the shell, never
  // to the kept tab: a document-wide lookup reads the kept copy too
  // (2026-12-09, the round 3 hotfix's class). A menu or a dialog a page
  // portals to the body's end is the page shown's.
  function inShown(el) {
    return !!el && !(el.closest && el.closest("#page-keep"));
  }
  function shownAll(sel) {
    return Array.prototype.filter.call(document.querySelectorAll(sel), inShown);
  }
  function shownOne(sel) {
    var el = document.querySelector(sel);
    if (inShown(el)) return el;
    var all = shownAll(sel);
    return all.length ? all[0] : null;
  }
  // byId is the element with this id that is not the kept copy's.
  function byId(id) {
    if (!id) return null;
    var el = document.getElementById(id);
    if (!el || inShown(el)) return el;
    return shownOne("#" + CSS.escape(id));
  }
  function selecting() {
    var p = page();
    return !!(p && p.hasAttribute("data-selecting"));
  }
  function itemOf(card) {
    var ref = (card.getAttribute("data-ref") || "").split("/");
    if (ref.length !== 2) return "";
    return ref[0] + "/" + card.getAttribute("data-kind") + "/" + ref[1];
  }
  function cards() {
    var p = page();
    return p ? Array.prototype.slice.call(p.querySelectorAll("#library-rows [data-ref]")) : [];
  }

  // A selecting grid is a set of checkboxes to assistive technology
  // (2026-12-13, the designer's round 3, R3-lens-input-4), as a list's rows
  // are (views.listselect): every card's link is role="checkbox" with
  // aria-checked while the page selects, and neither once it stops. The
  // mark stays aria-hidden; the link names the card. Written only when it
  // changes: a stream frame renders every card.
  function linkOf(card) {
    var a = card.firstElementChild;
    return a && a.hasAttribute("data-card-link") ? a : card.querySelector("[data-card-link]");
  }
  function checkLink(card, sel, on) {
    var link = linkOf(card);
    if (!link) return;
    if (!sel) {
      if (link.hasAttribute("role")) link.removeAttribute("role");
      if (link.hasAttribute("aria-checked")) link.removeAttribute("aria-checked");
      return;
    }
    var v = on ? "true" : "false";
    if (link.getAttribute("role") !== "checkbox") link.setAttribute("role", "checkbox");
    if (link.getAttribute("aria-checked") !== v) link.setAttribute("aria-checked", v);
  }
  // html[data-with-bulk-bar]: the page shown is selecting, so the bulk bar
  // stands at the foot (input.css: a phone's toasts stand above it; a
  // :has() on the page would re-read it at every insertion, "Cheap :has").
  function bulkFact(on) {
    var d = document.documentElement;
    if (d.hasAttribute("data-with-bulk-bar") !== on) d.toggleAttribute("data-with-bulk-bar", on);
  }

  // render re-applies the selection to the cards on screen and the counts
  // and buttons to it.
  function render() {
    var sel = selecting();
    bulkFact(sel);
    // data-selected="true": shadcn's data-selected variant matches the
    // value, not the bare attribute.
    cards().forEach(function (card) {
      var on = selected.has(itemOf(card));
      if (on) card.setAttribute("data-selected", "true");
      else card.removeAttribute("data-selected");
      checkLink(card, sel, on);
    });
    // "N Selected" at every width, as Channels' and the lists' bars say it
    // (2026-12-14, R5-grids-other-4).
    shownAll("[data-selected-count]").forEach(function (el) {
      if (el.textContent !== String(selected.size)) el.textContent = String(selected.size);
    });
    if (!single) deleteSubject(null);
    // Every bulk action waits for a selection: a button by its disabled, a
    // phone "…" row as the menu component draws a disabled item
    // (aria-disabled="true"). The "…" itself (data-bulk-more) is no bulk
    // action: Select All is in it (2026-12-09).
    // Written only when it changes: render runs at every stream frame and
    // settle, a fill's included (R6-grids-video-2).
    var none = selected.size === 0;
    shownAll("[data-bulk-action]").forEach(function (el) {
      if (el.getAttribute("role") === "menuitem") {
        if (none && el.getAttribute("aria-disabled") !== "true") el.setAttribute("aria-disabled", "true");
        else if (!none && el.hasAttribute("aria-disabled")) el.removeAttribute("aria-disabled");
      } else if (el.disabled !== none) {
        el.disabled = none;
      }
      if (el.hasAttribute("data-disabled") !== none) el.toggleAttribute("data-disabled", none);
    });
  }

  // renderCards applies the selection to a slice of cards alone (the
  // fill's new and morphed ones), not the whole grid: a morph syncs every
  // attribute to the answer's markup, data-selected and the link's role
  // with them.
  function renderCards(list) {
    var sel = selecting();
    if (!sel && !selected.size) return;
    list.forEach(function (card) {
      var on = selected.has(itemOf(card));
      if (on) card.setAttribute("data-selected", "true");
      checkLink(card, sel, on);
    });
  }

  function setSelecting(on) {
    var p = page();
    if (!p) return;
    p.toggleAttribute("data-selecting", on);
    p.querySelectorAll('[data-action="select-toggle"]').forEach(function (b) {
      b.setAttribute("aria-pressed", on ? "true" : "false");
    });
    if (!on) selected.clear();
    render();
  }

  // deleteSubject names what the delete dialog deletes: the card's title
  // for a card's Delete, else its default, the selection.
  // The alert asks "Delete 3 Movies?" or "Delete “Arrival”?", and its
  // button says "Delete 3 Movies" or "Delete Movie" (style guide §4.5.4);
  // its sentences ([data-delete-copy]) speak of one folder for a card or a
  // selection of one, of their folders for more (R4-grids-other-5), reset
  // at every open.
  function deleteSubject(text) {
    var oneCopy = !!text || selected.size === 1;
    shownAll("[data-delete-copy]").forEach(function (el) {
      el.textContent = el.getAttribute(oneCopy ? "data-singular" : "data-plural") || el.textContent;
    });
    // On a tab of two kinds (data-nouns, "kind one many|...") the alert
    // names what it deletes, each kind counted in the grid's order and
    // title-cased: "Delete 1 Author and 1 Book?", the button "Delete 2
    // Items"; a card's Delete keeps its title and its own kind's noun
    // (R6-overlay-B5).
    var kinds = gridKinds();
    var counts = {}, total = 0;
    if (kinds.length) {
      (text ? [single] : Array.from(selected)).forEach(function (it) {
        var k = (it || "").split("/")[1];
        counts[k] = (counts[k] || 0) + 1;
        total++;
      });
    }
    var parts = [];
    kinds.forEach(function (g) {
      if (counts[g[0]]) parts.push(counts[g[0]] + " " + titleCase(counts[g[0]] === 1 ? g[1] : g[2]));
    });
    shownAll("[data-delete-subject]").forEach(function (el) {
      var one = el.getAttribute("data-singular") || "Item", many = el.getAttribute("data-plural") || "Items";
      var n = selected.size;
      var label = text ? "\u201c" + text + "\u201d" : n + " " + (n === 1 ? one : many);
      var verb = text ? one : n + " " + (n === 1 ? one : many);
      if (parts.length) {
        if (text) {
          label = "\u201c" + text + "\u201d";
          verb = titleCase(kinds.filter(function (g) { return counts[g[0]]; })[0][1]);
        } else {
          label = parts.join(" and ");
          verb = parts.length > 1 ? total + " Items" : label;
        }
      }
      el.textContent = label;
      shownAll("[data-delete-verb]").forEach(function (v) {
        v.textContent = verb;
      });
    });
  }
  // gridKinds are the kinds the tab's grid shows when it has more than one
  // ([["author","author","authors"], ...], the grid's order), else none.
  function gridKinds() {
    var p = page();
    var el = p && p.querySelector("[data-filter-count][data-nouns]");
    var spec = el ? el.getAttribute("data-nouns") : "";
    return spec ? spec.split("|").map(function (x) { return x.split(" "); }) : [];
  }
  function titleCase(w) {
    return w.charAt(0).toUpperCase() + w.slice(1);
  }

  document.addEventListener(
    "click",
    function (e) {
      if (!e.target.closest) return;
      var cardDelete = e.target.closest("[data-card-delete]");
      if (cardDelete) {
        var owner = cardDelete.closest("[data-ref]");
        single = owner ? itemOf(owner) : null;
        var link = owner && owner.querySelector("[data-card-link]");
        deleteSubject(link ? link.getAttribute("data-card-name") || link.getAttribute("aria-label") : single);
        return;
      }
      if (e.target.closest('[data-bulk-action="delete"]')) {
        single = null;
        deleteSubject(null);
        return;
      }
      var toggle = e.target.closest('[data-action="select-toggle"]');
      if (toggle) {
        e.preventDefault();
        // An empty tab's Select is disabled (views.selectToggle).
        if (toggle.getAttribute("aria-disabled") === "true") return;
        setSelecting(!selecting());
        return;
      }
      if (e.target.closest('[data-action="select-all"]')) {
        e.preventDefault();
        cards().forEach(function (card) {
          var it = itemOf(card);
          if (it) selected.add(it);
        });
        render();
        return;
      }
      if (!selecting()) return;
      var card = e.target.closest("#library-rows [data-ref]");
      if (!card) return;
      // A selecting click selects; it never follows the card's link (Enter
      // on a focused card is its link's click).
      e.preventDefault();
      toggleCard(card);
    },
    true
  );
  function toggleCard(card) {
    var it = itemOf(card);
    if (!it) return;
    if (selected.has(it)) selected.delete(it);
    else selected.add(it);
    render();
  }
  // Space on a focused card toggles it while the grid selects, as a
  // checkbox does; the page does not scroll (R3-lens-input-4).
  document.addEventListener("keydown", function (e) {
    if (e.key !== " " || e.ctrlKey || e.metaKey || e.altKey) return;
    var link = e.target && e.target.closest ? e.target.closest("[data-card-link]") : null;
    var card = link && cardOf(link);
    var p = page();
    if (!card || !p || !p.contains(card) || !selecting()) return;
    e.preventDefault();
    if (!e.repeat) toggleCard(card);
  });

  // Escape leaves select mode (style guide §4.5.3) unless a dialog or a
  // sheet is open, which Escape closes first. An open one carries
  // data-open; the sidebar's sheet is always in the document, so a test for
  // any [role=dialog] that is not hidden never let Escape through.
  var OPEN_DIALOG = '[data-slot$="dialog-content"][data-open], [data-slot="sheet-content"][data-open]';
  // Focus then goes to the Select toggle (style guide §4.5.3; 2026-12-13,
  // R4-lens-input-9 and R4-grids-other-4) when it was in the page, on the
  // page body or nowhere (<body>, after a card was clicked): a ticked card's
  // link is no checkbox any more, and the toggle is what Escape undid.
  // It listens in the capture phase: a focused card's title tooltip (the
  // components' use_dismiss, on the link) stops Escape there, so from the
  // keyboard a bubbling listener never heard it. An open menu, select or
  // popover keeps its Escape (OPEN_LAYER); a tooltip is no layer.
  var OPEN_LAYER = OPEN_DIALOG + ', [data-slot$="menu-content"][data-open], [data-slot="menubar-content"][data-open], [data-slot="popover-content"][data-open], [data-slot="select-content"][data-open]';
  document.addEventListener("keydown", function (e) {
    if (e.key !== "Escape" || e.isComposing || !selecting() || document.querySelector(OPEN_LAYER)) return;
    var p = page();
    var a = document.activeElement;
    var back = !a || a === document.body || a.id === "page-body" || (p && p.contains(a));
    setSelecting(false);
    if (!back || !p) return;
    var toggle = Array.prototype.filter.call(p.querySelectorAll('[data-action="select-toggle"]'), function (b) {
      return b.getClientRects().length > 0;
    })[0];
    if (toggle) toggle.focus();
  }, true);

  document.addEventListener("submit", function (e) {
    var form = e.target;
    if (!form || !form.hasAttribute || !form.hasAttribute("data-bulk-form")) return;
    // Only the delete dialog's form carries a hidden action field; the
    // bar's form names its action on the button.
    var items = single && form.querySelector('input[name="action"][value="delete"]') ? new Set([single]) : selected;
    if (items.size === 0) {
      e.preventDefault();
      return;
    }
    form.querySelectorAll('input[name="item"]').forEach(function (el) {
      el.remove();
    });
    items.forEach(function (it) {
      var input = document.createElement("input");
      input.type = "hidden";
      input.name = "item";
      input.value = it;
      form.appendChild(input);
    });
  });

  // Through htmx the form's values are collected before the submit
  // listener above could add the selection, so it is added to the request
  // here (and the listener's inputs, when both ran, are not sent twice).
  document.addEventListener("htmx:configRequest", function (e) {
    var form = e.detail && e.detail.elt;
    if (!form || !form.hasAttribute || !form.hasAttribute("data-bulk-form")) return;
    var items = single && form.querySelector('input[name="action"][value="delete"]') ? new Set([single]) : selected;
    if (items.size === 0) {
      e.preventDefault();
      return;
    }
    e.detail.formData.delete("item");
    items.forEach(function (it) {
      e.detail.formData.append("item", it);
    });
  });

  // The stream replaces the cards' markup on every frame, the infinite
  // scroll the whole grid, and a view change the whole page, which drops
  // selecting with it.
  document.addEventListener("htmx:afterSettle", function () {
    if (!selecting()) selected.clear();
    render();
  });
  document.addEventListener("htmx:historyRestore", function () {
    bulkFact(selecting());
  });
  document.addEventListener("htmx:sseMessage", render);

  var statusTimer = null;
  document.addEventListener("htmx:afterSwap", function (e) {
    if (!e.target || e.target.id !== "action-status") return;
    clearTimeout(statusTimer);
    // A question (a bulk delete's) waits for its answer.
    if (e.target.querySelector("[data-action-confirm]")) return;
    statusTimer = setTimeout(function () {
      e.target.innerHTML = "";
    }, 4000);
  });

  // The cards' shared action bar.
  function actionBar() {
    return document.querySelector("#page-body [data-card-actions]");
  }
  function parkBar() {
    var bar = actionBar();
    var home = document.querySelector("#page-body [data-card-actions-home]");
    if (bar && home && bar.parentNode !== home) home.appendChild(bar);
  }
  function cardOf(target) {
    return target && target.closest ? target.closest("#library-rows [data-ref]") : null;
  }
  function placeBar(card) {
    var poster = card && card.querySelector("[data-card-poster]");
    var bar = actionBar();
    if (poster && bar && bar.parentNode !== poster) poster.appendChild(bar);
  }
  // The bar for a poster's context menu (rowmenu.js; 2026-12-13, the
  // designer's round 3, R3-grids-other-1): place puts it in a card of the
  // page shown silently -- no tooltip, and drawn only for a hovering
  // pointer or the keyboard's focus (input.css) -- so the menu's Search,
  // Monitor, Refresh & Scan and Delete proxy its buttons on touch too;
  // park puts it home.
  window.clustarr = window.clustarr || {};
  window.clustarr.cardBar = {
    place: function (card) {
      var p = page();
      if (card && p && p.contains(card) && cardOf(card) === card) placeBar(card);
    },
    park: parkBar,
  };
  // A move of the bar is a DOM mutation, and every mutation has the
  // components' lifecycle observer rescan the page (about 10 ms over a
  // thousand cards), so a pointer sweeping across the grid moves it only
  // once it rests on a card; the bar fades in over longer than the wait.
  // Nor for a card the page scrolled under a pointer that did not move
  // (2026-12-08: each wheel step rested the pointer on another card, and
  // the bar's moves, the tooltips' clones and their positioning were most
  // of a scroll's long tasks): a scroll puts away the card's open tooltip,
  // and the bar and the tooltip wait for the pointer's own next move, as a
  // Mac shows no help tag for what scrolled under a still pointer.
  var barTimer = null;
  var scrolledAt = -1e9;
  var movedAt = -1e9;
  // The wheel comes first: on a loaded machine its scroll event followed a
  // frame or more later, and the tooltip went on positioning meanwhile.
  ["wheel", "scroll"].forEach(function (name) {
    window.addEventListener(
      name,
      function () {
        if (movedAt >= scrolledAt) dropTooltip();
        scrolledAt = performance.now();
      },
      { passive: true }
    );
  });
  document.addEventListener(
    "pointermove",
    function (e) {
      if (e.pointerType && e.pointerType !== "mouse") return;
      var first = movedAt < scrolledAt;
      movedAt = performance.now();
      // The first move after a scroll: the card under the pointer now.
      if (first) hoverCard(e);
    },
    { passive: true }
  );
  document.addEventListener("pointerover", function (e) {
    var mouse = !e.pointerType || e.pointerType === "mouse";
    if (mouse && movedAt < scrolledAt) {
      clearTimeout(barTimer);
      return;
    }
    hoverCard(e);
  });
  // The bar and the title tooltip are a hovering pointer's: a touch
  // long-press opens the context menu alone (style guide §4.5.7; a touch
  // fires pointerover too, and the bar drawn in a 115 px poster was cut at
  // its edges, a help tag beside the menu).
  var canHover = window.matchMedia ? window.matchMedia("(hover: hover)") : null;
  function hoverCard(e) {
    var card = cardOf(e.target);
    clearTimeout(barTimer);
    if (!card) return;
    var pointerType = e.pointerType || "mouse";
    if ((pointerType !== "mouse" && pointerType !== "pen") || (canHover && !canHover.matches)) return;
    var rest = function () {
      if ((pointerType === "mouse" && movedAt < scrolledAt) || !card.matches(":hover")) return;
      placeBar(card);
      attachTooltip(card, function (link) {
        // The pointer is already over the link: tell the tooltip so, as
        // the browser would have had it been there.
        if (!link.matches(":hover")) return;
        link.dispatchEvent(new PointerEvent("pointerenter", { pointerType: pointerType }));
        link.dispatchEvent(new MouseEvent("mouseenter"));
      });
    };
    barTimer = setTimeout(rest, 60);
  }
  // The keyboard's way to a card's actions (2026-12-14,
  // R5-carried-content-B1-copies): the bar's buttons are out of the Tab
  // order (views.cardActionBar), so a card is one Tab stop, and Shift+F10 or
  // the ContextMenu key on a focused card opens its context menu
  // (rowmenu.js), which holds the same actions, with its first item
  // highlighted and focused, as a menu opened from the keyboard is. A
  // browser that sends no contextmenu event for the key (Safari) gets one
  // at the card's art.
  var menuByKey = 0;
  document.addEventListener(
    "keydown",
    function (e) {
      if (e.defaultPrevented || !(e.key === "ContextMenu" || (e.key === "F10" && e.shiftKey))) return;
      var link = e.target && e.target.closest ? e.target.closest("[data-card-link]") : null;
      var card = link && cardOf(link);
      var p = page();
      if (!card || !p || !p.contains(card)) return;
      menuByKey = performance.now();
      var native = false;
      var seen = function () {
        native = true;
      };
      document.addEventListener("contextmenu", seen, true);
      setTimeout(function () {
        document.removeEventListener("contextmenu", seen, true);
        if (native || !link.isConnected) return;
        var r = (card.querySelector("[data-card-art]") || card).getBoundingClientRect();
        link.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: r.left + r.width / 2, clientY: r.top + r.height / 2 }));
      }, 150);
    },
    true
  );
  document.addEventListener("contextmenu-open-change", function (e) {
    if (!e.detail || e.detail.open !== true || performance.now() - menuByKey > 1000) return;
    menuByKey = 0;
    // Once the menu's own focus manager has focused the popup (a frame or
    // more after the open): its list navigation's ArrowDown highlights and
    // focuses the first item.
    var first = function (a) {
      if (!a || !a.getAttribute || a.getAttribute("role") !== "menu" || a.closest("#page-keep")) return false;
      a.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", code: "ArrowDown", bubbles: true, cancelable: true }));
      return true;
    };
    var timer = 0;
    var onFocus = function (ev) {
      if (!first(ev.target)) return;
      document.removeEventListener("focusin", onFocus, true);
      clearTimeout(timer);
    };
    if (first(document.activeElement)) return;
    document.addEventListener("focusin", onFocus, true);
    timer = setTimeout(function () {
      document.removeEventListener("focusin", onFocus, true);
    }, 600);
  });

  // lastInput is the last way of pointing, "touch" until a key is pressed:
  // the context menu a long-press opened gives focus back to the card's
  // link as it closes, :focus-visible, and that drew the bar and the help
  // tag after the menu.
  var lastInput = "";
  document.addEventListener(
    "pointerdown",
    function (e) {
      lastInput = e.pointerType || "mouse";
    },
    { capture: true, passive: true }
  );
  document.addEventListener(
    "keydown",
    function () {
      lastInput = "key";
    },
    true
  );
  document.addEventListener("focusin", function (e) {
    var card = cardOf(e.target);
    // The keyboard's focus only: a press focuses the card's link too, and a
    // touch long-press then drew the bar and the help tag beside its menu.
    if (!card || lastInput === "touch" || !e.target.matches || !e.target.matches(":focus-visible")) return;
    placeBar(card);
    attachTooltip(card, function (link) {
      // focusin on the link alone: the tooltip's focus interaction listens
      // there, and this one need not hear it again.
      if (document.activeElement === link) link.dispatchEvent(new FocusEvent("focusin"));
    });
  });

  // The cards' title tooltip (views.cardTooltip): no card renders one, so
  // the first rest of the pointer on a card, or focus entering it, clones
  // the page's one tooltip template into it, the card's link its trigger
  // and its label the link's aria-label. The components' lifecycle
  // observer starts the clone at the next microtask, after which opened
  // tells it of the hover or focus that is already under way. A stream
  // frame that morphs the card takes the tooltip away again, until the
  // next rest.
  // tipLink is the link the last tooltip was cloned for.
  var tipLink = null;
  function attachTooltip(card, opened) {
    var link = card && card.querySelector("[data-card-link]");
    var tpl = document.querySelector("#page-body template[data-card-tooltip]");
    if (!link || !tpl || !card.id) return;
    var id = "card-tip-" + card.id;
    if (link.getAttribute("data-templ-tooltip-trigger") === id && byId(id)) return;
    tipLink = link;
    var tip = tpl.content.cloneNode(true);
    var content = tip.querySelector('[data-slot="tooltip-content"]');
    var label = tip.querySelector("[data-card-tooltip-label]");
    if (!content || !label) return;
    content.id = id;
    label.textContent = link.getAttribute("data-card-name") || link.getAttribute("aria-label") || "";
    link.setAttribute("data-slot", "tooltip-trigger");
    link.setAttribute("data-base-ui-tooltip-trigger", "");
    link.setAttribute("data-templ-tooltip-trigger", id);
    link.after(tip);
    setTimeout(function () {
      opened(link);
    }, 0);
  }
  // dropTooltip takes the last card's tooltip away, shown, fading or only
  // attached, so nothing keeps positioning it against a scrolling page: the
  // components' lifecycle stops its hover and its positioning as it leaves
  // the document. The next rest clones it again. An attached clone not yet
  // shown (its positioner hidden) was left, and floating-ui's autoUpdate
  // then ran computePosition at every scroll, each a style flush (about 300
  // over four wheel steps on Movies, 2026-12-08).
  function dropTooltip() {
    var link = tipLink;
    if (!link) return;
    tipLink = null;
    var id = link.getAttribute("data-templ-tooltip-trigger");
    var content = id ? byId(id) : null;
    var positioner = content && content.parentElement;
    var portalNode = positioner && positioner.parentElement;
    var home = link.parentNode && link.parentNode.querySelector(":scope > [data-templ-portal]");
    if (portalNode && portalNode !== document.body) portalNode.remove();
    if (home) home.remove();
    link.removeAttribute("data-templ-tooltip-trigger");
    link.removeAttribute("data-base-ui-tooltip-trigger");
    link.removeAttribute("data-popup-open");
    link.removeAttribute("data-slot");
  }
  document.addEventListener("htmx:configRequest", function (e) {
    var elt = e.detail && e.detail.elt;
    if (!elt || !elt.closest || !elt.closest("[data-card-actions]")) return;
    var card = elt.closest("[data-ref]");
    var it = card ? itemOf(card) : "";
    if (!it) {
      e.preventDefault();
      return;
    }
    e.detail.path = "/library/" + it + "/" + elt.getAttribute("data-card-action");
  });

  /*
   * The cards in view (2026-12-31; owner: "Remove far cards and fill on
   * approach"). Every card the view keeps has its root in the grid from the
   * first paint, in order: the server renders the first LibraryFirstCards
   * whole and the rest empty (views.libraryBlank: data-blank, its id, ref,
   * kind and fingerprint), so the page's height, its scrollbar, the A-Z
   * index, the count, Select All and the selection are the whole view's at
   * once, with no page and no "load more". The roots are the manifest's
   * copy in the document; only their insides come and go. A root within a
   * screen behind and BAND_AHEAD screens ahead of the viewport is filled,
   * from the cache of cards already seen or by POST /library/{tab}/cards,
   * BATCH ids a request, the ones on screen first; one more than BAND_KEEP
   * screens past that band is emptied again. The first HEAD cards (Tab into
   * the grid), the focused card's neighbours and everything while a menu or
   * a dialog is open stay. A stream frame (library-manifest) adds, drops
   * and orders roots and records each card's fingerprint; a filled card
   * whose fingerprint moved is fetched again when in the band, an empty one
   * only takes the new one.
   */
  var BATCH = 48;
  var SLICE = 12;
  var BAND_BEHIND = 1;
  var BAND_AHEAD = 2.5;
  var BAND_KEEP = 1.5;
  var HEAD = 12;
  var NEAR = 12;
  var CACHE_MAX = 800;
  var REQUESTS = 2;
  var FEW = 24;
  var SWEEP_MS = 200;
  // cache is the cards seen, by id: {fp, html} of the card as the server
  // wrote it, so a card scrolled back to is filled in the same task.
  var cache = new Map();
  // asked are the ids in flight, of at most REQUESTS requests.
  var asked = new Set();
  var fetching = 0;
  var retryAt = 0;
  var retryWait = 0;
  var retryTimer = 0;
  var RETRY_MS = 3000;
  var RETRY_MAX_MS = 30000;
  var pendingManifest = null;
  var pendingPage = null;

  function remember(card) {
    var id = card.id;
    var fp = card.getAttribute("data-fp") || "";
    var had = cache.get(id);
    cache.delete(id);
    cache.set(id, had && had.fp === fp ? had : { fp: fp, html: pristine(card) });
    if (cache.size > CACHE_MAX) cache.delete(cache.keys().next().value);
  }
  // pristine is a card's markup without what the page has done to it: the
  // selection, the tooltip, the action bar and the art's load marks.
  function pristine(card) {
    var c = card.cloneNode(true);
    c.removeAttribute("data-selected");
    c.removeAttribute("data-tilting");
    c.removeAttribute("style");
    PLACE_ATTRS.forEach(function (a) {
      c.removeAttribute(a);
    });
    c.querySelectorAll("[data-card-actions], [data-templ-portal]").forEach(function (el) {
      el.remove();
    });
    c.querySelectorAll("[data-art-loaded], [data-art-failed]").forEach(function (el) {
      el.removeAttribute("data-art-loaded");
      el.removeAttribute("data-art-failed");
    });
    var link = c.querySelector("[data-card-link]");
    if (link) {
      ["role", "aria-checked", "data-slot", "data-templ-tooltip-trigger", "data-base-ui-tooltip-trigger", "data-popup-open"].forEach(function (a) {
        link.removeAttribute(a);
      });
    }
    return c.outerHTML;
  }
  function parseCards(html) {
    var tpl = document.createElement("template");
    tpl.innerHTML = html;
    return Array.prototype.slice.call(tpl.content.children);
  }
  // fill puts src's attributes and children into the empty root card, which
  // keeps its node (the index, the observers and the reader's place hold
  // it).
  function fill(card, src) {
    Array.prototype.forEach.call(src.attributes, function (a) {
      if (card.getAttribute(a.name) !== a.value) card.setAttribute(a.name, a.value);
    });
    var frag = document.createDocumentFragment();
    while (src.firstChild) frag.appendChild(src.firstChild);
    card.appendChild(frag);
    card.removeAttribute("data-blank");
    card.removeAttribute("data-blank-wait");
    // A card's only htmx is its link's (boosted, preloaded).
    var link = card.querySelector("[data-card-link]");
    if (link && window.htmx) window.htmx.process(link);
    var g = card.parentNode;
    if (g && g.__full) g.__full.add(card);
  }
  // blankKeeps are the attributes an empty root keeps.
  var blankKeeps = { id: 1, "data-ref": 1, "data-kind": 1, "data-fp": 1, "data-selected": 1 };
  function empty(card, bar) {
    if (bar && card.contains(bar)) parkBar();
    if (tipLink && card.contains(tipLink)) dropTooltip();
    remember(card);
    card.textContent = "";
    Array.prototype.slice.call(card.attributes).forEach(function (a) {
      if (!blankKeeps[a.name]) card.removeAttribute(a.name);
    });
    card.setAttribute("data-blank", "");
  }
  function wantedFp(g, card) {
    var fp = g.__fps && g.__fps.get(card.id);
    return fp === undefined ? card.getAttribute("data-fp") : fp;
  }
  // topAt is the first root whose top is at or past y (a bisection: about
  // eleven rect reads of a laid-out grid, and no card is walked).
  function topAt(kids, y) {
    var lo = 0, hi = kids.length;
    while (lo < hi) {
      var mid = (lo + hi) >> 1;
      if (kids[mid].getBoundingClientRect().top >= y) hi = mid;
      else lo = mid + 1;
    }
    return lo;
  }
  // rootsOf are the grid's card roots as an array, read once: the live
  // children collection is walked again at every index once anything in the
  // document changed (1.1 s of a 400-frame scroll of Movies in takePlace
  // alone). orderCards, the one place that adds or drops a root, forgets it.
  function rootsOf(g) {
    if (!g.__roots || g.__roots.length !== g.childElementCount) {
      g.__roots = Array.prototype.slice.call(g.children);
      g.__roots.forEach(function (el, i) {
        el.__at = i;
      });
    }
    return g.__roots;
  }
  // A filled card says its place in the whole view to a screen reader, as a
  // list item: the page holds every root but only the cards near the screen
  // have anything in them. An empty one is no item (it has no name to read).
  // The server writes none of this, the place being the view's.
  var PLACE_ATTRS = ["role", "aria-posinset", "aria-setsize"];
  function numberCards(g, list) {
    var kids = rootsOf(g);
    var size = String(kids.length);
    list.forEach(function (card) {
      if (card.hasAttribute("data-blank") || card.__at === undefined || !card.hasAttribute("data-ref")) return;
      var at = String(card.__at + 1);
      if (card.getAttribute("role") !== "listitem") card.setAttribute("role", "listitem");
      if (card.getAttribute("aria-posinset") !== at) card.setAttribute("aria-posinset", at);
      if (card.getAttribute("aria-setsize") !== size) card.setAttribute("aria-setsize", size);
    });
  }
  // fullOf are the grid's filled roots, kept so no pass walks them all.
  function fullOf(g) {
    if (!g.__full) g.__full = new Set(g.querySelectorAll(":scope > [data-ref]:not([data-blank])"));
    return g.__full;
  }
  // sweep empties the filled cards outside keep, at most once in SWEEP_MS.
  var sweptAt = -1e9;
  var sweepTimer = 0;
  function sweep(g, kids, keep) {
    var wait = SWEEP_MS - (performance.now() - sweptAt);
    if (wait > 0) {
      if (!sweepTimer) {
        sweepTimer = window.setTimeout(function () {
          sweepTimer = 0;
          scheduleBand();
        }, wait);
      }
      return;
    }
    var full = fullOf(g);
    var far = [];
    full.forEach(function (card) {
      if (!keep.has(card)) far.push(card);
    });
    if (!far.length || cardsHeld()) return;
    sweptAt = performance.now();
    var bar = actionBar();
    far.forEach(function (card) {
      if (card.parentNode === g) empty(card, bar);
      full.delete(card);
    });
  }
  // held is whether no card may be emptied now: a menu or a dialog is over
  // the page and may act on the card it was opened on.
  function cardsHeld() {
    return !!document.querySelector(OPEN_LAYER + ', [data-slot="context-menu-content"][data-open]');
  }
  var lastY = 0;
  var down = true;
  // band fills the cards near the viewport and empties the far ones.
  function band() {
    var g = grid();
    var p = page();
    if (!g || !p) return;
    var kids = rootsOf(g);
    var n = kids.length;
    if (!n) return;
    var y = window.scrollY;
    if (y !== lastY) down = y > lastY;
    lastY = y;
    var vh = window.innerHeight;
    var tall = kids[0].getBoundingClientRect().height;
    var y0 = -(down ? BAND_BEHIND : BAND_AHEAD) * vh;
    var y1 = vh + (down ? BAND_AHEAD : BAND_BEHIND) * vh;
    var a = topAt(kids, y0 - tall), b = topAt(kids, y1);
    var v0 = topAt(kids, -tall), v1 = topAt(kids, vh);
    var order = [];
    var i;
    var add = function (from, to) {
      for (i = Math.max(0, from); i < Math.min(n, to); i++) order.push(kids[i]);
    };
    var addBack = function (from, to) {
      for (i = Math.min(n, to) - 1; i >= Math.max(0, from); i--) order.push(kids[i]);
    };
    // On screen first, then ahead, then behind.
    add(v0, v1);
    var visible = new Set(order);
    if (down) {
      add(v1, b);
      addBack(a, v0);
    } else {
      addBack(a, v0);
      add(v1, b);
    }
    add(0, HEAD);
    var focused = cardOf(document.activeElement);
    if (focused && focused.parentNode === g) {
      var at = Array.prototype.indexOf.call(kids, focused);
      add(at - NEAR, at + NEAR + 1);
    }
    var need = [];
    var placedNow = [];
    var onScreen = false;
    var seen = new Set();
    order.forEach(function (card) {
      if (seen.has(card)) return;
      seen.add(card);
      if (!card.hasAttribute("data-ref")) return;
      var fp = wantedFp(g, card);
      if (card.hasAttribute("data-blank")) {
        var had = cache.get(card.id);
        if (had && had.fp === fp) {
          fill(card, parseCards(had.html)[0]);
          placedNow.push(card);
          return;
        }
      } else if (card.getAttribute("data-fp") === fp) {
        return;
      }
      if (asked.has(card.id) || (g.__gone && g.__gone.has(card.id + " " + fp))) return;
      need.push(card.id);
      if (visible.has(card)) onScreen = true;
    });
    var k0 = topAt(kids, y0 - BAND_KEEP * vh - tall), k1 = topAt(kids, y1 + BAND_KEEP * vh);
    var keep = new Set(seen);
    for (i = k0; i < k1; i++) keep.add(kids[i]);
    sweep(g, kids, keep);
    if (placedNow.length) placedCards(g, placedNow, !need.length);
    for (i = v0; i < v1; i++) {
      if (kids[i].hasAttribute("data-blank")) {
        armPulse();
        break;
      }
    }
    // A request is for what is on screen, or else for enough cards to be
    // worth one: a scroll asks every frame.
    if (need.length && (onScreen || need.length >= FEW)) fetchCards(g, p, need.slice(0, BATCH));
  }
  // placedCards applies the selection to cards just filled and tells
  // jump.js; the first fill of a grid measures its cards.
  function placedCards(g, list, done) {
    renderCards(list);
    numberCards(g, list);
    if (!g.style.getPropertyValue("--card-h")) measureCard(g);
    placed(g, done);
  }
  function fetchCards(g, p, ids) {
    if (fetching >= REQUESTS || performance.now() < retryAt) return;
    fetching++;
    var body = new URLSearchParams();
    ids.forEach(function (id) {
      asked.add(id);
      body.append("id", id);
    });
    var failed = false;
    fetch("/library/" + p.getAttribute("data-tab") + "/cards", {
      method: "POST",
      body: body,
      credentials: "same-origin",
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
    })
      .then(function (r) {
        return r.ok ? r.text() : Promise.reject(new Error("cards: " + r.status));
      })
      .then(function (html) {
        // The page may have been swapped for another view meanwhile.
        if (grid() !== g) return;
        var nodes = parseCards(html);
        var got = new Set();
        nodes.forEach(function (c) {
          got.add(c.id);
        });
        // A card the answer leaves out has left the library: the next
        // frame drops its root, and it is not asked for again meanwhile.
        ids.forEach(function (id) {
          var root = cardIn(g, id);
          if (root && !got.has(id)) (g.__gone || (g.__gone = new Set())).add(id + " " + wantedFp(g, root));
        });
        return placeAnswer(g, nodes);
      })
      .catch(function () {
        failed = true;
      })
      .then(function () {
        fetching--;
        ids.forEach(function (id) {
          asked.delete(id);
        });
        if (!failed) {
          retryWait = 0;
          scheduleBand();
          return;
        }
        // Not asked again in a loop, and asked again without a scroll: a
        // grid nobody moves must not stay skeletons because one request
        // failed. Each wait is twice the last, RETRY_MAX_MS at most.
        retryWait = Math.min(retryWait ? retryWait * 2 : RETRY_MS, RETRY_MAX_MS);
        retryAt = performance.now() + retryWait;
        window.clearTimeout(retryTimer);
        retryTimer = window.setTimeout(scheduleBand, retryWait + 20);
      });
  }
  // placeAnswer puts an answer's cards in their roots a slice a task, so a
  // press is answered between them.
  function placeAnswer(g, nodes) {
    var i = 0;
    function step() {
      if (i >= nodes.length) return Promise.resolve();
      return nextTask().then(function () {
        if (grid() !== g) return;
        var done = [];
        var bar = actionBar();
        nodes.slice(i, i + SLICE).forEach(function (node) {
          var root = cardIn(g, node.id);
          if (!root) return;
          // The server's card is the manifest's now, whatever a frame in
          // flight says.
          if (g.__fps) g.__fps.set(node.id, node.getAttribute("data-fp"));
          cache.delete(node.id);
          cache.set(node.id, { fp: node.getAttribute("data-fp") || "", html: node.outerHTML });
          if (cache.size > CACHE_MAX) cache.delete(cache.keys().next().value);
          if (root.hasAttribute("data-blank")) fill(root, node);
          else {
            if (bar && root.contains(bar)) parkBar();
            window.Idiomorph.morph(root, node);
            var link = root.querySelector("[data-card-link]");
            if (link && window.htmx) window.htmx.process(link);
          }
          done.push(root);
        });
        i += SLICE;
        placedCards(g, done, i >= nodes.length);
        return step();
      });
    }
    return step();
  }
  var bandQueued = false;
  // scheduleBand runs band in a task after the next frame, when the layout
  // is done and a rect read costs nothing.
  function scheduleBand() {
    if (bandQueued) return;
    bandQueued = true;
    window.requestAnimationFrame(function () {
      post(function () {
        bandQueued = false;
        band();
      });
    });
  }
  // A skeleton still on screen a second after the page last scrolled pulses
  // (input.css, data-blank-wait; at most --art-pulse-runs times), as art.js
  // has a poster's: a wait someone sees. None while scrolling.
  var PULSE_WAIT = 1000;
  var pulseTimer = 0;
  var pulsing = [];
  function armPulse() {
    if (!pulseTimer) pulseTimer = window.setTimeout(pulse, PULSE_WAIT);
  }
  function stillPulse() {
    window.clearTimeout(pulseTimer);
    pulseTimer = 0;
    pulsing.forEach(function (card) {
      card.removeAttribute("data-blank-wait");
    });
    pulsing = [];
  }
  function pulse() {
    pulseTimer = 0;
    var g = grid();
    if (!g) return;
    var kids = rootsOf(g);
    if (!kids.length) return;
    var tall = kids[0].getBoundingClientRect().height;
    var end = topAt(kids, window.innerHeight);
    for (var i = topAt(kids, -tall); i < end; i++) {
      var card = kids[i];
      if (!card.hasAttribute("data-blank") || card.hasAttribute("data-blank-wait")) continue;
      if (card.getBoundingClientRect().bottom <= 0) continue;
      card.setAttribute("data-blank-wait", "");
      pulsing.push(card);
    }
  }
  window.addEventListener(
    "scroll",
    function () {
      stillPulse();
      armPulse();
    },
    { passive: true },
  );
  window.addEventListener("scroll", scheduleBand, { passive: true });
  window.addEventListener("resize", scheduleBand);
  // Back on the network: ask now, whatever wait a failure left.
  window.addEventListener("online", function () {
    retryAt = 0;
    retryWait = 0;
    scheduleBand();
  });
  document.addEventListener("clustarr:grid-layout", scheduleBand);
  document.addEventListener("focusin", function (e) {
    if (cardOf(e.target)) scheduleBand();
  });

  // placed tells jump.js (and the Back scroll below) that cards arrived.
  function placed(g, done) {
    if (!g) return;
    g.dispatchEvent(new CustomEvent("clustarr:cards-placed", { bubbles: true, detail: { done: !!done } }));
    applyPendingScroll(done);
  }

  function parseManifest(data) {
    var lines = String(data || "").split("\n");
    var m = { total: 0, entries: [] };
    lines.forEach(function (line, i) {
      var parts = line.split(" ");
      if (i === 0 && parts[0] === "total") {
        m.total = parseInt(parts[1] || "0", 10) || 0;
        return;
      }
      if (parts.length === 2 && parts[0]) m.entries.push({ id: parts[0], fp: parts[1] });
    });
    return m;
  }
  function grid() {
    var rows = document.querySelector("#page-body #library-rows");
    return rows ? rows.querySelector("[data-library-grid]") : null;
  }
  // cardIn is the grid's own card with this id, never another page's. The
  // kept tab's box (#page-keep) is in the document too, and it holds the
  // same ids when it is another view of the tab shown: Sort > Year and Back
  // keeps the Year view in turn, and so does a link to the tab from another
  // page. A document-wide lookup found the kept copy for every card the
  // page shown did not have yet, so the fill asked for nothing and the grid
  // stayed at the server's first 60 of 1,295 under a count of 1,295 (round
  // 3's probe, 2026-12-09). The document's first element with an id is the
  // page shown's when it has one (the box is the body's last child), so the
  // id map answers nearly every call; the query is for an id only the box
  // holds, and both engines answer it from the id map as well.
  function cardIn(g, id) {
    if (!g || !id) return null;
    var el = document.getElementById(id);
    if (!el || el.parentNode === g) return el;
    el = g.querySelector("#" + CSS.escape(id));
    return el && el.parentNode === g ? el : null;
  }
  // nextTask resolves in a task of its own. Within FRAME_BUDGET of the
  // frame it started in, that is scheduler.yield's (input first); past it,
  // a task posted right after the next frame, so the page paints between
  // slices: scheduler.yield's continuations run ahead of rendering, and on
  // a loaded machine they ran back to back for 780 ms with no frame
  // (measured, Chromium 148). A hidden page, with no frames, goes on at
  // 100 ms.
  var FRAME_BUDGET = 8;
  var frameStart = -1e9;
  function post(fn) {
    var ch = new MessageChannel();
    ch.port1.onmessage = function () {
      ch.port1.close();
      fn();
    };
    ch.port2.postMessage(null);
  }
  function nextTask() {
    if (performance.now() - frameStart < FRAME_BUDGET) {
      if (window.scheduler && typeof window.scheduler.yield === "function") return window.scheduler.yield();
      return new Promise(post);
    }
    return new Promise(function (resolve) {
      var gone = false;
      var go = function () {
        if (gone) return;
        gone = true;
        post(function () {
          frameStart = performance.now();
          resolve();
        });
      };
      window.requestAnimationFrame(go);
      setTimeout(go, 100);
    });
  }
  // countPhrase is the count's words for the manifest m, as the server
  // writes them (views.countPhrase, 2026-12-14, R5-grids-other-1): on a tab
  // of one kind "1,295 movies"; on one of two (data-nouns, "kind one
  // many|...") each kind the grid shows, "2 authors, 9 books", a kind at 0
  // left out. A card's id names its kind (views.CardID, "card-<kind>-...").
  function countPhrase(el, m) {
    var n = m.entries.length;
    var spec = el.getAttribute("data-nouns") || "";
    var many = function (k, one, more) {
      return k === 1 ? "1 " + one : k.toLocaleString("en-US") + " " + more;
    };
    if (!spec) return many(n, el.getAttribute("data-noun-one") || "", el.getAttribute("data-noun") || "").trim();
    var nouns = spec.split("|").map(function (s) {
      return s.split(" ");
    });
    var counts = {};
    m.entries.forEach(function (en) {
      var kind = en.id.slice(5, en.id.indexOf("-", 5));
      counts[kind] = (counts[kind] || 0) + 1;
    });
    var parts = [];
    nouns.forEach(function (k) {
      if (counts[k[0]]) parts.push(many(counts[k[0]], k[1], k[2]));
    });
    return parts.length ? parts.join(", ") : many(0, nouns[0][1], nouns[0][2]);
  }
  // setCount is the count under the title and the placeholder, from the
  // manifest.
  function setCount(m) {
    var rows = document.querySelector("#page-body #library-rows");
    var n = m.entries.length;
    var empty = rows && rows.querySelector('[data-empty="library"]');
    if (empty && empty.hidden !== n > 0) empty.hidden = n > 0;
    if (rows && rows.getAttribute("data-total") !== String(n)) rows.setAttribute("data-total", String(n));
    document.querySelectorAll("#page-body [data-filter-count]").forEach(function (el) {
      // The number with its separators; the tab's size, in the grid's noun,
      // its title. Written only when it moves: every DOM change has the
      // components' lifecycle observer rescan the page.
      var text = countPhrase(el, m);
      var title = n === m.total ? text : n.toLocaleString("en-US") + " of " + m.total.toLocaleString("en-US");
      if (el.textContent !== text) el.textContent = text;
      if (el.title !== title) el.title = title;
    });
    if (m.total > 0) enableEmptyTab();
  }
  // enableEmptyTab: an empty tab's first item (from its stream) gives
  // Select, Filter and Sort something to act on.
  function enableEmptyTab() {
    var p = page();
    if (!p || !p.hasAttribute("data-empty-tab")) return;
    p.removeAttribute("data-empty-tab");
    p.querySelectorAll("[data-empty-disabled]").forEach(function (el) {
      el.removeAttribute("data-empty-disabled");
      el.removeAttribute("data-disabled");
      el.removeAttribute("disabled");
      el.setAttribute("aria-disabled", "false");
    });
  }
  // blankFor is the empty root of a card the stream lists and the grid has
  // none of: its id names its kind and, after the grid's namespace
  // (data-ns), its name (views.CardID).
  function blankFor(g, en) {
    var kind = en.id.slice(5, en.id.indexOf("-", 5));
    var ns = g.getAttribute("data-ns") || "";
    var card = document.createElement("div");
    card.id = en.id;
    card.setAttribute("data-ref", ns + "/" + en.id.slice(("card-" + kind + "-" + ns + "-").length));
    card.setAttribute("data-kind", kind);
    card.setAttribute("data-fp", en.fp);
    card.setAttribute("data-blank", "");
    return card;
  }
  // orderCards makes the grid's roots the manifest's: the gone dropped, the
  // new added empty, all in its order, each card's fingerprint recorded (an
  // empty root takes it at once; a filled one is fetched when in the band).
  function orderCards(g, m) {
    var fps = new Map();
    m.entries.forEach(function (en) {
      fps.set(en.id, en.fp);
    });
    g.__fps = fps;
    var bar = actionBar();
    var have = new Map();
    Array.prototype.slice.call(g.children).forEach(function (el) {
      if (el.id && !fps.has(el.id)) {
        if (bar && el.contains(bar)) parkBar();
        el.remove();
      } else if (el.id) {
        have.set(el.id, el);
      }
    });
    var cur = g.firstElementChild;
    m.entries.forEach(function (en) {
      var el = have.get(en.id) || blankFor(g, en);
      if (el.hasAttribute("data-blank") && el.getAttribute("data-fp") !== en.fp) el.setAttribute("data-fp", en.fp);
      if (el === cur) cur = cur.nextElementSibling;
      else g.insertBefore(el, cur);
    });
    g.__roots = null;
    g.__full = null;
    numberCards(g, Array.from(fullOf(g)));
    setCount(m);
    render();
  }
  function applyManifest() {
    var p = page();
    var data = pendingManifest;
    // Only the page shown's own: another's was kept with its page
    // (keepPage) or went with it.
    var theirs = pendingPage !== p;
    pendingManifest = null;
    pendingPage = null;
    var g = grid();
    if (data === null || theirs || !g) return;
    orderCards(g, parseManifest(data));
    measureSoon();
    band();
  }
  document.addEventListener("htmx:sseMessage", function (e) {
    if (!e.detail) return;
    // A new cover: what was seen of the cards may show the old one.
    if (e.detail.type === "art") cache.clear();
    if (e.detail.type !== "library-manifest") return;
    // The kept tab's stream (below) keeps its last manifest for its return.
    if (kept && e.target && e.target.closest && e.target.closest("#page-keep")) {
      kept.manifest = e.detail.data;
      return;
    }
    if (held && held.contains(e.target)) return;
    var owner = e.target && e.target.closest ? e.target.closest("#library-page") : null;
    if (!owner || owner !== page()) return;
    pendingManifest = e.detail.data;
    pendingPage = owner;
    applyManifest();
  });
  // A page shown at a swap or a load: its cards measured, a Back's scroll
  // put back, and the cards at that place filled, all in this task where
  // they have been seen before.
  function takePage() {
    var g = grid();
    if (!g) return;
    measureSoon();
    measureCard(g);
    numberCards(g, Array.from(fullOf(g)));
    applyPendingScroll(true);
    band();
  }

  // A view change (a Sort, a Filter: #library-page swapped whole) shows the
  // new order from its first card (2026-12-14, R6-carried-content-B3-copies:
  // it kept the scroll, which the short new page clamped, Sort > Year from
  // 8,000 landing at about 1,970 in an order the reader never saw the top
  // of). The scroll is 0 once the swap lands, a Back's pending scroll is
  // dropped, and a place held across a size change lets go. htmx inserts
  // the new page before it removes the old, and Chrome's scroll anchoring
  // then kept the card in view by the new page's height (QA, 2026-12-08):
  // no anchoring for the swap; it is back once the page settled.
  var unanchored = false;
  var viewTop = false;
  document.addEventListener("htmx:beforeSwap", function (e) {
    var t = e.detail && e.detail.target;
    if (!t || t.id !== "library-page" || !e.detail.shouldSwap) return;
    unanchored = true;
    viewTop = true;
    pendingScroll = null;
    endPlace();
    document.documentElement.style.overflowAnchor = "none";
  });
  document.addEventListener("htmx:afterSwap", function () {
    if (!viewTop) return;
    viewTop = false;
    pendingScroll = null;
    window.scrollTo({ top: 0, left: 0, behavior: "instant" });
  });
  document.addEventListener("htmx:afterSettle", function () {
    if (!unanchored) return;
    unanchored = false;
    window.requestAnimationFrame(function () {
      if (!unanchored) document.documentElement.style.removeProperty("overflow-anchor");
    });
  });
  document.addEventListener("htmx:afterSettle", takePage);
  document.addEventListener("htmx:historyRestore", takePage);
  // A deferred script runs before DOMContentLoaded.
  if (document.readyState === "complete") takePage();
  else document.addEventListener("DOMContentLoaded", takePage);

  /*
   * Every card of the grid is as tall as a rendered one, filled or empty
   * (2026-12-31; before it, off screen only, 2026-12-08): --card-h on the
   * grid is a rendered card's height, measured here whenever the grid's
   * width, the poster size or the details change, so filling and emptying
   * move nothing. A comic's, a book's and an audiobook's title takes two
   * lines, so those are measured apart (--card-h-tall). With each height
   * goes the empty card's skeleton, one SVG of the poster at its place, size
   * and corner on --art-fill and the title and year lines on --fill-4, the
   * root's background (no element: both its pseudo-elements are the select
   * mark's). Until the first measurement input.css gives an empty card its
   * height from its width. A card on screen is read as it is; with none on
   * screen, one is rendered for the read alone (content-visibility visible,
   * then back).
   */
  var TALL = { comic: true, book: true, audiobook: true };
  function measureCard(g) {
    if (!g) return;
    measureClass(g, false, "");
    measureClass(g, true, "-tall");
  }
  function measureClass(g, tall, suffix) {
    var details = document.documentElement.getAttribute("data-library-details") === "shown";
    var card = null;
    var onScreen = false;
    var view = window.innerHeight;
    var list = g.querySelectorAll(":scope > [data-ref]:not([data-blank])");
    for (var k = 0; k < list.length && k < 120; k++) {
      var el = list[k];
      if (!!TALL[el.getAttribute("data-kind")] !== tall) continue;
      if (!el.querySelector("[data-card-year]")) continue;
      if (details) {
        var d = el.querySelector("[data-card-details]");
        if (!d || !d.textContent.trim()) continue;
      }
      var r = el.getBoundingClientRect();
      if (r.bottom > 0 && r.top < view) {
        card = el;
        onScreen = true;
        break;
      }
      card = card || el;
      if (r.top >= view) break;
    }
    for (var j = 0; !card && j < list.length; j++) {
      if (!!TALL[list[j].getAttribute("data-kind")] === tall) card = list[j];
    }
    var art = card && card.querySelector("[data-card-art]");
    var title = card && card.querySelector("[data-card-title]");
    if (!art || !title) return;
    // The card's row, each card rendered for the read when none is on
    // screen.
    var row = rowOf(card).filter(function (c) {
      return !!TALL[c.getAttribute("data-kind")] === tall;
    });
    var cvs = row.map(function (c) {
      return c.style.contentVisibility;
    });
    if (!onScreen) {
      row.forEach(function (c) {
        c.style.contentVisibility = "visible";
      });
    }
    // The content height: the lowest line under the art's top. A rendered
    // row is as tall as its tallest card, and the columns' widths are
    // fractional, so each column's art is snapped to a height of its own
    // (2026-12-09); read at the layout's own 1/64 px.
    var h = 0;
    row.forEach(function (c) {
      var a = c.querySelector("[data-card-art]");
      if (!a) return;
      var top = a.getBoundingClientRect().top;
      // The card's lowest line; a hidden one's rect is all zeroes.
      c.querySelectorAll("[data-card-title], [data-card-year], [data-card-details]").forEach(function (line) {
        var own = line.getBoundingClientRect().bottom - top;
        if (own > h) h = own;
      });
    });
    h = Math.round(h * 64) / 64;
    var tile = h > 0 ? skeletonTile(card, art, title, h) : "";
    if (!onScreen) {
      row.forEach(function (c, i) {
        c.style.contentVisibility = cvs[i];
      });
    }
    if (!(h > 0)) return;
    var ring = window.getComputedStyle(card).paddingTop;
    setProp(g, "--card-h" + suffix, "calc(" + h + "px + 2 * " + ring + ")");
    setProp(g, "--card-pad" + suffix, ring);
    setProp(g, "--card-tile" + suffix, tile);
  }
  function setProp(el, name, v) {
    if (el.style.getPropertyValue(name) !== v) el.style.setProperty(name, v);
  }
  function px(v) {
    var n = parseFloat(v);
    return isFinite(n) ? n : 0;
  }
  function r2(n) {
    return Math.round(n * 100) / 100;
  }
  // skeletonTile is an empty card's picture, in card's own geometry: its
  // content box is the cell, block tall.
  function skeletonTile(card, art, title, block) {
    var cr = card.getBoundingClientRect();
    var ring = px(window.getComputedStyle(card).paddingLeft);
    var x0 = cr.left + ring;
    var y0 = cr.top + px(window.getComputedStyle(card).paddingTop);
    var track = cr.width - 2 * ring;
    var ar = art.getBoundingClientRect();
    var aw = art.offsetWidth || ar.width;
    var ah = art.offsetHeight || ar.height;
    var root = window.getComputedStyle(document.documentElement);
    var artFill = root.getPropertyValue("--art-fill").trim() || root.getPropertyValue("--platter-solid-2").trim() || "#2c2c2e";
    var line = root.getPropertyValue("--fill-4").trim() || "rgba(118,118,128,0.18)";
    var rx = px(window.getComputedStyle(art).borderTopLeftRadius);
    var shapes = ['<rect x="' + r2(ar.left - x0) + '" y="' + r2(ar.top - y0) + '" width="' + r2(aw) + '" height="' + r2(ah) + '" rx="' + r2(rx) + '" fill="' + artFill + '"/>'];
    var bar = function (el, frac, h) {
      if (!el) return;
      var r = el.getBoundingClientRect();
      shapes.push('<rect x="' + r2(ar.left - x0) + '" y="' + r2(r.top - y0 + (r.height - h) / 2) + '" width="' + r2(track * frac) + '" height="' + h + '" rx="4" fill="' + line + '"/>');
    };
    bar(title, 0.62, 12);
    bar(card.querySelector("[data-card-year]"), 0.34, 10);
    var svg = '<svg xmlns="http://www.w3.org/2000/svg" preserveAspectRatio="none" viewBox="0 0 ' + r2(track) + " " + block + '" width="' + r2(track) + '" height="' + block + '">' + shapes.join("") + "</svg>";
    return 'url("data:image/svg+xml,' + encodeURIComponent(svg) + '")';
  }
  // rowOf is the cards of card's grid row (the cards beside it with its top).
  function rowOf(card) {
    var top = card.getBoundingClientRect().top;
    var row = [card];
    var el;
    for (el = card.previousElementSibling; el && el.hasAttribute("data-ref"); el = el.previousElementSibling) {
      if (Math.abs(el.getBoundingClientRect().top - top) > 1) break;
      row.unshift(el);
    }
    for (el = card.nextElementSibling; el && el.hasAttribute("data-ref"); el = el.nextElementSibling) {
      if (Math.abs(el.getBoundingClientRect().top - top) > 1) break;
      row.push(el);
    }
    return row;
  }
  var measureQueued = false;
  var sized = null;
  var sizedGrid = null;
  function measureSoon() {
    var g = grid();
    if (g && g !== sizedGrid && window.ResizeObserver) {
      // The column width follows the grid's: a new width, a new height.
      sizedGrid = g;
      if (!sized) {
        var lastW = 0;
        sized = new ResizeObserver(function (entries) {
          var w = Math.round(entries[entries.length - 1].contentRect.width);
          if (w === lastW) return;
          lastW = w;
          measureSoon();
        });
      }
      sized.disconnect();
      sized.observe(g);
    }
    if (measureQueued) return;
    measureQueued = true;
    window.requestAnimationFrame(function () {
      measureQueued = false;
      measureCard(grid());
      // A column change's held place, again: the measure changed the
      // height of every card off screen above it.
      releasePlace();
    });
  }

  /*
   * The reader's place across a change of the grid's columns (2026-12-14,
   * R5-grids-video-1; style guide §4.5.8, after Photos' pinch): a poster
   * size, Show Details, or a resize or a rotation that changes the grid's
   * width keeps the reader's card where it was. The place is the first card
   * whose top is at or below the chrome's foot (the top bar, and the
   * toolbar where it stands in its row) and how far below it; after the new
   * layout the scroll puts that card's top at the same distance, in the
   * same task, before a paint, and again before each paint from the frame
   * that measures the cards again (measureSoon) until it has held for three
   * frames: a card drawn at the old width keeps that size while skipped
   * (content-visibility: auto remembers it) and is re-laid a frame or two
   * later, which moved the place 500 px on a desktop's Small. A wheel, a
   * touch's move or a scrolling key ends the hold at once. The card stays
   * the reader's across the next change too while it is still where it was
   * put (Large, Small, Medium keep one card, not the first of each new
   * row). At the top the page stays at the top; while
   * the grid fills the place is a card it has, the last one when the reader
   * is among the rows still to come. Chrome's own scroll anchoring is off
   * meanwhile (it chose another node and kept nothing). clustarr:grid-layout
   * fires after the place is put back, so the A-Z thumb and the handle
   * follow it. A resize is known after the fact, so the place is noted in a
   * task after each scroll's frame (a bisection, about eleven rect reads of
   * a laid-out page), and a resize that keeps the width (a phone's bars
   * showing and hiding while it scrolls) touches nothing.
   */
  var place = null;
  var placeHeld = null;
  var placeWidth = window.innerWidth;
  function chromeFoot() {
    var top = document.querySelector("#page-body [data-topbar]") || document.querySelector("[data-topbar]");
    var tb = document.querySelector("#page-body #library-page [data-toolbar]");
    var y = top ? top.getBoundingClientRect().bottom : 0;
    if (tb) {
      var r = tb.getBoundingClientRect();
      if (r.height && r.top <= y + 1 && r.bottom > y) y = r.bottom;
    }
    return y;
  }
  // stillAt: the place is where it was put, so nothing has scrolled since.
  function stillAt(p) {
    if (!p || p.g !== grid()) return false;
    if (p.top0) return window.scrollY <= 0;
    return p.card.parentNode === p.g && Math.abs(p.card.getBoundingClientRect().top - chromeFoot() - p.off) < 1;
  }
  // readerPlace is the reader's card now: the last one kept while it has
  // not moved, else the first at the chrome's foot.
  function readerPlace() {
    if (placeHeld) return placeHeld;
    if (place && place.kept && stillAt(place)) return place;
    return takePlace();
  }
  function takePlace() {
    var g = grid();
    if (!g) return null;
    if (window.scrollY <= 0) return { g: g, top0: true };
    var kids = rootsOf(g);
    var n = kids.length;
    if (!n) return null;
    var foot = chromeFoot();
    var lo = 0, hi = n;
    while (lo < hi) {
      var mid = (lo + hi) >> 1;
      if (kids[mid].getBoundingClientRect().top >= foot - 0.5) hi = mid;
      else lo = mid + 1;
    }
    var card = kids[Math.min(lo, n - 1)];
    return { g: g, card: card, off: card.getBoundingClientRect().top - foot };
  }
  function putPlace(p) {
    if (!p || p.g !== grid()) return false;
    if (p.top0) {
      if (window.scrollY === 0) return false;
      window.scrollTo({ top: 0, left: 0, behavior: "instant" });
      return true;
    }
    if (p.card.parentNode !== p.g) return false;
    var d = p.card.getBoundingClientRect().top - chromeFoot() - p.off;
    // Half a pixel is as near as a whole-pixel scroll can put a card laid
    // out at a 1/64 px offset: at exactly 0.5 the scroll rounded back and
    // the hold never saw a still frame (it ran to its cap mid-fill).
    if (Math.abs(d) <= 0.5 + 1e-3) return false;
    window.scrollTo({ top: Math.max(0, window.scrollY + d), left: 0, behavior: "instant" });
    return true;
  }
  // holdPlace puts p back now and holds it from the measure's frame on.
  // layout: the change raises clustarr:grid-layout (a poster size, the
  // details), which the hold waits to have handled; a resize raises none.
  //
  // The hold ends only when everything that moves the grid after a change
  // has moved it (2026-12-14, R6-carried-grids-video-1; round 5 ended at
  // three still frames or 30 frames and missed three later movers): the
  // menu that made the change is closed and its scroll lock released (the
  // lock puts its own saved scroll back as it lets go), a grid-layout of
  // this change has been handled, and the card has stood within half a
  // pixel of its place under the chrome's foot for PLACE_STILL frames in a
  // row (content-visibility re-lays a card drawn at the old width a frame
  // or more later). PLACE_CAP ms at most. The reader's own wheel, touch,
  // scroll key or scrollbar press ends it at once.
  var PLACE_STILL = 6;
  var PLACE_CAP = 2000;
  var placeStill = 0;
  var placeSince = 0;
  var placeLaidOut = true;
  var placeWatching = false;
  function holdPlace(p, layout) {
    if (!p) return;
    placeHeld = p;
    placeStill = 0;
    placeSince = performance.now();
    placeLaidOut = !layout;
    document.documentElement.style.overflowAnchor = "none";
    putPlace(p);
    measureSoon();
  }
  // menuHolds: a menu is still open over the page, or a scroll lock still
  // holds it (the vendored lock's attribute, or the overflow it sets on the
  // root or the body).
  function menuHolds() {
    var d = document.documentElement;
    if (document.querySelector('[data-slot="menubar-content"][data-open]')) return true;
    if (d.hasAttribute("data-base-ui-scroll-locked")) return true;
    return d.style.overflowY === "hidden" || (document.body && document.body.style.overflowY === "hidden");
  }
  document.addEventListener("clustarr:grid-layout", function () {
    if (placeHeld) placeLaidOut = true;
  });
  function releasePlace() {
    if (!placeHeld || placeWatching) return;
    placeWatching = true;
    watchPlace();
  }
  function watchPlace() {
    var p = placeHeld;
    if (!p) {
      placeWatching = false;
      return;
    }
    placeStill = putPlace(p) ? 0 : placeStill + 1;
    var settled = placeStill >= PLACE_STILL && placeLaidOut && !menuHolds();
    if (settled || performance.now() - placeSince >= PLACE_CAP) {
      endPlace();
      return;
    }
    window.requestAnimationFrame(watchPlace);
  }
  function endPlace() {
    var p = placeHeld;
    if (!p) return;
    placeHeld = null;
    p.kept = true;
    place = p;
    placeWatching = false;
    if (!unanchored) document.documentElement.style.removeProperty("overflow-anchor");
    notePlace();
  }
  ["wheel", "touchmove"].forEach(function (name) {
    window.addEventListener(name, endPlace, { passive: true, capture: true });
  });
  // A key that moves inside an open menu is the menu's, not a scroll.
  var SCROLL_KEYS = { PageUp: 1, PageDown: 1, Home: 1, End: 1, ArrowUp: 1, ArrowDown: 1, " ": 1 };
  window.addEventListener("keydown", function (e) {
    if (!SCROLL_KEYS[e.key]) return;
    if (e.target && e.target.closest && e.target.closest('[role="menu"]')) return;
    endPlace();
  }, true);
  // A press on the scrollbar (past the root's client width) or on the A-Z
  // index scrolls by the reader's hand too.
  window.addEventListener("pointerdown", function (e) {
    if (!placeHeld) return;
    var d = document.documentElement;
    var t = e.target;
    if ((t === d && e.clientX >= d.clientWidth) || (t && t.closest && t.closest("[data-jump-bar], [data-jump-scrub]"))) endPlace();
  }, true);
  var placeQueued = false;
  function notePlace() {
    if (placeQueued) return;
    placeQueued = true;
    window.requestAnimationFrame(function () {
      post(function () {
        placeQueued = false;
        if (!placeHeld && !(place && place.kept && stillAt(place))) place = takePlace();
      });
    });
  }
  window.addEventListener("scroll", notePlace, { passive: true });
  document.addEventListener("htmx:afterSettle", notePlace);
  window.addEventListener("resize", function () {
    var w = window.innerWidth;
    if (w === placeWidth) return;
    placeWidth = w;
    holdPlace(placeHeld || place, false);
  });

  /*
   * The kept tab (2026-12-02; owner: "UI caching should be done in the web
   * app instead of the server"). A library tab's page, once built, is kept
   * when a navigation leaves it for another page: its nodes move into
   * #page-keep (hidden, at the end of <body>), where its stream stays open
   * and its last manifest is kept, instead of htmx tearing them down (about
   * 300 ms for Movies' 20,000 nodes). A navigation back to the same URL is
   * not sent: the nodes move back, with the scroll, the shell's nav, tab bar
   * and search as they were, and the manifest is applied. Building Movies
   * again was a request and the fill; putting it back is its layout. One
   * tab is kept. A view change on the tab (a filter, a sort) replaces it as
   * before. htmx's history cache is not written while a library page is in
   * the document (#library-page carries hx-history="false", its snapshot
   * was 4 MB).
   *
   * Back returns to the same place (2026-12-08: Back to a scrolled Movies
   * asked the server, and the grid refilled from the top). The browser's
   * Back or Forward to the kept tab's URL puts it back as a link does,
   * without a request and without a new history entry, its scroll restored
   * before the first frame. htmx's popstate handler is window.onpopstate,
   * which runs before any listener added later, capture or not (Chromium
   * 148, measured), so it is wrapped, as modal.js wraps it; a pop that
   * lands on a sheet's entry ({modal}) or stays on the page shown is not a
   * navigation and passes. Any other pop that htmx redraws the body for
   * takes the kept box (and a library tab being left, kept in turn) out of
   * the document while it does, and puts it back after, so Forward then
   * Back still finds it. A tab that is not kept is htmx's as before, and
   * the scroll it was left at (history.state.libraryScroll, written as it
   * is left) is applied once the fill has made the page tall enough.
   */
  var KEPT_SHELL = ["app-nav", "app-nav-foot", "app-tabbar", "header-find"]; // views.ShellOOB
  var kept = null;
  // held is the kept box while htmx redraws the body, out of the document.
  var held = null;
  // shownURL is the URL of the page shown, which a popstate has already
  // moved location past.
  var shownURL = here();
  function here() {
    return window.location.pathname + window.location.search;
  }
  function keepBox() {
    var box = document.getElementById("page-keep") || held;
    if (!box) {
      box = document.createElement("div");
      box.id = "page-keep";
      box.hidden = true;
      box.setAttribute("inert", "");
      document.body.appendChild(box);
    }
    return box;
  }
  function pathOf(url) {
    var a = document.createElement("a");
    a.href = url;
    return a.pathname + a.search;
  }
  // shellNow snapshots the shell as it stands, without htmx's in-flight
  // marks: it is taken while the link that leaves the tab is still being
  // requested, and a restored link kept .htmx-request, a request indicator
  // that never cleared (2026-12-08, the chaos kit's Back).
  function inFlightClasses() {
    var c = (window.htmx && window.htmx.config) || {};
    return [c.requestClass || "htmx-request", c.settlingClass || "htmx-settling", c.swappingClass || "htmx-swapping", c.addedClass || "htmx-added"];
  }
  function shellNow() {
    var marks = inFlightClasses();
    var sel = marks
      .map(function (c) {
        return "." + c;
      })
      .join(",");
    return KEPT_SHELL.map(function (id) {
      var el = document.getElementById(id);
      if (!el) return [id, null];
      var copy = el.cloneNode(true);
      [copy].concat(Array.prototype.slice.call(copy.querySelectorAll(sel))).forEach(function (n) {
        marks.forEach(function (c) {
          n.classList.remove(c);
        });
        if (n.getAttribute("class") === "") n.removeAttribute("class");
      });
      return [id, copy.outerHTML];
    });
  }
  // keepPage moves the page body's nodes into the box: the kept tab's. Its
  // cards stay as they are, filled where the reader was.
  function keepPage(body, url) {
    var box = keepBox();
    discard(box.childNodes);
    box.replaceChildren();
    // A stream frame not applied yet goes with it; neither it nor the
    // selection stays behind for the page that comes next (2026-12-09).
    var manifest = pendingManifest !== null && pendingPage === page() ? pendingManifest : null;
    kept = {
      url: url || shownURL || here(),
      title: document.title,
      scrollY: window.scrollY,
      shell: shellNow(),
      manifest: manifest,
      // Its selection and select mode go with it (data-selecting rides on
      // the page itself); the page that comes next starts with none.
      selected: selected,
    };
    selected = new Set();
    single = null;
    pendingManifest = null;
    pendingPage = null;
    var nodes = Array.prototype.slice.call(body.childNodes);
    nodes.forEach(function (n) {
      box.appendChild(n);
    });
    wrapPop();
  }
  // discard closes the streams of nodes this script drops for good (a kept
  // tab another replaces, the page a kept tab is put back over, a stale
  // box), as htmx closes them on a page it swaps out. The SSE extension
  // closes a stream at htmx's cleanup, else only at its next message once
  // its element has left the document, and a tab's stream may send none
  // for minutes: each tab dropped from the box held one of the six
  // connections a browser keeps to the server, and from the seventh
  // library tab every request waited for ever (2026-12-09, the designer's
  // round 3, chaos desktop seed 2: each press after it stayed on the wire,
  // its .htmx-request with it; base too).
  function discard(nodes) {
    var sel = "[sse-connect], [data-sse-connect]";
    Array.prototype.slice.call(nodes).forEach(function (n) {
      if (n.nodeType !== 1 || !window.htmx) return;
      var streams = Array.prototype.slice.call(n.querySelectorAll(sel));
      if (n.matches(sel)) streams.unshift(n);
      streams.forEach(function (el) {
        window.htmx.trigger(el, "htmx:beforeCleanupElement");
      });
    });
  }
  // leftScroll is the scroll of the library tab a navigation is leaving,
  // written into its history entry once htmx has written its own state.
  var leftScroll = null;
  // Leaving a library tab for another page keeps it.
  document.addEventListener("htmx:beforeSwap", function (e) {
    var d = e.detail;
    if (!d || !d.target || d.target.id !== "page-body" || !d.shouldSwap) return;
    var elt = d.requestConfig && d.requestConfig.elt;
    if (elt && elt.id === "page-refresh") return;
    if (!page() || !d.requestConfig) return;
    var to = pathOf(d.requestConfig.path);
    if (to.split("?")[0] === window.location.pathname) return;
    keepPage(d.target);
    leftScroll = kept.scrollY;
  });
  function noteScroll(y) {
    try {
      var st = history.state && typeof history.state === "object" ? history.state : {};
      var next = {};
      for (var k in st) next[k] = st[k];
      next.libraryScroll = Math.round(y);
      history.replaceState(next, "");
    } catch (err) {
      /* a state the browser will not clone: the scroll is not kept */
    }
  }
  document.addEventListener("htmx:beforeHistoryUpdate", function () {
    if (leftScroll === null) return;
    noteScroll(leftScroll);
    leftScroll = null;
  });
  ["htmx:pushedIntoHistory", "htmx:replacedInHistory", "htmx:historyRestore"].forEach(function (name) {
    document.addEventListener(name, function () {
      leftScroll = null;
      shownURL = here();
    });
  });
  // The browser's Back and Forward to another page redraw the whole body
  // (htmx's history): the kept box waits outside it while htmx does, and
  // comes back after.
  //
  // Back never shows an empty page (2026-12-09, the designer's round 3: a
  // Back off a library tab emptied the page body at the pop and htmx's
  // answer filled it 65 to 650 ms later, a blank screen). When htmx has the
  // page in its history cache it redraws the body in the pop's own task, so
  // the tab is kept there, as before. When it must ask the server (a cache
  // miss, which every library tab is: none is ever snapshotted), the page
  // being left stays exactly where it is, under the navigation's line
  // (#nav-progress, as a link's press shows it), and is kept only when
  // htmx's answer is in (htmx:historyCacheMissLoad, raised in the answer's
  // task just before htmx swaps). popWait is that wait: from, the page
  // shown's URL; leaving, whether it is a library tab; scroll, the scroll
  // the destination was left at. missXhr is htmx's request for it. popMark
  // is the marker that keeps htmx from snapshotting the page body a cache
  // hit's pop has emptied (htmx snapshots the page it leaves at every pop
  // unless an hx-history="false" element is in the document).
  var missXhr = null;
  var popMark = null;
  var popWait = null;
  // popLine is whether a pop htmx must ask the server for holds the
  // navigation's line. feedback.js draws it (window.clustarrProgress, the
  // only writer of the line's attributes, 2026-12-13, R4-shell-nav-1):
  // popLineStart starts it, after 150 ms as a press's; popLineEnd ends it,
  // unless a navigation has taken it over.
  var popLine = false;
  function popLineStart() {
    var prog = window.clustarrProgress;
    popLine = true;
    if (prog) prog.start();
  }
  function popLineEnd() {
    if (!popLine) return;
    popLine = false;
    if (window.clustarrProgress) window.clustarrProgress.end();
  }
  // dropMiss forgets a pop still waiting on htmx's answer: a later pop, a
  // press or a kept tab put back replaces it. It answers whether one was.
  function dropMiss() {
    var was = popWait !== null || missXhr !== null;
    if (missXhr) missXhr.abort();
    missXhr = null;
    popWait = null;
    popLineEnd();
    return was;
  }
  // htmxCached is whether htmx's history cache holds path: htmx then
  // restores it in the pop's task. The cache's keys are htmx's own
  // (pathname and search, a trailing slash dropped).
  function htmxCached(path) {
    var c = (window.htmx && window.htmx.config) || {};
    if (c.historyEnabled === false || c.historyCacheSize <= 0) return false;
    var key = path === "/" ? path : path.replace(/\/+$/, "");
    try {
      var raw = window.localStorage.getItem("htmx-history-cache");
      return !!raw && raw.indexOf('"url":' + JSON.stringify(key) + ",") >= 0;
    } catch (err) {
      return false;
    }
  }
  document.addEventListener("htmx:historyCacheMiss", function (e) {
    missXhr = (e.detail && e.detail.xhr) || null;
    if (!missXhr) return;
    // No answer at all (the network): the page left stays, its line ends.
    var xhr = missXhr;
    xhr.addEventListener("error", function () {
      if (missXhr !== xhr) return;
      missXhr = null;
      popWait = null;
      popLineEnd();
    });
  });
  // holdBox takes the kept box out of the document while htmx redraws the
  // body: the box, else htmx would discard it with the body's content.
  function holdBox() {
    var box = document.getElementById("page-keep");
    if (box && box.querySelector("#library-page")) {
      held = box;
      box.remove();
    }
  }
  // htmx's answer for a pop is in, and htmx swaps it in this task: the page
  // left is kept now, and the box held, at the last moment.
  document.addEventListener("htmx:historyCacheMissLoad", function (e) {
    var w = popWait;
    popWait = null;
    if (e.detail && e.detail.xhr === missXhr) missXhr = null;
    var body = document.getElementById("page-body");
    if (w && w.leaving && body && page()) keepPage(body, w.from);
    if (!held) holdBox();
    if (!held) kept = null;
    if (w) pendingScroll = w.scroll;
  });
  function rehome() {
    missXhr = null;
    popWait = null;
    if (popMark) {
      popMark.remove();
      popMark = null;
    }
    if (!held) return false;
    var box = held;
    held = null;
    var stale = document.getElementById("page-keep");
    if (stale && stale !== box) {
      discard([stale]);
      stale.remove();
    }
    document.body.appendChild(box);
    return true;
  }
  document.addEventListener("htmx:historyRestore", function () {
    if (!rehome()) kept = null;
    popLineEnd();
  });
  // An error answer to a pop is shown as a failed navigation is: loaded
  // whole, as boost.js loads a press's (the page left stays meanwhile).
  ["htmx:historyCacheMissLoadError", "htmx:historyCacheMissError"].forEach(function (name) {
    document.addEventListener(name, function () {
      rehome();
      popLineEnd();
      window.location.reload();
    });
  });
  function keptHere() {
    var box = document.getElementById("page-keep") || held;
    if (kept && !(box && box.querySelector("#library-page"))) kept = null;
    return kept;
  }
  // navcache.js fetches nothing for the kept tab's URL.
  window.clustarrKeptURL = function () {
    return keptHere() ? kept.url : null;
  };
  document.addEventListener("htmx:beforeRequest", function (e) {
    var d = e.detail;
    if (!d || !d.target || d.target.id !== "page-body") return;
    var h = d.requestConfig && d.requestConfig.headers;
    if (h && h["HX-Preloaded"] === "true") return;
    // A press while a pop waits on htmx's answer: the press is the
    // navigation now, and htmx's late answer must not cover its page. A
    // redraw of the page shown (#page-refresh) waits for the pop's page.
    if (popWait !== null || missXhr !== null) {
      if (d.requestConfig && d.requestConfig.elt && d.requestConfig.elt.id === "page-refresh") {
        e.preventDefault();
        return;
      }
      dropMiss();
    }
    // A navigation to the kept tab's URL puts it back instead.
    if (!keptHere() || !d.requestConfig || pathOf(d.requestConfig.path) !== kept.url) return;
    e.preventDefault();
    restoreKept(d.requestConfig.elt, false);
  });
  // restoreKept puts the kept tab back: pushed as a link's navigation, or
  // in place of a Back or Forward (pop), which has moved the URL already.
  function restoreKept(elt, pop) {
    var body = document.getElementById("page-body");
    var box = keepBox();
    if (!body || !kept) return;
    var back = kept;
    var incoming = Array.prototype.slice.call(box.childNodes);
    // A pop still waiting on htmx is over: this is the page now.
    var waited = dropMiss();
    // A request of the page being left still in flight is dropped
    // (boost.js and navcache.js number navigations).
    document.dispatchEvent(new CustomEvent("clustarr:navigation", { bubbles: true, detail: { url: back.url, kept: true } }));
    // The tab coming back leaves the box first, so what keepPage drops
    // from it for good is never this tab.
    box.replaceChildren();
    // The page shown now: kept in turn if it is a library tab, else gone
    // (htmx stops its polls once they leave the document; discard closes
    // its streams).
    if (page()) {
      if (!pop && !waited) noteScroll(window.scrollY);
      keepPage(body);
    } else {
      kept = null;
      discard(body.childNodes);
      body.replaceChildren();
    }
    incoming.forEach(function (n) {
      body.appendChild(n);
    });
    // Its own selection, and select mode with it (on the page).
    selected = back.selected || new Set();
    single = null;
    back.shell.forEach(function (pair) {
      var el = document.getElementById(pair[0]);
      if (!el || !pair[1]) return;
      var t = document.createElement("template");
      t.innerHTML = pair[1];
      var fresh = t.content.firstElementChild;
      if (!fresh) return;
      el.replaceWith(fresh);
      if (window.htmx) window.htmx.process(fresh);
    });
    document.title = back.title;
    if (!pop) history.pushState({ htmx: true }, "", back.url);
    shownURL = back.url;
    pendingScroll = null;
    var shown = page();
    // The page's scripts follow a settled navigation (the title bar, the
    // A-Z bar, the selection, the options); then the scroll it was left
    // at, in this task, before the first frame, and the cards there.
    if (window.htmx) window.htmx.trigger(body, "htmx:afterSettle", { target: body, elt: body, requestConfig: { elt: elt, target: body } });
    window.scrollTo({ top: back.scrollY, left: 0, behavior: "instant" });
    if (back.manifest !== null) {
      pendingManifest = back.manifest;
      pendingPage = shown;
      applyManifest();
    } else {
      band();
    }
  }

  // pendingScroll is a Back's scroll for a tab that was not kept: htmx
  // redraws it from the server and the fill grows it; the scroll is applied
  // once the page is tall enough to show it, never before, and the reader's
  // own scrolling meanwhile cancels it.
  var pendingScroll = null;
  function applyPendingScroll(done) {
    if (pendingScroll == null) return;
    var doc = document.documentElement;
    if (done || doc.scrollHeight >= pendingScroll + window.innerHeight) {
      var y = pendingScroll;
      pendingScroll = null;
      window.scrollTo({ top: y, left: 0, behavior: "instant" });
    }
  }
  ["wheel", "touchmove"].forEach(function (name) {
    window.addEventListener(
      name,
      function () {
        pendingScroll = null;
      },
      { passive: true }
    );
  });

  function onPop(e) {
    var st = e.state;
    var to = here();
    // A sheet's entry (modal.js): not a navigation.
    if (st && st.modal) return false;
    // A pop before the last pop's answer came: that answer is not wanted.
    // Back onto the page still shown (Forward, then Back) leaves it there.
    var w = popWait;
    if (w || missXhr) dropMiss();
    if (w && to === w.from) {
      shownURL = to;
      return true;
    }
    // A pop that leaves the page where it is (a sheet closing): not a
    // navigation.
    if (to === shownURL) return false;
    if (keptHere() && to === kept.url) {
      restoreKept(null, true);
      return true;
    }
    if (!st || !st.htmx) return false;
    var body = document.getElementById("page-body");
    var leaving = !!(page() && body);
    var scroll = typeof st.libraryScroll === "number" ? st.libraryScroll : null;
    if (!htmxCached(to)) {
      // htmx asks the server: the page shown stays until its answer.
      popWait = { from: shownURL, leaving: leaving, scroll: scroll };
      pendingScroll = null;
      popLineStart();
      return false;
    }
    // htmx redraws the whole body in this task: the kept box, and the
    // library tab being left (kept in turn), wait outside it.
    if (leaving) keepPage(body);
    holdBox();
    if (held && leaving) {
      // The page body is empty now: htmx must not keep it as the left
      // page's snapshot (it keeps none of a library page).
      popMark = document.createElement("i");
      popMark.hidden = true;
      popMark.setAttribute("hx-history", "false");
      document.body.appendChild(popMark);
    }
    pendingScroll = scroll;
    shownURL = to;
    return false;
  }
  var popWrapped = false;
  function wrapPop() {
    if (popWrapped) return;
    var prev = window.onpopstate;
    if (!prev) return; // htmx has not started yet: the next keep wraps
    popWrapped = true;
    var w = function (e) {
      if (!onPop(e) && prev) prev.call(window, e);
    };
    w.__kept = true;
    window.onpopstate = w;
  }
  // After htmx's start (and modal.js's, which wraps it too), for a Back to
  // a tab that is not kept.
  function startPop() {
    setTimeout(wrapPop, 0);
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", startPop);
  else startPop();

  // Dialogs opened from the Filter menu and the chips, and builder rows.
  document.addEventListener("click", function (e) {
    if (!e.target.closest) return;
    var opener = e.target.closest("[data-open-dialog]");
    if (opener) {
      if (opener.hasAttribute("data-disabled") || opener.getAttribute("aria-disabled") === "true") return;
      e.preventDefault();
      var id = opener.getAttribute("data-open-dialog");
      // After the menu closes and gives focus back.
      setTimeout(function () {
        if (window.templ && window.templ.dialog) window.templ.dialog.open(id);
      }, 0);
      return;
    }
    // A menu row that submits a form is the Options listener's, below: one
    // press, one request (2026-12-08: a second listener here posted every
    // "…" row and Rescan Library twice).
    var remove = e.target.closest("[data-filter-remove]");
    if (remove) {
      e.preventDefault();
      var row = remove.closest("[data-filter-row]");
      if (row) row.remove();
    }
  });

  // Saved custom filters.
  var FILTERS_KEY = "clustarr.library.filters";
  function savedAll() {
    try {
      var all = JSON.parse(stored(FILTERS_KEY) || "{}");
      return all && typeof all === "object" ? all : {};
    } catch (err) {
      return {};
    }
  }
  function savedFor(tab) {
    var list = savedAll()[tab];
    return Array.isArray(list) ? list : [];
  }
  function setSaved(tab, list) {
    var all = savedAll();
    all[tab] = list;
    store(FILTERS_KEY, JSON.stringify(all));
  }
  function renderSaved() {
    shownAll("[data-saved-filters]").forEach(function (box) {
      var tab = box.getAttribute("data-tab");
      var tpl = box.nextElementSibling;
      if (!tpl || !tpl.matches("template[data-saved-filter-template]")) return;
      box.innerHTML = "";
      var current = (page() && page().getAttribute("data-query")) || "";
      savedFor(tab).forEach(function (f, i) {
        if (!f || typeof f.name !== "string") return;
        var node = tpl.content.firstElementChild.cloneNode(true);
        var query = typeof f.query === "string" ? f.query : "";
        var href = "/library/" + tab + (query ? "?" + query : "");
        node.setAttribute("href", href);
        node.setAttribute("hx-get", href);
        node.setAttribute("hx-push-url", "true");
        node.setAttribute("hx-target", "#library-page");
        node.setAttribute("hx-select", "#library-page");
        node.setAttribute("hx-swap", "outerHTML");
        node.setAttribute("data-saved-filter", String(i));
        if (query === current) node.setAttribute("data-active", "");
        var name = node.querySelector("[data-saved-filter-name]");
        if (name) name.textContent = f.name;
        box.appendChild(node);
      });
      if (window.htmx) window.htmx.process(box);
    });
  }
  document.addEventListener(
    "click",
    function (e) {
      var del = e.target.closest ? e.target.closest("[data-saved-filter-delete]") : null;
      if (!del) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      var entry = del.closest("[data-saved-filter]");
      var box = del.closest("[data-saved-filters]");
      if (!entry || !box) return;
      var tab = box.getAttribute("data-tab");
      var list = savedFor(tab);
      list.splice(parseInt(entry.getAttribute("data-saved-filter"), 10), 1);
      setSaved(tab, list);
      renderSaved();
    },
    true
  );
  document.addEventListener("submit", function (e) {
    var form = e.target;
    if (!form || !form.hasAttribute || !form.hasAttribute("data-filter-save-form")) return;
    e.preventDefault();
    var input = form.querySelector('input[name="name"]');
    var name = input ? input.value.trim() : "";
    if (!name) return;
    var tab = form.getAttribute("data-tab");
    var list = savedFor(tab).filter(function (f) {
      return f && f.name !== name;
    });
    list.push({ name: name, query: form.getAttribute("data-query") || "" });
    setSaved(tab, list);
    renderSaved();
    if (input) input.value = "";
    if (window.templ && window.templ.dialog) window.templ.dialog.close("library-filter-save");
  });
  document.addEventListener("htmx:afterSettle", renderSaved);
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", renderSaved);
  } else {
    renderSaved();
  }

  // Options.
  var SIZE_KEY = "clustarr.library.posterSize";
  var DETAILS_KEY = "clustarr.library.details";
  function stored(key) {
    try {
      return window.localStorage.getItem(key);
    } catch (err) {
      return null;
    }
  }
  function store(key, value) {
    try {
      window.localStorage.setItem(key, value);
    } catch (err) {
      /* private mode: the choice lasts for this page only */
    }
  }
  function sizeItem(key) {
    return shownOne('[data-poster-size="' + key + '"]');
  }
  function setChecked(item, checked) {
    if (!item) return;
    item.toggleAttribute("data-checked", checked);
    item.toggleAttribute("data-unchecked", !checked);
    item.setAttribute("aria-checked", checked ? "true" : "false");
    var indicator = item.querySelector(":scope > span > span[aria-hidden]");
    if (indicator) indicator.hidden = !checked;
  }
  // A poster size is a column width from 40rem (data-width, the grid's
  // auto-fill) and a column count under it (data-cols: Small 4, Medium 3,
  // Large 2, as Photos on iPhone; 2026-12-13, the designer's round 3,
  // R3-grids-other-2: the three widths all clamped to a phone's three
  // columns). Both ride on <html>, as the details do, so a swap or a kept
  // tab put back never draws a frame at the default. A change raises
  // clustarr:grid-layout on the grid: jump.js counts its columns again.
  // keep: the reader chose it (the place is kept; a page's own apply at
  // its load or swap takes none, its scroll is the Back restore's).
  function applySize(key, keep) {
    var item = sizeItem(key);
    var width = item && item.getAttribute("data-width");
    if (!width) return;
    var root = document.documentElement.style;
    var cols = item.getAttribute("data-cols") || "";
    var changed = root.getPropertyValue("--library-poster-width") !== width || root.getPropertyValue("--library-cols") !== cols;
    // The reader's card, taken before the columns change (keep the place).
    var p = changed && keep ? readerPlace() : null;
    if (root.getPropertyValue("--library-poster-width") !== width) root.setProperty("--library-poster-width", width);
    if (!cols) root.removeProperty("--library-cols");
    else if (root.getPropertyValue("--library-cols") !== cols) root.setProperty("--library-cols", cols);
    holdPlace(p, changed);
    measureSoon();
    var g = grid();
    if (changed && g) g.dispatchEvent(new CustomEvent("clustarr:grid-layout", { bubbles: true }));
    shownAll("[data-poster-size]").forEach(function (other) {
      setChecked(other, other === item);
    });
  }
  // The details are off unless the reader turned them on (2026-11-28, the
  // Liquid Glass redesign: a card is its art, title and year).
  function applyDetails(show, keep) {
    var d = document.documentElement;
    var changed = (d.getAttribute("data-library-details") === "shown") !== show;
    var p = changed && keep ? readerPlace() : null;
    if (show) d.setAttribute("data-library-details", "shown");
    else d.removeAttribute("data-library-details");
    holdPlace(p, changed);
    measureSoon();
    var g = grid();
    if (changed && g) g.dispatchEvent(new CustomEvent("clustarr:grid-layout", { bubbles: true }));
    setChecked(shownOne('[data-library-option="details"]'), show);
  }
  function applyOptions() {
    var size = stored(SIZE_KEY);
    if (size) applySize(size);
    applyDetails(stored(DETAILS_KEY) === "shown");
  }

  document.addEventListener("menubar-value-change", function (e) {
    var group = e.target.closest && e.target.closest("[data-poster-sizes]");
    if (!group || !e.detail || !e.detail.value) return;
    store(SIZE_KEY, e.detail.value);
    applySize(e.detail.value, true);
    // A poster size is a choice, and a choice closes its menu, as a menu's
    // radio item does on macOS and iOS (2026-12-14, R6-carried-content-B3-
    // copies): the vendored dismissal's own Escape, focus back on Options.
    // The place's hold waits for the menu and its scroll lock to let go.
    var item = group.querySelector('[data-poster-size="' + CSS.escape(e.detail.value) + '"]');
    (item || group).dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
  });
  // Sort and Filter are exclusive choices (2026-12-13, the designer's round
  // 3, R3-lens-input-8): the vendored menubar radio items (menuitemradio,
  // aria-checked, one checked a group), each carrying its view's swap of
  // #library-page (hx-get, which htmx sends at the press, as it did for the
  // links they were). A radio item keeps its menu open; a choice that
  // changes the view closes it, as an item press does, by the vendored
  // dismissal's own Escape (focus back on the trigger).
  document.addEventListener("menubar-value-change", function (e) {
    var group = e.target.closest && e.target.closest("[data-view-choices]");
    if (!group || !e.detail) return;
    var item = group.querySelector('[data-templ-value="' + CSS.escape(e.detail.value || "") + '"]');
    (item || group).dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
  });
  document.addEventListener("menubar-checked-change", function (e) {
    var item = e.target.closest && e.target.closest('[data-library-option="details"]');
    if (!item || !e.detail) return;
    store(DETAILS_KEY, e.detail.checked ? "shown" : "hidden");
    applyDetails(e.detail.checked, true);
  });

  // A menu row that submits a form beside the menu (the Options menu's
  // Rescan Library, an item's "…" rows): the only listener for them.
  document.addEventListener("click", function (e) {
    var item = e.target.closest && e.target.closest("[data-submit-form]");
    if (!item || item.hasAttribute("data-disabled") || item.getAttribute("aria-disabled") === "true") return;
    e.preventDefault();
    var form = byId(item.getAttribute("data-submit-form"));
    if (form && form.requestSubmit) form.requestSubmit();
  });

  document.addEventListener("htmx:afterSettle", applyOptions);
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", applyOptions);
  } else {
    applyOptions();
  }
})();
