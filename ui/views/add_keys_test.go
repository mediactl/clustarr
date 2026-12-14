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

package views_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/views"
)

// Every id and selector of an Add New hit's sheet is built from a key of its own (R3-overlay-B3,
// R3-carried-review-05e-9): its source, "-", and its provider id with every character outside
// [A-Za-z0-9_-] replaced. A raw id ("a.b:c/1") made "#add-error-a.b:c/1", a selector that throws
// in querySelector, and two sources' same numeric id made two sheets with one id.
func TestAddHitSheetsHaveDistinctValidIDs(t *testing.T) {
	kind := views.AddKind{Kind: mediakind.Movie, Tab: cards.TabMovies, Label: "Movie"}
	body := render(t, views.AddResults(views.AddResultsData{
		Kind: kind, Query: "x",
		Hits: []views.AddHit{
			{ID: "a.b:c/1", Source: "tvdb", Title: "One"},
			{ID: "1", Source: "tvdb", Title: "Two"},
			{ID: "1", Source: "tmdb", Title: "Three"},
			{ID: "9", Title: "Four"},
			{ID: "9", Title: "Five"},
		},
	}))

	ids := regexp.MustCompile(`\bid="(add-[^"]*)"`).FindAllStringSubmatch(body, -1)
	seen := map[string]bool{}
	valid := regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
	for _, m := range ids {
		require.Regexp(t, valid, m[1], "an id a selector can name")
		require.False(t, seen[m[1]], "id %q appears twice", m[1])
		seen[m[1]] = true
	}
	for _, id := range []string{"add-tvdb-a-b-c-1", "add-form-tvdb-a-b-c-1", "add-error-tvdb-a-b-c-1", "add-form-tvdb-1", "add-form-tmdb-1"} {
		require.True(t, seen[id], "no id %s in %v", id, seen)
	}
	require.True(t, seen["add-form-9-3"] && seen["add-form-9-4"], "two hits of one key take their index: %v", seen)

	for _, m := range regexp.MustCompile(`hx-target="#([^"]*)"`).FindAllStringSubmatch(body, -1) {
		require.Regexp(t, valid, m[1], "a valid selector")
		require.True(t, seen[m[1]], "hx-target #%s names no element", m[1])
	}
	for _, m := range regexp.MustCompile(`hx-disabled-elt="[^"]*form=&#39;([^&]*)&#39;`).FindAllStringSubmatch(body, -1) {
		require.True(t, seen[m[1]], "hx-disabled-elt names form %s, which is no id", m[1])
	}
	// The post keeps the provider's own id.
	require.True(t, strings.Contains(body, `name="id" value="a.b:c/1"`), "the hidden id is the raw one")
}
