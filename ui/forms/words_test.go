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

package forms_test

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui/forms"
)

// jargon is what no label, help or option a person reads may hold: a Go
// identifier, a section sign, CRD, ADR, design, an ISO date.
var jargon = regexp.MustCompile(`\b[a-z]+[A-Z]\w*|\b[A-Z][a-z]+[A-Z]\w*|§|\bCRD\b|\bADR\b|design|\d{4}-\d{2}-\d{2}`)

// brandNames are the proper nouns with a capital inside them the forms may
// say; nothing else with one is a label.
var brandNames = []string{
	"MusicBrainz", "ListenBrainz", "OpenLibrary", "AniList", "OpenSubtitles", "TRaSH", "IMDb", "TMDB", "TVDB", "iPhone",
	"MediUX", "MDBList", "StevenLu", "FlareSolverr", "ComicVine", "OMDb", "SubDL", "SubSource", "TheIntroDB",
	"BitTorrent", "FFmpeg", "QuickSync", "NVENC", "VobSub",
}

func jargonIn(s string) string {
	for _, b := range brandNames {
		s = strings.ReplaceAll(s, b, "")
	}
	return jargon.FindString(s)
}

// everyText is each label, help, footer, section title and option label of
// the New and the Edit form of every settings kind, as the real builder
// makes them, named by where it sits.
func everyText(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	var walk func(where string, c forms.Control)
	walk = func(where string, c forms.Control) {
		w := where + "/" + c.Name
		out[w+" label"] = c.Label
		out[w+" help"] = c.Help
		for _, o := range c.Options {
			out[w+" option "+o.Value] = o.Label
		}
		for _, r := range c.Rows {
			for _, rc := range r.Controls {
				walk(w, rc)
			}
		}
		for _, rc := range c.Template {
			walk(w, rc)
		}
	}
	for _, k := range forms.Kinds() {
		root := rootOf(t, k)
		for _, mode := range []forms.Mode{forms.ModeNew, forms.ModeEdit} {
			f := forms.Build(k, root, nil, nil, mode)
			where := k.Slug + " " + string(mode)
			out[where+" subtitle"] = k.Help
			for _, s := range f.Sections {
				out[where+" ["+s.Title+"] title"] = s.Title
				out[where+" ["+s.Title+"] help"] = s.Help
				out[where+" ["+s.Title+"] footer"] = s.Footer
				for _, c := range s.Controls {
					walk(where+" ["+s.Title+"]", c)
				}
			}
		}
	}
	return out
}

// TestNoFormTextIsJargon (round 2, settings-8, HIG Writing): no label, help
// or option label a person reads holds a Go identifier, a CRD, a design
// record's section sign or date; no brand of the *arr family is named.
func TestNoFormTextIsJargon(t *testing.T) {
	var lines []string
	for where, text := range everyText(t) {
		if text != "" && jargonIn(text) != "" {
			lines = append(lines, fmt.Sprintf("%s: %q (%s)", where, text, jargonIn(text)))
		}
		require.NotRegexp(t, `(?i)sonarr|radarr`, text, where)
	}
	sort.Strings(lines)
	require.Empty(t, lines, strings.Join(lines, "\n"))
}

// TestAnOptionIsNotItsIdentifier: a value with a capital inside it or a
// hyphen is shown by its words ("Prefer and Upgrade", "Anime (Series)"),
// and what is submitted is still the value.
func TestAnOptionIsNotItsIdentifier(t *testing.T) {
	identifier := regexp.MustCompile(`[a-z][A-Z]|-`)
	for where, text := range everyText(t) {
		i := strings.Index(where, " option ")
		if i < 0 {
			continue
		}
		value := where[i+len(" option "):]
		if identifier.MatchString(value) {
			require.NotEqual(t, value, text, where)
		}
	}

	k := kind(t, "qualityprofiles")
	f := forms.Build(k, rootOf(t, k), nil, nil, forms.ModeNew)
	set := control(t, section(t, f, "Profile"), "scoreSet")
	require.Contains(t, set.Options, forms.Option{Value: "default", Label: "Standard"})
	require.Contains(t, set.Options, forms.Option{Value: "anime-radarr", Label: "Anime (Movies)"})
	require.Contains(t, set.Options, forms.Option{Value: "anime-sonarr", Label: "Anime (Series)"})
}

func TestHumanizeValue(t *testing.T) {
	for value, want := range map[string]string{
		"preferAndUpgrade": "Prefer and Upgrade", "spaceDashSpace": "Space Dash Space", "prefixedRange": "Prefixed Range",
		"inCinemas": "In Cinemas", "movie": "Movie", "series": "Series", "tmdb": "TMDB", "stevenLu": "StevenLu",
		"and": "And", "": "",
	} {
		require.Equal(t, want, forms.HumanizeValue(value), value)
	}
}

// TestTheLastSectionIsMoreSettings: the fields no group places are "More
// settings", and on an add form of a namespaced kind its first control is
// the namespace (R1-settings-8).
func TestTheLastSectionIsMoreSettings(t *testing.T) {
	k := kind(t, "downloadclients")
	require.True(t, k.Namespaced)
	root := rootOf(t, k)

	f := forms.Build(k, root, nil, nil, forms.ModeNew)
	more := section(t, f, "More settings")
	require.Equal(t, "Settings most people leave as they are.", more.Help)
	require.True(t, more.Namespace, "an add form keeps its namespace here")
	require.Equal(t, "More settings", f.Sections[len(f.Sections)-1].Title)

	f = forms.Build(k, root, map[string]any{}, nil, forms.ModeEdit)
	for _, s := range f.Sections {
		require.False(t, s.Namespace, "an edit shows it read-only under General")
	}
}

// TestARuleSentenceIsTheFirstGroupsFooter: a sheet's subtitle is one
// sentence of context; the sentence that states a rule is the first
// group's footer (R1-settings-11, style guide 4.5.4).
func TestARuleSentenceIsTheFirstGroupsFooter(t *testing.T) {
	for slug, rule := range map[string]string{
		"qualityprofiles": "Custom format scoring comes from TRaSH and is not editable here.",
		"rootfolders":     "The path and kind cannot change once created.",
	} {
		k := kind(t, slug)
		f := forms.Build(k, rootOf(t, k), nil, nil, forms.ModeNew)
		require.Contains(t, f.Sections[0].Footer, rule, slug)
		require.NotContains(t, k.Help, "cannot", slug)
		require.Less(t, len(k.Help), 110, "%s: two lines of subtitle at the most", slug)
	}
}
