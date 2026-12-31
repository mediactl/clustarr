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
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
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

	// With features and no filter, every published row is measured.
	err = public(context.Background(), append(slices.Clone(args), "-check"), &out, &errOut)
	require.ErrorIs(t, err, errCheck)
	require.NotErrorIs(t, err, errUnmeasured)

	// Invented data cannot give the design's figures.
	err = public(context.Background(), append(args, "-check", "-rows", "^crowd tree$"), &out, &errOut)
	require.ErrorIs(t, err, errCheck)
	assert.ErrorContains(t, err, rowCrowd)
}

// TestPublicCheckNamesWhatWasNotMeasured: -check says which published rows it
// did not measure, and fails on them unless -partial is given.
func TestPublicCheckNamesWhatWasNotMeasured(t *testing.T) {
	args := append(nicheArgs(t), "-check", "-rows", "^crowd tree$")
	for _, tc := range []struct {
		name    string
		args    []string
		partial bool
	}{
		{"check alone", args, false},
		{"partial", append(slices.Clone(args), "-partial"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			err := public(context.Background(), tc.args, &out, &errOut)
			require.ErrorIs(t, err, errCheck, "invented data cannot give the design's figures")
			assert.Contains(t, out.String(), "\nnot measured: ")
			assert.Contains(t, out.String(), rowWalk4)
			assert.Contains(t, out.String(), rowNoneVotes+"+.3 tok")
			if tc.partial {
				assert.NotContains(t, err.Error(), "not measured")
				return
			}
			require.ErrorContains(t, err, "not measured")
			assert.ErrorContains(t, err, rowWalk4)
		})
	}
}

func TestVerdict(t *testing.T) {
	want := map[string]cells{"near": {}, "other": {}, "gone": {}}
	cell := []measure.Cell{{}, {}, {}, {}}
	report := measure.Report{Rows: []measure.Result{{Name: "near", Test: cell}, {Name: "other", Test: cell[:3]}, {Name: "gone", Test: cell}}}
	assert.Equal(t, []string{"gone", "other"}, unmeasured(report, want, map[string]bool{"gone": true}),
		"a control measures nothing, and a row short of a fold is not measured")

	for _, tc := range []struct {
		name            string
		failed, missing []string
		partial         bool
		want            []error
	}{
		{"all measured, all near", nil, nil, false, nil},
		{"unmeasured alone", nil, []string{"gone"}, false, []error{errUnmeasured}},
		{"unmeasured, partial", nil, []string{"gone"}, true, nil},
		{"both", []string{"near"}, []string{"gone"}, false, []error{errCheck, errUnmeasured}},
		{"off, partial", []string{"near"}, []string{"gone"}, true, []error{errCheck}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verdict(tc.failed, tc.missing, tc.partial)
			if tc.want == nil {
				assert.NoError(t, err)
				return
			}
			for _, want := range tc.want {
				require.ErrorIs(t, err, want)
			}
			assert.Equal(t, len(tc.want) == 2, errors.Is(err, errCheck) && errors.Is(err, errUnmeasured))
		})
	}
}

// The niche data: titles 1 to 130, invented. Training person j of 120 likes
// titles 1 to j, so title m has 121-m likes; 8 fans like titles 121 to 130
// and nothing else. Each of the two test people likes, in this order, 121 to
// 123, 124 to 130 and 1 to 3.
func nicheArgs(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	file := func(name, body string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		return path
	}
	var links, rated, ids, catalog strings.Builder
	links.WriteString("movieId,imdbId,tmdbId\n")
	rated.WriteString("userId,movieId,rating,timestamp\n")
	for m := 1; m <= 130; m++ {
		fmt.Fprintf(&links, "%d,%07d,%d\n", m, m, 1000+m)
		fmt.Fprintf(&ids, "%d\n", 1000+m)
		line, err := json.Marshal(recommend.Title{
			ID: recommend.TitleID(recommend.KindMovie, int64(1000+m)), Kind: recommend.KindMovie, TmdbID: int64(1000 + m),
			Title: fmt.Sprintf("Invented %d", m),
		})
		require.NoError(t, err)
		catalog.Write(line)
		catalog.WriteByte('\n')
	}
	likes := func(person int, titles ...int) {
		for at, m := range titles {
			fmt.Fprintf(&rated, "%d,%d,4.5,%d\n", person, m, 1_000_000+at)
		}
	}
	span := func(from, to int) []int {
		var out []int
		for m := from; m <= to; m++ {
			out = append(out, m)
		}
		return out
	}
	// An id of 0 or 1 modulo 20 is a test or a validation person.
	id := 0
	train := func(titles []int) {
		id++
		for id%20 < 2 {
			id++
		}
		likes(id, titles...)
	}
	for j := 1; j <= 120; j++ {
		train(span(1, j))
	}
	for range 8 {
		train(span(121, 130))
	}
	for _, person := range []int{2000, 2020} {
		likes(person, append(span(121, 130), 1, 2, 3)...)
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
	return []string{
		"-archive", archive, "-library", file("ids.txt", ids.String()),
		"-catalog", file("catalog.jsonl", catalog.String()), "-facts-size", "0",
	}
}

// TestPublicCells holds computed cells of the niche data against figures
// worked by hand. The columns are lib k=3, lib k=5, lib k=10, lib 80% and
// k=5; a person has 13 likes, so only lib k=3 and lib 80% have anyone.
//
// lib k=3 is told 121 to 123 and asked for the ten that follow, 124 to 130
// and 1 to 3. Popularity puts 1, 2, 3 first and the seven niche titles past
// place 100: recall@100 is 3/10 and nDCG@10 is
// (1 + 1/log2 3 + 1/log2 4) / sum over i=2..11 of 1/log2 i = 2.1309/4.5436 =
// 0.469. The walk goes from 121 to 123 only to 124 to 130, then breaks the
// tie of the rest by popularity: all ten are its first ten, 1.000/1.000.
//
// lib 80% is told the ten niche titles and asked for 1, 2 and 3, which both
// orders put first: 1.000/1.000.
//
// The join ("engine facts"; these titles share no fact) scales the crowd's
// fused values min-max, so the last of the seven, 130, scales to 0, ties with
// every other title and falls past place 100. At lib k=3 the first nine are
// hits: recall@100 9/10, nDCG@10 (4.5436 - 1/log2 11) / 4.5436 = 0.936.
func TestPublicCells(t *testing.T) {
	var out, errOut bytes.Buffer
	require.NoError(t, public(context.Background(), nicheArgs(t), &out, &errOut))
	// The first line of a name is its row of the report.
	cellsOf := func(name string) []string {
		for line := range strings.Lines(out.String()) {
			if rest, ok := strings.CutPrefix(line, fmt.Sprintf("%-30s ", name)); ok {
				fields := strings.Fields(rest)
				require.GreaterOrEqual(t, len(fields), 5, line)
				return fields[:5]
			}
		}
		require.Fail(t, "no row "+name, out.String())
		return nil
	}
	none := "0.000/0.000"
	all := "1.000/1.000"
	assert.Equal(t, []string{"0.469/0.300", none, none, all, none}, cellsOf(rowPopular))
	for _, name := range []string{rowWalk6, rowEASEThin, rowCrowd} {
		assert.Equal(t, []string{all, none, none, all, none}, cellsOf(name), name)
	}
	assert.Equal(t, []string{"0.936/0.900", none, none, all, none}, cellsOf("engine facts"))
}
