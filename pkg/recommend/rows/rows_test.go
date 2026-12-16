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
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

// panelWatches is a person with two seeds in each of two taste pools.
func panelWatches() []rt.Watch {
	return []rt.Watch{
		{ID: rt.ID("crime", 0), DaysAgo: 30, Rating: 10},
		{ID: rt.ID("crime", 1), DaysAgo: 5, Rating: 10},
		{ID: rt.ID("scifi", 0), DaysAgo: 20, Rating: 9},
		{ID: rt.ID("scifi", 1), DaysAgo: 25, Rating: 10},
		{ID: rt.ID("comedy", 0), DaysAgo: 40, Rating: 3},
	}
}

func input(rowsN, limit int, ws ...rt.Watch) rows.Input {
	return rows.Input{Taste: rt.Profile(true, nil, ws...), Declared: rt.Declared(rowsN, limit), Managed: true, Now: rt.Now}
}

func keys(rs []recommend.Row) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Key)
	}
	return out
}

func idsOf(r recommend.Row) []string {
	var out []string
	for _, p := range r.Picks {
		out = append(out, recommend.TitleID(p.Kind, p.TmdbID))
	}
	return out
}

func TestSlotsSpendTheDeclaredRows(t *testing.T) {
	for _, tc := range []struct {
		rows   int
		next   bool
		panels int
	}{
		{0, false, 0}, {1, false, 0}, {2, false, 1}, {3, true, 1}, {4, true, 2}, {10, true, 8}, {11, true, 8},
	} {
		next, panels, far := rows.Slots(tc.rows)
		assert.Equal(t, tc.next, next, "rows=%d next", tc.rows)
		assert.Equal(t, tc.panels, panels, "rows=%d panels", tc.rows)
		assert.False(t, far, "Something different is not reserved")
	}
}

func TestAPersonWhoIsNotManagedHasNoRows(t *testing.T) {
	in := input(6, 12, panelWatches()...)
	in.Managed = false
	res := rows.Make(in)
	assert.Empty(t, res.Rows)
	assert.Empty(t, res.Left)
}

func TestEveryRowHasAtLeastMinRowPicksAndATitleIsOnOneRow(t *testing.T) {
	for _, n := range []int{2, 3, 6, 10} {
		res := rows.Make(input(n, 20, panelWatches()...))
		require.NotEmpty(t, res.Rows, "rows=%d", n)
		assert.LessOrEqual(t, len(res.Rows), n-1, "Top picks has the first row")
		seen := map[string]string{}
		for _, r := range res.Rows {
			assert.GreaterOrEqual(t, len(r.Picks), recommend.MinRowPicks, "%s", r.Key)
			assert.LessOrEqual(t, len(r.Picks), 20)
			for i, p := range r.Picks {
				assert.Equal(t, i+1, p.Rank)
				id := recommend.TitleID(p.Kind, p.TmdbID)
				assert.Empty(t, seen[id], "%s is on %s and %s", id, seen[id], r.Key)
				seen[id] = r.Key
			}
		}
	}
}

func TestTopPicksTitlesAreClaimedAndSoOnNoOtherRow(t *testing.T) {
	base := rows.Make(input(6, 20, panelWatches()...))
	require.NotEmpty(t, base.Rows)
	top := slices.Clone(base.Rows[0].Picks[:3])
	in := input(6, 20, panelWatches()...)
	in.Top = top
	res := rows.Make(in)
	for _, r := range res.Rows {
		for _, p := range top {
			assert.NotContains(t, idsOf(r), recommend.TitleID(p.Kind, p.TmdbID), "%s", r.Key)
		}
	}
}

func TestSeedPanelsComeInOrderOfTheMostRecentlyWatchedSeed(t *testing.T) {
	res := rows.Make(input(6, 12, panelWatches()...))
	ks := keys(res.Rows)
	require.Equal(t, "next", ks[0])
	panels := ks[1:]
	require.GreaterOrEqual(t, len(panels), 2)
	for _, k := range panels {
		assert.True(t, strings.HasPrefix(k, "seed-"), k)
	}
	assert.Equal(t, "seed-"+rt.ID("crime", 1), panels[0], "the crime film watched 5 days ago is the freshest seed")
	for _, r := range res.Rows[1:] {
		assert.GreaterOrEqual(t, len(r.Picks), 6, "a new panel needs six neighbours")
		assert.LessOrEqual(t, len(r.Picks), 12, "a panel holds twelve")
		assert.Contains(t, r.Title, "Because you liked")
	}
}

