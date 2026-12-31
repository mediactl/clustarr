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

package search_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/search"
)

// Invented titles.
func shelf() []recommend.Title {
	return []recommend.Title{
		{Kind: recommend.KindMovie, TmdbID: 1, Title: "The Glass Harbour", Cast: []string{"Ada Quill"}, Summary: "A lighthouse keeper vanishes and his daughter returns to find him."},
		{Kind: recommend.KindMovie, TmdbID: 2, Title: "Salt", Keywords: []string{"desert"}, Summary: "Two smugglers cross the dunes with a stolen engine."},
		{Kind: recommend.KindSeries, TmdbID: 3, Title: "Night Ledger", Summary: "An accountant forges the books of a crime family."},
		{Kind: recommend.KindSeries, TmdbID: 4, Title: "Lighthouse Kitchen", Summary: "Cooks feed a harbour town."},
	}
}

func names(ts []recommend.Title) []string {
	out := []string{}
	for _, t := range ts {
		out = append(out, t.Title)
	}
	return out
}

func TestWordsFindATitleByItsPlotAndItsPeople(t *testing.T) {
	x := search.New(shelf(), nil)
	for q, want := range map[string]string{
		"the keeper of a lighthouse who vanished": "The Glass Harbour",
		"ada quill":                     "The Glass Harbour",
		"smuggling through deserts":     "Salt",
		"FORGING an accountant's Bóoks": "Night Ledger",
	} {
		if got := names(x.Find(q, nil, "", 5)); assert.NotEmpty(t, got, q) {
			assert.Equal(t, want, got[0], q)
		}
	}
	assert.Empty(t, x.Find("zebra", nil, "", 5), "no word is shared")
	assert.Empty(t, x.Find("who is it that was", nil, "", 5), "common words find nothing")
}

func TestAVectorFindsWhatSharesNoWord(t *testing.T) {
	x := search.New(shelf(), map[int][]float32{0: {1, 0}, 1: {0, 3}, 2: {1, 1}})
	assert.Equal(t, []string{"Salt", "Night Ledger", "The Glass Harbour"}, names(x.Find("zebra", []float32{0, 9}, "", 5)),
		"by nearness, whatever the lengths; a title with no vector is not found")
	assert.Empty(t, x.Find("zebra", []float32{1, 2, 3}, "", 5), "another model's vector is compared with none")
}

// Each half puts another title first; the one both put high wins.
func TestTheTwoOrdersAreJoined(t *testing.T) {
	x := search.New(shelf(), map[int][]float32{0: {0.9, 0.1}, 1: {1, 0}, 2: {0, 1}, 3: {-1, 0}})
	assert.Equal(t, "Lighthouse Kitchen", names(x.Find("lighthouse kitchen", nil, "", 5))[0])
	assert.Equal(t, "Salt", names(x.Find("zebra", []float32{1, 0}, "", 5))[0])
	assert.Equal(t, "The Glass Harbour", names(x.Find("lighthouse kitchen", []float32{1, 0}, "", 5))[0])
}

func TestAKindAndALimitAreKept(t *testing.T) {
	x := search.New(shelf(), nil)
	assert.Equal(t, []string{"Lighthouse Kitchen"}, names(x.Find("lighthouse", nil, recommend.KindSeries, 5)))
	assert.Len(t, x.Find("lighthouse", nil, "", 1), 1)
	assert.Empty(t, search.New(nil, nil).Find("lighthouse", []float32{1}, "", 5))
}
