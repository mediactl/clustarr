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

package likeness_test

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/likeness"
)

func movie(n int64) recommend.Title {
	return recommend.Title{ID: recommend.TitleID(recommend.KindMovie, n), Kind: recommend.KindMovie, TmdbID: n, Title: fmt.Sprintf("Film %d", n)}
}

// filler is n titles with a keyword of their own, so every other keyword's
// document frequency is set by the titles a test names.
func filler(n int, common ...string) []recommend.Title {
	var out []recommend.Title
	for i := range n {
		t := movie(int64(1000 + i))
		t.Keywords = append([]string{fmt.Sprintf("own-%d", i)}, common...)
		out = append(out, t)
	}
	return out
}

// idf is a term's weight in a catalog of n titles of which df hold it.
func idf(n, df int) float64 { return math.Log(1 + float64(n)/float64(df)) }

// genrePart is the genres' part: the idf of the genres in common over the
// idf of all of them and likeness.GenreSmooth.
func genrePart(both, all float64) float64 { return both / (all + likeness.GenreSmooth) }

func TestLikenessShares(t *testing.T) {
	a := movie(1)
	a.Genres = []string{"Drama", "Crime"}
	a.Keywords = []string{"heist", "betrayal", "city"}
	a.Directors = []string{"Michael Mann"}
	a.Franchise = "Collection F"
	a.Year, a.Language, a.Runtime = 2000, "en", 100
	b := a
	b.ID, b.TmdbID = recommend.TitleID(recommend.KindMovie, 2), 2

	// The catalog is the two and 8 others that share nothing, so a genre
	// both hold has a document frequency of 2 and one of them alone 1.
	const n = 10
	same := genrePart(2*idf(n, 2), 2*idf(n, 2))
	half := genrePart(idf(n, 2), idf(n, 2)+2*idf(n, 1))

	tests := []struct {
		name         string
		edit         func(a, b *recommend.Title)
		like, surfac float64
	}{
		{
			// keywords 1.0 x 0.35 + genres x 0.15 + director 1.0 x 0.15 + franchise 0.10 + era 1.0 x 0.05
			name: "identical but for the id", edit: func(a, b *recommend.Title) {},
			like: 0.35 + 0.15*same + 0.15 + 0.10 + 0.05,
			// the surface is the same without the 0.35, over 0.65
			surfac: (0.15*same + 0.15 + 0.10 + 0.05) / 0.65,
		},
		{
			// one lists the other as similar: the lists' 0.20 in full
			name: "one lists the other", edit: func(a, b *recommend.Title) { a.Similar = []string{b.ID} },
			like: 0.35 + 0.20 + 0.15*same + 0.15 + 0.10 + 0.05, surfac: (0.20 + 0.15*same + 0.15 + 0.10 + 0.05) / 0.65,
		},
		{
			// no shared keywords: only the surface is left
			name: "no keywords in common", edit: func(a, b *recommend.Title) { b.Keywords = []string{"other", "words"} },
			like: 0.15*same + 0.15 + 0.10 + 0.05, surfac: (0.15*same + 0.15 + 0.10 + 0.05) / 0.65,
		},
		{
			// genres {Drama, Crime} against {Drama, Thriller}: one of three in common
			name: "half the genres", edit: func(a, b *recommend.Title) { b.Genres = []string{"Drama", "Thriller"} },
			like: 0.35 + 0.15*half + 0.15 + 0.10 + 0.05, surfac: (0.15*half + 0.15 + 0.10 + 0.05) / 0.65,
		},
		{
			// the director is the whole of the people part: shared cast adds nothing to it
			name: "same director and three of the cast", edit: func(a, b *recommend.Title) {
				a.Cast, b.Cast = []string{"x", "y", "z"}, []string{"x", "y", "z"}
			},
			like: 0.35 + 0.15*same + 0.15 + 0.10 + 0.05, surfac: (0.15*same + 0.15 + 0.10 + 0.05) / 0.65,
		},
		{
			// no director in common: three shared leading cast are 0.4 of the people part
			name: "three of the cast and another director", edit: func(a, b *recommend.Title) {
				a.Cast, b.Cast = []string{"x", "y", "z"}, []string{"x", "y", "z"}
				b.Directors = []string{"Someone Else"}
			},
			like: 0.35 + 0.15*same + 0.15*0.4 + 0.10 + 0.05, surfac: (0.15*same + 0.15*0.4 + 0.10 + 0.05) / 0.65,
		},
		{
			// era: 25 years apart is half of the 0.4; language and runtime unchanged
			name: "25 years apart", edit: func(a, b *recommend.Title) { b.Year = 2025 },
			like: 0.35 + 0.15*same + 0.15 + 0.10 + 0.05*(0.2+0.3+0.3), surfac: (0.15*same + 0.15 + 0.10 + 0.05*0.8) / 0.65,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			x, y := a, b
			tt.edit(&x, &y)
			cat := append([]recommend.Title{x, y}, filler(n-2)...)
			ix := likeness.New(cat)
			assert.InDelta(t, tt.like, ix.Likeness(x.ID, y.ID), 1e-9)
			assert.InDelta(t, tt.surfac, ix.Surface(x.ID, y.ID), 1e-9)
			assert.InDelta(t, ix.Likeness(x.ID, y.ID), ix.Likeness(y.ID, x.ID), 1e-12, "symmetric")
		})
	}
}

