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

// Package taste writes a small ratings archive in the shape of a public
// dataset, of invented people in groups who like films together. The
// recommendation engine's end-to-end scenarios say with it which films the
// crowd holds together.
package taste

import (
	"archive/zip"
	"bufio"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"slices"

	"github.com/mediactl/clustarr/pkg/recommend/ratings"
)

// Film is a film of a group and the share of its people who like it, 0 to 1.
type Film struct {
	TmdbID int64
	Share  float64
}

// Group is people who like the same films. Nobody is in two groups, so no
// film of one group is liked beside a film of another.
type Group struct {
	People int
	Films  []Film
}

// Liked are films that everyone of a group likes with probability share.
func Liked(share float64, tmdbIDs ...int64) []Film {
	out := make([]Film, len(tmdbIDs))
	for i, id := range tmdbIDs {
		out[i] = Film{TmdbID: id, Share: share}
	}
	return out
}

// rated is the time of a person's first rating, July 2023. The last rating's
// year is what makes a film newer than the dataset.
const rated = 1_690_000_000

// Write writes the archive of groups to file. The same groups give the same
// bytes of ratings. A film's id in the dataset is its TMDB id.
func Write(file string, groups ...Group) (err error) {
	ds := ratings.MovieLens32M()
	rng := rand.New(rand.NewPCG(1, 2))
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	zw := zip.NewWriter(f)
	w, err := zw.Create(ds.RatingsFile)
	if err != nil {
		return err
	}
	out := bufio.NewWriter(w)
	if _, err := out.WriteString("userId,movieId,rating,timestamp\n"); err != nil {
		return err
	}
	var ids []int64
	person := 0
	for _, g := range groups {
		for _, film := range g.Films {
			ids = append(ids, film.TmdbID)
		}
		for range g.People {
			person++
			n := 0
			for _, film := range g.Films {
				if rng.Float64() >= film.Share {
					continue
				}
				if _, err := fmt.Fprintf(out, "%d,%d,5.0,%d\n", person, film.TmdbID, rated+n*86400); err != nil {
					return err
				}
				n++
			}
		}
	}
	if err := out.Flush(); err != nil {
		return err
	}
	w, err = zw.Create(ds.LinksFile)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(w, "movieId,imdbId,tmdbId\n"); err != nil {
		return err
	}
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		if _, err := fmt.Fprintf(w, "%d,1,%d\n", id, id); err != nil {
			return err
		}
	}
	return zw.Close()
}
