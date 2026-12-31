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

package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/test/recommendtest"
)

// The row -experiment different measures: what crowdRow takes of a list made
// by list.Build over a crowd table in which the crime films a person loves
// bring in eight complements, eight films that only look like them and, far
// down, eight decoys.
func TestCrowdRowTakesWhatTheCrowdPutsForwardAndTheFactsWouldNot(t *testing.T) {
	titles := recommendtest.FarProfileTitles()
	// Three complements of one franchise, of which two may stand.
	for i := range titles {
		for n := range 3 {
			if titles[i].ID == recommendtest.FarID(recommendtest.ComplementPrefix, n) {
				titles[i].Franchise = "One Reel"
			}
		}
	}
	rec := recommendtest.Record(true, titles, recommendtest.Loved()...)
	prof := profile.Build(rec, titles, nil, recommendtest.Now)

	var ids []int32
	for _, x := range titles {
		if x.Kind == recommend.KindMovie {
			ids = append(ids, int32(x.TmdbID))
		}
	}
	slices.Sort(ids)
	likes := make([]uint32, len(ids))
	for p := range likes {
		likes[p] = 100
	}
	at := func(prefix string, n int) int {
		_, tmdb, ok := recommend.ParseTitleID(recommendtest.FarID(prefix, n))
		require.True(t, ok)
		p, ok := slices.BinarySearch(ids, int32(tmdb))
		require.True(t, ok)
		return p
	}
	var brought []linear.Neighbor
	for n := range 8 {
		brought = append(brought,
			linear.Neighbor{Index: uint32(at(recommendtest.ComplementPrefix, n)), Weight: 1 - float32(n)/100},
			linear.Neighbor{Index: uint32(at(recommendtest.NearPrefix, n)), Weight: 0.9 - float32(n)/100},
			linear.Neighbor{Index: uint32(at(recommendtest.DecoyPrefix, n)), Weight: 0.01},
		)
	}
	slices.SortFunc(brought, func(a, b linear.Neighbor) int {
		switch {
		case a.Weight > b.Weight:
			return -1
		case a.Weight < b.Weight:
			return 1
		}
		return 0
	})
	ease := make([][]linear.Neighbor, len(ids))
	for n := range 3 {
		_, tmdb, _ := recommend.ParseTitleID(recommendtest.ID("crime", n))
		p, ok := slices.BinarySearch(ids, int32(tmdb))
		require.True(t, ok)
		ease[p] = brought
	}
	table, err := linear.NewTable(linear.EASE, len(brought), ease)
	require.NoError(t, err)
	m, err := linear.New(recommendtest.Now, ids, likes, table)
	require.NoError(t, err)
	lib, err := list.Library(m, recommend.KindMovie, recommendtest.Section, titles, time.Time{})
	require.NoError(t, err)
	made := list.Build(list.Input{
		Taste: prof, Signals: rec, Library: recommendtest.Section, Source: lib, Options: merge.DefaultOptions(),
		Now: recommendtest.Now,
	})

	complement := func(n int) string { return recommendtest.FarID(recommendtest.ComplementPrefix, n) }
	// The third of the one franchise is out; the near films are alike on the
	// surface and the decoys' crowd value is under the bar.
	want := []string{complement(0), complement(1), complement(3), complement(4), complement(5), complement(6), complement(7)}
	assert.Equal(t, want, crowdRow(prof, made.Entries, nil))
	require.Greater(t, prof.Surface(recommendtest.FarID(recommendtest.NearPrefix, 0), recommendtest.ID("crime", 0)), rows.FarMaxSurface)

	// With the first on another row, the franchise's third takes its place.
	assert.Equal(t, []string{complement(1), complement(2), complement(3), complement(4), complement(5), complement(6), complement(7)},
		crowdRow(prof, made.Entries, map[string]bool{complement(0): true}))
	assert.Nil(t, crowdRow(prof, made.Entries, map[string]bool{complement(3): true, complement(4): true}),
		"five titles make no row")
}

func TestStandInCatalogHoldsTheDatasetsFacts(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "movies.csv"), []byte(
		"movieId,title,genres\n1,\"One, The (1995)\",Comedy|Drama\n2,Two,(no genres listed)\n3,Three (2001),Action\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tags.csv"), []byte(
		"userId,movieId,tag,timestamp\n1,1,Heist,1\n2,1,heist ,1\n3,1,once,1\n"), 0o600))

	got, err := standInCatalog(dir, map[int32]int64{10: 1, 20: 2, 30: 3}, map[int32]int64{10: 5, 20: 7})
	require.NoError(t, err)
	film := func(tmdb int64, title string, votes int64) recommend.Title {
		id := recommend.TitleID(recommend.KindMovie, tmdb)
		return recommend.Title{
			ID: id, Kind: recommend.KindMovie, TmdbID: tmdb, Title: title, Votes: votes,
			OnServer: true, Section: diffSection, Name: id,
		}
	}
	one, two := film(10, "One, The", 5), film(20, "Two", 7)
	one.Year, one.Genres, one.Keywords = 1995, []string{"Comedy", "Drama"}, []string{"heist"}
	two.Keywords = one.Keywords[:0]
	require.Len(t, got, 2, "a title outside the library is left out")
	assert.Equal(t, one, got[0])
	assert.Empty(t, got[1].Keywords)
	got[1].Keywords, two.Keywords = nil, nil
	assert.Equal(t, two, got[1])
}

func TestStandInIsOnlyForTheDifferentExperiment(t *testing.T) {
	base := []string{"-ratings", "r", "-movies", "d"}
	for _, tt := range []struct {
		name string
		args []string
		ok   bool
	}{
		{"different", []string{"-experiment", "different"}, true},
		{"another experiment", []string{"-experiment", "measures"}, false},
		{"the design's rows", nil, false},
		{"with a household's library", []string{"-experiment", "different", "-library", "l", "-catalog", "c"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parsePublic(append(slices.Clone(base), tt.args...), os.Stderr)
			assert.Equal(t, tt.ok, err == nil, "%v", err)
		})
	}
}
