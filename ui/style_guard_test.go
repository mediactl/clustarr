/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package ui_test

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The style guard (docs/design/style-guide.md §14): the views and the theme
// may not drift from the guide. A "ban" rule allows nothing outside
// ui/style_allowlist.txt; a "ratchet" rule allows exactly the count the
// allow-list records, so a new violation fails and a fixed one asks for the
// count to be lowered.

type styleRule struct {
	id, what string
	re       *regexp.Regexp
	// skip drops a match the rule's pattern cannot tell apart (a token
	// expression, an allowed value).
	skip func(match string) bool
}

var viewRules = []styleRule{
	{id: "V1", what: "arbitrary type size (use a named text style)", re: regexp.MustCompile(`\btext-\[[^\]]+\]`)},
	{id: "V2", what: "leading utility (leading comes from the text style)", re: regexp.MustCompile(`\bleading-(?:tight|snug|normal|relaxed|loose|\d+|\[[^\]]+\])`)},
	{id: "V3", what: "tracking utility (tracking comes from the text style)", re: regexp.MustCompile(`\btracking-[\w\[\].-]+`)},
	{id: "V4", what: "font weight outside the ramp", re: regexp.MustCompile(`\bfont-(?:thin|extralight|light|extrabold|black)\b`)},
	{id: "V5", what: "Tailwind size step for content type (use a named text style)", re: regexp.MustCompile(`\btext-(?:lg|xl|2xl|3xl|4xl|5xl|6xl)\b`)},
	{id: "V6", what: "raw palette colour (use a role)", re: regexp.MustCompile(`\b(?:bg|text|border|ring|fill|stroke|outline|from|to|via|divide|decoration|shadow)-(?:red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose|slate|gray|zinc|neutral|stone)-\d{2,3}`)},
	{id: "V7", what: "white or black alpha (use a role)", re: regexp.MustCompile(`\b(?:bg|text|border|ring|outline)-(?:white|black)(?:/\d+)?\b`)},
	{
		id: "V8", what: "arbitrary dimension (use a token)", re: regexp.MustCompile(`\b(?:h|w|size|min-h|min-w|max-h|max-w)-\[[^\]]+\]`),
		skip: func(m string) bool { return strings.Contains(m, "[var(--") || strings.Contains(m, "[calc(var(--") },
	},
	{id: "V11", what: "radius outside the scale", re: regexp.MustCompile(`\brounded-\[[^\]]+\]|(?:^|[\s"` + "`" + `])rounded(?:[\s"` + "`" + `])`)},
	{id: "V15", what: "glyph size outside the set", re: regexp.MustCompile(`\bsize-\[[^\]]+\]`)},
	{id: "V16", what: "ad-hoc shadow or blur (use elevation and materials)", re: regexp.MustCompile(`\bshadow-(?:sm|md|lg|xl|2xl|inner|black(?:/\d+)?)\b|\bbackdrop-(?:blur|saturate|brightness)`)},
	{id: "V17", what: "uppercase", re: regexp.MustCompile(`\buppercase\b`)},
}

var (
	// 0 is a square corner: the foot of the phone's bottom sheet, which
	// meets the screen's edges (style guide §4.5.4, Frame).
	radiusAtom = `(?:9999px|50%|inherit|0|var\(--(?:radius-[a-z0-9]+|r-[a-z]+|field-r|menu-r|menu-item-r)\))`
	// A radius is one step of the scale, or up to four (a joined group's
	// end caps, a sheet's top corners).
	radiusOK   = regexp.MustCompile(`^` + radiusAtom + `(?:\s+` + radiusAtom + `){0,3}$`)
	fontSizeOK = regexp.MustCompile(`^(?:var\(--(?:fs|text|ctl-fs)-[a-z0-9-]+\)|var\(--text-display\)|inherit|1em|100%)$`)
	leadingOK  = regexp.MustCompile(`^(?:var\(--lh-[a-z0-9-]+\)|1|normal|inherit)$`)
	trackingOK = regexp.MustCompile(`^(?:var\(--(?:tracking|ls-[a-z0-9-]+)(?:,\s*[0-9.]+em)?\)|0|normal)$`)
	weightOK   = regexp.MustCompile(`^(?:400|500|600|700|inherit|100 900)$`)
)

