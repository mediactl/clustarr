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

package profile_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

var now = time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC)

const day = 24 * time.Hour

const (
	movies = "Movies"
	anime  = "Anime"
)

// features is the catalog document of a title of a cluster. Titles of one
// cluster share their keywords, director and franchise, so two of them are
// alike at 0.35 + 0.15 + 0.10 + 0.05 = 0.65 (§5.2: keywords, a director,
// the franchise, the era), and two of different clusters share nothing but
// the era, the language and the length. They carry no genre: what a shared
// genre counts for depends on how common it is in the library, which is
// the likeness package's to test. The world is under likeness.CalibrateMin
// titles, so the measure is read as it is, on no scale of the library's.
func features(cluster string, n int64) recommend.Title {
	return recommend.Title{
		ID: recommend.TitleID(recommend.KindMovie, n), Kind: recommend.KindMovie, TmdbID: n,
		Title: fmt.Sprintf("%s %d", cluster, n), Year: 2000, Language: "en", Runtime: 100,
		Keywords:  []string{cluster + "-a", cluster + "-b", cluster + "-c"},
		Directors: []string{cluster + "-director"}, Franchise: cluster + "-collection",
		Certification: "PG-13", Rating: 7, Votes: 3_000_000,
		OnServer: true, Section: movies, AddedAt: now.Add(-400 * day),
	}
}

const sameCluster = 0.65

// world is a small library: space (m1..m6), romance (m11..m15), horror
// (m21..m26), and one anime film.
func world() []recommend.Title {
	var ts []recommend.Title
	for n := int64(1); n <= 6; n++ {
		ts = append(ts, features("space", n))
	}
	for n := int64(11); n <= 15; n++ {
		ts = append(ts, features("romance", n))
	}
	for n := int64(21); n <= 26; n++ {
		ts = append(ts, features("horror", n))
	}
	a := features("anime", 31)
	a.Section = anime
	ts = append(ts, a)
	// A series, a film the server lacks, and a film of another certification.
	s := features("space", 41)
	s.ID, s.Kind = recommend.TitleID(recommend.KindSeries, 41), recommend.KindSeries
	ts = append(ts, s)
	off := features("space", 42)
	off.OnServer, off.Section = false, ""
	ts = append(ts, off)
	r := features("space", 43)
	r.Certification = "R"
	ts = append(ts, r)
	return ts
}

func item(n int64, kind recommend.Kind) signals.Item {
	return signals.Item{Kind: kind, TmdbID: n, Title: fmt.Sprint("t", n)}
}

// record builds a person's record through the real producer: rated films by
// tmdb id and rating, each played once, `at` days ago.
func record(t *testing.T, access *signals.Access, ratings map[int64]int32, at time.Duration) signals.Record {
	t.Helper()
	in := signals.Input{Items: map[string]signals.Item{}}
	for n, r := range ratings {
		it := item(n, recommend.KindMovie)
		id := it.ID()
		in.Items[id] = it
		in.Plays = append(in.Plays, signals.Play{ID: id, At: now.Add(-at)})
		in.Standings = append(in.Standings, signals.Standing{ID: id, Rated: true, Rating: r, RatedAt: now.Add(-at), Count: 1, LastAt: now.Add(-at)})
	}
	return signals.Build(signals.Record{Account: 9, Access: access}, in, now)
}

var base = map[int64]int32{1: 10, 2: 9, 3: 8, 11: 10, 21: 2}

