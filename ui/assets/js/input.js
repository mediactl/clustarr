// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// The page's one script: every script of ui/assets in the order they run,
// built into assets/js/app.js by esbuild (ui/ui.go; `make assets`). The Shell
// loads that file alone, deferred (ui/views/layout.templ), and the binary
// holds no other script of these: a script changed here ships only once
// the bundle is built again (TestTheBundleIsBuiltFromItsSources).
//
// The order is part of what the scripts rely on. A new script is imported
// here, in its place.

// htmx and Idiomorph as globals, then htmx's extensions, which ask for them
// as they are run: sse, morph (idiomorph 0.8.0 dist/idiomorph-htmx.js) and
// preload, the ones <body hx-ext> names.
import "./globals.js";
import "./htmx-ext-sse.js";
import "./idiomorph-htmx.js";
import "./htmx-ext-preload.js";

// guide.js is before the pages' scripts as it was when it blocked the parse:
// it touches nothing until a guide is there.
import "./guide.js";

// The pages' own scripts. boost.js is first: it readies the links at htmx's
// first processing of <body>, at DOMContentLoaded. lens.js is before
// library.js: it takes a lens in flight out of the page before library.js
// keeps the page (both at htmx:beforeSwap). sheetdrag.js is right after
// modal.js (R6-overlay-B3): a phone sheet's drag closes it by the word
// modal.js answers for every dismissal. pullrefresh.js (2026-12-30) is
// after both: a pull never starts under a sheet, and it asks for the page
// through feedback.js's #page-refresh.
import "./boost.js";
import "./lens.js";
import "./jump.js";
import "./find.js";
import "./settings.js";
import "./library.js";
import "./navcache.js";
import "./art.js";
import "./portals.js";
import "./livetv.js";
import "./listselect.js";
import "./dashboard.js";
import "./confirm.js";
import "./shell.js";
import "./feedback.js";
import "./rowselect.js";
import "./rowmenu.js";
import "./actionbar.js";
import "./hubs.js";
import "./parallax.js";
import "./glass.js";
import "./modal.js";
import "./sheetdrag.js";
import "./pullrefresh.js";
import "./pwa.js";
