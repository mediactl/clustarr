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

// Package recommendtest is a small catalog and the watching of a person
// worked into a taste by the real producers (signals.Build, profile.Build),
// for the tests of the rows, the settle, the near ask and fit_titles. Nothing
// here is shaped like an answer: a test reads what the code makes of it.
package recommendtest

import (
	"fmt"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

// Now is the clock of every test.
var Now = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

// Day is a day.
const Day = 24 * time.Hour

// Section is the library of the movies; Shows the library of the series.
const (
	Section = "Movies"
	Shows   = "TV Shows"
)

// Account is the person the records are for.
const Account int64 = 7

// The clusters of the catalog: each is alike within itself and little alike
// to the others.
type cluster struct {
	name     string
	base     int64
	n        int
	genres   []string
	keywords []string
	people   []string
	cast     []string
	year     int32
}

var clusters = []cluster{
	{"crime", 100, 26, []string{"crime", "drama"}, []string{"heist", "gangster", "betrayal", "noir", "underworld"}, []string{"Mann", "Scorsese"}, []string{"Pacino", "DeNiro", "Pesci"}, 1990},
	{"scifi", 200, 26, []string{"science fiction", "thriller"}, []string{"android", "dystopia", "space", "simulation", "artificial mind"}, []string{"Villeneuve", "Scott"}, []string{"Ford", "Gosling", "Weaver"}, 1982},
	{"comedy", 300, 14, []string{"comedy"}, []string{"parody", "slapstick", "sketch", "road trip", "buddy"}, []string{"Brooks", "Zucker"}, []string{"Moranis", "Candy", "Pryor"}, 1985},
}

// ID is the title id of the n-th title of a cluster ("crime", "scifi",
// "comedy").
func ID(name string, n int) string {
	for _, c := range clusters {
		if c.name == name {
			return recommend.TitleID(recommend.KindMovie, c.base+int64(n))
		}
	}
	panic("recommendtest: no cluster " + name)
}

// Catalog is 66 films in the Movies section, in three clusters, and four
// series in TV Shows, all on the server and unwatched.
func Catalog() []recommend.Title {
	var out []recommend.Title
	for _, c := range clusters {
		for i := range c.n {
			t := recommend.Title{
				ID: recommend.TitleID(recommend.KindMovie, c.base+int64(i)), Kind: recommend.KindMovie, TmdbID: c.base + int64(i),
				Title: fmt.Sprintf("%s %02d", c.name, i), Year: c.year + int32(i%8),
				Genres: c.genres, Keywords: append(append([]string(nil), c.keywords...), fmt.Sprintf("%s-theme-%d", c.name, i)),
				Directors: []string{c.people[i%2]}, Cast: c.cast,
				Franchise: fmt.Sprintf("The %s Saga %d", c.name, i/4),
				Runtime:   100 + int32(i%5)*3, Certification: "R", Language: "en", Rating: 7 + float64(i%3)/2, Votes: 5000,
				OnServer: true, Name: fmt.Sprintf("%s-%02d", c.name, i), Section: Section,
				AddedAt: Now.Add(-90 * Day),
			}
			for _, d := range []int{1, 2} {
				if i+d < c.n {
					t.Similar = append(t.Similar, recommend.TitleID(recommend.KindMovie, c.base+int64(i+d)))
				}
			}
			out = append(out, t)
		}
	}
	for i := range 4 {
		out = append(out, recommend.Title{
			ID: recommend.TitleID(recommend.KindSeries, 400+int64(i)), Kind: recommend.KindSeries, TmdbID: 400 + int64(i), TvdbID: 9000 + int64(i),
			Title: fmt.Sprintf("Show %d", i), Year: 2015 + int32(i), Genres: []string{"drama"}, Keywords: []string{"family", fmt.Sprintf("show-%d", i)},
			Runtime: 45, Certification: "TV-MA", Language: "en", Rating: 8, Votes: 9000, OnServer: true, Name: fmt.Sprintf("show-%d", i),
			Section: Shows, AddedAt: Now.Add(-200 * Day), Seasons: 2, Episodes: 10, Status: "continuing",
		})
	}
	return out
}

// Watch is one thing a person did: they played the title DaysAgo days ago
// and, if Rating is above 0, rated it then.
type Watch struct {
	ID      string
	DaysAgo float64
	Rating  int32
}

func ago(days float64) time.Time { return Now.Add(-time.Duration(days * float64(Day))) }

// Record is the signals of a person who did watches, built by
// signals.Build from what Plex would say. Managed is set as given.
func Record(managed bool, titles []recommend.Title, watches ...Watch) signals.Record {
	byID := map[string]recommend.Title{}
	for _, t := range titles {
		byID[t.ID] = t
	}
	in := signals.Input{Items: map[string]signals.Item{}}
	for _, w := range watches {
		t := byID[w.ID]
		in.Items[w.ID] = signals.Item{Kind: t.Kind, Name: t.Name, TmdbID: t.TmdbID, TvdbID: t.TvdbID, Title: t.Title, Year: t.Year}
		in.Plays = append(in.Plays, signals.Play{ID: w.ID, At: ago(w.DaysAgo)})
		st := signals.Standing{ID: w.ID, Count: 1, LastAt: ago(w.DaysAgo)}
		if w.Rating > 0 {
			st.Rated, st.Rating, st.RatedAt = true, w.Rating, ago(w.DaysAgo)
		}
		in.Standings = append(in.Standings, st)
	}
	return signals.Build(signals.Record{Account: Account, Username: "owner", Owner: true, Managed: managed}, in, Now)
}

// Profile is the taste of the person who did watches, with mem's pool
// registry when given.
func Profile(managed bool, mem *memory.Record, watches ...Watch) *profile.Profile {
	titles := Catalog()
	return profile.Build(Record(managed, titles, watches...), titles, mem, Now)
}

// Declared is the person's collection: Rows rows of at most limit titles.
func Declared(rows, limit int) recommend.Declared {
	return recommend.Declared{
		UID: "uid-top", Namespace: "clustarr-system", Name: "recs", Section: Section, Kind: recommend.KindMovie,
		Limit: limit, Rows: rows, Accounts: []int64{Account},
	}
}

// Loved is the watching of a person who loves the crime cluster, likes two
// science fiction films and turned a comedy off, the most recent last.
func Loved() []Watch {
	return []Watch{
		{ID("scifi", 0), 60, 9},
		{ID("scifi", 1), 50, 9},
		{ID("crime", 0), 30, 10},
		{ID("crime", 1), 20, 10},
		{ID("crime", 2), 12, 10},
		{ID("crime", 3), 6, 10},
		{ID("crime", 4), 3, 10},
		{ID("comedy", 0), 8, 2},
		{ID("scifi", 2), 1, 0},
	}
}
