// The web app's service worker. ui/sw.go serves it under three constants:
// BUILD (this build's name), PRECACHE (the URLs fetched at install) and
// OFFLINE (the page for a navigation with no kept copy). What it answers
// and why is ui/sw.go's record; in short:
//
//   /static/*          the cache, filled at install; else the network
//   /art/*?v=          the cache; else the network, kept when immutable
//   a navigation       the network; a kept copy only when that fails
//   a page for htmx    a boosted link's: the kept copy first where the page
//                      may be shown old (KEPT_FIRST), marked so pwa.js asks
//                      for the fresh one; else the network, a kept copy only
//                      when that fails, from a cache of its own
//   anything else      not touched (other htmx requests, streams, writes;
//                      a write is only noted, so no page kept before it is
//                      answered first)
"use strict";

const STATIC = "static-" + BUILD;
const PAGES = "pages-" + BUILD;
const BODIES = "bodies-" + BUILD;
const ART = "art-v1";
const MAX_PAGES = 40;
const MAX_BODIES = 60;
const MAX_ART = 600;
const BUILD_HEADER = "Clustarr-Build";
const KEPT_AT = "X-Kept-At";
// A kept page body says so to pwa.js, which marks the document as kept.
const KEPT_HEADER = "Clustarr-Kept";
// One answered first, before the network was asked, says so instead (when it
// was kept): pwa.js shows it, asks for the page again and morphs the answer
// in (2026-12-31).
const STALE_HEADER = "Clustarr-Stale";
// On a kept page body: when the request that brought it was sent, and that a
// preload brought it.
const SENT_AT = "X-Sent-At";
const PRELOADED = "X-Preloaded";
// Where the worker notes the last write, kept past a restart of the worker.
const META = "meta-" + BUILD;
const WRITTEN = "/written";

// A preload's answer this young is the page, not an old copy of it: it was
// asked for by the press that shows it.
const PRELOAD_FRESH = 10 * 1000;
// A write is seen in the pages a moment after it is made (the ui's cache
// trails it by a watch event): a page asked for this soon after one may
// still be the old one.
const SETTLE = 5 * 1000;

// The pages that may be shown from the kept copy first, by path, and how old
// that copy may be. A path with a query is never one (a search, a filter, a
// tab or a page number), nor is any path not named here: its first paint is
// the network's. Why each:
//   a library tab    its live stream sends the manifest at once and corrects
//                    every card, the order and the count; a day.
//   an item's page,  its states and files move as it downloads; the fresh
//   a season's       page is morphed in; an hour.
//   Settings' lists  change when a person changes them, and a write here
//                    forgets them; a day. Not the account page (no-store).
//   the dashboard    its shell and tiles; an hour.
//   Activity is not one: a queue shown old, even for one request, is wrong
//   more often than it is quick (owner, 2026-12-31).
const HOUR = 60 * 60 * 1000;
const KEPT_FIRST = [
  [/^\/library\/(movies|tv|anime|music|books|comics|audiobooks)$/, 24 * HOUR],
  [/^\/library\/[^/]+\/(movie|series|episode|artist|album|author|book|audiobook|comic|issue)\/[^/]+$/, HOUR],
  [/^\/library\/[^/]+\/series\/[^/]+\/seasons\/[0-9]+$/, HOUR],
  [/^\/settings(\/(?!account$)[^/]+)?$/, 24 * HOUR],
  [/^\/dashboard$/, HOUR],
];

// Every file is fetched past the HTTP cache and kept only when this build
// answered it: during a roll another build's replica answers a digest's
// URL with its own bytes, which must never be kept under that URL. One
// such answer fails the install, and the browser tries again at its next
// check, so a worker never starts with half its files.
async function install() {
  const cache = await caches.open(STATIC);
  await Promise.all(
    PRECACHE.map(async (url) => {
      const res = await fetch(url, { cache: "no-store" });
      if (res.status !== 200 || res.redirected || res.headers.get(BUILD_HEADER) !== BUILD) {
        throw new Error("install: " + url + " was not answered by build " + BUILD);
      }
      await cache.put(url, res);
    }),
  );
  await self.skipWaiting();
}

// The caches of other builds go: their documents name static files this
// worker does not hold.
async function activate() {
  const keep = [STATIC, PAGES, BODIES, ART, META];
  for (const name of await caches.keys()) {
    if (!keep.includes(name)) await caches.delete(name);
  }
  if (self.registration.navigationPreload) await self.registration.navigationPreload.enable();
  await self.clients.claim();
}

self.addEventListener("install", (e) => e.waitUntil(install()));
self.addEventListener("activate", (e) => e.waitUntil(activate()));