func TestAPanelIsOrderedByLikenessTimesTheSteadiedScore(t *testing.T) {
	in := input(6, 12, panelWatches()...)
	res := rows.Make(in)
	panel := res.Rows[1]
	seed := strings.TrimPrefix(panel.Key, "seed-")
	score := func(id string) float64 {
		return in.Taste.Likeness(seed, id) * in.Taste.Score(id).Steadied
	}
	ids := idsOf(panel)
	for i := 1; i < len(ids); i++ {
		assert.GreaterOrEqual(t, score(ids[i-1]), score(ids[i]), "%s before %s", ids[i-1], ids[i])
	}
}

func TestAPoolWithThreeSeedsHasOnePanelInPlaceOfItsSeedsPanels(t *testing.T) {
	ws := []rt.Watch{
		{ID: rt.ID("crime", 0), DaysAgo: 30, Rating: 10},
		{ID: rt.ID("crime", 1), DaysAgo: 20, Rating: 10},
		{ID: rt.ID("crime", 2), DaysAgo: 12, Rating: 10},
		{ID: rt.ID("crime", 3), DaysAgo: 6, Rating: 10},
		{ID: rt.ID("scifi", 0), DaysAgo: 60, Rating: 9},
	}
	res := rows.Make(input(6, 12, ws...))
	var pools, seeds int
	for _, r := range res.Rows {
		switch {
		case strings.HasPrefix(r.Key, "pool-"):
			pools++
			assert.NotEmpty(t, r.Pool)
		case strings.HasPrefix(r.Key, "seed-"):
			seeds++
		}
	}
	assert.Equal(t, 1, pools, "%v", keys(res.Rows))
	for _, r := range res.Rows {
		if strings.HasPrefix(r.Key, "seed-") {
			for _, c := range []int{0, 1, 2, 3} {
				assert.NotEqual(t, "seed-"+rt.ID("crime", c), r.Key, "the pool's seeds have no panel of their own")
			}
		}
	}
}

func TestAPoolWithFourSeedsTakesTheNameInTheRegistry(t *testing.T) {
	ws := []rt.Watch{
		{ID: rt.ID("crime", 0), DaysAgo: 30, Rating: 10},
		{ID: rt.ID("crime", 1), DaysAgo: 20, Rating: 10},
		{ID: rt.ID("crime", 2), DaysAgo: 12, Rating: 10},
		{ID: rt.ID("crime", 3), DaysAgo: 6, Rating: 10},
	}
	prof := rt.Profile(true, nil, ws...)
	pools := prof.Pools(rt.Section, recommend.KindMovie)
	require.NotEmpty(t, pools)
	var named string
	for _, p := range pools {
		if len(p.Seeds()) >= rows.PoolNameFrom {
			named = p.ID
		}
	}
	require.NotEmpty(t, named, "four crime seeds make one pool")
	mem := &memory.Record{}
	prof.Remember(mem)
	mp, ok := mem.Pool(named)
	require.True(t, ok)
	mp.Name = "Slow-burn crime"
	prof = rt.Profile(true, mem, ws...)
	res := rows.Make(rows.Input{Taste: prof, Declared: rt.Declared(6, 12), Managed: true, Now: rt.Now})
	var titles []string
	for _, r := range res.Rows {
		titles = append(titles, r.Title)
	}
	assert.Contains(t, titles, "Slow-burn crime")
}

