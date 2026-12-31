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
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// An interaction never restyles the document (style guide §14.2, C15 to C17;
// the owner, 2026-12-31: "Stop whole-document restyles on interaction"). Three
// shapes of rule did, each measured on a library grid of 8,800 nodes:
//
//   - a custom property set on the root by a mark that comes and goes at a
//     press: every element inherits a custom property, so both engines restyle
//     every node (45 ms in Chromium, 525 ms in WebKitGTK, at each sheet);
//   - a structural pseudo-class (:first-child, :last-child, :only-child and the
//     nth kind) in a compound that stands before a descendant combinator:
//     Chromium then restyles, under the sibling of a node that comes or goes,
//     every element the rule could style (30 ms for one node under #page-body);
//   - a structural pseudo-class tested on an element nothing has rejected
//     first, which is what Tailwind's space-y-N and a subject written
//     :is(a, b):last-child are: WebKit marks every last child in the document,
//     and restyles a marked element's whole subtree when a sibling is added
//     after it or removed (260-330 ms for the same node).
//
// The measurements are a browser's (docs/claude/ui.md, "Cheap restyles"); this
// holds the rules they rest on.
func TestAnInteractionNeverRestylesTheDocument(t *testing.T) {
	// The root marks that may set a custom property: page facts, written once
	// at a navigation (views.pageFacts), when the whole body is new anyway. A
	// mark an interaction toggles sets its property on the elements that read
	// it instead (the toasts' --foot-clear is the model).
	pageFacts := map[string]bool{"data-with-bottom-bar": true, "data-with-empty-nav-row": true}
	rootMark := regexp.MustCompile(`\[(data-[a-z-]+)`)
	customProperty := regexp.MustCompile(`(^|[;{\s])--[a-zA-Z_]`)

	own := []string{"assets/css/input.css", "assets/css/primitives.css", "assets/css/modal.css"}
	var found []string
	for _, path := range own {
		for _, rule := range sheetRules(readStatic(t, path)) {
			for _, selector := range rule.selectors {
				if structuralBeforeDescendant(selector) {
					found = append(found, path+": before a descendant: "+selector)
				}
				if structuralFirst(selector) {
					found = append(found, path+": tested first: "+selector)
				}

				if !bareRoot(selector) || !customProperty.MatchString(rule.declarations) {
					continue
				}
				for _, mark := range rootMark.FindAllStringSubmatch(selector, -1) {
					require.True(t, pageFacts[mark[1]],
						"%s: %q sets a custom property on the root under %s, which restyles every element when it changes; set it on the elements that read it", path, selector, mark[1])
				}
			}
		}
	}

	require.Empty(t, found, "a structural pseudo-class is written on the element the rule styles, named by a tag, a class or an attribute in the same compound outside :is(), or one child combinator above a keyed subject, or under a parent named by a class or an attribute of its own; a rule carries it down in a private custom property")

	// The built sheet carries Tailwind's and the vendored components' rules
	// too: a utility that arrives with a new class is redrawn in input.css
	// ("Space between"), and one of a vendored component's is measured
	// before it is allowed here.
	var built []string
	rules := sheetRules(readStatic(t, "assets/css/app.css"))
	require.Greater(t, len(rules), 3000, "the built sheet's rules were read")
	for _, rule := range rules {
		for _, selector := range rule.selectors {
			if structuralBeforeDescendant(selector) || structuralFirst(selector) {
				built = append(built, selector)
			}
		}
	}
	sort.Strings(built)
	require.Equal(t, vendoredStructuralRules, built, "assets/css/app.css: the rules with a structural pseudo-class before a descendant combinator, or tested first")
}

// A grid's posters carry no backdrop (style guide §7.4; the owner,
// 2026-12-31: "Take blur off scrolling content"): the availability mark is on
// every poster, and a backdrop filter is one more pass for each while the grid
// scrolls.
func TestAPosterMarkHasNoBackdrop(t *testing.T) {
	seen := 0
	for _, rule := range sheetRules(readStatic(t, "assets/css/input.css")) {
		for _, selector := range rule.selectors {
			if !strings.Contains(selector, "[data-avail-mark") && !strings.Contains(selector, "[data-avail-bar") && !strings.Contains(selector, "[data-seg") {
				continue
			}
			seen++
			require.NotContains(t, rule.declarations, "backdrop-filter", selector)
		}
	}
	require.Greater(t, seen, 8, "the availability rules were read")
	require.Contains(t, readStatic(t, "assets/css/input.css"), "  border-radius: 9999px;\n  background: var(--platter-solid);\n  box-shadow: 0 0 0 0.5px rgba(255, 255, 255, 0.22);\n}\n[data-avail-mark] svg {")
}

