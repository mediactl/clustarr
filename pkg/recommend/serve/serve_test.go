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

package serve_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/list/fixture"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/serve"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

const day = 24 * time.Hour

func built(t *testing.T, titles []recommend.Title) list.Record {
	t.Helper()
	table := fixture.Rows{}
	for f := 10; f < 30; f++ {
		table[1] = append(table[1], fixture.Weight{Film: f, Weight: float32(40-f) / 100})
		table[2] = append(table[2], fixture.Weight{Film: f + 20, Weight: float32(40-f) / 100})
	}
	rec := fixture.Record(nil, fixture.Rated(1, 10, day), fixture.Rated(2, 10, 2*day), fixture.Rated(3, 10, 3*day))
	lib, err := list.Library(fixture.Model(len(titles), table), recommend.KindMovie, fixture.Library, titles, fixture.LastDay)
	require.NoError(t, err)
	return list.Build(list.Input{
		Taste: profile.Build(rec, titles, nil, fixture.Now), Signals: rec, Library: fixture.Library,
		Source: lib, Options: merge.DefaultOptions(), Now: fixture.Now,
	})
}

func catalog(titles []recommend.Title) func(string) (recommend.Title, bool) {
	by := map[string]recommend.Title{}
	for _, t := range titles {
		by[t.ID] = t
	}
	return func(id string) (recommend.Title, bool) {
		t, ok := by[id]
		return t, ok
	}
}

func ids(items []serve.Item) []string {
	out := []string{}
	for _, i := range items {
		out = append(out, i.ID)
	}
	return out
}

func TestTheFilter(t *testing.T) {
	titles := fixture.Films(300)
	l := built(t, titles)
	require.Len(t, l.Entries, 200)
	head := make([]string, 8)
	for i := range head {
		head[i] = l.Entries[i].ID
	}
	n := func(id string) int {
		_, tmdb, _ := recommend.ParseTitleID(id)
		return int(tmdb)
	}
	at := func(i int) *recommend.Title { return &titles[n(head[i])-1] }

	all := ids(serve.Members(l, serve.View{Title: catalog(titles)}, 20))
	assert.Equal(t, head, all[:8], "nothing changed, nothing dropped")

	// Since the list was made: 0 played, 1 left the library, 2 gone from the
	// catalog, 3 moved to another library, 4 avoided, 5 past the share, 6
	// passed over.
	at(1).OnServer = false
	gone := at(2).ID
	at(2).ID = "m999999"
	at(3).Section = "Other"
	at(4).Keywords = []string{"gore"}
	at(5).Certification = "R"
	rec := fixture.Record(&recommend.PersonProfile{Avoids: []string{"gore"}}, fixture.Played(n(head[0]), 1, 0))
	rec.Access = &signals.Access{ExcludeRatings: map[string][]string{"movie": {"R"}}}
	v := serve.View{Signals: &rec, Title: catalog(titles), Passed: func(id string) bool { return id == head[6] }}

	row := serve.Members(l, v, 20)
	require.Len(t, row, 20, "200 behind a row of 20 never empties it")
	assert.Equal(t, head[7], row[0].ID)
	assert.Equal(t, row[0].ID, row[0].Title.ID)
	for _, id := range append(head[:7:7], gone) {
		assert.NotContains(t, ids(row), id)
		assert.False(t, v.Shows(fixture.Library, recommend.KindMovie, id))
	}
	assert.True(t, v.Shows(fixture.Library, recommend.KindMovie, head[7]))

	page, total := serve.Page(l, v, 20, 10)
	assert.Equal(t, 193, total)
	assert.Len(t, page, 10)
	assert.Equal(t, serve.Members(l, v, 30)[20:], page)
	page, total = serve.Page(l, v, 500, 10)
	assert.Empty(t, page)
	assert.Equal(t, 193, total)
}

func TestSimilarIsWhatBecauseNames(t *testing.T) {
	titles := fixture.Films(60)
	l := built(t, titles)
	v := serve.View{Title: catalog(titles)}
	got := ids(serve.Similar(l, v, fixture.ID(2), 0))
	want := []string{}
	for f := 30; f < 50; f++ {
		want = append(want, fixture.ID(f))
	}
	assert.Equal(t, want, got)
	assert.Equal(t, want[:3], ids(serve.Similar(l, v, fixture.ID(2), 3)))
	assert.Empty(t, serve.Similar(l, v, fixture.ID(9), 0))
}

func TestSimilarOfATitleThatCarriesNothing(t *testing.T) {
	titles := fixture.Films(60)
	l := built(t, titles)
	v := serve.View{Title: catalog(titles)}
	untouched := l.Entries[0].ID
	assert.Empty(t, serve.Similar(l, v, untouched, 0), "in the list, and not one of the person's")
	assert.Empty(t, serve.Similar(l, v, "m999999", 0), "not in the list")
	assert.Empty(t, serve.Similar(l, v, "", 0))

	// A record that names a title as its own because: it is left out.
	l.Entries[0].Because = []merge.Because{{ID: untouched, Share: 1}}
	l.Entries[1].Because = []merge.Because{{ID: untouched, Share: 1}}
	assert.Equal(t, []string{l.Entries[1].ID}, ids(serve.Similar(l, v, untouched, 0)))
}