func TestUpNextFollowsWhatWasWatchedLately(t *testing.T) {
	res := rows.Make(input(3, 20, rt.Loved()...))
	require.Equal(t, []string{"next"}, keys(res.Rows[:1]))
	next := res.Rows[0]
	assert.Equal(t, "Up next", next.Title)
	assert.GreaterOrEqual(t, len(next.Picks), recommend.MinRowPicks)
	assert.Equal(t, rt.ID("scifi", 2), res.Recent[0], "the most recent first")
	per := map[string]int{}
	for _, p := range next.Picks {
		assert.NotEmpty(t, p.Reason)
		per[p.Reason]++
	}
	for reason, n := range per {
		if strings.HasPrefix(reason, "After ") {
			assert.LessOrEqual(t, n, rows.NextPerTitle, reason)
		}
	}
	for _, id := range res.Recent {
		assert.NotContains(t, idsOf(next), id, "what was watched is not up next")
	}
}

// seriesInput is a person of the series library who watched every episode
// of Show 0's two seasons, the last of them lastDays ago, and rated it; a
// third season arrived arrivedDays ago. They finished Show 1 five days ago,
// so there is something recent for an Up next to be made from. It is built
// as the feed builds it; the library holds six more shows than the catalog's.
func seriesInput(lastDays, arrivedDays float64, rating int32) rows.Input {
	titles := rt.Catalog()
	for i := range 6 {
		n := int64(404 + i)
		titles = append(titles, recommend.Title{
			ID: recommend.TitleID(recommend.KindSeries, n), Kind: recommend.KindSeries, TmdbID: n, TvdbID: 9000 + n,
			Title: fmt.Sprintf("Show %d", n-400), Year: 2019, Genres: []string{"drama"}, Keywords: []string{"family"},
			Runtime: 45, Language: "en", Rating: 7.5, Votes: 4000, OnServer: true, Name: fmt.Sprintf("show-%d", n-400), Section: rt.Shows,
		})
	}
	byID := map[string]recommend.Title{}
	for _, ti := range titles {
		byID[ti.ID] = ti
	}
	at := func(days float64) time.Time { return rt.Now.Add(-time.Duration(days * float64(rt.Day))) }
	old, fresh := recommend.TitleID(recommend.KindSeries, 400), recommend.TitleID(recommend.KindSeries, 401)
	in := signals.Input{
		Items:   map[string]signals.Item{},
		Held:    map[string]map[int32]int32{old: {1: 5, 2: 5, 3: 4}, fresh: {1: 3}},
		Arrived: map[string]map[int32]time.Time{old: {1: at(400), 2: at(300), 3: at(arrivedDays)}, fresh: {1: at(100)}},
	}
	for _, id := range []string{old, fresh} {
		ti := byID[id]
		in.Items[id] = signals.Item{Kind: ti.Kind, Name: ti.Name, TmdbID: ti.TmdbID, TvdbID: ti.TvdbID, Title: ti.Title, Year: ti.Year}
	}
	for season := int32(1); season <= 2; season++ {
		for ep := int32(1); ep <= 5; ep++ {
			in.Plays = append(in.Plays, signals.Play{ID: old, Season: season, Episode: ep, At: at(lastDays + float64(16-5*season-ep))})
		}
	}
	for ep := int32(1); ep <= 3; ep++ {
		in.Plays = append(in.Plays, signals.Play{ID: fresh, Season: 1, Episode: ep, At: at(5)})
	}
	in.Standings = []signals.Standing{
		{ID: old, Rated: true, Rating: rating, RatedAt: at(lastDays)},
		{ID: fresh, Rated: true, Rating: 8, RatedAt: at(5)},
	}
	rec := signals.Build(signals.Record{Account: rt.Account, Username: "owner", Owner: true, Managed: true}, in, rt.Now)
	d := rt.Declared(3, 20)
	d.Section, d.Kind = rt.Shows, recommend.KindSeries
	return rows.Input{Taste: profile.Build(rec, titles, nil, rt.Now), Declared: d, Managed: true, Now: rt.Now}
}