// cssRules check one declaration's value.
var cssRules = []struct {
	id, what, prop string
	ok             *regexp.Regexp
}{
	{"C1", "font size not from a token", "font-size", fontSizeOK},
	{"C2", "font weight outside the ramp", "font-weight", weightOK},
	{"C3", "line height not from a token", "line-height", leadingOK},
	{"C4", "letter spacing not from a token", "letter-spacing", trackingOK},
	{"C5", "radius not from the scale", "border-radius", radiusOK},
}

func TestTheUIKeepsToItsStyleGuide(t *testing.T) {
	allowed := readStyleAllowList(t)
	counts := map[string]int{} // "rule path" -> matches
	examples := map[string][]string{}
	note := func(key, ex string) {
		counts[key]++
		if len(examples[key]) < 3 {
			examples[key] = append(examples[key], ex)
		}
	}

	views, err := filepath.Glob("views/*")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range views {
		if !(strings.HasSuffix(path, ".templ") || strings.HasSuffix(path, ".go")) ||
			strings.HasSuffix(path, "_templ.go") || strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range viewRules {
			for _, m := range r.re.FindAllString(string(src), -1) {
				if r.skip != nil && r.skip(m) {
					continue
				}
				note(r.id+" "+path, strings.TrimSpace(m))
			}
		}
	}

	decl := regexp.MustCompile(`(?m)^\s*([a-z-]+)\s*:\s*([^;{}]+);`)
	for _, path := range []string{"assets/css/input.css", "assets/css/primitives.css", "assets/css/modal.css"} {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range decl.FindAllStringSubmatch(string(src), -1) {
			for _, r := range cssRules {
				if m[1] != r.prop {
					continue
				}
				v := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(m[2]), "!important"))
				if !r.ok.MatchString(v) {
					note(r.id+" "+path, m[1]+": "+v)
				}
			}
		}
	}

	keys := map[string]bool{}
	for k := range counts {
		keys[k] = true
	}
	for k := range allowed {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		got, want := counts[k], allowed[k]
		switch {
		case got > want:
			t.Errorf("%s: %d (allowed %d) -- %s; e.g. %s", k, got, want, ruleWhat(k), strings.Join(examples[k], " | "))
		case got < want:
			t.Errorf("%s: %d, below the allowed %d: lower its count in ui/style_allowlist.txt (a ratchet only goes down)", k, got, want)
		}
	}
}

func ruleWhat(key string) string {
	id, _, _ := strings.Cut(key, " ")
	for _, r := range viewRules {
		if r.id == id {
			return r.what
		}
	}
	for _, r := range cssRules {
		if r.id == id {
			return r.what
		}
	}
	return ""
}

// readStyleAllowList reads ui/style_allowlist.txt: "RULE path count  # why".
func readStyleAllowList(t *testing.T) map[string]int {
	t.Helper()
	f, err := os.Open("style_allowlist.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string]int{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 3 {
			t.Fatalf("style_allowlist.txt: %q is not RULE path count", sc.Text())
		}
		n, err := strconv.Atoi(fields[2])
		if err != nil {
			t.Fatalf("style_allowlist.txt: %q: %v", sc.Text(), err)
		}
		out[fields[0]+" "+fields[1]] = n
	}
	if err := sc.Err(); err != nil {
		t.Fatal(fmt.Errorf("style_allowlist.txt: %w", err))
	}
	return out
}

