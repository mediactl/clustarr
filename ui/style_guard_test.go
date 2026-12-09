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
	// --sheet-foot-r is the phone's bottom sheet's foot, concentric with
	// the display (style guide §4.5.4, Frame).
	radiusAtom = `(?:9999px|50%|inherit|0|var\(--(?:radius-[a-z0-9]+|r-[a-z]+|field-r|menu-r|menu-item-r|sheet-foot-r)\))`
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
	for _, path := range []string{"static/input.css", "static/primitives.css", "static/modal.css"} {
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
