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

package source

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
)

// The library of these tests, by position.
const (
	classic  = iota // liked by nearly everyone
	hit             // as well liked, and nothing like any other
	kin             // little known, alike to the classic and the small film
	small           // a small film the person loves
	cartoon         // a family film
	revenge         // an adults' film the cartoon's public also liked
	cartoon2        // another family film
	titles
)

func tasteLibrary(t *testing.T) *Library {
	t.Helper()
	near := func(pairs map[int]float32) []linear.Neighbor {
		row := make([]float32, titles)
		for i, v := range pairs {
			row[i] = v
		}
		return linear.Largest(row, titles)
	}
	crowd := [][]linear.Neighbor{
		classic:  near(map[int]float32{hit: .5, kin: .2}),
		hit:      near(map[int]float32{classic: .5}),
		kin:      near(map[int]float32{classic: .2, small: .3}),
		small:    near(map[int]float32{kin: .3, hit: .25}),
		cartoon:  near(map[int]float32{revenge: .4, cartoon2: .3}),
		revenge:  near(map[int]float32{cartoon: .4}),
		cartoon2: near(map[int]float32{cartoon: .3}),
	}
	alike := [][]linear.Neighbor{
		classic: near(map[int]float32{kin: .4}), hit: nil,
		kin: near(map[int]float32{classic: .4, small: .4}), small: near(map[int]float32{kin: .4}),
		cartoon: near(map[int]float32{cartoon2: .5, revenge: .5}), revenge: near(map[int]float32{cartoon: .5}),
		cartoon2: near(map[int]float32{cartoon: .5}),
	}
	table := func(name string, rows [][]linear.Neighbor) *linear.Table {
		tb, err := linear.NewTable(name, titles, rows)
		require.NoError(t, err)
		return tb
	}
	m, err := linear.New(time.Unix(0, 0), []int32{1, 2, 3, 4, 5, 6, 7},
		[]uint32{classic: 80_000, hit: 70_000, kin: 4_000, small: 3_000, cartoon: 5_000, revenge: 5_000, cartoon2: 5_000},
		table(linear.EASE, crowd), table(linear.Walk, crowd), table(linear.Content, alike))
	require.NoError(t, err)
	var ts []recommend.Title
	for i := range titles {
		x := recommend.Title{Kind: recommend.KindMovie, TmdbID: int64(i + 1)}
		switch i {
		case cartoon, cartoon2:
			x.Certification, x.Genres = "PG", []string{"Family"}
		case revenge:
			x.Certification = "R"
		}
		ts = append(ts, x)
	}
	return NewLibrary(m, recommend.KindMovie, ts, time.Time{})
}

func order(l *Library, o Options, positives ...int) []int {
	p := Person{Positives: positives, Candidates: make([]bool, l.Len())}
	for i := range p.Candidates {
		p.Candidates[i] = true
	}
	for _, i := range positives {
		p.Candidates[i] = false
	}
	v := l.Gather(o, p, l.NewScratch())
	var out []int
	for _, k := range Top(v.Crowd, p.Candidates, l.Len(), nil, true) {
		out = append(out, Position(k))
	}
	return out
}

// TestATasteIsNotWhatEveryoneLikes is the owner's report of 2026-12-31: The
// Godfather "means you like Star Wars and The Matrix". The film as well liked
// and nothing alike leads by the crowd alone, which "more like this" keeps,
// and does not in a taste.
func TestATasteIsNotWhatEveryoneLikes(t *testing.T) {
	l := tasteLibrary(t)
	assert.Equal(t, []int{hit, kin}, order(l, DefaultOptions(), classic))
	assert.Equal(t, []int{kin, hit}, order(l, TasteOptions(), classic))
}

// TestAFamiliarFavouriteCountsForLess holds a positive's weight: a film nearly
// everyone likes says less of a person than a small one does.
func TestAFamiliarFavouriteCountsForLess(t *testing.T) {
	l := tasteLibrary(t)
	weights := func(o Options) []float32 {
		p := Person{Positives: []int{classic, small}, Candidates: make([]bool, l.Len())}
		return append([]float32(nil), l.Gather(o, p, l.NewScratch()).Weights...)
	}
	assert.Equal(t, []float32{1, 1}, weights(DefaultOptions()))
	got := weights(TasteOptions())
	assert.InDelta(t, 1, got[1], 1e-6, "no more liked than most of the library")
	assert.InDelta(t, .25, got[0], .001, "sixteen times the middle title's likes, at a half power")
}

// TestAFamilyFilmDoesNotSpeakForAnAdultsOne is the Kill Bill of a family
// list: its likeness and its crowd are both there, and the audience is not.
func TestAFamilyFilmDoesNotSpeakForAnAdultsOne(t *testing.T) {
	l := tasteLibrary(t)
	assert.Equal(t, []int{revenge, cartoon2}, order(l, DefaultOptions(), cartoon))
	assert.Equal(t, []int{cartoon2}, order(l, TasteOptions(), cartoon))
	assert.Equal(t, []int(nil), order(l, TasteOptions(), revenge), "nor the other way round")
}

// TestSpeaksRisesWithLikeness holds the numbers between.
func TestSpeaksRisesWithLikeness(t *testing.T) {
	l, o := tasteLibrary(t), TasteOptions()
	assert.InDelta(t, 1, l.Speaks(o, classic, kin), 1e-6)
	assert.InDelta(t, o.Unalike, l.Speaks(o, classic, hit), 1e-6)
	assert.InDelta(t, 1, l.Speaks(DefaultOptions(), classic, hit), 1e-6, "more like this reads the crowd alone")
	assert.InDelta(t, .55, l.spoken(o, classic, kin, o.Alike/2), 1e-6)
}

func TestATinyFollowingIsNotLiftedToTheTop(t *testing.T) {
	o := TasteOptions()
	assert.InDelta(t, o.discount(discountFloor), o.discount(3), 1e-9)
	assert.Greater(t, o.discount(1_000), o.discount(50_000))
}

func TestGatherOfATasteAllocatesNothing(t *testing.T) {
	l := tasteLibrary(t)
	p := Person{Positives: []int{classic, small, cartoon}, Candidates: make([]bool, l.Len())}
	s, o := l.NewScratch(), TasteOptions()
	assert.Zero(t, testing.AllocsPerRun(20, func() { l.Gather(o, p, s) }))
}
