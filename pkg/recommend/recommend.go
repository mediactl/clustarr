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

// Package recommend builds each Plex user's recommendations
// (docs/superpowers/specs/2026-12-16-recommendations-design.md): candidates
// from the provider's "similar" titles of what the person watched, less
// what they watched and what they dismissed, ranked and explained by a
// model that may only choose among them. Titles the library lacks are
// suggestions to add; titles it holds are what the person's "Recommended
// for" collections in Plex are made of.
package recommend

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Kind is what a title is.
type Kind string

const (
	KindMovie  Kind = "movie"
	KindSeries Kind = "series"
)

// Kinds are the kinds recommended, in the order the page shows them.
var Kinds = []Kind{KindMovie, KindSeries}

// Shelf is one list the model ranks: a kind's titles the library lacks, or
// with InLibrary those it holds.
type Shelf struct {
	Kind      Kind
	InLibrary bool
}

// Shelves are every shelf, in the order a build ranks them.
var Shelves = []Shelf{
	{Kind: KindMovie},
	{Kind: KindSeries},
	{Kind: KindMovie, InLibrary: true},
	{Kind: KindSeries, InLibrary: true},
}

// Holds says whether a candidate or pick of kind and inLibrary is on s.
func (s Shelf) Holds(kind Kind, inLibrary bool) bool {
	return s.Kind == kind && s.InLibrary == inLibrary
}

// Watched is one title a person watched: a movie, or the series an episode
// belongs to.
type Watched struct {
	Kind     Kind      `json:"kind"`
	Title    string    `json:"title"`
	Year     int32     `json:"year,omitempty"`
	TmdbID   int64     `json:"tmdbID,omitempty"`
	ViewedAt time.Time `json:"viewedAt"`
}

// Candidate is a title a provider recommends beside something the person
// watched: one the library does not have, or with InLibrary one it holds
// that they have not watched.
type Candidate struct {
	Kind      Kind   `json:"kind"`
	Title     string `json:"title"`
	Year      int32  `json:"year,omitempty"`
	TmdbID    int64  `json:"tmdbID"`
	TvdbID    int64  `json:"tvdbID,omitempty"`
	InLibrary bool   `json:"inLibrary,omitempty"`
	// Poster is the provider's poster URL, or "".
	Poster string `json:"poster,omitempty"`
	// Because are the watched titles that recommend it, most recent first.
	Because []string `json:"because"`
	// Score orders candidates before the model sees them, and is the order
	// of the fallback: thousandths of the recency-weighted count of the
	// watched titles that recommend it.
	Score int64 `json:"score"`
}

// Key is the candidate's identity across builds: what a dismissal names.
func (c Candidate) Key() string { return Key(c.Kind, c.TmdbID) }

// Key is a title's identity: its kind and TMDB id.
func Key(kind Kind, tmdbID int64) string {
	return string(kind) + ":" + strconv.FormatInt(tmdbID, 10)
}

// AccountKey is a person's key in clustarr-recommend and
// clustarr-recommend-dismissed: their plex.tv account id.
func AccountKey(account int64) string { return strconv.FormatInt(account, 10) }

// Task is one person's build: what the manager hands the agent.
type Task struct {
	// Account is the person's plex.tv account id.
	Account  int64  `json:"account"`
	Username string `json:"username,omitempty"`
	// Recent are the person's most recently watched distinct titles.
	Recent     []Watched   `json:"recent"`
	Candidates []Candidate `json:"candidates"`
	// Inputs is the task's Digest, which the agent keeps on the picks it
	// writes, so the next pass knows whether anything changed.
	Inputs string `json:"inputs,omitempty"`
}

// Pick is one recommendation as the page shows it.
type Pick struct {
	Kind   Kind   `json:"kind"`
	Title  string `json:"title"`
	Year   int32  `json:"year,omitempty"`
	TmdbID int64  `json:"tmdbID"`
	TvdbID int64  `json:"tvdbID,omitempty"`
	// InLibrary is set on a title the library holds, which the person has
	// not watched: a member of their "Recommended for" collection.
	InLibrary bool     `json:"inLibrary,omitempty"`
	Poster    string   `json:"poster,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	Because   []string `json:"because,omitempty"`
	// Rank is the pick's place on its shelf, from 1.
	Rank int `json:"rank"`
}

// Key is the pick's identity.
func (p Pick) Key() string { return Key(p.Kind, p.TmdbID) }

// Picks is one person's recommendations: what the agent writes.
type Picks struct {
	Account int64 `json:"account"`
	// Username is the person's plex.tv username: what their collections
	// are titled for.
	Username string    `json:"username,omitempty"`
	BuiltAt  time.Time `json:"builtAt"`
	// Model is the model that ranked them; empty when the model could not
	// be asked and the picks are the candidates in score order.
	Model string `json:"model,omitempty"`
	Picks []Pick `json:"picks"`
	// Inputs is the Digest of the task they were built from.
	Inputs string `json:"inputs,omitempty"`
}

// Dismissed is one person's dismissed titles, newest last.
type Dismissed struct {
	Keys []string `json:"keys"`
}

// MaxDismissed caps a person's dismissals; the oldest go first.
const MaxDismissed = 2000

// Add records key as dismissed, once, keeping the newest MaxDismissed.
func (d *Dismissed) Add(key string) {
	for i, k := range d.Keys {
		if k == key {
			d.Keys = append(d.Keys[:i], d.Keys[i+1:]...)
			break
		}
	}
	d.Keys = append(d.Keys, key)
	if n := len(d.Keys) - MaxDismissed; n > 0 {
		d.Keys = d.Keys[n:]
	}
}

// Set is the dismissals as a set.
func (d *Dismissed) Set() map[string]bool {
	m := make(map[string]bool, len(d.Keys))
	for _, k := range d.Keys {
		m[k] = true
	}
	return m
}

// ParseKey is the kind and TMDB id of a Key; an error for anything Key
// does not make.
func ParseKey(key string) (Kind, error) {
	kind, id, ok := strings.Cut(key, ":")
	n, err := strconv.ParseInt(id, 10, 64)
	if !ok || err != nil || n <= 0 || !slices.Contains(Kinds, Kind(kind)) {
		return "", fmt.Errorf("recommend: %q names no title", key)
	}
	return Kind(kind), nil
}
