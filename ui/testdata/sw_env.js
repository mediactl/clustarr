// A worker's world for the served /sw.js (ui/sw_kept_test.go): a cache storage, a clock, a
// network the test sets, and fetch events fired by hand.
var now = 1000000000;
Date.now = function () { return now; };

function Headers(init) {
  var h = (this.map = {});
  if (init instanceof Headers) for (var k in init.map) h[k] = init.map[k];
  else if (init) for (var n in init) h[n.toLowerCase()] = String(init[n]);
}
Headers.prototype.get = function (n) { var v = this.map[n.toLowerCase()]; return v === undefined ? null : v; };
Headers.prototype.has = function (n) { return n.toLowerCase() in this.map; };
Headers.prototype.set = function (n, v) { this.map[n.toLowerCase()] = String(v); };
Headers.prototype.delete = function (n) { delete this.map[n.toLowerCase()]; };

function Response(body, init) {
  init = init || {};
  this.body = body === undefined ? "" : body;
  this.status = init.status || 200;
  this.headers = new Headers(init.headers);
  this.type = "basic";
  this.redirected = !!init.redirected;
  this.url = init.url || "";
}
Response.prototype.text = function () { return Promise.resolve(this.body); };
Response.prototype.clone = function () {
  return new Response(this.body, { status: this.status, headers: this.headers, redirected: this.redirected, url: this.url });
};
Response.error = function () { return new Response("", { status: 599 }); };

function URL(u) {
  var m = /^(https?:\/\/[^\/]+)([^?#]*)(\?[^#]*)?/.exec(u);
  this.origin = m[1];
  this.pathname = m[2] || "/";
  this.search = m[3] || "";
}

var store = new Map();
var caches = {
  open: function (name) {
    if (!store.has(name)) store.set(name, new Map());
    var c = store.get(name);
    return Promise.resolve({
      match: function (k) { var r = c.get(k); return Promise.resolve(r && r.clone()); },
      put: function (k, r) { c.delete(k); c.set(k, r.clone()); return Promise.resolve(); },
      delete: function (k) { return Promise.resolve(c.delete(k)); },
      keys: function () { return Promise.resolve(Array.from(c.keys())); },
    });
  },
  keys: function () { return Promise.resolve(Array.from(store.keys())); },
  delete: function (name) { return Promise.resolve(store.delete(name)); },
};

var handlers = {};
var self = {
  location: { origin: "https://clustarr.test" },
  registration: {},
  clients: {},
  addEventListener: function (type, fn) { handlers[type] = fn; },
  skipWaiting: function () {},
};

var asked = []; // the paths the worker asked the network for
var server = null; // (path) -> Response, or a throw when the ui cannot be reached
function fetch(req) {
  var u = new URL(req.url);
  asked.push(u.pathname + u.search);
  try { return Promise.resolve(server(u.pathname + u.search)); } catch (e) { return Promise.reject(e); }
}

var answer = null; // the last event's answer
// request fires a fetch event and leaves its answer, when the worker gave one, in answer.
function request(method, path, headers, mode) {
  asked = [];
  answer = null;
  handlers.fetch({
    request: { method: method, url: "https://clustarr.test" + path, headers: new Headers(headers), mode: mode || "cors" },
    preloadResponse: undefined,
    respondWith: function (p) {
      p.then(function (r) {
        return r.text().then(function (t) {
          answer = { status: r.status, body: t, stale: r.headers.has("Clustarr-Stale"), kept: r.headers.has("Clustarr-Kept") };
        });
      });
    },
    waitUntil: function () {},
  });
}
