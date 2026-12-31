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
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/measure"
)

func TestMapping(t *testing.T) {
	// The universe by item, popularity first; 20 is not in the library.
	w := mapping([]int32{30, 10, 20, 40}, map[int32]bool{10: true, 30: true, 40: true, 99: true})

	assert.Equal(t, []int32{10, 30, 40}, w.ids, "positions ascend by TMDB id")
	assert.Equal(t, []int32{1, 0, 3}, w.item)
	assert.Equal(t, []int32{1, 0, -1, 2}, w.pos)
	assert.Equal(t, []bool{true, true, false, true}, w.library)

	var hist []int
	var ok []bool
	m := w.model("m", func(h []int, o []bool, out []float32) {
		hist, ok = append(hist, h...), append(ok, o...)
		copy(out, []float32{1, 2, 3}) // by position
	})
	sc := make([]float32, 4)
	m.Score(measure.Past{Items: []int32{3, 2, 0}}, []bool{false, true, true, false}, sc)

	assert.Equal(t, []int{2, 1}, hist, "items 3 and 0 as positions, the one outside the library left out")
	assert.Equal(t, []bool{true, false, false}, ok, "candidates by position")
	assert.Equal(t, []float32{2, 1, 0, 3}, sc, "scores back by item")
}

func TestTokens(t *testing.T) {
	e := newTokens([][]string{
		{"7", "a", "b", "a"},
		{"8", "c", "a"},
		{"9", "d"},
		{"100", "a"}, // not a title of the model
	}, []int32{7, 8, 9})

	// Three titles: a is held by two, b and c by one.
	a, rare := math.Log(1.5), math.Log(3)
	assert.InDelta(t, a*a/(a*a+rare*rare), e.Measure(0, 1), 1e-6)
	assert.InDelta(t, e.Measure(0, 1), e.Measure(1, 0), 0)
	assert.Zero(t, e.Measure(0, 2))
}

func TestCompare(t *testing.T) {
	test := func(ndcg float64) []measure.Cell {
		c := measure.Cell{NDCG: ndcg, Recall: .5}
		// A fifth fold, which compare does not read.
		return []measure.Cell{c, c, c, c, {}}
	}
	want := map[string]cells{"near": {.2, .5, .2, .5, .2, .5, .2, .5}}
	want["far"], want["kept"] = want["near"], want["near"]
	report := measure.Report{Rows: []measure.Result{
		{Name: "near", Test: test(.2049)},
		{Name: "far", Test: test(.2051)},
		{Name: "kept [full]", Test: test(.3)},
		{Name: "unknown", Test: test(.9)},
	}}
	var out bytes.Buffer

	failed := compare(&out, report, want, map[string]bool{"kept [full]": true}, tolerance)

	assert.Equal(t, []string{"far"}, failed)
	assert.Contains(t, out.String(), "max 0.0049 PASS")
	assert.Contains(t, out.String(), "max 0.0051 FAIL")
	assert.Contains(t, out.String(), "differs (control)")
	assert.NotContains(t, out.String(), "unknown")
}

// TestPublic runs the subcommand on invented data made the way the real data
// is: an archive compacted by the ratings package, a catalog, a feature file.
func TestPublic(t *testing.T) {
	const titles, people = 40, 200
	dir := t.TempDir()
	file := func(name, body string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		return path
	}

	var links, rated, ids, features, catalog strings.Builder
	links.WriteString("movieId,imdbId,tmdbId\n")
	rated.WriteString("userId,movieId,rating,timestamp\n")
	for m := 1; m <= titles; m++ {
		tmdb := 1000 + m
		fmt.Fprintf(&links, "%d,%07d,%d\n", m, m, tmdb)
		fmt.Fprintf(&ids, "%d\n", tmdb)
		fmt.Fprintf(&features, "%d g:%d k:%d\n", tmdb, m%3, m%7)
		line, err := json.Marshal(recommend.Title{
			ID: recommend.TitleID(recommend.KindMovie, int64(tmdb)), Kind: recommend.KindMovie, TmdbID: int64(tmdb),
			Title: fmt.Sprintf("Invented %d", m), Year: int32(1990 + m%20), Genres: []string{fmt.Sprintf("genre %d", m%3)},
			Keywords: []string{fmt.Sprintf("keyword %d", m%7)}, Votes: int64(m * 10),
		})
		require.NoError(t, err)
		catalog.Write(line)
		catalog.WriteByte('\n')
	}
	for u := 1; u <= people; u++ {
		for k := range 24 {
			m := 1 + (u+k*7)%titles // 7 and 40 share no factor: 24 different titles
			fmt.Fprintf(&rated, "%d,%d,4.5,%d\n", u, m, 1_000_000+k*100_000)
		}
	}
	archive := filepath.Join(dir, "a.zip")
	f, err := os.Create(archive)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	for name, body := range map[string]string{"ml-32m/links.csv": links.String(), "ml-32m/ratings.csv": rated.String()} {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())

	args := []string{
		"-archive", archive, "-library", file("ids.txt", ids.String()),
		"-catalog", file("catalog.jsonl", catalog.String()), "-features", file("features.txt", features.String()),
		"-facts-size", "50", "-diagnose",
	}
	var out, errOut bytes.Buffer
	require.NoError(t, public(context.Background(), args, &out, &errOut))
	for _, want := range []string{
		"universe 40, library 40", "engine tokens", "engine facts", "hid: 0.5 mix votes tok [left+0]",
		"none: votes +.3 facts", "facts table at 50", "distinct titles",
	} {
		assert.Contains(t, out.String(), want)
	}

	// Invented data cannot give the design's figures.
	err = public(context.Background(), append(args, "-check", "-rows", "^crowd tree$"), &out, &errOut)
	require.ErrorIs(t, err, errCheck)
	assert.ErrorContains(t, err, rowCrowd)
}
