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

package window_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/window"
	"github.com/mediactl/clustarr/test/recommendtest"
)

func TestTopFillsTheSizeFromTheWholeLibraryInScoreOrder(t *testing.T) {
	p := recommendtest.Profile(false, nil, recommendtest.Loved()...)
	for _, size := range []int{10, window.UpdateSize} {
		w := window.Top(p, recommendtest.Section, recommend.KindMovie, size, nil)
		assert.False(t, w.Thin)
		assert.LessOrEqual(t, len(w.Entries), size)
		assert.NotEmpty(t, w.Entries)
		ids := w.IDs()
		assert.Len(t, slices.Compact(slices.Sorted(slices.Values(ids))), len(ids), "a title is in the window once")
		for i := 1; i < len(w.Entries); i++ {
			assert.GreaterOrEqual(t, w.Entries[i-1].Steadied, w.Entries[i].Steadied, "best first")
		}
		for _, e := range w.Entries {
			assert.False(t, p.Seen(e.ID), "%s was watched or touched and is not a candidate", e.ID)
			assert.NotEmpty(t, e.Source)
		}
	}
	// 66 films, 9 touched: most of the update size is filled.
	w := window.Top(p, recommendtest.Section, recommend.KindMovie, window.UpdateSize, nil)
	assert.Greater(t, len(w.Entries), 40)
	assert.LessOrEqual(t, len(w.Entries), window.UpdateSize)
}

func TestTopDefaultsTheSizeAndLeavesOutSkipped(t *testing.T) {
	p := recommendtest.Profile(false, nil, recommendtest.Loved()...)
	all := window.Top(p, recommendtest.Section, recommend.KindMovie, 0, nil)
	require.NotEmpty(t, all.Entries)
	assert.LessOrEqual(t, len(all.Entries), window.UpdateSize)
	gone := all.Entries[0].ID
	w := window.Top(p, recommendtest.Section, recommend.KindMovie, 0, func(id string) bool { return id == gone })
	assert.NotContains(t, w.IDs(), gone)
}

func TestTopCrimeLoverIsShownCrimeFirst(t *testing.T) {
	p := recommendtest.Profile(false, nil, recommendtest.Loved()...)
	w := window.Top(p, recommendtest.Section, recommend.KindMovie, 10, nil)
	crime := 0
	for _, e := range w.Entries[:5] {
		if strings.HasPrefix(e.ID, "m1") {
			crime++
		}
	}
	assert.GreaterOrEqual(t, crime, 3, "the best of a person who loves crime films is crime films: %v", w.IDs())
}

func TestTopFranchiseNextAndArrivals(t *testing.T) {
	titles := recommendtest.Catalog()
	// One crime film arrived last week.
	for i := range titles {
		if titles[i].ID == recommendtest.ID("crime", 20) {
			titles[i].AddedAt = recommendtest.Now.Add(-3 * recommendtest.Day)
		}
	}
	rec := recommendtest.Record(false, titles, recommendtest.Loved()...)
	p := profile.Build(rec, titles, nil, recommendtest.Now)
	w := window.Top(p, recommendtest.Section, recommend.KindMovie, 40, nil)
	sources := map[string]int{}
	for _, e := range w.Entries {
		sources[e.Source]++
	}
	assert.Positive(t, sources[window.SourceFranchise], "the next film of a liked franchise has its quota: %v", sources)
	assert.LessOrEqual(t, sources[window.SourceFranchise], 4)
	assert.LessOrEqual(t, sources[window.SourceBetween], 8)
	assert.LessOrEqual(t, sources[window.SourceArrival], 6)
	assert.Contains(t, w.IDs(), recommendtest.ID("crime", 20), "a well-scored new arrival is in the window")
}