func TestBuildPoolsAndWeights(t *testing.T) {
	p := profile.Build(record(t, nil, base, 0), world(), nil, now)

	assert.Equal(t, int64(9), p.Account())
	assert.Equal(t, now, p.Now())
	assert.InDelta(t, sameCluster, p.Likeness("m1", "m2"), 1e-9)
	assert.Less(t, p.Likeness("m1", "m11"), 0.1)
	assert.InDelta(t, 1.0, p.Likeness("m1", "m1"), 1e-9)

	pools := p.Pools(movies, recommend.KindMovie)
	require.Len(t, pools, 2, "space and romance; the dislike joins none")
	space, romance := pools[0], pools[1]
	assert.Greater(t, space.Weight, romance.Weight, "heaviest first")
	var members []string
	for _, m := range space.Members {
		members = append(members, m.ID)
	}
	assert.Equal(t, []string{"m1", "m2", "m3"}, members, "heaviest pull first")
	// The ratings 10, 9, 8, 10, 2 give centre (39 + 30) / 10 = 6.9 and, from a
	// standard deviation of 2.993, spread (5 x 2.993 + 10) / 10 = 2.497, so a
	// rating weighs 6 + 2 x (r - 6.9) / 2.497: 10 -> 8.483, 9 -> 7.682,
	// 8 -> 6.881, 2 -> 2.075. A seed counts for its pull over 4.
	assert.InDelta(t, 2.4833/4, space.Members[0].Share, 0.005)
	assert.InDelta(t, 1.6822/4, space.Members[1].Share, 0.005)
	assert.InDelta(t, 0.8811/4, space.Members[2].Share, 0.005)
	for _, m := range space.Members {
		assert.Equal(t, recommend.RoleSeed, m.Role)
		assert.InDelta(t, sameCluster, m.Likeness, 1e-9)
	}
	assert.Equal(t, "Movies", space.Section)
	assert.Equal(t, recommend.KindMovie, space.Kind)
	assert.Len(t, romance.Members, 1)
	assert.InDelta(t, 0.30, space.Floor, 1e-9, "no edges: the least floor")
	// Space: pulls 2.4833 + 1.6822 + 0.8811 = 5.0466, each x (0.5 + 0.5 x 0.65) = 0.825.
	assert.InDelta(t, 5.0466*0.825, space.Weight, 0.01)
	assert.True(t, space.Trend, "everything was watched this week, nothing before")

	assert.Empty(t, p.Pools(anime, recommend.KindMovie))
	assert.Empty(t, p.Pools(movies, recommend.KindSeries))

	// What the person rated 2 is a dislike in no pool.
	d, ok := p.Weight("m21")
	require.True(t, ok)
	assert.Equal(t, recommend.ClassDisliked, d.Class)
	assert.Equal(t, recommend.RoleDislike, d.Role)
	dl := p.Dislikes()
	require.Len(t, dl, 1)
	assert.Equal(t, "m21", dl[0].ID)

	assert.True(t, p.Seen("m1"))
	assert.False(t, p.Seen("m4"))
	_, ok = p.Weight("m4")
	assert.False(t, ok)
	assert.Len(t, p.Watched(), 5)
	assert.Equal(t, "m1", p.Watched()[0].ID, "heaviest lasting pull first")

	centre, spread, count := p.Scale()
	// ratings 10, 9, 8, 10, 2: sum 39; centre = (39 + 30) / 10.
	assert.InDelta(t, 6.9, centre, 1e-9)
	assert.Equal(t, 5, count)
	assert.GreaterOrEqual(t, spread, 1.0)
	assert.Equal(t, int64(9), p.Record().Account)
}

func TestCandidates(t *testing.T) {
	t.Run("the filters of §5.10", func(t *testing.T) {
		p := profile.Build(record(t, nil, base, 0), world(), nil, now)
		got := p.Candidates(movies, recommend.KindMovie)
		// m4..m6 space, m12..m15 romance, m43 the R-rated space film; m21..m26 horror is ruled out
		// (alike to the dislike at 0.65, to no seed at more than 0.1).
		assert.ElementsMatch(t, []string{"m4", "m5", "m6", "m12", "m13", "m14", "m15", "m43"}, got)
		assert.NotContains(t, got, "m1", "watched")
		assert.NotContains(t, got, "m21", "disliked")
		assert.NotContains(t, got, "m22", "ruled out")
		assert.NotContains(t, got, "m31", "another section")
		assert.NotContains(t, got, "m42", "not on the server")
		assert.NotContains(t, got, "s41", "another kind")
		assert.True(t, p.RuledOut("m22"))
		assert.False(t, p.RuledOut("m4"))
		assert.Equal(t, []string{"s41"}, p.Candidates(movies, recommend.KindSeries))
		assert.Equal(t, []string{"m31"}, p.Candidates(anime, recommend.KindMovie))
	})
	t.Run("what the share lets them play", func(t *testing.T) {
		access := &signals.Access{Sections: []string{movies}, ExcludeRatings: map[string][]string{"movie": {"r"}}}
		p := profile.Build(record(t, access, base, 0), world(), nil, now)
		got := p.Candidates(movies, recommend.KindMovie)
		assert.NotContains(t, got, "m43", "inside the share's content ratings, any case")
		assert.Contains(t, got, "m4")
		assert.Empty(t, p.Candidates(anime, recommend.KindMovie), "a library not shared with them")

		allow := &signals.Access{AllowRatings: map[string][]string{"movie": {"G"}}}
		p = profile.Build(record(t, allow, base, 0), world(), nil, now)
		assert.Empty(t, p.Candidates(movies, recommend.KindMovie))
	})
	t.Run("a title they only started is not a candidate", func(t *testing.T) {
		in := signals.Input{
			Items:     map[string]signals.Item{"m4": item(4, recommend.KindMovie)},
			Standings: []signals.Standing{{ID: "m4", Offset: 50, Length: 1000, LastAt: now.Add(-day)}},
		}
		rec := signals.Build(signals.Record{Account: 9}, in, now)
		p := profile.Build(rec, world(), nil, now)
		assert.NotContains(t, p.Candidates(movies, recommend.KindMovie), "m4")
		assert.True(t, p.Seen("m4"))
		w, _ := p.Weight("m4")
		assert.Equal(t, recommend.RoleNone, w.Role, "sampled: seen and nothing more")
	})
}

