// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// The tabbed cards and paged lists of the dashboard (owner, 2026-11-04) and
// the Activity pages (2026-11-10): the list poller ([data-list-poller])
// replaces the list cards every 10 s, and on the dashboard the charts
// poller and the range picker the chart cards, so each of their requests says
// which tab every card shows (tab-<card>=<value>) and which page every
// paged list shows (page-<list>=<n>), and the server renders those -- a
// refresh never snaps a tab or a page back. A pager's link moves its list
// to the page and asks the list poller for it at once (dashboard:page);
// without this script the link loads the page on that page.
(function () {
  "use strict";

  // asked holds a page a pager's link asked for until a summary request
  // carries it: if a refresh is in flight when the link is pressed, htmx
  // queues the link's request behind it, and that refresh's answer re-renders
  // the list on its old page before the queued request reads it.
  var asked = {};

  document.addEventListener("htmx:configRequest", function (e) {
    var path = (e.detail && e.detail.path) || "";
    // Only the pollers' own requests: a sidebar entry's GET of an Activity
    // page also starts /activity/, and carried the leaving page's tab and
    // page into the next page's URL.
    if (path.indexOf("/dashboard/") !== 0 && !/^\/activity\/[^/]+\/list/.test(path)) return;
    // The charts' times are the reader's, not the ui pod's (UTC in a
    // cluster): the server labels them in this zone.
    if (path.indexOf("/dashboard/charts") === 0) {
      try {
        e.detail.parameters.tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
      } catch (err) {
        /* no Intl: the server's zone */
      }
    }
    document.querySelectorAll("[data-dashboard-tabs], [data-activity-tabs]").forEach(function (root) {
      var tab = root.querySelector('[role="tab"][aria-selected="true"]');
      if (tab) {
        var key = root.getAttribute("data-dashboard-tabs") || root.getAttribute("data-activity-tabs");
        e.detail.parameters["tab-" + key] = tab.getAttribute("data-templ-value");
      }
    });
    document.querySelectorAll("[data-dashboard-page-list]").forEach(function (list) {
      e.detail.parameters["page-" + list.getAttribute("data-dashboard-page-list")] = list.getAttribute("data-dashboard-page");
    });
    if (path.indexOf("/dashboard/summary") === 0 || /^\/activity\/[^/]+\/list/.test(path)) {
      Object.keys(asked).forEach(function (key) {
        e.detail.parameters["page-" + key] = asked[key];
      });
      asked = {};
      // What each list shows now, so an answer that would change none of
      // them is a 204 and swaps nothing (ui/fingerprint.go). The charts'
      // poll is not asked this.
      document.querySelectorAll("[data-fingerprint]").forEach(function (el) {
        var key = el.getAttribute("data-dashboard-page-list") || el.getAttribute("data-fingerprint-for");
        var fp = el.getAttribute("data-fingerprint");
        if (key && fp) e.detail.parameters["fp-" + key] = fp;
      });
    }
  });

  document.addEventListener("click", function (e) {
    var link = e.target && e.target.closest ? e.target.closest("[data-dashboard-goto]") : null;
    if (!link) return;
    var key = link.getAttribute("data-dashboard-list");
    var list = document.querySelector('[data-dashboard-page-list="' + key + '"]');
    var poller = document.querySelector("[data-list-poller]");
    if (!list || !poller || !window.htmx) return;
    e.preventDefault();
    asked[key] = link.getAttribute("data-dashboard-goto");
    paged = true;
    window.htmx.trigger(poller, "dashboard:page");
  });

  // An Activity page's open tab and that tab's page are its URL's (owner,
  // 2026-11-27: "selected tab should be both saved on page refresh and
  // reflected in the url"): ?tab=<value>, and &page=<n> past the first. The
  // URL is replaced, not pushed, so Back still leaves the page; it moves
  // when a person opens a tab or a page, never at a refresh alone.
  var paged = false;

  function activityURL() {
    var root = document.querySelector("[data-activity-tabs]");
    var tab = root && root.querySelector('[role="tab"][aria-selected="true"]');
    if (!tab) return;
    var value = tab.getAttribute("data-templ-value");
    var list = document.querySelector('[data-dashboard-page-list="' + root.getAttribute("data-activity-tabs") + "-" + value + '"]');
    var page = list ? list.getAttribute("data-dashboard-page") : "1";
    var url = new URL(window.location.href);
    url.searchParams.set("tab", value);
    if (page && page !== "1") url.searchParams.set("page", page);
    else url.searchParams.delete("page");
    window.history.replaceState(window.history.state, "", url);
  }

  // The tabs component announces a change before it makes it.
  document.addEventListener("tabs-value-change", function (e) {
    if (!e.target || !e.target.closest || !e.target.closest("[data-activity-tabs]")) return;
    window.setTimeout(activityURL, 0);
  });

  // htmx raises an out-of-band swap's events with the swapped element as
  // the detail's target; the event's own target is the requester afterwards.
  function swapped(e) {
    return (e.detail && e.detail.target) || e.target;
  }

  document.addEventListener("htmx:oobAfterSwap", function (e) {
    var card = swapped(e);
    if (!paged || !card || card.id !== "activity-card") return;
    paged = false;
    activityURL();
  });

  // A row's menu and its popover are moved to <body> while they are open
  // (ui/components/baseui/portal.js) and stay there, closed, afterwards. The
  // lists' poll waits while one is open (views.activityPollTrigger), and a
  // redraw first takes away every one the old rows own: the morph draws each
  // row's again where it is declared, from what the row now is.
  var FLOAT = '[data-slot="dropdown-menu-content"][data-open], [data-slot="popover-content"][data-open], [data-slot="context-menu-content"][data-open]';

  window.activityFloatOpen = function () {
    return !!document.querySelector("[data-activity]") && !!document.querySelector(FLOAT);
  };

  document.addEventListener("htmx:oobBeforeSwap", function (e) {
    var card = swapped(e);
    if (!card || card.id !== "activity-card") return;
    var portal = window.templ && window.templ.portal;
    document.querySelectorAll("body > [data-base-ui-portal]").forEach(function (node) {
      var owner = node._templPortalOwner;
      if (!owner || !card.contains(owner)) return;
      if (portal && portal.remove) portal.remove(node);
      else node.remove();
    });
  });

  // ---- The charts ----------------------------------------------------
  //
  // The vendored chart (ui/components/chart/chart.js) draws each panel's
  // svg itself, from the panel's model script, and animates a new model
  // from what it shows. The charts' answers are morphed (hx-swap-oob=
  // "morph"), so the card, its tabs and the chart's container keep their
  // nodes; a morph must leave the drawn panel alone, and the panel is told
  // its new model through the component's own API afterwards.
  var MODEL = "script[data-templ-chart-model]";
  var modelled = [];

  function chartCallbacks() {
    var cb = window.Idiomorph && window.Idiomorph.defaults && window.Idiomorph.defaults.callbacks;
    if (!cb || cb.chartsInstalled) return;
    var before = cb.beforeNodeMorphed;
    cb.chartsInstalled = true;
    cb.beforeNodeMorphed = function (from, to) {
      if (from && from.classList && from.classList.contains("recharts-wrapper") && to && to.querySelector && from.closest('[data-slot="chart"]')) {
        // The wrapper holds what the renderer drew (the svg, the tooltip,
        // its cursor and dots, the sizes it set): none of it is the
        // server's to replace. Take the new model, keep the rest.
        var old = from.querySelector(":scope > " + MODEL);
        var next = to.querySelector(":scope > " + MODEL);
        if (old && next && old.textContent !== next.textContent) {
          old.textContent = next.textContent;
          modelled.push(from);
        }
        return false;
      }
      return before ? before.apply(this, arguments) : undefined;
    };
  }
  chartCallbacks();
  document.addEventListener("DOMContentLoaded", chartCallbacks);

  // A panel the reader can see is told its model at once and the chart
  // morphs from its old values to the new; one out of view is told when it
  // comes into view, since the renderer redraws every frame of an animation
  // (a pick animates six charts, and the minute's poll as many again) and a
  // chart nobody sees is not worth that. A newer model replaces the one a
  // panel waits with.
  var waiting = typeof WeakMap === "function" ? new WeakMap() : null;
  var seer = null;

  function inView(el) {
    var r = el.getBoundingClientRect();
    return r.bottom > 0 && r.right > 0 && r.top < window.innerHeight && r.left < window.innerWidth && r.width > 0;
  }

  function tell(panel, model) {
    var chart = window.templ && window.templ.chart;
    if (chart && panel.isConnected) chart.update(panel, model);
  }

  function modelsApplied() {
    var panels = modelled;
    modelled = [];
    panels.forEach(function (panel) {
      var script = panel.querySelector(":scope > " + MODEL);
      if (!script || !panel.isConnected) return;
      var model;
      try {
        model = JSON.parse(script.textContent);
      } catch (err) {
        return; /* a model that does not parse leaves the chart as it was */
      }
      if (!waiting || !window.IntersectionObserver || inView(panel)) {
        if (waiting) waiting.delete(panel);
        tell(panel, model);
        return;
      }
      waiting.set(panel, model);
      if (!seer) {
        seer = new IntersectionObserver(function (entries) {
          entries.forEach(function (entry) {
            if (!entry.isIntersecting) return;
            var next = waiting.get(entry.target);
            seer.unobserve(entry.target);
            if (!next) return;
            waiting.delete(entry.target);
            tell(entry.target, next);
          });
        });
      }
      seer.observe(panel);
    });
  }
  document.addEventListener("htmx:oobAfterSwap", modelsApplied);

  // A chart is a picture: its svg is not a tab stop and not read (the
  // container is role=img with a name, views.chartView). The renderer
  // writes tabindex=0 back at each frame it syncs attributes, so each chart
  // container is watched.
  var watching = typeof WeakSet === "function" ? new WeakSet() : null;

  function quiet(root) {
    root.querySelectorAll("svg.recharts-surface").forEach(function (svg) {
      if (svg.getAttribute("tabindex") !== "-1") svg.setAttribute("tabindex", "-1");
      if (svg.getAttribute("aria-hidden") !== "true") svg.setAttribute("aria-hidden", "true");
    });
  }

  function watchCharts() {
    if (!watching || !window.MutationObserver) return;
    document.querySelectorAll('[data-slot="chart"]').forEach(function (box) {
      quiet(box);
      if (watching.has(box)) return;
      watching.add(box);
      new MutationObserver(function () {
        quiet(box);
      }).observe(box, { childList: true, subtree: true, attributes: true, attributeFilter: ["tabindex"] });
    });
  }
  ["DOMContentLoaded", "htmx:load", "htmx:afterSettle", "htmx:oobAfterSwap"].forEach(function (name) {
    document.addEventListener(name, watchCharts);
  });
  watchCharts();

  // A chart's readout is transient: a touch tap shows it and it would stay
  // up under a scroll or a press elsewhere. The renderer hides it on the
  // panel's own leave, so that is what is sent.
  function hideReadouts() {
    document.querySelectorAll(".recharts-tooltip-wrapper").forEach(function (tip) {
      if (tip.style.visibility !== "visible") return;
      var panel = tip.parentElement;
      if (!panel) return;
      // A tap focuses the chart, which puts it in the renderer's keyboard
      // mode, and a leave then keeps the readout up: let go of the focus
      // first.
      var active = document.activeElement;
      if (active && active !== document.body && panel.contains(active) && active.blur) active.blur();
      ["pointerleave", "mouseleave"].forEach(function (type) {
        panel.dispatchEvent(new MouseEvent(type, { bubbles: false }));
      });
    });
  }
  // The page scrolls inside the shell, not always the window: a scroll of
  // anything is heard in the capture phase.
  //
  // A finger that has begun to scroll the page is not scrubbing the chart
  // under it: the renderer's touchmove would show the readout again, so
  // for the rest of that gesture the chart is not told of it.
  var scrolling = false;
  document.addEventListener(
    "scroll",
    function () {
      scrolling = true;
      hideReadouts();
    },
    { capture: true, passive: true },
  );
  document.addEventListener(
    "touchstart",
    function () {
      scrolling = false;
    },
    { capture: true, passive: true },
  );
  document.addEventListener(
    "touchmove",
    function (e) {
      if (scrolling && e.target && e.target.closest && e.target.closest('[data-slot="chart"]')) e.stopPropagation();
    },
    { capture: true, passive: true },
  );
  document.addEventListener(
    "pointerdown",
    function (e) {
      if (e.target && e.target.closest && e.target.closest('[data-slot="chart"]')) return;
      hideReadouts();
    },
    { passive: true },
  );
})();
