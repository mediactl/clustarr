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
	"cmp"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/measure"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// -experiment different (the recommendation engine, phase 4, section 3):
// Something different made from the crowd, beside the list's head and the most
// voted titles the person has not seen. A held-out person's likes before the cut
// go to signals.Build as plays and ratings, then profile.Build, list.Build,
// rows.TopFromList and rows.FromList, all the tree's own; crowdRow chooses the
// row beside them.
//
// Measured 2026-12-31 and not taken: the row's nDCG@10 was far under the most
// voted titles', so nothing the product runs makes it. crowdRow is here alone,
// for the next measurement of it.
//
// With -movies in place of -library and -catalog the library and its catalog
// are made from the public dataset alone. That catalog holds a year, genres and
// viewers' tags: no people, provider lists, franchise, language or length, so
// surface likeness there is genres and era only, read on the library's own
// scale, and no franchise cap applies.

const (
	// standInTitles is the size of a stand-in library, the design's, drawn
	// with standInSeed from the most liked titles of the universe.
	standInTitles = 1150
	standInSeed   = 23
	// standInTags is the most tags a title's keywords hold, and standInTagged
	// the fewest people who must have given one.
	standInTags   = 20
	standInTagged = 2

	// The collection the rows are formed for.
	diffSection = "Movies"
	diffLimit   = 20
	diffRows    = 6
)

// standInLibrary draws a library from the titles the training people like most.
func standInLibrary(people []measure.Person, order func(int32) int64, top int) map[int32]bool {
	counts := map[int32]int{}
	for _, p := range measure.Split(people, 0).Train {
		for _, e := range p.Likes {
			counts[e.Item]++
		}
	}
	all := make([]int32, 0, len(counts))
	for t := range counts {
		all = append(all, t)
	}
	slices.SortFunc(all, func(a, b int32) int {
		return cmp.Or(cmp.Compare(counts[b], counts[a]), cmp.Compare(order(a), order(b)), cmp.Compare(a, b))
	})
	all = all[:min(top, len(all))]
	rand.New(rand.NewSource(standInSeed)).Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
	out := map[int32]bool{}
	for _, t := range all[:min(standInTitles, len(all))] {
		out[t] = true
	}
	return out
}

var yearAtEnd = regexp.MustCompile(`^(.*) \((\d{4})\)\s*$`)

// standInCatalog is the library's catalog from the dataset's movies.csv in dir
// and the tags.csv beside it. movie maps a TMDB id to the dataset's movieId,
// and votes is each title's count of likes.
func standInCatalog(dir string, movie map[int32]int64, votes map[int32]int64) ([]recommend.Title, error) {
	tmdbOf := map[int64]int32{}
	for t := range votes {
		if m, ok := movie[t]; ok {
			tmdbOf[m] = t
		}
	}
	read := func(name string, row func([]string)) error {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		r := csv.NewReader(f)
		r.ReuseRecord = true
		for {
			rec, err := r.Read()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			row(rec)
		}
	}
	titles := map[int32]*recommend.Title{}
	if err := read("movies.csv", func(rec []string) {
		m, err := strconv.ParseInt(rec[0], 10, 64)
		tmdb, ok := tmdbOf[m]
		if err != nil || !ok || len(rec) < 3 {
			return
		}
		id := recommend.TitleID(recommend.KindMovie, int64(tmdb))
		t := &recommend.Title{
			ID: id, Kind: recommend.KindMovie, TmdbID: int64(tmdb), Title: strings.Clone(rec[1]),
			Votes: votes[tmdb], OnServer: true, Section: diffSection, Name: id,
		}
		if got := yearAtEnd.FindStringSubmatch(t.Title); got != nil {
			year, _ := strconv.Atoi(got[2])
			t.Title, t.Year = got[1], int32(year)
		}
		if rec[2] != "(no genres listed)" {
			t.Genres = strings.Split(strings.Clone(rec[2]), "|")
		}
		titles[tmdb] = t
	}); err != nil {
		return nil, err
	}
	tags := map[int32]map[string]int{}
	if err := read("tags.csv", func(rec []string) {
		m, err := strconv.ParseInt(rec[1], 10, 64)
		tmdb, ok := tmdbOf[m]
		if err != nil || !ok || len(rec) < 3 {
			return
		}
		if tags[tmdb] == nil {
			tags[tmdb] = map[string]int{}
		}
		tags[tmdb][strings.ToLower(strings.TrimSpace(rec[2]))]++
	}); err != nil {
		return nil, err
	}
	var out []recommend.Title
	for tmdb := range votes {
		t, ok := titles[tmdb]
		if !ok {
			continue
		}
		var kw []string
		for k, n := range tags[tmdb] {
			if n >= standInTagged && k != "" {
				kw = append(kw, k)
			}
		}
		slices.SortFunc(kw, func(a, b string) int {
			return cmp.Or(cmp.Compare(tags[tmdb][b], tags[tmdb][a]), strings.Compare(a, b))
		})
		t.Keywords = kw[:min(len(kw), standInTags)]
		out = append(out, *t)
	}
	slices.SortFunc(out, func(a, b recommend.Title) int { return cmp.Compare(a.TmdbID, b.TmdbID) })
	return out, nil
}

