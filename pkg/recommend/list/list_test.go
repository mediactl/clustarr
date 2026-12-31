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

package list_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/list/fixture"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

const day = 24 * time.Hour

// crowd is films 1 to 3 each leading to films 10 to 24.
func crowd() fixture.Rows {
	rows := fixture.Rows{}
	for seed := 1; seed <= 3; seed++ {
		for f := 10; f < 25; f++ {
			rows[seed] = append(rows[seed], fixture.Weight{Film: f, Weight: float32(40-f) / 100})
		}
	}
	return rows
}

func likes3() []signals.Entry {
	return []signals.Entry{fixture.Rated(1, 10, 90*day), fixture.Rated(2, 10, 91*day), fixture.Rated(3, 10, 92*day)}
}

func build(tb testing.TB, m *linear.Model, titles []recommend.Title, rec signals.Record) list.Record {
	tb.Helper()
	lib, err := list.Library(m, recommend.KindMovie, fixture.Library, titles, fixture.LastDay)
	require.NoError(tb, err)
	return list.Build(list.Input{
		Taste: profile.Build(rec, titles, nil, fixture.Now), Signals: rec, Revision: 412,
		Library: fixture.Library, Source: lib, Encoder: "facts", Options: merge.DefaultOptions(), Now: fixture.Now,
	})
}

func ids(r list.Record) []string {
	out := make([]string, len(r.Entries))
	for i, e := range r.Entries {
		out[i] = e.ID
	}
	return out
}

func TestThreeLikesAreLedByTheCrowd(t *testing.T) {
	// Film 60 came out after the dataset, has no row and few votes.
	titles := fixture.Films(60)
	titles[59].Year, titles[59].Votes = 2025, 150
	// Thirty-five older films with no row either are far more voted on, so
	// score alone leaves it out of the first twenty.
	noRow := []int{60}
	for i := 24; i < 59; i++ {
		titles[i].Votes = 100000
		noRow = append(noRow, i+1)
	}
	r := build(t, fixture.Model(60, crowd(), noRow...), titles, fixture.Record(nil, likes3()...))

	assert.Equal(t, fixture.Account, r.Account)
	assert.Equal(t, "Movies", r.Library)
	assert.Equal(t, recommend.KindMovie, r.Kind)
	assert.Equal(t, "1798675200000", r.Model)
	assert.Equal(t, "facts", r.Encoder)
	assert.Equal(t, "join", r.Source)
	assert.Equal(t, merge.DefaultOptions().Digest(), r.Config)
	assert.Equal(t, uint64(412), r.Signals)
	assert.Equal(t, 3, r.History.Positive)
	assert.Equal(t, 3, r.History.WithRow)
	require.Greater(t, len(r.Entries), 20)

	for i, e := range r.Entries[:8] {
		assert.Equal(t, fixture.ID(10+i), e.ID)
		assert.Greater(t, 0.9*e.Parts.Crowd, 0.1*e.Parts.Content, "place %d", i+1)
		assert.Len(t, e.Because, 3)
	}
	assert.Contains(t, ids(r)[:20], fixture.ID(60), "the reserved place")
}

func TestUnderTheGate(t *testing.T) {
	titles := fixture.Films(20)
	titles[10].Genres, titles[10].Rating = []string{"Western"}, 5
	titles[11].Genres, titles[11].Rating = []string{"Western"}, 9
	titles[14].AddedAt = fixture.Now.Add(-day)
	titles[15].AddedAt = fixture.Now.Add(-2 * day)
	undated := fixture.Films(20)
	undated[6].Votes = 9000
	westerns := &recommend.PersonProfile{Likes: []string{"westerns", "western"}}
	for _, tc := range []struct {
		name   string
		titles []recommend.Title
		rec    signals.Record
		head   []string
		len    int
		source string
	}{
		{"declared likes", titles, fixture.Record(westerns, fixture.Rated(1, 10, day)), []string{fixture.ID(12), fixture.ID(11)}, 2, "declared"},
		{"nothing: arrivals", titles, fixture.Record(nil), []string{fixture.ID(15), fixture.ID(16)}, 20, "arrivals"},
		{"nothing and nothing dated: popular", undated, fixture.Record(nil), []string{fixture.ID(7)}, 20, "popular"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := build(t, fixture.Model(20, nil), tc.titles, tc.rec)
			require.Len(t, r.Entries, tc.len)
			assert.Equal(t, tc.head, ids(r)[:len(tc.head)])
			assert.Equal(t, tc.source, r.Source)
			// A fallback's entries describe the fallback: the prior and
			// nothing of a join it did not use.
			var priors float64
			for _, e := range r.Entries {
				assert.Equal(t, merge.Parts{Prior: e.Parts.Prior}, e.Parts, e.ID)
				assert.Equal(t, []merge.Because{}, e.Because, e.ID)
				assert.Zero(t, e.Evidence, e.ID)
				assert.Zero(t, e.Confidence, e.ID)
				priors += e.Parts.Prior
			}
			if tc.source == "popular" {
				assert.Positive(t, priors)
			}
		})
	}
}