// TestScoreAndFit are §5.4 by hand for a space title and a romance one.
func TestScoreAndFit(t *testing.T) {
	p := profile.Build(record(t, nil, base, 0), world(), nil, now)

	// m4 is alike to m1, m2, m3 at 0.65, each at confidence ~1: weights 8.483, 7.682,
	// 6.881 (the person's own scale). score = their mean 7.682; E = 3 x 0.65 = 1.95;
	// confidence = 1.95 / 3.45; affinity = 0.65 x (2.483 + 1.682 + 0.881) = 3.280;
	// the community rating is ~7: steadied = 7 + 2 x 3.280 / 3.45.
	s := p.Score("m4")
	assert.InDelta(t, 7.682, s.Score, 0.01)
	assert.InDelta(t, 1.95/3.45, s.Confidence, 0.01)
	assert.InDelta(t, 0.65*5.0466, s.Affinity, 0.01)
	assert.InDelta(t, 7+2*0.65*5.0466/3.45, s.Steadied, 0.01)
	assert.Equal(t, s, p.Score("m4"), "a second ask answers the same")

	// One loved romance: E = 0.65, confidence 0.65 / 2.15, affinity 0.65 x 2.483,
	// steadied 7 + 2 x 1.614 / 2.15.
	r := p.Score("m12")
	assert.InDelta(t, 8.483, r.Score, 0.01)
	assert.InDelta(t, 0.65/2.15, r.Confidence, 0.01)
	assert.InDelta(t, 7+2*0.65*2.4833/2.15, r.Steadied, 0.01)
	assert.Greater(t, s.Steadied, r.Steadied, "three liked neighbours stand above one loved")

	// A title alike to nothing watched but the dislike: the score is low,
	// the evidence of one rating of 2, and it stands under everyone's rating:
	// affinity 0.65 x (2.075 - 6), steadied 7 - 2 x 2.551 / 2.15.
	h := p.Score("m22")
	assert.InDelta(t, 2.075, h.Score, 0.01)
	assert.Negative(t, h.Affinity)
	assert.InDelta(t, 7-2*0.65*3.925/2.15, h.Steadied, 0.01)

	// A title alike to nothing they watched is where everyone's rating puts it.
	a := p.Score("m31")
	assert.Zero(t, a.Affinity)
	assert.InDelta(t, 7.0, a.Steadied, 0.01)

	// A title the catalog does not hold scores nothing.
	assert.Equal(t, recommend.Scored{}, p.Score("m999"))

	// Fit to the space pool: the joint profile 0.65, two further seeds alike
	// at 0.4 or more add 0.2, less 0.5 x its likeness to the dislike x strength 1.
	pools := p.Pools(movies, recommend.KindMovie)
	space := pools[0]
	want := sameCluster + 0.2 - 0.5*p.Likeness("m4", "m21")
	assert.InDelta(t, want, p.Fit("m4", space), 1e-9)
	assert.Less(t, p.Fit("m12", space), 0.3, "a romance does not fit space")
	assert.Greater(t, p.Fit("m4", space), p.Fit("m4", pools[1]))
	assert.Less(t, p.DislikeFit("m21", pools[0]), 0.1, "the dislike is nothing like the space pool")
}

