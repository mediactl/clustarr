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
	"bufio"
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/measure"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
)

// maxRatings caps the compact object read, twice MovieLens 32M's.
const maxRatings = 256 << 20

// world is the measured universe and the library inside it. An item is a
// universe index as measure numbers it, the most liked first; a position is a
// library title's place in the model's ascending TMDB ids.
type world struct {
	items   int
	library []bool // by item

	ids   []int32  // by position, ascending
	likes []uint32 // by position: training likes
	item  []int32  // position to item
	pos   []int32  // item to position, -1 outside the library

	sets measure.Sets
	// universe is the TMDB id of each item. train, when not nil, is who the
	// models are trained on in place of sets.Train (-train-like).
	universe []int32
	train    []measure.Person
	// validation is Split's validation people, whom the design's rows do not
	// measure and -experiment select chooses on.
	validation []measure.Person
}

// trainOn makes people, whose titles are TMDB ids, what the models are
// trained on: those Split puts in Train, over the same universe. The
// measured people and popularity stay as they were.
func (w *world) trainOn(people []measure.Person) {
	index := make(map[int32]int32, len(w.universe))
	for i, t := range w.universe {
		index[t] = int32(i)
	}
	w.train = measure.Split(measure.Index(people, func(t int32) (int32, bool) {
		i, ok := index[t]
		return i, ok
	}), 0).Train
	clear(w.likes)
	for _, p := range w.train {
		for _, e := range p.Likes {
			if q := w.pos[e.Item]; q >= 0 {
				w.likes[q]++
			}
		}
	}
}

// newWorld numbers the universe: the top most liked titles of the training
// people, and each library title outside them with at least support likes.
// Ties go to the lower order(tmdb). The library's titles of the universe are
// what a model is trained on.
func newWorld(people []measure.Person, library map[int32]bool, order func(int32) int64, top, support int) (*world, error) {
	counts := map[int32]uint32{}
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
	n := max(0, min(top, len(all)))
	universe := all[:n:n]
	for _, t := range all[n:] {
		if library[t] && int(counts[t]) >= support {
			universe = append(universe, t)
		}
	}
	w := mapping(universe, library)
	if len(w.ids) == 0 {
		return nil, errors.New("no library title is in the universe")
	}
	for p, i := range w.item {
		w.likes[p] = counts[universe[i]]
	}
	index := make(map[int32]int32, len(universe))
	for i, t := range universe {
		index[t] = int32(i)
	}
	people = measure.Index(people, func(t int32) (int32, bool) { i, ok := index[t]; return i, ok })
	w.sets = measure.Split(people, 0)
	// Only the test people are asked: the design's tables are theirs.
	w.validation, w.sets.Validation = w.sets.Validation, nil
	return w, nil
}

// mapping is the two-way numbering of a universe given as TMDB ids by item.
func mapping(universe []int32, library map[int32]bool) *world {
	w := &world{items: len(universe), universe: universe, library: make([]bool, len(universe)), pos: make([]int32, len(universe))}
	for i, t := range universe {
		w.pos[i] = -1
		if library[t] {
			w.library[i] = true
			w.item = append(w.item, int32(i))
		}
	}
	slices.SortFunc(w.item, func(a, b int32) int { return cmp.Compare(universe[a], universe[b]) })
	w.ids, w.likes = make([]int32, len(w.item)), make([]uint32, len(w.item))
	for p, i := range w.item {
		w.ids[p], w.pos[i] = universe[i], int32(p)
	}
	return w
}

// liked yields each training person's liked positions. The slice is reused.
func (w *world) liked(yield func([]int32) bool) {
	var own []int32
	train := w.train
	if train == nil {
		train = w.sets.Train
	}
	for _, p := range train {
		own = own[:0]
		for _, e := range p.Likes {
			if q := w.pos[e.Item]; q >= 0 {
				own = append(own, q)
			}
		}
		if len(own) > 0 && !yield(own) {
			return
		}
	}
}

// readPeople streams a compact ratings object into people.
func readPeople(path string) ([]measure.Person, error) { return readPeopleAt(path, 0) }