// vendoredStructuralRules are the built sheet's rules of either shape that are
// not ours to rewrite, sorted. The three are the vendored select item's
// `*:[span]:last:*` classes: they test :last-child on every span, so a span
// that is the last child of a large element's parent restyles that element
// when it goes (measured, 300 ms in WebKitGTK); nothing in the ui adds one
// there.
var vendoredStructuralRules = []string{
	`:is(.\*\:\[span\]\:last\:flex>*):is(span):last-child`,
	`:is(.\*\:\[span\]\:last\:gap-2>*):is(span):last-child`,
	`:is(.\*\:\[span\]\:last\:items-center>*):is(span):last-child`,
}

// The parser is told from the rules it reads: each must see the shapes the
// guard exists for, and pass the ones it allows.
func TestStructuralBeforeDescendantReadsSelectors(t *testing.T) {
	for selector, want := range map[string]bool{
		`.glass-pill > :last-child :is([data-slot$="-trigger"], [data-slot="toggle"])`: true,
		`.glass-pill>:first-child [data-slot=toggle]`:                                  true,
		`[data-slot="button-group"] > :first-child:not(:only-child) .group\/button`:    true,
		`.a :is(.b:nth-child(2n+1) .c)`:                                                true,
		`.a:not(:last-child) > .b .c`:                                                  true,
		`.glass-pill > :last-child`:                                                    false,
		`.glass-pill > :last-child > .group\/button`:                                   false,
		`[data-row-lines] > [data-row-line]:not(:last-child)`:                          false,
		`.a .b:first-child`:                                                            false,
		`.a .b:nth-child(2n + 1)::before`:                                              false,
		`.a:has(> :last-child) .b`:                                                     false,
		`.\[\&\>\*\:first-child\]\:mt-0 .b`:                                            false,
	} {
		require.Equal(t, want, structuralBeforeDescendant(selector), selector)
	}

	for selector, want := range map[string]bool{
		`:where(.space-y-1 > :not(:last-child))`:                                 true,
		`[data-slot="table"] :is(th, td):last-child`:                             true,
		`[data-slot="button-group"] > :is([data-slot="button"], .b):last-child`:  true,
		`:is(.\*\:\[span\]\:last\:flex > *):is(span):last-child`:                 true,
		`:is([data-slot="a"], [data-slot$="-item"] > :is(svg, img):first-child)`: true,
		`.space-y-1 > :not(:last-child)`:                                         false,
		`[data-slot="table"] th:last-child`:                                      false,
		`[data-episode-meta] > :where(:not(:first-child))::before`:               false,
		`:is([data-slot="a"], [data-slot$="-item"] > svg:first-child)`:           false,
		`.last\:border-0:last-child`:                                             false,
		`.a > :last-child > .b`:                                                  false,
	} {
		require.Equal(t, want, structuralFirst(selector), selector)
	}

	rules := sheetRules(`/* a { b: c } */ @media (width < 48rem) { html[data-x] .a, .b { --y: 1; .c & { color: red } &:first-child .d { top: 0 } } } @keyframes k { from { top: 0 } } .e { background: url("a;b{") }`)
	var selectors []string
	for _, rule := range rules {
		selectors = append(selectors, strings.Join(rule.selectors, " | "))
	}
	require.Equal(t, []string{
		"html[data-x] .a | .b",
		".c html[data-x] .a | .c .b",
		"html[data-x] .a:first-child .d | .b:first-child .d",
		".e",
	}, selectors)
	require.Contains(t, rules[0].declarations, "--y: 1")
	require.NotContains(t, rules[0].declarations, "color")
}

type sheetRule struct {
	// selectors are the rule's complex selectors, nesting resolved.
	selectors []string
	// declarations are the rule's own, without its nested rules'.
	declarations string
}

var sheetComment = regexp.MustCompile(`(?s)/\*.*?\*/`)