func TestANewSeasonOfASeriesWatchedThroughIsUpNext(t *testing.T) {
	res := rows.Make(seriesInput(40, 5, 9))
	require.NotEmpty(t, res.Rows)
	next := res.Rows[0]
	require.Equal(t, "next", next.Key)
	require.GreaterOrEqual(t, len(next.Picks), recommend.MinRowPicks)
	assert.EqualValues(t, 400, next.Picks[0].TmdbID, "what follows comes before what is nearest")
	assert.Equal(t, "A new season of Show 0", next.Picks[0].Reason)
	for _, p := range next.Picks[1:] {
		assert.NotEqualValues(t, 400, p.TmdbID)
	}

	on := func(in rows.Input) bool {
		for _, r := range rows.Make(in).Rows {
			for _, p := range r.Picks {
				if p.TmdbID == 400 && p.Kind == recommend.KindSeries {
					return true
				}
			}
		}
		return false
	}
	assert.False(t, on(seriesInput(50, 31, 9)), "a season that arrived more than NewSeasonWithin ago is no news")
	assert.False(t, on(seriesInput(40, 5, 2)), "nor is one of a series they disliked")
	assert.False(t, on(seriesInput(40, 60, 9)), "nor one that was there before they stopped")
}

func TestUpNextIsLeftOutWhenItWouldHaveFewerThanFourTitles(t *testing.T) {
	in := input(3, 3, rt.Loved()...)
	res := rows.Make(in)
	for _, r := range res.Rows {
		assert.NotEqual(t, "next", r.Key)
	}
}

func TestATitleLeavesUpNextAfterFourteenDaysAndRestsThirtyDays(t *testing.T) {
	in := input(3, 20, rt.Loved()...)
	first := rows.Make(in)
	require.Equal(t, "next", first.Rows[0].Key)
	stale := first.Rows[0].Picks[0]
	id := recommend.TitleID(stale.Kind, stale.TmdbID)

	was := rows.Standing{"next": {}}
	for _, p := range first.Rows[0].Picks {
		was["next"][recommend.TitleID(p.Kind, p.TmdbID)] = rt.Now.Add(-time.Hour)
	}
	was["next"][id] = rt.Now.Add(-15 * rt.Day)
	in.Was = was
	second := rows.Make(in)
	require.NotEmpty(t, second.Rows)
	assert.NotContains(t, idsOf(second.Rows[0]), id)
	assert.Contains(t, second.Left, id)
	assert.Equal(t, rt.Now, second.Left[id])

	in.Was = rows.Standing{rows.LeftKey: {id: rt.Now.Add(-29 * rt.Day)}}
	assert.NotContains(t, idsOf(rows.Make(in).Rows[0]), id, "still resting at 29 days")
	in.Was = rows.Standing{rows.LeftKey: {id: rt.Now.Add(-31 * rt.Day)}}
	res := rows.Make(in)
	assert.NotContains(t, res.Left, id, "the rest is over")
}

func TestAWatchedTitleLeavesAtTheNextForming(t *testing.T) {
	before := rows.Make(input(3, 20, rt.Loved()...))
	require.Equal(t, "next", before.Rows[0].Key)
	watched := before.Rows[0].Picks[0]
	id := recommend.TitleID(watched.Kind, watched.TmdbID)
	ws := append(slices.Clone(rt.Loved()), rt.Watch{ID: id, DaysAgo: 0.5, Rating: 8})
	after := rows.Make(input(3, 20, ws...))
	for _, r := range after.Rows {
		assert.NotContains(t, idsOf(r), id)
	}
}

func TestADroppedTitleStaysOffItsRowForDropRest(t *testing.T) {
	in := input(3, 20, rt.Loved()...)
	first := rows.Make(in)
	id := recommend.TitleID(first.Rows[0].Picks[0].Kind, first.Rows[0].Picks[0].TmdbID)
	key := "next/" + id

	in.Was = rows.Standing{rows.LeftKey: {key: rt.Now.Add(-29 * rt.Day)}}
	res := rows.Make(in)
	assert.NotContains(t, idsOf(res.Rows[0]), id)
	assert.Contains(t, res.Left, key, "still kept")

	in.Was = rows.Standing{rows.LeftKey: {key: rt.Now.Add(-31 * rt.Day)}}
	res = rows.Make(in)
	assert.NotContains(t, res.Left, key, "forgotten after DropRest")
}

