// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// htmx and Idiomorph as the globals a page's scripts and htmx's own
// extensions ask for (window.htmx, window.Idiomorph). In the bundle
// (input.js, ui/ui.go) a library is a module, and its top-level name is the
// module's alone, so the two are named here, from upstream's own module
// builds (htmx 2.0.4 dist/htmx.esm.js; idiomorph 0.8.0 dist/idiomorph.esm.js),
// before anything that uses them is run.
import htmx from "./htmx.esm.js";
import { Idiomorph } from "./idiomorph.esm.js";

window.htmx = htmx;
window.Idiomorph = Idiomorph;