// TestTopHoldsOnlyWhatTheRecordSpeaksFor: a person who finished five crime
// films, in a library whose crime films everyone rates low. By score alone
// the window was the other shelves, as it was on talos, 2026-12-29, where a
// fifth of the model's picks were titles it had to search the library for.
// Now a title is in the window only for a reason in the person, so the other
// shelves, which nothing they watched resembles, are not in it however well
// they are rated.
func TestTopHoldsOnlyWhatTheRecordSpeaksFor(t *testing.T) {
	titles := recommendtest.Catalog()
	for i := range titles {
		if strings.HasPrefix(titles[i].Title, "crime") {
			titles[i].Rating = 2
		} else {
			titles[i].Rating = 9
		}
	}
	var watched []recommendtest.Watch
	for n := range 5 {
		watched = append(watched, recommendtest.Watch{ID: recommendtest.ID("crime", n), DaysAgo: float64(40 - n)})
	}
	p := profile.Build(recommendtest.Record(false, titles, watched...), titles, nil, recommendtest.Now)
	w := window.Top(p, recommendtest.Section, recommend.KindMovie, 20, nil)
	require.False(t, w.Thin)
	require.Len(t, w.Entries, 20)
	alike := 0
	for _, e := range w.Entries {
		assert.True(t, strings.HasPrefix(e.ID, "m1"), "%s: what the record speaks for is crime", e.ID)
		assert.True(t, p.Reasoned(e.ID), e.ID)
		if e.Source == window.SourceAlike {
			alike++
			assert.Positive(t, e.Affinity)
		}
	}
	assert.Equal(t, 5, alike, "a quarter of 20 places")

	// Nothing they watched resembles a title: a person whose record speaks
	// for nothing has no window at all, not the library's best.
	none := profile.Build(recommendtest.Record(false, titles), titles, nil, recommendtest.Now)
	assert.Empty(t, window.Top(none, recommendtest.Section, recommend.KindMovie, 20, nil).Entries)
}

// TestTopThinWindowHoldsNoTitleWithoutAReason: a person who rated one film
// is thin; their window is the titles that film speaks for, and neither the
// library's best rated nor its newest.
func TestTopThinWindowHoldsNoTitleWithoutAReason(t *testing.T) {
	titles := recommendtest.Catalog()
	for i := range titles {
		if titles[i].ID == recommendtest.ID("comedy", 9) {
			titles[i].AddedAt = recommendtest.Now.Add(-time.Hour)
			titles[i].Rating = 9.9
			titles[i].Votes = 90000
		}
	}
	rec := recommendtest.Record(false, titles, recommendtest.Watch{ID: recommendtest.ID("crime", 0), DaysAgo: 5, Rating: 9})
	p := profile.Build(rec, titles, nil, recommendtest.Now)
	w := window.Top(p, recommendtest.Section, recommend.KindMovie, 10, nil)
	assert.True(t, w.Thin)
	require.NotEmpty(t, w.Entries)
	for _, e := range w.Entries {
		assert.Equal(t, window.SourceThin, e.Source)
		assert.True(t, p.Reasoned(e.ID), "%s has a reason in the person", e.ID)
		assert.Positive(t, e.Affinity)
	}
	assert.NotContains(t, w.IDs(), recommendtest.ID("comedy", 9), "the newest and best rated title is no reason")
	assert.NotContains(t, w.IDs(), recommendtest.ID("crime", 0))
	for i := 1; i < len(w.Entries); i++ {
		assert.GreaterOrEqual(t, w.Entries[i-1].Affinity, w.Entries[i].Affinity, "the record speaks for them in order")
	}
}

// TestTopThinWindowReadsARatingByItsVotes: three people rating a film 10 do
// not make it the library's best.
func TestTopThinWindowOfAPersonWithNothingIsEmpty(t *testing.T) {
	titles := recommendtest.Catalog()
	p := profile.Build(recommendtest.Record(false, titles), titles, nil, recommendtest.Now)
	w := window.Top(p, recommendtest.Section, recommend.KindMovie, 10, nil)
	require.True(t, w.Thin)
	assert.Empty(t, w.Entries, "the library's best rated is not a reason")
}

func TestLineAndHead(t *testing.T) {
	p := recommendtest.Profile(false, nil, recommendtest.Loved()...)
	w := window.Top(p, recommendtest.Section, recommend.KindMovie, 10, nil)
	e := w.Entries[0]
	title, ok := p.Title(e.ID)
	require.True(t, ok)

	head := window.Head(title)
	assert.True(t, strings.HasPrefix(head, title.ID+" · "+title.Title+" ("), head)
	assert.Contains(t, head, "min")
	assert.Contains(t, head, "R")
	assert.NotContains(t, head, "\n")

	line := window.Line(title, e, "new arrival")
	first, rest, found := strings.Cut(line, "\n")
	assert.Equal(t, head, first)
	require.True(t, found)
	assert.Contains(t, rest, "new arrival")
	if e.Confidence > 0 {
		assert.Contains(t, rest, "score ")
	}
	if e.Pool != "" {
		assert.Contains(t, rest, "fits "+e.Pool)
	}

	bare := window.Line(title, window.Entry{ID: e.ID}, "")
	assert.NotContains(t, bare, "\n", "no facts, no second line")

	noYear := title
	noYear.Year = 0
	assert.NotContains(t, window.Head(noYear), "(")
}