// sheetRules reads a stylesheet's style rules, through its conditional group
// rules and its nesting.
func sheetRules(css string) []sheetRule {
	var rules []sheetRule
	var walk func(block string, parents []string) string
	walk = func(block string, parents []string) string {
		var declarations strings.Builder
		for i := 0; i < len(block); {
			end := cssScan(block, i, ";{")
			if end >= len(block) || block[end] == ';' {
				declarations.WriteString(block[i:min(end+1, len(block))])
				i = end + 1
				continue
			}
			prelude := strings.TrimSpace(block[i:end])
			closing := cssScan(block, end+1, "}")
			inner := block[end+1 : min(closing, len(block))]
			i = closing + 1
			switch {
			case strings.HasPrefix(prelude, "@keyframes"), strings.HasPrefix(prelude, "@-webkit-keyframes"),
				strings.HasPrefix(prelude, "@font-face"), strings.HasPrefix(prelude, "@property"),
				strings.HasPrefix(prelude, "@counter-style"), strings.HasPrefix(prelude, "@page"):
			case strings.HasPrefix(prelude, "@"):
				declarations.WriteString(walk(inner, parents))
			default:
				at := len(rules)
				rules = append(rules, sheetRule{selectors: nestSelectors(splitSelectors(prelude), parents)})
				rules[at].declarations = walk(inner, rules[at].selectors)
			}
		}
		return declarations.String()
	}
	walk(sheetComment.ReplaceAllString(css, ""), nil)
	return rules
}

// cssScan returns the index of the first of stops at or after from that is
// outside a string, a bracket pair and, for a closing brace, a nested block.
func cssScan(s string, from int, stops string) int {
	depth, braces := 0, 0
	for i := from; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case c == '"' || c == '\'':
			for i++; i < len(s) && s[i] != c; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case c == '(' || c == '[':
			depth++
		case c == ')' || c == ']':
			depth--
		case stops == "}" && c == '{':
			braces++
		case stops == "}" && c == '}' && braces > 0:
			braces--
		case depth <= 0 && strings.IndexByte(stops, c) >= 0:
			return i
		}
	}
	return len(s)
}

// splitSelectors splits a selector list at its top-level commas.
func splitSelectors(list string) []string {
	var out []string
	for i := 0; i <= len(list); {
		end := cssScan(list, i, ",")
		if s := strings.TrimSpace(list[i:end]); s != "" {
			out = append(out, s)
		}
		i = end + 1
	}
	return out
}

// nestSelectors resolves a nested rule's selectors against its parent's.
func nestSelectors(selectors, parents []string) []string {
	if len(parents) == 0 {
		return selectors
	}
	var out []string
	for _, selector := range selectors {
		for _, parent := range parents {
			if strings.Contains(selector, "&") {
				out = append(out, strings.ReplaceAll(selector, "&", parent))
			} else {
				out = append(out, parent+" "+selector)
			}
		}
	}
	return out
}

var (
	structuralPseudo = regexp.MustCompile(`:(first-child|last-child|only-child|first-of-type|last-of-type|only-of-type|nth-child\(|nth-last-child\(|nth-of-type\(|nth-last-of-type\()`)
	hasArgument      = regexp.MustCompile(`:has\(`)
	logicalArgument  = regexp.MustCompile(`:(is|where|not|matches|-webkit-any)\(`)
	// cssEscape is an escaped character: a Tailwind class name spells its
	// variant, pseudo-classes and all, behind backslashes.
	cssEscape = regexp.MustCompile(`\\.`)
)

// structuralBeforeDescendant reports whether a complex selector tests a
// structural pseudo-class in a compound that a descendant combinator follows,
// at the top level or inside :is(), :where() or :not().
func structuralBeforeDescendant(selector string) bool {
	selector = dropArguments(selector, hasArgument)
	compounds, combinators := splitCompounds(selector)
	descendantAfter := make([]bool, len(compounds))
	for i, combinator := range combinators {
		descendantAfter[i] = combinator == ' '
	}

	later := false
	for i, compound := range slices.Backward(compounds) {
		later = later || descendantAfter[i]
		if later && structuralPseudo.MatchString(cssEscape.ReplaceAllString(compound, "_")) {
			return true
		}
		for _, list := range arguments(compound, logicalArgument) {
			if slices.ContainsFunc(splitSelectors(list), structuralBeforeDescendant) {
				return true
			}
		}
	}
	return false
}

// cssScanPair returns the index of the bracket that closes the one at open.
func cssScanPair(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			i++
		case '"', '\'':
			for i++; i < len(s) && s[i] != c; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case '(', '[':
			depth++
		case ')', ']':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return len(s) - 1
}