// A declared list of a person with plays: the join is gathered and unused.
func TestADeclaredListNamesNoBecause(t *testing.T) {
	titles := fixture.Films(30)
	titles[11].Genres = []string{"Western"}
	r := build(t, fixture.Model(30, crowd()), titles,
		fixture.Record(&recommend.PersonProfile{Likes: []string{"western"}}, fixture.Played(1, 1, 7*day)))
	assert.Equal(t, "declared", r.Source)
	require.Equal(t, []string{fixture.ID(12)}, ids(r))
	assert.Equal(t, []merge.Because{}, r.Entries[0].Because)
	assert.Equal(t, merge.Parts{Prior: r.Entries[0].Parts.Prior}, r.Entries[0].Parts)
	assert.Zero(t, r.Entries[0].Evidence)
}

func TestFinishedPlaysArePositives(t *testing.T) {
	stopped := func(n int, ago time.Duration) signals.Entry {
		e := fixture.Played(n, 0, ago)
		e.Progress, e.ProgressAt = 400, e.LastAt
		return e
	}
	marked := func(n int) signals.Entry {
		e := fixture.Played(n, 0, 7*day)
		e.Marked = true
		return e
	}
	for _, tc := range []struct {
		name               string
		entries            []signals.Entry
		positive, negative int
		source             string
	}{
		{"three plays a week old", []signals.Entry{fixture.Played(1, 1, 7*day), fixture.Played(2, 1, 8*day), fixture.Played(3, 1, 9*day)}, 3, 0, "join"},
		{"a mark as watched", []signals.Entry{marked(1)}, 1, 0, "join"},
		{"a play years old", []signals.Entry{fixture.Played(1, 1, 3000*day)}, 1, 0, "join"},
		{"stopped lately", []signals.Entry{fixture.Played(1, 1, 7*day), stopped(2, day)}, 1, 0, "join"},
		{"stopped and left", []signals.Entry{fixture.Played(1, 1, 7*day), stopped(2, 60*day)}, 1, 1, "join"},
		{"three stars", []signals.Entry{fixture.Played(1, 1, 7*day), fixture.Rated(2, 6, 7*day)}, 1, 0, "join"},
		{"two stars", []signals.Entry{fixture.Played(1, 1, 7*day), fixture.Rated(2, 4, 7*day)}, 1, 1, "join"},
		{"a play and five stars of one title", []signals.Entry{fixture.Played(1, 1, 7*day), fixture.Rated(1, 10, 7*day)}, 1, 0, "join"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := build(t, fixture.Model(30, crowd()), fixture.Films(30), fixture.Record(nil, tc.entries...))
			assert.Equal(t, tc.positive, r.History.Positive, "positive")
			assert.Equal(t, tc.positive, r.History.WithRow, "with a row")
			assert.Equal(t, tc.negative, r.History.Negative, "negative")
			assert.Equal(t, tc.source, r.Source)
		})
	}

	r := build(t, fixture.Model(30, crowd()), fixture.Films(30), fixture.Record(nil,
		fixture.Played(1, 1, 7*day), fixture.Played(2, 1, 8*day), fixture.Played(3, 1, 9*day)))
	require.NotEmpty(t, r.Entries)
	assert.Equal(t, fixture.ID(10), r.Entries[0].ID)
	assert.Greater(t, 0.9*r.Entries[0].Parts.Crowd, 0.5)
	assert.Len(t, r.Entries[0].Because, 3)
}

// The oldest and the newest like lead to different films, the older by the
// heavier row: the sum of rows lists the older's first and the weights the
// newer's.
func TestTheNewerLikeOutweighsTheOlder(t *testing.T) {
	rows := fixture.Rows{1: {{Film: 10, Weight: .6}}, 2: {{Film: 11, Weight: .5}}, 3: {{Film: 12, Weight: .1}}}
	r := build(t, fixture.Model(30, rows), fixture.Films(30), fixture.Record(nil,
		fixture.Rated(1, 8, 900*day), fixture.Rated(2, 8, 10*day), fixture.Rated(3, 8, 400*day)))
	require.Equal(t, 3, r.History.Positive)
	assert.Equal(t, []string{fixture.ID(11), fixture.ID(10)}, ids(r)[:2])
}

