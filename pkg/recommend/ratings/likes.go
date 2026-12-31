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

package ratings

import (
	"errors"
	"iter"

	"github.com/mediactl/clustarr/pkg/recommend/measure"
)

// Likes is Each reduced to a universe: fn gets, for each person, the
// universe indices of the titles they rated threshold stars or more (0 or
// less: measure.DefaultLike), in time order. index says where a TMDB id
// stands; a title it refuses is left out, and so is a person left with
// nothing. The slice is reused. It consumes the Reader.
func (r *Reader) Likes(threshold float64, index func(tmdb int32) (int32, bool),
	fn func(person int64, liked []int32) error,
) error {
	if threshold <= 0 {
		threshold = measure.DefaultLike
	}
	var liked []int32
	return r.Each(func(person int64, list []Rating) error {
		liked = liked[:0]
		for _, x := range list {
			if float64(x.Stars)/2 < threshold {
				continue
			}
			if i, ok := index(x.TMDB); ok {
				liked = append(liked, i)
			}
		}
		if len(liked) == 0 {
			return nil
		}
		return fn(person, liked)
	})
}

var errStop = errors.New("ratings: stop")

// Rows is the object as measure.Gather reads it, Title being the TMDB id:
//
//	rows, rowsErr := r.Rows()
//	people := measure.Gather(rows, measure.Thresholds{})
//	if err := rowsErr(); err != nil { ... }
//
// Row.Time is in seconds: the rating's day, plus its place among that
// person's ratings of the day, so that Gather keeps the order rated in. The
// sequence consumes the Reader; the error function is for after it.
func (r *Reader) Rows() (iter.Seq[measure.Row], func() error) {
	var failed error
	seq := func(yield func(measure.Row) bool) {
		err := r.Each(func(person int64, list []Rating) error {
			var day int32
			var place int64
			for _, x := range list {
				if x.Day != day {
					day, place = x.Day, 0
				}
				row := measure.Row{
					Person: person,
					Title:  x.TMDB,
					Rating: float64(x.Stars) / 2,
					Time:   int64(x.Day)*secondsPerDay + min(place, secondsPerDay-1),
				}
				place++
				if !yield(row) {
					return errStop
				}
			}
			return nil
		})
		if !errors.Is(err, errStop) {
			failed = err
		}
	}
	return seq, func() error { return failed }
}
