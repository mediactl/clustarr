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

package rows_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/list/fixture"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

const day = 24 * time.Hour

// cut builds a person's list and the input the rows are cut from.
func cut(t *testing.T, titles []recommend.Title, table fixture.Rows, limit, n int, entries ...signals.Entry) (rows.Input, list.Record) {
	t.Helper()
	rec := fixture.Record(nil, entries...)
	lib, err := list.Library(fixture.Model(len(titles), table), recommend.KindMovie, fixture.Library, titles, fixture.LastDay)
	require.NoError(t, err)
	taste := profile.Build(rec, titles, nil, fixture.Now)
	l := list.Build(list.Input{
		Taste: taste, Signals: rec, Library: fixture.Library, Source: lib, Options: merge.DefaultOptions(), Now: fixture.Now,
	})
	in := rows.Input{
		Taste: taste, Managed: true, Now: fixture.Now,
		Declared: recommend.Declared{UID: "u", Section: fixture.Library, Kind: recommend.KindMovie, Limit: limit, Rows: n, Accounts: []int64{fixture.Account}},
	}
	return in, l
}

func pickIDs(ps []recommend.Pick) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, recommend.TitleID(p.Kind, p.TmdbID))
	}
	return out
}

func films(ns ...int) []string {
	out := []string{}
	for _, n := range ns {
		out = append(out, fixture.ID(n))
	}
	return out
}

func span(from, to int) []string {
	out := []string{}
	for n := from; n <= to; n++ {
		out = append(out, fixture.ID(n))
	}
	return out
}

// Film 1 leads to films 10 to 17 and film 2 to films 20 to 27, their weights
// taking turns: the list is 10, 20, 11, 21, and so on.
func twoSeeds() fixture.Rows {
	table := fixture.Rows{}
	for q := range 8 {
		table[1] = append(table[1], fixture.Weight{Film: 10 + q, Weight: float32(90-10*q) / 100})
		table[2] = append(table[2], fixture.Weight{Film: 20 + q, Weight: float32(85-10*q) / 100})
	}
	return table
}

func TestTopIsTheHeadAndPanelsHoldWhatBecauseNames(t *testing.T) {
	// The newer like weighs 1 and the older 0.5, and a loved title twice a
	// liked one (design, section 5.1): the two seeds weigh the same.
	in, l := cut(t, fixture.Films(30), twoSeeds(), 6, 3,
		fixture.Rated(1, 8, 100*day), fixture.Rated(2, 10, 101*day))

	top := rows.TopFromList(in, l)
	assert.Equal(t, films(10, 20, 11, 21, 12, 22), pickIDs(top))
	assert.Equal(t, "Like Film 1", top[0].Reason)
	assert.Equal(t, "Like Film 2", top[1].Reason)
	assert.Equal(t, 1, top[0].Rank)
	assert.InDelta(t, l.Entries[0].Score, top[0].Score, 1e-9)
	require.NotNil(t, top[0].Parts)
	assert.Equal(t, l.Entries[0].Parts.Ease, top[0].Parts.Ease)

	// Top picks of 4 leaves six of each seed's eight: the panels.
	in.Declared.Limit = 12
	in.Top = top[:4]
	got := rows.FromList(in, l).Rows
	require.Len(t, got, 2)
	assert.Equal(t, "seed-m1", got[0].Key, "the most recently watched seed first")
	assert.Equal(t, "Because you liked Film 1", got[0].Title)
	assert.Equal(t, span(12, 17), pickIDs(got[0].Picks))
	assert.Equal(t, span(22, 27), pickIDs(got[1].Picks))
	assert.Positive(t, got[0].Picks[0].Score)
	assert.NotNil(t, got[0].Picks[0].Parts)
}

func TestTopLeavesOutWhatHasNothingOfThePerson(t *testing.T) {
	in, l := cut(t, fixture.Films(30), twoSeeds(), 100, 1, fixture.Rated(1, 10, 100*day))
	assert.Greater(t, len(l.Entries), 8, "the list goes on by popularity")
	assert.Equal(t, span(10, 17), pickIDs(rows.TopFromList(in, l)))

	in.Passed = func(id string) bool { return id == fixture.ID(10) }
	assert.Equal(t, span(11, 17), pickIDs(rows.TopFromList(in, l)))

	in.Declared.Section = "Other"
	assert.Empty(t, rows.TopFromList(in, l), "another library's list")
}

