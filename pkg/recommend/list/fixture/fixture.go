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

// Package fixture makes the synthetic library the tests of a person's list
// share: invented films, a tiny model through linear.NewTable and linear.New,
// signals, and the taste profile.Build makes of them.
package fixture

import (
	"strconv"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

// Library is the Plex library of every fixture title.
const Library = "Movies"

// Account is the person.
const Account = int64(7)

// Now is when everything is worked out, and LastDay the dataset's last.
var (
	Now     = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	LastDay = time.Date(2023, 10, 1, 0, 0, 0, 0, time.UTC)
	Built   = time.UnixMilli(1798675200000).UTC()
)

// ID is film n's title id.
func ID(n int) string { return recommend.TitleID(recommend.KindMovie, int64(n)) }

// Films are films 1 to n, each with facts of its own, so that no two are
// alike until a test makes them so.
func Films(n int) []recommend.Title {
	out := make([]recommend.Title, n)
	for i := range out {
		k := strconv.Itoa(i + 1)
		out[i] = recommend.Title{
			ID: ID(i + 1), Kind: recommend.KindMovie, TmdbID: int64(i + 1), Title: "Film " + k,
			Year: 2000, Genres: []string{"genre " + k}, Keywords: []string{"keyword " + k},
			Directors: []string{"director " + k}, Rating: 6, Votes: 100,
			OnServer: true, Section: Library, Name: "film-" + k,
		}
	}
	return out
}

// Rows are a table's rows by film number: each film's neighbours, heaviest
// first.
type Rows map[int][]Weight

// Weight is one neighbour.
type Weight struct {
	Film   int
	Weight float32
}

// Model is a model of films 1 to n with rows as its ease and walk tables and
// as its content table. A film in noRow has no crowd row.
func Model(n int, rows Rows, noRow ...int) *linear.Model {
	ids, likes := make([]int32, n), make([]uint32, n)
	packed := make([][]linear.Neighbor, n)
	k := 1
	for i := range n {
		ids[i], likes[i] = int32(i+1), 100
		for _, w := range rows[i+1] {
			packed[i] = append(packed[i], linear.Neighbor{Index: uint32(w.Film - 1), Weight: w.Weight})
		}
		k = max(k, len(packed[i]))
	}
	for _, f := range noRow {
		likes[f-1] = 0
	}
	var tables []*linear.Table
	for _, name := range []string{linear.EASE, linear.Walk, linear.Content} {
		t, err := linear.NewTable(name, k, packed)
		if err != nil {
			panic(err)
		}
		tables = append(tables, t)
	}
	m, err := linear.New(Built, ids, likes, tables...)
	if err != nil {
		panic(err)
	}
	return m
}

// Rated is film n played once and rated, ago before Now.
func Rated(n int, rating int32, ago time.Duration) signals.Entry {
	e := Played(n, 1, ago)
	e.Rated, e.Rating, e.RatedAt = true, rating, e.LastAt
	return e
}

// Played is film n played plays times, the last ago before Now.
func Played(n, plays int, ago time.Duration) signals.Entry {
	at := Now.Add(-ago)
	return signals.Entry{
		ID: ID(n), Kind: recommend.KindMovie, TmdbID: int64(n), Title: "Film " + strconv.Itoa(n),
		Plays: int32(plays), FirstAt: at, LastAt: at, //nolint:gosec // a test's count
	}
}

// Record is the person's signals.
func Record(profile *recommend.PersonProfile, entries ...signals.Entry) signals.Record {
	return signals.Record{Account: Account, Managed: true, BuiltAt: Now, Profile: profile, Entries: entries}
}
