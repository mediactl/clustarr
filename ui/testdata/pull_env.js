// A page for ui/assets/js/pullrefresh.js to run in (ui/pull_passive_test.go): enough of a document to
// start a touch on the page body at its top, with every listener the script adds recorded.
var listeners = [];
var prevented = 0;
var store = {};
var overscroll = true;
function record(on, type, fn, opts) {
  listeners.push({ on: on, type: type, fn: fn, passive: !!(opts && opts.passive) });
}
function forget(on, type, fn) {
  listeners = listeners.filter(function (l) {
    return !(l.on === on && l.type === type && l.fn === fn);
  });
}
function target(on) {
  return {
    addEventListener: function (type, fn, opts) { record(on, type, fn, opts); },
    removeEventListener: function (type, fn) { forget(on, type, fn); },
  };
}
var window = target("window");
window.scrollY = 0;
window.visualViewport = { offsetTop: 0, scale: 1 };
var CSS = { supports: function () { return overscroll; } };
window.CSS = CSS;
var localStorage = {
  getItem: function (k) { return Object.prototype.hasOwnProperty.call(store, k) ? store[k] : null; },
  setItem: function (k, v) { store[k] = String(v); },
};
var pageBody = { querySelector: function () { return null; } };
var touched = {
  parentElement: pageBody, scrollTop: 0, scrollWidth: 0, clientWidth: 0,
  closest: function (sel) { return sel === "#page-body" ? pageBody : null; },
};
var document = target("document");
document.documentElement = {
  scrollTop: 0,
  getAttribute: function (n) { return n === "data-build" ? "b1" : null; },
  hasAttribute: function () { return false; },
};
document.querySelector = function () { return null; };
document.getElementById = function (id) { return id === "page-body" ? pageBody : null; };
function matchMedia() { return { matches: true }; }
function setTimeout() { return 0; }
function clearTimeout() {}
var performance = { now: function () { return 0; } };

function fire(on, type, e) {
  listeners.filter(function (l) { return l.on === on && l.type === type; }).forEach(function (l) { l.fn(e); });
}
function touch(type, y) {
  var p = { identifier: 1, clientX: 100, clientY: y };
  fire("document", type, {
    type: type, target: touched, cancelable: true,
    touches: type === "touchend" ? [] : [p], changedTouches: [p],
    preventDefault: function () { prevented++; },
  });
}
// The passive flag of the touchmove listener a touch holds, or "none".
function moveMode() {
  var m = listeners.filter(function (l) { return l.type === "touchmove"; });
  if (!m.length) return "none";
  if (m.length > 1) return "two";
  return m[0].passive ? "passive" : "blocking";
}