// The row's numbers (section 3): the least scaled crowd value of a title on
// it, the fewest titles it is made with and the most of one franchise. Its
// surface bar and size are rows.FarMaxSurface and rows.FarSize.
const (
	diffCrowdMin     = 0.3
	diffAtLeast      = 6
	diffPerFranchise = 2
)

// crowdRow is Something different made from the crowd: the entries of a list
// that are candidates, stand on no other row (taken), have a crowd value of
// diffCrowdMin or more and are no more than rows.FarMaxSurface alike on the
// surface to any seed, by crowd value, diffPerFranchise of a franchise at most
// and rows.FarSize at most. Nil with fewer than diffAtLeast, or with no seed.
func crowdRow(t recommend.Taste, entries []merge.Entry, taken map[string]bool) []string {
	var seeds []string
	for _, p := range t.Pools(diffSection, recommend.KindMovie) {
		seeds = append(seeds, p.Seeds()...)
	}
	if len(seeds) == 0 {
		return nil
	}
	free := map[string]bool{}
	for _, id := range t.Candidates(diffSection, recommend.KindMovie) {
		free[id] = !taken[id]
	}
	var got []merge.Entry
	for _, e := range entries {
		if free[e.ID] && e.Parts.Crowd >= diffCrowdMin &&
			!slices.ContainsFunc(seeds, func(s string) bool { return t.Surface(e.ID, s) > rows.FarMaxSurface }) {
			got = append(got, e)
		}
	}
	// Stable: titles of one crowd value stay in the list's order.
	slices.SortStableFunc(got, func(a, b merge.Entry) int { return cmp.Compare(b.Parts.Crowd, a.Parts.Crowd) })
	franchise := map[string]int{}
	var out []string
	for _, e := range got {
		ti, _ := t.Title(e.ID)
		if ti.Franchise != "" {
			if franchise[ti.Franchise] >= diffPerFranchise {
				continue
			}
			franchise[ti.Franchise]++
		}
		out = append(out, e.ID)
	}
	if len(out) < diffAtLeast {
		return nil
	}
	return out[:min(len(out), rows.FarSize)]
}

// The orders compared, each by its first ten.
const (
	diffRow = iota
	diffHead
	diffVoted
	diffVotedFree
	nDiff
)

var diffNames = [nDiff]string{"something different", "the list's head", "most voted, unseen", "most voted, on no other row"}

// diffCase is one person on one fold.
type diffCase struct {
	ok, row  bool
	half     int
	size     int
	ndcg     [nDiff]float64
	distance [nDiff]float64
}

type differs struct {
	w      *world
	lib    *source.Library
	ids    []string // by position
	at     map[string]int
	titles []recommend.Title
	alike  func(i, j int) float32
}

func (d *differs) score(fold measure.Fold, p measure.Person) diffCase {
	var c diffCase
	var past []measure.Event
	for _, e := range p.Likes {
		if d.w.library[e.Item] {
			past = append(past, e)
		}
	}
	cut, last := fold.K, fold.K+10
	if fold.K == 0 {
		if len(past) < 10 {
			return c
		}
		cut, last = len(past)*8/10, len(past)
	}
	if len(past) < last {
		return c
	}
	targets := map[string]bool{}
	for _, e := range past[cut:last] {
		targets[d.ids[d.w.pos[e.Item]]] = true
	}

	in := signals.Input{Items: map[string]signals.Item{}}
	var now time.Time
	for _, e := range past[:cut] {
		t := d.titles[d.w.pos[e.Item]]
		at := time.Unix(e.Time, 0).UTC()
		in.Items[t.ID] = signals.Item{Kind: t.Kind, Name: t.Name, TmdbID: t.TmdbID, Title: t.Title, Year: t.Year}
		in.Plays = append(in.Plays, signals.Play{ID: t.ID, At: at})
		in.Standings = append(in.Standings, signals.Standing{
			ID: t.ID, Count: 1, LastAt: at, Rated: true, Rating: int32(2 * e.Rating), RatedAt: at,
		})
		if at.After(now) {
			now = at
		}
	}
	now = now.Add(24 * time.Hour)
	rec := signals.Build(signals.Record{Account: p.ID + 1, Owner: true, Managed: true}, in, now)
	prof := profile.Build(rec, d.titles, nil, now)
	made := list.Build(list.Input{
		Taste: prof, Signals: rec, Library: diffSection, Source: d.lib, Options: merge.DefaultOptions(), Now: now,
	})
	ri := rows.Input{
		Taste: prof, Managed: true, Now: now,
		Declared: recommend.Declared{Section: diffSection, Kind: recommend.KindMovie, Limit: diffLimit, Rows: diffRows},
	}
	ri.Top = rows.TopFromList(ri, made)
	beside := rows.FromList(ri, made).Rows

	taken := map[string]bool{}
	for _, pk := range ri.Top {
		taken[recommend.TitleID(pk.Kind, pk.TmdbID)] = true
	}
	for _, r := range beside {
		for _, pk := range r.Picks {
			taken[recommend.TitleID(pk.Kind, pk.TmdbID)] = true
		}
	}
	var orders [nDiff][]string
	row := crowdRow(prof, made.Entries, taken)
	orders[diffRow] = row
	for _, e := range made.Entries {
		orders[diffHead] = append(orders[diffHead], e.ID)
	}
	voted := slices.Clone(prof.Candidates(diffSection, recommend.KindMovie))
	slices.SortFunc(voted, func(a, b string) int {
		x, y := d.at[a], d.at[b]
		return cmp.Or(cmp.Compare(d.titles[y].Votes, d.titles[x].Votes), cmp.Compare(x, y))
	})
	orders[diffVoted] = voted
	orders[diffVotedFree] = slices.DeleteFunc(slices.Clone(voted), func(id string) bool { return taken[id] })

	c.ok, c.row, c.size = true, len(row) > 0, len(row)
	c.half = int((p.ID / measure.DefaultMod) % 2)
	gain := func(at int) float64 { return 1 / math.Log2(float64(at)+2) }
	ideal := 0.0
	for at := range min(len(targets), 10) {
		ideal += gain(at)
	}
	for n, order := range orders {
		order = order[:min(len(order), 10)]
		pairs := 0
		for i, id := range order {
			if targets[id] {
				c.ndcg[n] += gain(i) / ideal
			}
			for _, other := range order[i+1:] {
				c.distance[n] += float64(1 - d.alike(d.at[id], d.at[other]))
				pairs++
			}
		}
		c.distance[n] /= float64(max(pairs, 1))
	}
	return c
}