// TestKeywordsCountInFullAtKeywordFull: two titles whose weighted keywords
// overlap by KeywordFull or more are as alike in theme as two that share
// them all, since two hands seldom tag alike; under it the theme side is the
// overlap's part of KeywordFull.
func TestKeywordsCountInFullAtKeywordFull(t *testing.T) {
	a, half, all, little := movie(1), movie(2), movie(3), movie(4)
	a.Keywords = []string{"k1", "k2"}
	half.Keywords = []string{"k1", "x2"}
	all.Keywords = []string{"k1", "k2"}
	little.Keywords = []string{"k2", "y1", "y2", "y3", "y4", "y5", "y6", "y7"}
	ix := likeness.New(append([]recommend.Title{a, half, all, little}, filler(6)...))
	assert.InDelta(t, 0.35, ix.Likeness(a.ID, all.ID), 1e-9)
	assert.InDelta(t, 0.35, ix.Likeness(a.ID, half.ID), 1e-9, "one keyword of two in common is over KeywordFull")
	l := ix.Likeness(a.ID, little.ID)
	assert.Greater(t, l, 0.0)
	assert.Less(t, l, 0.35, "one keyword of many is under it")
}

// TestOneCommonGenreIsLittle: sharing the one genre most titles hold makes
// two titles less alike than sharing a genre few hold.
func TestOneCommonGenreIsLittle(t *testing.T) {
	a, b, c, d := movie(1), movie(2), movie(3), movie(4)
	a.Genres, b.Genres = []string{"Drama"}, []string{"Drama"}
	c.Genres, d.Genres = []string{"Giallo"}, []string{"Giallo"}
	others := filler(40)
	for i := range others {
		others[i].Genres = []string{"Drama"}
	}
	ix := likeness.New(append([]recommend.Title{a, b, c, d}, others...))
	assert.Greater(t, ix.Likeness(c.ID, d.ID), ix.Likeness(a.ID, b.ID))
	assert.Less(t, ix.Likeness(a.ID, b.ID), 0.15*0.25, "a common genre alone is under a quarter of the genres' part")
}