func TestAvoidedAndTouchedAreNeverListed(t *testing.T) {
	titles := fixture.Films(30)
	titles[9].Keywords = []string{"gore"}
	entries := append(likes3(), fixture.Played(11, 1, day), fixture.Rated(12, 2, day))
	r := build(t, fixture.Model(30, crowd()), titles, fixture.Record(&recommend.PersonProfile{Avoids: []string{"gore"}}, entries...))
	got := ids(r)
	for _, n := range []int{1, 2, 3, 10, 11, 12} {
		assert.NotContains(t, got, fixture.ID(n))
	}
	assert.Contains(t, got, fixture.ID(13))
	assert.Equal(t, 1, r.History.Negative)
}

func TestContextFieldsChangeNothing(t *testing.T) {
	titles := fixture.Films(30)
	m := fixture.Model(30, crowd())
	a := &recommend.PersonProfile{Likes: []string{"keyword 20"}, Sex: "a", Region: "b", Politics: "c"}
	b := &recommend.PersonProfile{Likes: []string{"keyword 20"}, Sex: "d", Region: "e", Politics: "f"}
	first := marshal(t, build(t, m, titles, fixture.Record(a, likes3()...)))
	assert.Equal(t, first, marshal(t, build(t, m, titles, fixture.Record(b, likes3()...))))
	assert.Equal(t, first, marshal(t, build(t, m, titles, fixture.Record(a, likes3()...))), "the same inputs twice")
}

func TestNoModel(t *testing.T) {
	titles := fixture.Films(12)
	titles[4].Votes = 5000
	r := build(t, nil, titles, fixture.Record(nil, likes3()...))
	assert.Empty(t, r.Model)
	require.Len(t, r.Entries, 9)
	assert.Equal(t, fixture.ID(5), r.Entries[0].ID)
	assert.Equal(t, 3, r.History.Positive)
	assert.Zero(t, r.History.WithRow)
}

// A model of content alone (no ratings fetched, or a kind with no dataset) has
// a version and orders no collection: its list is mostly the most voted.
func TestOnlyACrowdOrdersACollection(t *testing.T) {
	full := fixture.Model(60, crowd())
	content, ok := full.Table(linear.Content)
	require.True(t, ok)
	ids, likes := make([]int32, 60), make([]uint32, 60)
	for i := range ids {
		ids[i] = full.ID(i)
	}
	alone, err := linear.New(fixture.Built, ids, likes, content)
	require.NoError(t, err)

	plain, prompted := recommend.Declared{}, recommend.Declared{Prompt: "heists"}
	require.True(t, prompted.Prompted())
	for name, tc := range map[string]struct {
		model *linear.Model
		want  bool
	}{"crowd": {full, true}, "content alone": {alone, false}, "none": {nil, false}} {
		t.Run(name, func(t *testing.T) {
			r := build(t, tc.model, fixture.Films(60), fixture.Record(nil, likes3()...))
			assert.Equal(t, tc.model != nil, r.Model != "")
			assert.Equal(t, tc.want, list.Orders(plain, r))
			assert.False(t, list.Orders(prompted, r))
		})
	}
}

// A library with a crowd says nothing for a person who has liked nothing the
// public rated: their list is the most voted, and orders no collection.
func TestAPersonTheCrowdSaysNothingForIsNotOrdered(t *testing.T) {
	disliked := make([]signals.Entry, 6)
	for i := range disliked {
		disliked[i] = fixture.Rated(i+1, 2, time.Duration(i+1)*day)
	}
	western := fixture.Films(60)
	western[40].Genres = []string{"Western"}
	for name, tc := range map[string]struct {
		rec    signals.Record
		source string
		want   bool
	}{
		"likes with rows":      {fixture.Record(nil, likes3()...), list.SourceJoin, true},
		"dislikes alone":       {fixture.Record(nil, disliked...), list.SourceJoin, false},
		"a like with no row":   {fixture.Record(nil, fixture.Rated(50, 10, day)), list.SourceJoin, false},
		"nothing at all":       {fixture.Record(nil), list.SourcePopular, false},
		"declared likes alone": {fixture.Record(&recommend.PersonProfile{Likes: []string{"western"}}), list.SourceDeclared, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := build(t, fixture.Model(60, crowd(), 50), western, tc.rec)
			assert.Equal(t, tc.source, r.Source)
			assert.NotEmpty(t, r.Entries)
			assert.NotEmpty(t, r.Model)
			assert.Equal(t, tc.want, list.Orders(recommend.Declared{}, r))
			// As a build before 2026-12-31 wrote it: crowd for every list of
			// a library with a crowd table.
			r.Crowd = true
			assert.Equal(t, tc.want, list.Orders(recommend.Declared{}, r))
		})
	}
}