self.addEventListener("fetch", (e) => {
  const req = e.request;
  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  if (req.method !== "GET") {
    // Never answered here: only noted. Signing in or out drops every kept
    // page; any other write ages them. A library grid's cards are read
    // by POST (library.js), which writes nothing.
    if (url.pathname.startsWith("/auth/")) e.waitUntil(forget());
    else if (req.method !== "HEAD" && !/^\/library\/[^/]+\/cards$/.test(url.pathname)) e.waitUntil(markWritten());
    return;
  }
  // The sign-in pages: whoever comes back from them may be somebody else.
  if (url.pathname.startsWith("/auth/")) {
    e.waitUntil(forget());
    return;
  }
  if (req.mode === "navigate") {
    e.respondWith(page(e, url));
    return;
  }
  // A request of htmx's (or of navcache.js, which asks as htmx does). The
  // one that brings a page -- its target the page body, and not a walk
  // through the history, which htmx answers itself -- is kept like a
  // document; every other is not touched.
  if (req.headers.has("HX-Request")) {
    if (req.headers.get("HX-Target") === "page-body" && !req.headers.has("HX-History-Restore-Request")) {
      e.respondWith(body(e, url));
    }
    return;
  }
  if (url.pathname.startsWith("/static/")) {
    e.respondWith(fromStatic(req, url));
    return;
  }
  if (url.pathname.startsWith("/art/") && url.searchParams.has("v")) {
    e.respondWith(fromArt(e, req));
  }
});

// A static file by the URL it was asked with. A bare path (a font from the
// stylesheet, a provider's logo) is this build's file whatever its digest;
// a digest this worker does not hold is an older page's, and the network's.
async function fromStatic(req, url) {
  const cache = await caches.open(STATIC);
  let hit = await cache.match(url.pathname + url.search, { ignoreVary: true });
  if (!hit && !url.search) hit = await cache.match(url.pathname, { ignoreSearch: true, ignoreVary: true });
  return hit || fetch(req);
}

// Artwork by its digest. The server says immutable only when ?v= names the
// bytes it sends, which is also what tells its answer from a login page.
let artPuts = 0;
async function fromArt(e, req) {
  const cache = await caches.open(ART);
  const hit = await cache.match(req.url, { ignoreVary: true });
  if (hit) return hit;
  const res = await fetch(req);
  if (res.status === 200 && res.type === "basic" && /\bimmutable\b/.test(res.headers.get("Cache-Control") || "")) {
    const copy = res.clone();
    e.waitUntil(
      cache.put(req.url, copy).then(() => {
        if (++artPuts % 25 === 0) return trim(cache, MAX_ART);
      }),
    );
  }
  return res;
}

// A navigation is the network's. Its document is kept as it goes by, and
// the kept one is the answer only when the ui cannot be reached: the
// request failed, or the ingress answered for a ui that is not there.
async function page(e, url) {
  let res;
  try {
    res = (await e.preloadResponse) || (await fetch(e.request));
  } catch (err) {
    return (await kept(url)) || (await offline()) || Response.error();
  }
  if (res.status >= 502 && res.status <= 504) {
    return (await kept(url)) || (await offline()) || res;
  }
  if (storable(res, url)) e.waitUntil(keep(url, res.clone()));
  return res;
}

// A page for htmx: the same URL as its document, the page body alone, so
// it is kept apart from the documents and answered only to this request.
// Most pages of a session arrive this way, and a session kept only the
// document it began with until these were (2026-12-02). The kept one
// carries every header of the answer (htmx reads HX-Push-Url and its kin
// from them) and when it was kept.
//
// A boosted link's (a tap; navcache.js and htmx's preload ask the same way)
// is answered from the kept copy first where keptFirst allows. A redraw of
// the page shown (#page-refresh, pwa.js's revalidation among them) is not
// boosted and always goes to the network.
async function body(e, url) {
  const headers = e.request.headers;
  if (headers.get("HX-Boosted") === "true") {
    const first = await keptFirst(url);
    if (first) return first;
  }
  const sent = Date.now();
  const mine = epoch;
  let res;
  try {
    res = await fetch(e.request);
  } catch (err) {
    // No copy: the request fails for htmx as it did here (pwa.js then asks
    // for the page as a document).
    return (await keptBody(url)) || Response.error();
  }
  if (res.status >= 502 && res.status <= 504) return (await keptBody(url)) || res;
  // No longer signed in, or not allowed: nothing kept is this reader's.
  if (signedOut(res)) {
    e.waitUntil(forget());
    return res;
  }
  const build = res.headers.get(BUILD_HEADER);
  if (build && build !== BUILD) e.waitUntil(forgetBodies());
  else if (storable(res, url)) e.waitUntil(keepBody(url, res.clone(), sent, headers.get("HX-Preloaded") === "true", mine));
  return res;
}

function signedOut(res) {
  if (res.status === 401 || res.status === 403) return true;
  if ((res.headers.get("HX-Redirect") || "").startsWith("/auth/")) return true;
  return !!res.redirected && new URL(res.url).pathname.startsWith("/auth/");
}

function maxAge(url) {
  if (url.search) return 0;
  const rule = KEPT_FIRST.find(([path]) => path.test(url.pathname));
  return rule ? rule[1] : 0;
}