func differentExperiment(ctx context.Context, o publicOptions, in inputs, st *stages, out io.Writer) error {
	b, err := newBench(ctx, in, st)
	if err != nil {
		return err
	}
	w := b.w
	// The library's titles as the server would hold them, in the model's order.
	titles := slices.Clone(b.byVotes)
	for p := range titles {
		titles[p].OnServer, titles[p].Section, titles[p].Name = true, diffSection, titles[p].ID
	}
	lib, err := list.Library(b.crowd, recommend.KindMovie, diffSection, titles, time.Time{})
	if err != nil {
		return err
	}
	d := &differs{w: w, lib: lib, titles: titles, at: map[string]int{}, alike: b.encoder.Measure}
	for p, t := range titles {
		d.ids = append(d.ids, t.ID)
		d.at[t.ID] = p
	}
	people := everyNth(w.sets.Test, o.people)
	printf(out, "experiment different; %d held-out people; library %d titles; Top picks %d, %d rows\n",
		len(people), len(titles), diffLimit, diffRows)
	if o.movies != "" {
		printf(out, "stand-in catalog from the public dataset: year, genres, viewers' tags; surface likeness is genres and era only\n")
	}
	workers := o.workers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	printf(out, "\nover the people who get the row (at least %d titles): everyone / half one / half two\n", diffAtLeast)
	ships := true
	for _, fold := range experimentFolds() {
		cases := make([]diffCase, len(people))
		if err := st.run("rows, "+fold.String(), func() error {
			var wg sync.WaitGroup
			for first := range workers {
				wg.Go(func() {
					for i := first; i < len(people) && ctx.Err() == nil; i += workers {
						cases[i] = d.score(fold, people[i])
					}
				})
			}
			wg.Wait()
			return ctx.Err()
		}); err != nil {
			return err
		}
		var asked, got, size [3]float64
		var ndcg, distance [3][nDiff]float64
		for _, c := range cases {
			if !c.ok {
				continue
			}
			for _, h := range []int{0, 1 + c.half} {
				asked[h]++
				if !c.row {
					continue
				}
				got[h]++
				size[h] += float64(c.size)
				for n := range nDiff {
					ndcg[h][n] += c.ndcg[n]
					distance[h][n] += c.distance[n]
				}
			}
		}
		printf(out, "\n== %s: %.0f people; the row for %.3f / %.3f / %.3f of them, %.1f titles\n", fold, asked[0],
			got[0]/max(asked[0], 1), got[1]/max(asked[1], 1), got[2]/max(asked[2], 1), size[0]/max(got[0], 1))
		printf(out, "%-30s %-26s %s\n", "order, first ten", "nDCG@10", "distance")
		for n := range nDiff {
			printf(out, "%-30s", diffNames[n])
			for h := range 3 {
				printf(out, " %.4f", ndcg[h][n]/max(got[h], 1))
			}
			printf(out, "     ")
			for h := range 3 {
				printf(out, " %.4f", distance[h][n]/max(got[h], 1))
			}
			printf(out, "\n")
		}
		for h := range 3 {
			ships = ships && got[h] > 0 && distance[h][diffRow] > distance[h][diffHead] && ndcg[h][diffRow] > ndcg[h][diffVoted]
		}
	}
	printf(out, "\nship rule (further apart than the head, ahead of the most voted on nDCG@10, every fold and half): %v\n", ships)
	st.write(out)
	return nil
}
