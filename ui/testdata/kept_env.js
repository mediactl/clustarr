// A document for the served pwa.js (ui/kept_morph_test.go): a kept page answered first, then the
// fresh answer to the request for it anew, with whatever stands in the way set by the test.
var listeners = [];
function on(type, fn, capture) { listeners.push({ type: type, fn: fn, capture: !!capture }); }
var attrs = { "data-build": "b1" };
var root = {
  getAttribute: function (n) { return n in attrs ? attrs[n] : null; },
  hasAttribute: function (n) { return n in attrs; },
  setAttribute: function (n, v) { attrs[n] = v; },
  removeAttribute: function (n) { delete attrs[n]; },
};
var layerOpen = false;
var fields = []; // the page body's form fields
var inPage = {}; // a node of the page
var pageBody = { querySelectorAll: function () { return fields; }, contains: function (n) { return n === inPage; } };
var refresh = { id: "page-refresh", classList: { contains: function () { return false; } } };
var document = {
  documentElement: root,
  activeElement: null,
  addEventListener: on,
  getElementById: function (id) { return { "page-body": pageBody, "page-refresh": refresh }[id] || null; },
  querySelector: function () { return layerOpen ? {} : null; },
};
var navigator = {};
var assigned = [];
var location = { href: "https://clustarr.test/", pathname: "/", search: "", assign: function (p) { assigned.push(p); } };
function URL(u) { this.pathname = u.replace(/^https?:\/\/[^\/]+/, "").split("?")[0]; }
function DOMParser() {}
DOMParser.prototype.parseFromString = function (s) {
  var m = /<div id="page-body">[\s\S]*<\/div>/.exec(s);
  return { getElementById: function () { return m && { outerHTML: m[0] }; } };
};
var asked = []; // the requests htmx.ajax made
function xhr(headers, status, url) {
  return { status: status || 200, responseURL: url || "", getResponseHeader: function (n) { return headers[n] || null; } };
}
var scrolled = null;
var window = {
  addEventListener: function () {},
  scrollX: 0, scrollY: 120,
  scrollTo: function (o) { scrolled = o.top; },
  htmx: {
    ajax: function (verb, path, spec) {
      asked.push({ path: path, swap: spec.swap, source: spec.source.id, xhr: xhr({ "Clustarr-Build": "b1" }) });
      dispatch("htmx:beforeSend", { xhr: asked[asked.length - 1].xhr });
    },
  },
};

// dispatch runs a document event as the browser does: the capturing listeners, then the others
// unless one of them stopped it.
function dispatch(type, detail, target) {
  var stopped = false;
  var e = {
    type: type, detail: detail, target: target || null,
    preventDefault: function () {}, stopPropagation: function () { stopped = true; },
  };
  listeners.filter(function (l) { return l.type === type && l.capture; }).forEach(function (l) { l.fn(e); });
  if (!stopped) listeners.filter(function (l) { return l.type === type && !l.capture; }).forEach(function (l) { l.fn(e); });
}

function body(text, id) {
  return '<html><div id="page-body"><input id="id-' + (id || "AAAAAAAAAAAAAAAAAAAAAAAAAA") + '">' + text + "</div></html>";
}
function detail(x, elt, text) {
  return { target: { id: "page-body" }, requestConfig: { verb: "get", elt: elt }, pathInfo: { requestPath: location.pathname }, xhr: x, shouldSwap: true, serverResponse: text };
}
// show answers a tap on path with the kept page and settles it.
function show(path) {
  location.pathname = path;
  var x = xhr({ "Clustarr-Build": "b1", "Clustarr-Stale": "2026-12-31T00:00:00.000Z" });
  dispatch("htmx:beforeSwap", detail(x, { id: "" }, body("kept")));
  dispatch("htmx:afterSettle", { target: { id: "page-body" }, xhr: x });
}
var swapped = null; // the fresh answer's swap detail
// answered gives the request made anew its answer.
function answered(text, headers, status, url) {
  var a = asked[asked.length - 1];
  if (headers || status || url) {
    var h = { "Clustarr-Build": "b1" };
    for (var k in headers || {}) h[k] = headers[k];
    var x = xhr(h, status, url);
    a.xhr.getResponseHeader = x.getResponseHeader;
    a.xhr.status = x.status;
    a.xhr.responseURL = x.responseURL;
  }
  swapped = detail(a.xhr, refresh, text);
  dispatch("htmx:beforeSwap", swapped);
}