// arguments returns the argument of each functional pseudo-class opening
// matches in a compound.
func arguments(compound string, opening *regexp.Regexp) []string {
	var out []string
	for _, at := range opening.FindAllStringIndex(compound, -1) {
		if at[0] > 0 && compound[at[0]-1] == '\\' {
			continue
		}
		closing := cssScanPair(compound, at[1]-1)
		out = append(out, compound[at[1]:closing])
	}
	return out
}

// dropArguments empties the argument of each functional pseudo-class opening
// matches.
func dropArguments(selector string, opening *regexp.Regexp) string {
	for {
		at := opening.FindStringIndex(selector)
		if at == nil || (at[0] > 0 && selector[at[0]-1] == '\\') {
			return selector
		}
		closing := cssScanPair(selector, at[1]-1)
		selector = selector[:at[0]] + selector[min(closing+1, len(selector)):]
	}
}

// bareRoot reports whether a selector is the root element alone.
func bareRoot(selector string) bool {
	if !strings.HasPrefix(selector, "html") && !strings.HasPrefix(selector, ":root") {
		return false
	}
	for i := 0; i < len(selector); i++ {
		switch c := selector[i]; c {
		case '(', '[':
			i = cssScanPair(selector, i)
		case ' ', '>', '+', '~':
			return false
		}
	}
	return true
}

var (
	parenthesised   = regexp.MustCompile(`\([^()]*\)`)
	pseudoElement   = regexp.MustCompile(`::[a-zA-Z-]+`)
	ownKey          = regexp.MustCompile(`^[a-zA-Z]|[.#][a-zA-Z_-]|\[`)
	ancestorKey     = regexp.MustCompile(`[.#][a-zA-Z_-]|\[([a-zA-Z-]+)`)
	everywhereNames = map[string]bool{"data-slot": true}
	groupArgument   = regexp.MustCompile(`:(is|where|matches|-webkit-any)\(`)
)

// structuralFirst reports whether a selector tests a structural pseudo-class
// on an element that nothing has rejected first: its subject compound holds
// one, names no tag, class, id or attribute of its own outside a functional
// pseudo-class, and no ancestor compound names a class, an id or an attribute
// other than the one every component carries.
func structuralFirst(selector string) bool {
	return structuralFirstAt(cssEscape.ReplaceAllString(dropArguments(selector, hasArgument), "_"), true)
}

func structuralFirstAt(selector string, top bool) bool {
	compounds, combinators := splitCompounds(selector)
	if len(compounds) == 0 {
		return false
	}
	subject := pseudoElement.ReplaceAllString(compounds[len(compounds)-1], "")
	if !structuralPseudo.MatchString(subject) || ownKey.MatchString(bare(subject)) {
		return false
	}
	// The engine's ancestor filter rejects a whole selector, never one inside
	// :is() or :where().
	for i, compound := range compounds[:len(compounds)-1] {
		if !top || (combinators[i] != ' ' && combinators[i] != '>') {
			continue
		}
		for _, key := range ancestorKey.FindAllStringSubmatch(bare(compound), -1) {
			if key[1] == "" || !everywhereNames[key[1]] {
				return false
			}
		}
	}
	if structuralPseudo.MatchString(dropArguments(subject, groupArgument)) {
		return true
	}
	for _, list := range arguments(subject, groupArgument) {
		for _, inner := range splitSelectors(list) {
			if structuralFirstAt(inner, false) {
				return true
			}
		}
	}
	return false
}

// bare is a compound without its functional pseudo-classes' arguments.
func bare(compound string) string {
	for {
		next := parenthesised.ReplaceAllString(compound, "")
		if next == compound {
			return compound
		}
		compound = next
	}
}

// splitCompounds splits a complex selector into its compounds and the
// combinators between them (a space for the descendant combinator).
func splitCompounds(selector string) (compounds []string, combinators []byte) {
	start := 0
	flush := func(end int) bool {
		if c := strings.TrimSpace(selector[start:end]); c != "" {
			compounds = append(compounds, c)
			return true
		}
		return false
	}
	for i := 0; i < len(selector); i++ {
		switch selector[i] {
		case '\\':
			i++
		case '(', '[':
			i = cssScanPair(selector, i)
		case ' ', '>', '+', '~':
			flushed := flush(i)
			combinator := byte(' ')
			for ; i < len(selector) && strings.IndexByte(" >+~", selector[i]) >= 0; i++ {
				if selector[i] != ' ' {
					combinator = selector[i]
				}
			}
			if flushed && i < len(selector) {
				combinators = append(combinators, combinator)
			}
			start = i
			i--
		}
	}
	flush(len(selector))
	return compounds, combinators
}