// library is n films spread over genres, directors, keywords and years the
// way a library is: most pairs share little, a few share much.
func library(n int) []recommend.Title {
	genres := []string{"Drama", "Comedy", "Horror", "Thriller", "Documentary", "Animation", "Western", "Romance"}
	out := make([]recommend.Title, 0, n)
	for i := range n {
		m := movie(int64(i + 1))
		m.Genres = []string{genres[i%len(genres)], genres[(i/3)%len(genres)]}
		m.Keywords = []string{fmt.Sprintf("kw-%d", i%37), fmt.Sprintf("kw-%d", (i*7)%53), fmt.Sprintf("own-%d", i)}
		m.Directors = []string{fmt.Sprintf("Director %d", i%90)}
		m.Cast = []string{fmt.Sprintf("Actor %d", i%60), fmt.Sprintf("Actor %d", (i*11)%71)}
		m.Year, m.Language, m.Runtime = int32(1960+i%60), []string{"en", "fr", "ja"}[i%3], int32(80+i%70)
		if i%5 == 0 {
			m.Similar = []string{recommend.TitleID(recommend.KindMovie, int64((i+5)%n+1))}
		}
		out = append(out, m)
	}
	return out
}

// TestALibraryIsItsOwnScale: with enough titles of a kind, what the Index
// answers is how unusual a resemblance is among them: half of all pairs
// read under CalValues' first point and one in a hundred reaches 0.3,
// whatever the raw shares made of them; the order of two pairs is kept; and
// the order the titles came in changes nothing.
func TestALibraryIsItsOwnScale(t *testing.T) {
	cat := library(600)
	ix := likeness.New(cat)

	var vals []float64
	for i := 0; i < len(cat); i += 3 {
		for j := i + 1; j < len(cat); j += 17 {
			vals = append(vals, ix.Likeness(cat[i].ID, cat[j].ID))
		}
	}
	sort.Float64s(vals)
	at := func(q float64) float64 { return vals[int(q*float64(len(vals)))] }
	assert.InDelta(t, 0.02, at(0.5), 0.02, "the middle pair")
	assert.InDelta(t, 0.10, at(0.9), 0.04, "nine pairs in ten are under 0.1")
	assert.InDelta(t, 0.30, at(0.99), 0.08, "one pair in a hundred reaches 0.3")

	// A small catalog of the same titles keeps the raw measure, and the
	// scale keeps the order the raw measure gave.
	small := likeness.New(cat[:likeness.CalibrateMin-1])
	a, b, c := cat[0].ID, cat[90].ID, cat[1].ID // one director; nothing much
	require.Greater(t, small.Likeness(a, b), small.Likeness(a, c))
	assert.Greater(t, ix.Likeness(a, b), ix.Likeness(a, c))
	assert.InDelta(t, 1.0, ix.Likeness(a, a), 1e-9)

	// The same titles in another order are the same Index.
	back := slices.Clone(cat)
	slices.Reverse(back)
	other := likeness.New(back)
	for _, p := range [][2]string{{a, b}, {a, c}, {cat[5].ID, cat[10].ID}, {cat[17].ID, cat[311].ID}} {
		assert.InDelta(t, ix.Likeness(p[0], p[1]), other.Likeness(p[0], p[1]), 1e-12)
		assert.InDelta(t, ix.Surface(p[0], p[1]), other.Surface(p[0], p[1]), 1e-12)
	}
}

// TestListsOverlap: where neither lists the other, their lists' overlap
// counts for at most 0.8 of the lists' 0.20.
func TestListsOverlap(t *testing.T) {
	a, b := movie(1), movie(2)
	a.Similar = []string{"m10", "m11"}
	b.Similar = []string{"m10", "m12"}
	ix := likeness.New([]recommend.Title{a, b})
	// overlap 1 / sqrt(2 x 2) = 0.5; x 0.8 = 0.4; x 0.20 share = 0.08.
	assert.InDelta(t, 0.08, ix.Likeness(a.ID, b.ID), 1e-9)
}