// readPeopleAt is readPeople with a like at like stars or more; 0 is the
// protocol's.
func readPeopleAt(path string, like float64) ([]measure.Person, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	r, err := ratings.NewReader(f, maxRatings)
	if err != nil {
		return nil, err
	}
	rows, rowsErr := r.Rows()
	people := measure.Gather(rows, measure.Thresholds{Like: like})
	return people, rowsErr()
}

// compactArchive makes the compact object of a local archive in dir.
func compactArchive(ctx context.Context, archive, dir string) (string, error) {
	path := filepath.Join(dir, "compact.ratings")
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	_, err = ratings.Compact(ctx, ratings.MovieLens32M(), archive, f, ratings.CompactOptions{ScratchDir: dir})
	return path, errors.Join(err, f.Close())
}

// readOrder reads a MovieLens links.csv, or the one inside the archive, as
// TMDB id to movieId: the reference program broke ties of popularity by
// movieId, and the compact object does not keep it.
func readOrder(links, archive string) (map[int32]int64, error) {
	var src io.ReadCloser
	switch {
	case links != "":
		f, err := os.Open(links)
		if err != nil {
			return nil, err
		}
		src = f
	case archive != "":
		zr, err := zip.OpenReader(archive)
		if err != nil {
			return nil, err
		}
		defer func() { _ = zr.Close() }()
		if src, err = zr.Open(ratings.MovieLens32M().LinksFile); err != nil {
			return nil, err
		}
	default:
		return nil, nil
	}
	defer func() { _ = src.Close() }()
	rows, err := csv.NewReader(src).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("links: %w", err)
	}
	out := map[int32]int64{}
	for _, row := range rows {
		if len(row) < 3 {
			continue
		}
		movie, err1 := strconv.ParseInt(row[0], 10, 64)
		tmdb, err2 := strconv.ParseInt(row[2], 10, 32)
		if err1 == nil && err2 == nil {
			out[int32(tmdb)] = movie
		}
	}
	return out, nil
}

// readFields is each line of a file split at spaces, empty lines left out.
func readFields(name string) ([][]string, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out [][]string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	for sc.Scan() {
		if fields := strings.Fields(sc.Text()); len(fields) > 0 {
			out = append(out, fields)
		}
	}
	return out, sc.Err()
}

func readIDs(name string) (map[int32]bool, error) {
	lines, err := readFields(name)
	if err != nil {
		return nil, err
	}
	out := map[int32]bool{}
	for _, l := range lines {
		for _, s := range l {
			if v, err := strconv.ParseInt(s, 10, 32); err == nil && v > 0 {
				out[int32(v)] = true
			}
		}
	}
	return out, nil
}

// libraryTitles are the catalog's movies in the model's order, a title the
// catalog lacks standing as its id alone. votes, when not nil, replaces each
// title's vote count.
func libraryTitles(catalog []recommend.Title, ids []int32, votes map[int32]int64) []recommend.Title {
	byID := map[int64]recommend.Title{}
	for _, t := range catalog {
		if t.Kind == recommend.KindMovie {
			byID[t.TmdbID] = t
		}
	}
	out := make([]recommend.Title, len(ids))
	for p, id := range ids {
		t, ok := byID[int64(id)]
		if !ok {
			t = recommend.Title{ID: recommend.TitleID(recommend.KindMovie, int64(id)), Kind: recommend.KindMovie, TmdbID: int64(id)}
		}
		if votes != nil {
			t.Votes = votes[id]
		}
		out[p] = t
	}
	return out
}

// readVotes reads "tmdb votes ..." lines.
func readVotes(name string) (map[int32]int64, error) {
	lines, err := readFields(name)
	if err != nil {
		return nil, err
	}
	out := map[int32]int64{}
	for _, l := range lines {
		if len(l) < 2 {
			continue
		}
		id, err1 := strconv.ParseInt(l[0], 10, 32)
		v, err2 := strconv.ParseFloat(l[1], 64)
		if err1 == nil && err2 == nil {
			out[int32(id)] = int64(v)
		}
	}
	return out, nil
}