// wide is a library whose entries are as long as they get: seven-digit ids,
// every part, three becauses.
func TestTwoHundredEntriesFitUnder64KB(t *testing.T) {
	const n, base = 400, 1000000
	titles := fixture.Films(n)
	tmdb, likes := make([]int32, n), make([]uint32, n)
	rows := make([][]linear.Neighbor, n)
	var entries []signals.Entry
	for i := range n {
		titles[i].TmdbID, titles[i].ID = int64(base+i), recommend.TitleID(recommend.KindMovie, int64(base+i))
		titles[i].Votes = int64(i * 977)
		tmdb[i], likes[i] = int32(base+i), 200000
	}
	for i := range 3 {
		e := fixture.Rated(1, 10, 90*day)
		e.ID, e.TmdbID = titles[i].ID, titles[i].TmdbID
		entries = append(entries, e)
		for j := 3; j < n; j++ {
			rows[i] = append(rows[i], linear.Neighbor{Index: uint32(j), Weight: float32(n-j) / 997})
		}
	}
	var tables []*linear.Table
	for _, name := range []string{linear.EASE, linear.Walk, linear.Content} {
		table, err := linear.NewTable(name, n, rows)
		require.NoError(t, err)
		tables = append(tables, table)
	}
	m, err := linear.New(fixture.Built, tmdb, likes, tables...)
	require.NoError(t, err)
	r := build(t, m, titles, fixture.Record(nil, entries...))
	require.Len(t, r.Entries, 200)
	require.Len(t, r.Entries[0].Because, 3)
	size := len(marshal(t, r))
	t.Logf("200 entries: %d bytes", size)
	assert.Less(t, size, 64<<10)
}

func TestKeyAndStore(t *testing.T) {
	assert.Equal(t, "7.Movies", list.Key(7, "Movies"))
	assert.NotContains(t, list.Key(7, "TV Shows"), " ")
	assert.NotEqual(t, list.Key(7, "TV Shows"), list.Key(7, "TV.Shows"))
	bus := membus.New(clockwork.NewRealClock())
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(context.Background(), events.Default()))
	kv := bus.KV(list.Bucket)
	_, ok, err := list.Read(context.Background(), kv, 7, "TV Shows")
	require.NoError(t, err)
	assert.False(t, ok)
	r := build(t, fixture.Model(20, nil), fixture.Films(20), fixture.Record(nil))
	r.Library = "TV Shows"
	require.NoError(t, list.Put(context.Background(), kv, r))
	got, ok, err := list.Read(context.Background(), kv, 7, "TV Shows")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, r, got)
}

func marshal(tb testing.TB, r list.Record) string {
	tb.Helper()
	b, err := json.Marshal(r)
	require.NoError(tb, err)
	return string(b)
}

func BenchmarkBuild(b *testing.B) {
	const n = 2200
	titles := fixture.Films(n)
	rows := fixture.Rows{}
	for i := 1; i <= n; i++ {
		for q := range 100 {
			rows[i] = append(rows[i], fixture.Weight{Film: (i+q*17)%n + 1, Weight: float32(100-q) / 200})
		}
	}
	m := fixture.Model(n, rows)
	var entries []signals.Entry
	for i := range 40 {
		entries = append(entries, fixture.Rated(i*50+1, 10, 90*day))
	}
	rec := fixture.Record(nil, entries...)
	lib, err := list.Library(m, recommend.KindMovie, fixture.Library, titles, fixture.LastDay)
	require.NoError(b, err)
	taste := profile.Build(rec, titles, nil, fixture.Now)
	in := list.Input{Taste: taste, Signals: rec, Library: fixture.Library, Source: lib, Options: merge.DefaultOptions(), Now: fixture.Now}
	require.Len(b, list.Build(in).Entries, 200)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		list.Build(in)
	}
}

// A library with no crowd model and a person with 40 positives: the list is
// dealt in turns.
func BenchmarkBuildTurns(b *testing.B) {
	const n = 2200
	titles := fixture.Films(n)
	rows := fixture.Rows{}
	for i := 1; i <= n; i++ {
		for q := range 100 {
			rows[i] = append(rows[i], fixture.Weight{Film: (i+q*17)%n + 1, Weight: float32(100-q) / 200})
		}
	}
	full := fixture.Model(n, rows)
	content, _ := full.Table(linear.Content)
	ids, likes := make([]int32, n), make([]uint32, n)
	for i := range ids {
		ids[i] = int32(i + 1)
	}
	m, err := linear.New(fixture.Built, ids, likes, content)
	require.NoError(b, err)
	var entries []signals.Entry
	for i := range 40 {
		entries = append(entries, fixture.Rated(i*50+1, 10, 90*day))
	}
	rec := fixture.Record(nil, entries...)
	lib, err := list.Library(m, recommend.KindMovie, fixture.Library, titles, fixture.LastDay)
	require.NoError(b, err)
	in := list.Input{
		Taste: profile.Build(rec, titles, nil, fixture.Now), Signals: rec, Library: fixture.Library,
		Source: lib, Options: merge.DefaultOptions(), Now: fixture.Now,
	}
	require.Len(b, list.Build(in).Entries, 200)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		list.Build(in)
	}
}