func TestSelfAndUnknown(t *testing.T) {
	a := movie(1)
	ix := likeness.New([]recommend.Title{a, {ID: "", Title: "no id"}})
	assert.Equal(t, 1, ix.Len())
	assert.InDelta(t, 1.0, ix.Likeness(a.ID, a.ID), 1e-9)
	assert.InDelta(t, 0.0, ix.Likeness(a.ID, "m999"), 1e-9)
	assert.InDelta(t, 0.0, ix.Likeness("m998", "m999"), 1e-9)
	assert.InDelta(t, 0.0, ix.Likeness("m999", "m999"), 1e-9)
	assert.True(t, ix.Known(a.ID))
	assert.False(t, ix.Known("m999"))
}

// TestRareKeywordCountsForMore: one shared keyword, the same sizes of
// keyword sets; the shared keyword that few titles hold makes the pair more
// alike than one that most hold.
func TestRareKeywordCountsForMore(t *testing.T) {
	a, rare, common := movie(1), movie(2), movie(3)
	a.Keywords = []string{"lighthouse", "based on novel"}
	rare.Keywords = []string{"lighthouse", "x1"}
	common.Keywords = []string{"based on novel", "x2"}
	// 40 more titles hold "based on novel"; only these two hold "lighthouse".
	cat := append([]recommend.Title{a, rare, common}, filler(40, "based on novel")...)
	ix := likeness.New(cat)
	lr, lc := ix.Likeness(a.ID, rare.ID), ix.Likeness(a.ID, common.ID)
	assert.Greater(t, lr, lc, "the rare keyword must count for more")
	assert.Greater(t, lr, 0.0)
	// The surface does not read keywords at all: no surface part is set.
	assert.InDelta(t, 0.0, ix.Surface(a.ID, rare.ID), 1e-9)
}

func TestSurfaceIgnoresKeywords(t *testing.T) {
	a, b, c := movie(1), movie(2), movie(3)
	for _, x := range []*recommend.Title{&a, &b, &c} {
		x.Genres = []string{"Drama"}
	}
	a.Keywords = []string{"k1", "k2"}
	b.Keywords = []string{"k1", "k2"}
	c.Keywords = []string{"z1", "z2"}
	ix := likeness.New(append([]recommend.Title{a, b, c}, filler(5)...))
	assert.Greater(t, ix.Likeness(a.ID, b.ID), ix.Likeness(a.ID, c.ID))
	assert.InDelta(t, ix.Surface(a.ID, b.ID), ix.Surface(a.ID, c.ID), 1e-12)
}

func TestSubsetRelated(t *testing.T) {
	q, kw, dir, listed, lists, franchise, far := movie(1), movie(2), movie(3), movie(4), movie(5), movie(6), movie(7)
	q.Keywords, q.Directors, q.Franchise = []string{"k"}, []string{"D"}, "F"
	q.Similar = []string{listed.ID}
	kw.Keywords = []string{"k"}
	dir.Directors = []string{"d"}  // the case of a name does not matter
	lists.Similar = []string{q.ID} // it lists the query
	franchise.Franchise = "f"
	far.Keywords = []string{"unrelated"}
	cat := []recommend.Title{q, kw, dir, listed, lists, franchise, far}
	ix := likeness.New(cat)
	ids := []string{kw.ID, dir.ID, listed.ID, lists.ID, franchise.ID, far.ID, q.ID}
	got := ix.Subset(ids).Related(q.ID)
	assert.ElementsMatch(t, []string{kw.ID, dir.ID, listed.ID, lists.ID, franchise.ID}, got)
	assert.NotContains(t, got, far.ID)
	assert.NotContains(t, got, q.ID, "a title is not related to itself")
	assert.Nil(t, ix.Subset(ids).Related("m404"))

	// Whatever Related leaves out is under §5.2's 0.2 bar.
	for _, id := range []string{far.ID} {
		assert.Less(t, ix.Likeness(q.ID, id), 0.2)
	}
	require.Len(t, got, 5)
}