// TestStyleHitRegionsAndTouchRules pins round 2's content-B1 (style guide
// §5.10): one hit-region list per kind, with the selectors the designer named
// on a line of their own, the glass pill's trailing corners that beat the
// button group's !important, the episode row's one touch target, the
// checkbox on the motion tokens and the sidebar that holds no room for the
// field before find.js moves it.
func TestStyleHitRegionsAndTouchRules(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("assets", "css", "input.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(raw)
	block := func(start string) string {
		i := strings.Index(css, start)
		if i < 0 {
			t.Fatalf("input.css has no %q", start)
		}
		j := strings.Index(css[i:], "{")
		return css[i : i+j]
	}
	standalone := block(":is(\n  .group\\/button,\n  [data-slot=\"button\"],")
	for _, sel := range []string{
		`[data-slot="button"]`, `[data-slot="toggle"]`, `[data-select-toggle]`, `[data-action]`, `[data-inspector-toggle]`,
		`[data-slot="dialog-trigger"]`, `[data-slot="popover-trigger"]`, `[data-slot="dropdown-menu-trigger"]`,
		`[data-clamp-more]`, `[data-see-all]`, `[data-hero-marks] > [data-provider-link]`,
	} {
		if !strings.Contains(standalone, "\n  "+sel) {
			t.Errorf("the standalone hit-region list (both axes) lacks %s on a line of its own", sel)
		}
	}
	sideBySide := block(":is(\n  [data-slot=\"tabs-trigger\"],")
	for _, sel := range []string{
		`[data-slot="tabs-trigger"]`, `[data-slot="toggle-group-item"]`, `[data-toptabs] a`, `[data-slot="menubar-trigger"]`,
		`details > summary`, `[data-series-link]`, `[data-artist-link]`, `[data-parent-link]`,
	} {
		if !strings.Contains(sideBySide, sel) {
			t.Errorf("the side-by-side hit-region list (vertical only) lacks %s", sel)
		}
	}
	for _, want := range []string{
		":not(.absolute, .fixed, .sticky, [data-card-link]) {\n  position: relative;",
		// the pill's last segment is a button, never :last-child (the popup follows it)
		".glass-pill > button:is([data-slot$=\"-trigger\"], [data-slot=\"toggle\"]):last-of-type {\n    border-start-end-radius: 9999px !important;",
		"tr[data-episode] [data-episode-title]::after {\n    content: \"\";\n    position: absolute;\n    inset: 0;",
		"[data-selecting] tr[data-episode] [data-episode-title]::after {\n    pointer-events: none;",
		"[data-header-find-home] > #header-find {\n    display: none;",
		"transition: box-shadow var(--dur-2) var(--ease-out);",
		"--tabbar-inset: 16px;",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("input.css lacks %q", want)
		}
	}
	if strings.Contains(css, "left: 1rem;\n    right: 1rem;\n    bottom: max(var(--tabbar-bottom)") {
		t.Error("the search row's insets must read --tabbar-inset, as the tab bar's do")
	}
	views, err := os.ReadFile(filepath.Join("views", "series.templ"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(views), `"Open episode `) {
		t.Error("an episode row's chevron is a drawing; the title's link opens the episode")
	}
}

// TestStyleNothingClipsAHitRegion pins round 2's overlay-B4 (style guide §5.10,
// §5.2, §4.5.3): the controls the touch census found under 44 join the
// standalone list; a scrolling segmented list, a grouped list and a settings
// section no longer clip their controls' regions; a link that clips its own
// text carries its region as padding; a row's Remove is never 28 on touch;
// and the selection bar is 44 circles with no scroller, the phone's "…" in
// place of the icon row under 30rem.
func TestStyleNothingClipsAHitRegion(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("assets", "css", "input.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(raw)
	i := strings.Index(css, ":is(\n  .group\\/button,\n  [data-slot=\"button\"],")
	if i < 0 {
		t.Fatal("input.css has no standalone hit-region list")
	}
	standalone := css[i : i+strings.Index(css[i:], "{")]
	for _, sel := range []string{
		`[data-slot="collapsible-trigger"]`, `[data-picker-link]`, `[data-add-in-library]`, `[data-user] [data-slot="item-title"] > a`,
		`[data-links-more]`, `[data-select-all]`, `[data-select-row]`, `a[data-imageset-source]`,
	} {
		if !strings.Contains(standalone, "\n  "+sel) {
			t.Errorf("the standalone hit-region list (both axes) lacks %s on a line of its own", sel)
		}
	}
	// the vertical-only list (b) carries the links in a line of text.
	if j := strings.Index(css, ":is(\n  [data-slot=\"tabs-trigger\"],"); j < 0 {
		t.Fatal("input.css has no side-by-side hit-region list")
	} else {
		sideBySide := css[j : j+strings.Index(css[j:], ")::before")]
		for _, sel := range []string{`a[data-season-link]`, `a[data-author-link]`, `a[data-comic-link]`, `a[data-brand]`} {
			if !strings.Contains(sideBySide, "\n  "+sel) {
				t.Errorf("the side-by-side hit-region list (vertical only) lacks %s on a line of its own", sel)
			}
		}
	}
	for _, want := range []string{
		// a segmented list pads to the minimum and paints its content box
		"--seg-hit-pad: max(0px, (var(--hit-min) - var(--seg-h)) / 2);\n  height: calc(var(--seg-h) + 2 * var(--seg-hit-pad));\n  padding: var(--seg-hit-pad) 0;\n  background-clip: content-box;",
		"margin-block: calc(-1 * var(--seg-hit-pad));",
		// a native select's region is a transparent border
		"border: var(--seg-hit-pad) solid transparent;",
		// a link with an ellipsis carries its region as padding
		"--hit-pad: max(0px, (var(--hit-min) - 1lh) / 2);\n  position: relative;\n  padding-block: var(--hit-pad);",
		"[data-picker-link] {\n  overflow: visible;",
		"[data-settings-form] > [data-slot=\"card\"] {\n  overflow: visible;",
		"[data-user] [data-slot=\"item-title\"] {\n  overflow-x: clip;\n  overflow-y: visible;",
		"[data-slot=\"item-group\"][data-grouped] {\n  gap: 0;\n  overflow: visible;",
		// no mini control stands alone on touch
		"@media not ((pointer: fine) and (width >= 64rem)) {\n  [data-remove-row]:is([data-slot=\"button\"], .group\\/button) {\n    height: var(--ctl-h-sm);",
		// the selection bar: 44 circles, the "…" under 30rem, the icon row from it
		"[data-bulk-bar] :is([data-slot=\"button\"], .group\\/button) {\n  height: var(--hit-touch);\n  min-width: var(--hit-touch);",
		"@media (width < 30rem) {\n  [data-bulk-bar] {\n    width: calc(100% - 2rem);",
		"[data-bulk-bar] [data-bulk-wide] {\n    display: none;",
		"@media (width >= 30rem) {\n  [data-bulk-bar] [data-bulk-compact] {\n    display: none;",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("input.css lacks %q", want)
		}
	}
	views, err := os.ReadFile(filepath.Join("views", "library.templ"))
	if err != nil {
		t.Fatal(err)
	}
	v := string(views)
	at := strings.Index(v, "templ bulkBar(")
	if at < 0 {
		t.Fatal("library.templ has no bulkBar")
	}
	bar := v[at : at+strings.Index(v[at:], "\n}\n")]
	if strings.Contains(bar, "overflow-x-auto") {
		t.Error("the selection bar never scrolls (R1-grids-video-2)")
	}
	if !strings.Contains(bar, "@dropdownmenu.DropdownMenu(") {
		t.Error("the phone's selection bar menu is the vendored dropdown menu")
	}
}

// A duration is a token (style guide §12; R3-lens-motion-2): no literal ms
// or s in a transition or an animation outside the reduced-motion guard
// (which pins 1ms with !important), a spinner's own turn and the navigation
// bar's 8 s creep (a progress guess, not a transition between states).
func TestStyleMotionUsesTheDurationTokens(t *testing.T) {
	decl := regexp.MustCompile(`(?s)(?:^|[\s;{])(transition|transition-duration|transition-delay|animation|animation-duration|animation-delay)\s*:\s*([^;{}]+);`)
	lit := regexp.MustCompile(`(?:^|[\s,(])(?:\d+\.?\d*|\.\d+)m?s\b`)
	for _, path := range []string{"assets/css/input.css", "assets/css/primitives.css", "assets/css/modal.css"} {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range decl.FindAllStringSubmatch(string(src), -1) {
			v := strings.TrimSpace(m[2])
			if strings.HasSuffix(v, "!important") {
				continue
			}
			// var(--x, 1s) fallbacks and the zero delay are not literals.
			flat := regexp.MustCompile(`var\([^)]*\)`).ReplaceAllString(v, "")
			for _, l := range lit.FindAllString(flat, -1) {
				if strings.TrimSpace(l) == "0s" || strings.Contains(flat, "avail-spin") || strings.Contains(flat, "cubic-bezier(0.1, 0.7, 0.1, 1)") {
					continue
				}
				t.Errorf("%s: %s: %s -- a literal duration; use var(--dur-1..4) (style guide §12)", path, m[1], strings.Join(strings.Fields(v), " "))
				break
			}
		}
	}
}

// Escape leaves Select mode with library.js's test for an open overlay (the
// open dialog or sheet, a menu, a listbox), never a bare [role=dialog]:not([hidden]),
// which the always-present sidebar sheet matches (R3-item-video-10,
// R3-settings-9); and a sidebar slid off-canvas leaves the focus order
// (R3-lens-input-1; style guide §13).
func TestStyleEscapeAndTheHiddenSidebar(t *testing.T) {
	for _, f := range []string{"rowselect.js", "listselect.js"} {
		src, err := os.ReadFile(filepath.Join("assets", "js", f))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), `[role="dialog"]:not([hidden])`) {
			t.Errorf("%s tests for an open overlay with a bare [role=dialog], which the sidebar sheet always matches", f)
		}
		if !strings.Contains(string(src), `[data-slot$="dialog-content"][data-open]`) {
			t.Errorf("%s: Escape's overlay test is not library.js's", f)
		}
	}
	css, err := os.ReadFile(filepath.Join("assets", "css", "input.css"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), `[data-slot="sidebar"][data-collapsible="offcanvas"] > [data-slot="sidebar-container"] {
  visibility: hidden;`) {
		t.Error("a collapsed sidebar is visibility: hidden once it has slid out (style guide §13)")
	}
}