func TestOrderKeepsTheModelsOrderAndReasonsAndOnlyFillsWhatLeft(t *testing.T) {
	in := input(3, 20, rt.Loved()...)
	formed := rows.Make(in)
	row := formed.Rows[0]
	require.GreaterOrEqual(t, len(row.Picks), 6)
	ids := idsOf(row)

	// The model put the last four first, with its own reasons.
	chosen := []string{ids[len(ids)-1], ids[len(ids)-2], ids[len(ids)-3], ids[len(ids)-4]}
	mod := rows.Modelled{}
	reversed := row
	reversed.Picks = nil
	for _, id := range chosen {
		for _, p := range row.Picks {
			if recommend.TitleID(p.Kind, p.TmdbID) == id {
				p.Reason = "model says " + id
				reversed.Picks = append(reversed.Picks, p)
			}
		}
		mod.Mark("next", id)
	}
	mem := &memory.Record{}
	rows.Remember(mem, "uid-top", rows.Result{Rows: []recommend.Row{reversed}, Left: formed.Left}, mod, rt.Now)

	// Next settle: one of the model's titles was watched, so it left.
	gone := chosen[1]
	ws := append(slices.Clone(rt.Loved()), rt.Watch{ID: gone, DaysAgo: 0.5, Rating: 8})
	again := rows.Make(rows.Input{
		Taste: rt.Profile(true, nil, ws...), Declared: rt.Declared(3, 20), Managed: true, Now: rt.Now,
		Was: rows.StandingOf(mem.Rows["uid-top"]),
	})
	ordered, modelled := rows.Order(again.Rows, mem.Rows["uid-top"])
	require.Equal(t, "next", ordered[0].Key)
	got := idsOf(ordered[0])
	want := []string{chosen[0], chosen[2], chosen[3]}
	require.GreaterOrEqual(t, len(got), len(want))
	assert.Equal(t, want, got[:3], "the model's order, without what left")
	for i, id := range want {
		assert.Equal(t, "model says "+id, ordered[0].Picks[i].Reason)
		assert.True(t, modelled["next/"+id])
		assert.Equal(t, i+1, ordered[0].Picks[i].Rank)
	}
	for _, p := range ordered[0].Picks[3:] {
		assert.False(t, modelled["next/"+recommend.TitleID(p.Kind, p.TmdbID)], "what fills is the planner's")
	}
}

func TestRememberKeepsWhenATitleCameForgetsGoneRowsAndWritesWhatLeft(t *testing.T) {
	res := rows.Make(input(6, 12, panelWatches()...))
	require.GreaterOrEqual(t, len(res.Rows), 3)
	mem := &memory.Record{}
	earlier := rt.Now.Add(-3 * rt.Day)
	first := res
	rows.Remember(mem, "u", first, nil, earlier)
	for _, r := range res.Rows {
		require.Len(t, mem.Rows["u"][r.Key], len(r.Picks))
		assert.Equal(t, earlier, mem.Rows["u"][r.Key][0].AddedAt)
	}
	// A seed panel carries its pool.
	for _, r := range res.Rows {
		if r.Pool != "" {
			assert.Equal(t, []string{r.Pool}, mem.Rows["u"][r.Key][0].Basis)
		}
	}

	// A later forming with the first row dropped and one title marked.
	later := rows.Result{Rows: res.Rows[:2], Left: map[string]time.Time{"x": rt.Now}}
	mod := rows.Modelled{}
	mod.Mark(later.Rows[0].Key, recommend.TitleID(later.Rows[0].Picks[0].Kind, later.Rows[0].Picks[0].TmdbID))
	rows.Remember(mem, "u", later, mod, rt.Now)
	assert.Equal(t, earlier, mem.Rows["u"][later.Rows[0].Key][0].AddedAt, "a title already there keeps when it came")
	assert.Contains(t, mem.Rows["u"][later.Rows[0].Key][0].Basis, rows.ModelBasis)
	assert.Empty(t, mem.Rows["u"][res.Rows[2].Key], "a row that is gone is forgotten")
	require.Len(t, mem.Rows["u"][rows.LeftKey], 1)
	assert.Equal(t, "x", mem.Rows["u"][rows.LeftKey][0].ID)
}