func TestAPoolsPanelIsInTheListsOrder(t *testing.T) {
	// Films 1 to 3 and 10 to 17 are of one director, genre and keyword.
	titles := fixture.Films(30)
	for _, n := range []int{1, 2, 3, 10, 11, 12, 13, 14, 15, 16, 17} {
		titles[n-1].Genres, titles[n-1].Keywords, titles[n-1].Directors = []string{"crime"}, []string{"heist"}, []string{"d"}
	}
	table := fixture.Rows{}
	// The heavier weights go to the later films.
	for seed := 1; seed <= 3; seed++ {
		for f := 17; f >= 10; f-- {
			table[seed] = append(table[seed], fixture.Weight{Film: f, Weight: float32(f) / 100})
		}
	}
	in, l := cut(t, titles, table, 12, 2,
		fixture.Rated(1, 10, 100*day), fixture.Rated(2, 10, 101*day), fixture.Rated(3, 10, 102*day))
	got := rows.FromList(in, l).Rows
	require.Len(t, got, 1)
	assert.Equal(t, recommend.RowPool, got[0].Kind)
	assert.Equal(t, films(17, 16, 15, 14, 13, 12, 11, 10), pickIDs(got[0].Picks))
}

func TestUpNextIsAsMakeFormsIt(t *testing.T) {
	titles := fixture.Films(30)
	for _, n := range []int{1, 20, 21, 22} {
		titles[n-1].Genres, titles[n-1].Keywords, titles[n-1].Directors = []string{"crime"}, []string{"heist"}, []string{"d"}
	}
	for _, n := range []int{2, 23, 24, 25} {
		titles[n-1].Genres, titles[n-1].Keywords, titles[n-1].Directors = []string{"western"}, []string{"frontier"}, []string{"e"}
	}
	in, l := cut(t, titles, twoSeeds(), 12, 3, fixture.Rated(1, 10, day), fixture.Rated(2, 10, 2*day))
	made := rows.Make(in).Rows
	listed := rows.FromList(in, l).Rows
	require.NotEmpty(t, made)
	require.NotEmpty(t, listed)
	require.Equal(t, rows.NextKey, made[0].Key)
	assert.Equal(t, pickIDs(made[0].Picks), pickIDs(listed[0].Picks))
	assert.Nil(t, made[0].Picks[0].Parts)
	assert.NotNil(t, listed[0].Picks[0].Parts)
}

func TestAPickWithNoScoreReadsAsBefore(t *testing.T) {
	old := `{"kind":"movie","title":"Film A","tmdbID":1,"rank":1}`
	var p recommend.Pick
	require.NoError(t, json.Unmarshal([]byte(old), &p))
	assert.Zero(t, p.Score)
	assert.Nil(t, p.Parts)
	b, err := json.Marshal(p)
	require.NoError(t, err)
	assert.JSONEq(t, old, string(b))

	p.Score, p.Parts = 0.93, &recommend.Parts{Crowd: 0.97, Ease: 2, Walk: 5, Content: 0.58, Prior: 0.71}
	b, err = json.Marshal(p)
	require.NoError(t, err)
	var back recommend.Pick
	require.NoError(t, json.Unmarshal(b, &back))
	assert.Equal(t, p, back)
}

func TestADeclaredListStillHasTopPicks(t *testing.T) {
	titles := fixture.Films(20)
	titles[10].Genres, titles[11].Genres = []string{"western"}, []string{"western"}
	rec := fixture.Record(&recommend.PersonProfile{Likes: []string{"western"}}, fixture.Played(1, 1, 7*day))
	lib, err := list.Library(nil, recommend.KindMovie, fixture.Library, titles, fixture.LastDay)
	require.NoError(t, err)
	taste := profile.Build(rec, titles, nil, fixture.Now)
	l := list.Build(list.Input{Taste: taste, Signals: rec, Library: fixture.Library, Source: lib, Options: merge.DefaultOptions(), Now: fixture.Now})
	in := rows.Input{
		Taste: taste, Managed: true, Now: fixture.Now,
		Declared: recommend.Declared{Section: fixture.Library, Kind: recommend.KindMovie, Limit: 10, Rows: 1},
	}
	assert.Equal(t, films(11, 12), pickIDs(rows.TopFromList(in, l)))
}