// The tablet drawer's hold never reaches a history snapshot, and the drawer
// is still modal on a restored page (R4 hotfix, 2026-12-13): htmx saves the
// whole <body> before a row's navigation closes the drawer, so shell.js
// closes it at htmx:beforeHistorySave, and a restore replaces the sidebar,
// so its watch follows the new one. Without them Back from a drawer row
// left a page that was inert with nothing open, and a later drawer was not
// modal. The browser proves the behaviour (rounds/r4/hotfix/a4b.js); this
// holds the two hooks.
func TestShellDrawerHoldNeverSnapshotted(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("assets", "js", "shell.js"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	save := strings.Index(s, `"htmx:beforeHistorySave"`)
	if save < 0 || !strings.Contains(s[save:min(len(s), save+200)], "hideOverlay(true);\n    syncSidebar();") {
		t.Error("shell.js does not close a held drawer synchronously at htmx:beforeHistorySave")
	}
	restore := strings.Index(s, `addEventListener("htmx:historyRestore", function () {
    watchSidebar();`)
	if restore < 0 {
		t.Error("shell.js does not re-watch the sidebar a history restore put in the page")
	}
	if strings.Contains(s, "new MutationObserver(syncSidebar).observe(sb") {
		t.Error("shell.js watches only the sidebar of the first load")
	}
}