// TestRuledOutNeedsLikenessOfPointSix: a title that holds the dislike's
// keywords but the seeds' other features is alike to both under 0.6.
func TestRuledOutNeedsLikenessOfPointSix(t *testing.T) {
	ts := world()
	h := features("space", 50)
	h.Keywords = []string{"horror-a", "horror-b", "horror-c"}
	ts = append(ts, h)
	p := profile.Build(record(t, nil, base, 0), ts, nil, now)
	// To the dislike (horror): keywords 1.0 x 0.35 + era 0.05 = 0.40.
	// To the seeds (space): director 0.15 + franchise 0.10 + era 0.05 = 0.30.
	assert.InDelta(t, 0.40, p.Likeness("m50", "m21"), 1e-9)
	assert.InDelta(t, 0.30, p.Likeness("m50", "m1"), 1e-9)
	assert.False(t, p.RuledOut("m50"))
	assert.True(t, p.RuledOut("m23"))
}

func TestLedger(t *testing.T) {
	p := profile.Build(record(t, nil, base, 0), world(), nil, now)
	led := p.Ledger()
	t.Log("\n" + led)
	assert.Contains(t, led, "pool p")
	assert.Contains(t, led, "loved     m1")
	assert.Contains(t, led, "rated 10")
	assert.Contains(t, led, "dislikes\n  disliked  m21")
	assert.Contains(t, led, "t1 (2000)")
	assert.Less(t, indexOf(led, "pool p"), indexOf(led, "dislikes"))
	assert.Less(t, indexOf(led, "loved     m1"), indexOf(led, "liked     m2"), "strongest class first")
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestTitles(t *testing.T) {
	p := profile.Build(record(t, nil, base, 0), world(), nil, now)
	got := p.Titles(movies, recommend.KindMovie)
	assert.Len(t, got, 6+5+6+1, "every title there, watched or not: the space, romance, horror films and the R one")
	_, ok := p.Title("m1")
	assert.True(t, ok)
	_, ok = p.Title("m999")
	assert.False(t, ok)
}

// TestRememberKeepsPoolIDs: pool ids are stable between builds, names stay,
// and an id is never given again.
func TestRememberKeepsPoolIDs(t *testing.T) {
	ts := world()
	p1 := profile.Build(record(t, nil, base, 0), ts, nil, now)
	var mem memory.Record
	p1.Remember(&mem)
	require.Len(t, mem.Pools, 2)
	assert.Equal(t, 2, mem.NextPool)
	assert.Equal(t, now, mem.PoolsAt, "a build with no memory is a repair")

	spaceID := p1.Pools(movies, recommend.KindMovie)[0].ID
	space, ok := mem.Pool(spaceID)
	require.True(t, ok)
	space.Name, space.Ethos = "Cerebral sci-fi", "ideas over spectacle"

	// A day later, a new title watched in the space cluster, and a new cluster.
	tomorrow := now.Add(day)
	more := map[int64]int32{1: 10, 2: 9, 3: 8, 4: 9, 11: 10, 21: 2}
	p2 := profile.Build(record(t, nil, more, 0), ts, &mem, tomorrow)
	pools := p2.Pools(movies, recommend.KindMovie)
	require.Len(t, pools, 2)
	var got recommend.Pool
	for _, pl := range pools {
		if pl.ID == spaceID {
			got = pl
		}
	}
	require.Equal(t, spaceID, got.ID, "the pool keeps its id")
	assert.Equal(t, "Cerebral sci-fi", got.Name)
	assert.Equal(t, "ideas over spectacle", got.Ethos)
	assert.Len(t, got.Members, 4, "an incremental pass: the new title joined by fit")
	p2.Remember(&mem)
	assert.Equal(t, now, mem.PoolsAt, "not a repair: the grouping stands for a week")

	// The romance pool dissolves (nothing of it is watched now); a new one forms: its id is new.
	gone := map[int64]int32{1: 10, 2: 9, 3: 8, 4: 9, 21: 2}
	ts2 := append(world(), func() recommend.Title { x := features("western", 60); return x }())
	gone[60] = 10
	p3 := profile.Build(record(t, nil, gone, 0), ts2, &mem, tomorrow.Add(day))
	p3.Remember(&mem)
	var used []string
	for _, pl := range mem.Pools {
		used = append(used, pl.ID)
	}
	assert.NotContains(t, used, "p2", "the dissolved id is not given again")
	assert.Equal(t, 3, mem.NextPool)
	assert.Contains(t, used, "p3")

	// A week on the grouping is done again and matched by shared members.
	p4 := profile.Build(record(t, nil, gone, 0), ts2, &mem, now.Add(9*day))
	p4.Remember(&mem)
	assert.Equal(t, now.Add(9*day), mem.PoolsAt)
	kept, ok := mem.Pool(spaceID)
	require.True(t, ok, "the repair matched the pool to its standing id")
	assert.Equal(t, "Cerebral sci-fi", kept.Name)
}

// TestPinsStandThroughARepair: the model's move is applied by Build.
func TestPinsStandThroughARepair(t *testing.T) {
	mem := memory.Record{Pins: []memory.Pin{{Op: memory.PinMove, Title: "m3", To: "m11", At: now.Add(-day), Why: "the romance is the point"}}}
	p := profile.Build(record(t, nil, base, 0), world(), &mem, now)
	var with []string
	for _, pl := range p.Pools(movies, recommend.KindMovie) {
		for _, m := range pl.Members {
			if m.ID == "m3" {
				for _, x := range pl.Members {
					with = append(with, x.ID)
				}
			}
		}
	}
	assert.Contains(t, with, "m11", "m3 was moved to the pool of m11")
	assert.NotContains(t, with, "m1")
}

// countingKV counts whole-bucket reads.
type countingKV struct {
	events.KV
	entries atomic.Int32
}

func (c *countingKV) Entries(ctx context.Context) ([]events.Entry, error) {
	c.entries.Add(1)
	return c.KV.Entries(ctx)
}

func TestLoader(t *testing.T) {
	ctx := context.Background()
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(ctx, events.Default()))
	sig := bus.KV(events.BucketRecommendSignals)
	cat := &countingKV{KV: bus.KV(events.BucketRecommendCatalog)}
	memKV := bus.KV(events.BucketRecommendMemory)

	for _, ti := range world() {
		b, err := json.Marshal(ti)
		require.NoError(t, err)
		_, err = cat.Put(ctx, recommend.CatalogKey(ti.Kind, ti.TmdbID), b)
		require.NoError(t, err)
	}
	rec := record(t, nil, base, 0)
	b, err := json.Marshal(rec)
	require.NoError(t, err)
	_, err = sig.Put(ctx, signals.Key(9), b)
	require.NoError(t, err)

	l := &profile.Loader{Signals: sig, Catalog: cat, Memory: memKV}
	p, err := l.Load(ctx, 9, now)
	require.NoError(t, err)
	assert.Len(t, p.Pools(movies, recommend.KindMovie), 2)
	assert.Len(t, p.Titles(movies, recommend.KindMovie), 18)

	_, err = l.Load(ctx, 9, now.Add(30*time.Second))
	require.NoError(t, err)
	assert.Equal(t, int32(1), cat.entries.Load(), "two loads in 60 seconds scan the catalog once")
	_, err = l.Load(ctx, 9, now.Add(61*time.Second))
	require.NoError(t, err)
	assert.Equal(t, int32(2), cat.entries.Load())

	// Memory is read, and written back by Remember.
	store := memory.Store{KV: memKV}
	_, err = store.Update(ctx, 9, func(r *memory.Record) error {
		p.Remember(r)
		return nil
	})
	require.NoError(t, err)
	p2, err := l.Load(ctx, 9, now.Add(2*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, p.Pools(movies, recommend.KindMovie)[0].ID, p2.Pools(movies, recommend.KindMovie)[0].ID)

	// A person the feed has not met yet is an empty profile.
	empty, err := l.Load(ctx, 1234, now)
	require.NoError(t, err)
	assert.Empty(t, empty.Watched())
	assert.True(t, empty.Record().BuiltAt.IsZero())
	assert.NotEmpty(t, empty.Candidates(movies, recommend.KindMovie))
}

// TestScaleOfAPeople: the same rating means less to someone who gives it often.
func TestRatingOnThePersonsOwnScale(t *testing.T) {
	// Ten ratings of 9 and a rating of 7: centre = (90 + 7 + 30) / 16 ~ 7.94.
	r := map[int64]int32{}
	for n := int64(1); n <= 10; n++ {
		r[n] = 9
	}
	r[11] = 7
	ts := world()
	for n := int64(7); n <= 10; n++ {
		ts = append(ts, features("filler", n))
	}
	p := profile.Build(record(t, nil, r, 0), ts, nil, now)
	centre, spread, count := p.Scale()
	assert.InDelta(t, 127.0/16, centre, 1e-9)
	assert.Equal(t, 11, count)
	w, _ := p.Weight("m11")
	// weight = 6 + 2 x (7 - centre) / spread
	assert.InDelta(t, 6+2*(7-centre)/spread, w.Weight, 1e-9)
	assert.Less(t, w.Weight, 6.0, "a 3.5-star rating of someone who gives 4.5 is mildly against")
}

// TestSizeOfTheDesign: 600 watched titles and 2,500 candidates.
func TestSizeOfTheDesign(t *testing.T) {
	const clusters, perCluster, watchedPer = 40, 78, 15 // 3,120 titles, 600 watched
	rng := rand.New(rand.NewPCG(1, 2))
	vocab := func(prefix string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s%d", prefix, i)
		}
		return out
	}
	kws, gens, ppl := vocab("kw", 600), vocab("genre", 18), vocab("person", 500)
	type cl struct{ kw, gen, dir, cast []string }
	cls := make([]cl, clusters)
	for i := range cls {
		pick := func(from []string, n int) []string {
			var out []string
			for _, j := range rng.Perm(len(from))[:n] {
				out = append(out, from[j])
			}
			return out
		}
		cls[i] = cl{kw: pick(kws, 25), gen: pick(gens, 3), dir: pick(ppl, 3), cast: pick(ppl, 12)}
	}
	var titles []recommend.Title
	var watched []int64
	id := int64(1000)
	for ci, c := range cls {
		for k := range perCluster {
			id++
			ti := recommend.Title{
				ID: recommend.TitleID(recommend.KindMovie, id), Kind: recommend.KindMovie, TmdbID: id, Title: fmt.Sprint("t", id),
				Year: int32(1970 + rng.IntN(50)), Language: "en", Runtime: int32(80 + rng.IntN(80)),
				Genres: c.gen[:1+rng.IntN(3)], Directors: []string{c.dir[rng.IntN(3)]},
				Rating: 5 + rng.Float64()*4, Votes: int64(rng.IntN(20000)),
				OnServer: true, Section: movies, Certification: "PG-13",
			}
			for _, j := range rng.Perm(len(c.kw))[:14] {
				ti.Keywords = append(ti.Keywords, c.kw[j])
			}
			ti.Keywords = append(ti.Keywords, kws[rng.IntN(len(kws))])
			for _, j := range rng.Perm(len(c.cast))[:5] {
				ti.Cast = append(ti.Cast, c.cast[j])
			}
			if rng.IntN(3) == 0 {
				ti.Franchise = fmt.Sprintf("franchise-%d-%d", ci, rng.IntN(6))
			}
			for range 8 {
				ti.Similar = append(ti.Similar, recommend.TitleID(recommend.KindMovie, int64(1001+ci*perCluster+rng.IntN(perCluster))))
			}
			titles = append(titles, ti)
			if k < watchedPer {
				watched = append(watched, id)
			}
		}
	}
	require.Len(t, watched, 600)

	// 120 are rated, the rest played once; MaxUnrated keeps 500, so 480 + 120.
	in := signals.Input{Items: map[string]signals.Item{}}
	rated := map[int64]bool{}
	for i, n := range watched {
		if i%5 == 0 {
			rated[n] = true
		}
	}
	for i, n := range watched {
		it := item(n, recommend.KindMovie)
		in.Items[it.ID()] = it
		at := now.Add(-time.Duration(i%700) * day)
		in.Plays = append(in.Plays, signals.Play{ID: it.ID(), At: at})
		if rated[n] {
			in.Standings = append(in.Standings, signals.Standing{ID: it.ID(), Rated: true, Rating: int32(2 + rng.IntN(9)), RatedAt: at, Count: 1, LastAt: at})
		}
	}
	rec := signals.Build(signals.Record{Account: 9}, in, now)
	require.Len(t, rec.Entries, 600)

	start := time.Now()
	p := profile.Build(rec, titles, nil, now)
	built := time.Since(start)
	cands := p.Candidates(movies, recommend.KindMovie)
	var steady float64
	for _, c := range cands {
		steady += p.Score(c).Steadied
	}
	pools := p.Pools(movies, recommend.KindMovie)
	for _, c := range cands[:500] {
		for _, pl := range pools[:min(len(pools), 5)] {
			steady += p.Fit(c, pl)
		}
	}
	total := time.Since(start)
	t.Logf("%d watched, %d candidates, %d pools: Build %v, then Score of every candidate and Fit of 500 to 5 pools: %v in all (steadied sum %.0f)",
		len(p.Watched()), len(cands), len(pools), built, total, steady)
	assert.Len(t, p.Watched(), 600)
	assert.GreaterOrEqual(t, len(cands), 2400)
	assert.NotEmpty(t, pools)
	// The race detector slows this several times over, and by how much
	// depends on what else the machine runs; the bound is for a plain build.
	if !raceDetector {
		assert.Less(t, total, 10*time.Second)
	}
}
