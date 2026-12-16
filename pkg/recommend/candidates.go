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

package recommend

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// HalfLife is how fast a watch's weight fades: a title watched 60 days
	// ago counts half as much as one watched today.
	HalfLife = 60 * 24 * time.Hour
	// MaxCandidates is how many of each shelf a person's history keeps: a
	// recommended collection of up to 100 chooses among the library's own.
	MaxCandidates = 100
	// MaxRecent is how many recent titles the model is shown.
	MaxRecent = 30
	// MaxBecause is how many watched titles a candidate names.
	MaxBecause = 3
)

// Similar is one title a provider recommends beside a watched one.
type Similar struct {
	Title  string
	Year   int32
	TmdbID int64
	TvdbID int64
	Poster string
}

// Source is a watched title in the library and its provider's similar
// titles; one with none still says the title was watched.
type Source struct {
	Watched Watched
	Similar []Similar
}

// Owned says whether the library already holds a title, by kind and TMDB id.
type Owned func(kind Kind, tmdbID int64) bool

// Candidates merges the similar titles of what a person watched into
// candidates, dropping what they watched, and
// marking InLibrary what the library holds; each is scored by how many
// watched titles recommend it and how recently those were watched. The
// best MaxCandidates of each shelf, in Shelves' kind order with the
// library's own after the rest of a kind, best first.
func Candidates(now time.Time, sources []Source, owned Owned) []Candidate {
	watched := map[string]bool{}
	for _, s := range sources {
		watched[Key(s.Watched.Kind, s.Watched.TmdbID)] = true
	}
	type acc struct {
		c      Candidate
		weight float64
		latest map[string]time.Time
	}
	byKey := map[string]*acc{}
	for _, s := range sources {
		w := weight(now, s.Watched.ViewedAt)
		for _, sim := range s.Similar {
			if sim.TmdbID <= 0 {
				continue
			}
			k := Key(s.Watched.Kind, sim.TmdbID)
			if watched[k] {
				continue
			}
			a := byKey[k]
			if a == nil {
				a = &acc{c: Candidate{
					Kind: s.Watched.Kind, Title: strings.TrimSpace(sim.Title), Year: sim.Year, TmdbID: sim.TmdbID, TvdbID: sim.TvdbID,
					InLibrary: owned != nil && owned(s.Watched.Kind, sim.TmdbID),
				}, latest: map[string]time.Time{}}
				byKey[k] = a
			}
			if a.c.TvdbID == 0 {
				a.c.TvdbID = sim.TvdbID
			}
			if a.c.Poster == "" {
				a.c.Poster = sim.Poster
			}
			name := label(s.Watched)
			if t, ok := a.latest[name]; !ok || s.Watched.ViewedAt.After(t) {
				if !ok {
					a.weight += w
				}
				a.latest[name] = s.Watched.ViewedAt
			}
		}
	}
	var out []Candidate
	for _, a := range byKey {
		if a.c.Title == "" {
			continue
		}
		names := make([]string, 0, len(a.latest))
		for n := range a.latest {
			names = append(names, n)
		}
		slices.SortFunc(names, func(x, y string) int {
			if c := a.latest[y].Compare(a.latest[x]); c != 0 {
				return c
			}
			return strings.Compare(x, y)
		})
		if len(names) > MaxBecause {
			names = names[:MaxBecause]
		}
		a.c.Because = names
		a.c.Score = int64(math.Round(a.weight * 1000))
		out = append(out, a.c)
	}
	slices.SortFunc(out, func(x, y Candidate) int {
		if x.Kind != y.Kind {
			return kindOrder(x.Kind) - kindOrder(y.Kind)
		}
		if x.InLibrary != y.InLibrary {
			if y.InLibrary {
				return -1
			}
			return 1
		}
		if x.Score != y.Score {
			if x.Score > y.Score {
				return -1
			}
			return 1
		}
		return strings.Compare(x.Key(), y.Key())
	})
	return capPerShelf(out, MaxCandidates)
}

// Recent is the person's most recently watched distinct titles, newest
// first, at most MaxRecent.
func Recent(watched []Watched) []Watched {
	ws := slices.Clone(watched)
	slices.SortStableFunc(ws, func(x, y Watched) int { return y.ViewedAt.Compare(x.ViewedAt) })
	seen := map[string]bool{}
	var out []Watched
	for _, w := range ws {
		k := Key(w.Kind, w.TmdbID)
		if w.TmdbID == 0 {
			k = string(w.Kind) + ":" + w.Title
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, w)
		if len(out) == MaxRecent {
			break
		}
	}
	return out
}

// weight is a watch's weight now: 1 today, halving every HalfLife.
func weight(now, at time.Time) float64 {
	age := max(now.Sub(at), 0)
	return math.Pow(0.5, float64(age)/float64(HalfLife))
}

func label(w Watched) string {
	if w.Year > 0 {
		return w.Title + " (" + itoa(w.Year) + ")"
	}
	return w.Title
}

func kindOrder(k Kind) int {
	for i, x := range Kinds {
		if x == k {
			return i
		}
	}
	return len(Kinds)
}

func capPerShelf(cs []Candidate, n int) []Candidate {
	count := map[Shelf]int{}
	out := cs[:0]
	for _, c := range cs {
		shelf := Shelf{Kind: c.Kind, InLibrary: c.InLibrary}
		if count[shelf] < n {
			count[shelf]++
			out = append(out, c)
		}
	}
	return out
}

func itoa(n int32) string { return strconv.FormatInt(int64(n), 10) }