// The kept copy as a first answer, or null: an eligible path, young enough,
// and asked for after the last write had settled.
async function keptFirst(url) {
  const max = maxAge(url);
  if (!max) return null;
  const res = await keptBody(url);
  if (!res) return null;
  const sent = Number(res.headers.get(SENT_AT));
  const age = Date.now() - sent;
  const written = await writtenAt();
  if (!sent || !(age < max) || (written && sent < written + SETTLE)) return null;
  const headers = new Headers(res.headers);
  const at = headers.get(KEPT_HEADER);
  const fresh = headers.has(PRELOADED) && age < PRELOAD_FRESH;
  headers.delete(KEPT_HEADER);
  headers.delete(SENT_AT);
  headers.delete(PRELOADED);
  if (!fresh) headers.set(STALE_HEADER, at);
  return new Response(await res.text(), { status: 200, headers });
}

// The last write seen, in memory and in META: the browser stops an idle
// worker, and the page the write staled is still kept.
let written = null;
async function writtenAt() {
  if (written === null) {
    const res = await (await caches.open(META)).match(WRITTEN);
    const at = res ? Number(await res.text()) : 0;
    written = Math.max(written || 0, at);
  }
  return written;
}
async function markWritten() {
  written = Date.now();
  await (await caches.open(META)).put(WRITTEN, new Response(String(written)));
}

// forget drops every kept page, documents and bodies: nothing kept for one
// sign-in is shown to another. forgetBodies drops the bodies alone. An
// answer still on its way when either runs is not kept (epoch).
let epoch = 0;
async function forget() {
  epoch++;
  await Promise.all([caches.delete(PAGES), caches.delete(BODIES)]);
}
async function forgetBodies() {
  epoch++;
  await caches.delete(BODIES);
}

async function keepBody(url, res, sent, preloaded, mine) {
  const headers = new Headers(res.headers);
  headers.delete("Vary");
  headers.set(KEPT_HEADER, new Date().toISOString());
  headers.set(SENT_AT, String(sent));
  if (preloaded) headers.set(PRELOADED, "1");
  const html = await res.text();
  if (!html.trim() || (isDocument(html) && !whole(html))) return;
  const cache = await caches.open(BODIES);
  if (mine !== epoch) return;
  await cache.put(url.pathname + url.search, new Response(html, { status: 200, headers }));
  await trim(cache, MAX_BODIES);
}

// A document is kept only whole. A ui that is stopping can answer 200 and
// nothing, or half a page, which kept would replace the good copy with a
// blank one at the very moment the copy is for (seen 2026-12-02).
function isDocument(html) {
  return /^\s*<!doctype html/i.test(html);
}
function whole(html) {
  return /<\/html>\s*$/i.test(html);
}

async function keptBody(url) {
  const cache = await caches.open(BODIES);
  return (await cache.match(url.pathname + url.search, { ignoreVary: true })) || null;
}

function storable(res, url) {
  return (
    res.status === 200 &&
    res.type === "basic" &&
    !res.redirected &&
    url.pathname !== OFFLINE &&
    res.headers.get(BUILD_HEADER) === BUILD &&
    (res.headers.get("Content-Type") || "").startsWith("text/html") &&
    !/\bno-store\b/.test(res.headers.get("Cache-Control") || "")
  );
}

// The document is kept whole under its path and query, with when. Vary is
// dropped: the cache holds one shape of a URL, the document.
async function keep(url, res) {
  const html = await res.text();
  if (!isDocument(html) || !whole(html)) return;
  const cache = await caches.open(PAGES);
  await cache.put(
    url.pathname + url.search,
    new Response(html, { status: 200, headers: { "Content-Type": "text/html; charset=utf-8", [KEPT_AT]: new Date().toISOString() } }),
  );
  await trim(cache, MAX_PAGES);
}

// A kept copy says so in its <html> (data-kept, when it was kept), which
// the page shows before its first paint (views.keptBanner, pwa.js). It is
// the document kept at this URL, or else the page htmx was answered there
// when that is a whole document: a sidebar row's page is, htmx taking its
// page body out of it, so a reload of a page reached that way finds it.
async function kept(url) {
  const key = url.pathname + url.search;
  let res = await (await caches.open(PAGES)).match(key, { ignoreVary: true });
  let at = res && res.headers.get(KEPT_AT);
  let html = res && (await res.text());
  if (!res) {
    res = await (await caches.open(BODIES)).match(key, { ignoreVary: true });
    if (!res) return null;
    at = res.headers.get(KEPT_HEADER);
    html = await res.text();
    if (!isDocument(html)) return null;
  }
  at = (at || "").replace(/[^0-9TZ:.-]/g, "");
  html = html.replace("<html", '<html data-kept="' + at + '"');
  return new Response(html, { status: 200, headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" } });
}

async function offline() {
  const cache = await caches.open(STATIC);
  return cache.match(OFFLINE, { ignoreVary: true });
}

// A cache lists its entries oldest first, and a put of a URL it holds
// moves that entry to the end: the oldest go.
async function trim(cache, max) {
  const keys = await cache.keys();
  for (let i = 0; i < keys.length - max; i++) await cache.delete(keys[i]);
}
