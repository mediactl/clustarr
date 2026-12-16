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

// Package recommend is what recommendations are made of
// (docs/superpowers/specs/2026-12-16-recommendations-design.md, §14): each
// Plex user's History, their recent titles and the candidates the
// provider's "similar" titles of those make, less what they watched; and
// the Ask a list or a collection puts to a model, which chooses among the
// candidates (grounded) or names titles of its own (freeform), always
// with a reason.
package recommend

import (
	"strconv"
	"time"
)

// Kind is what a title is.
type Kind string

const (
	KindMovie  Kind = "movie"
	KindSeries Kind = "series"
)

// Kinds are the kinds recommended, in shelf order.
var Kinds = []Kind{KindMovie, KindSeries}

// Shelf is one kind of candidate, outside the library or in it: what a
// person's history keeps MaxCandidates of.
type Shelf struct {
	Kind      Kind
	InLibrary bool
}

// Holds says whether a candidate of kind, in or out of the library, is on s.
func (s Shelf) Holds(kind Kind, inLibrary bool) bool {
	return s.Kind == kind && s.InLibrary == inLibrary
}

// Of is the candidates on s, in their order.
func (s Shelf) Of(cands []Candidate) []Candidate {
	var out []Candidate
	for _, c := range cands {
		if s.Holds(c.Kind, c.InLibrary) {
			out = append(out, c)
		}
	}
	return out
}

// Watched is one title a person watched.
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

// Key is the candidate's identity: its kind and TMDB id.
func (c Candidate) Key() string { return Key(c.Kind, c.TmdbID) }

// Key is a title's identity: its kind and TMDB id.
func Key(kind Kind, tmdbID int64) string {
	return string(kind) + ":" + strconv.FormatInt(tmdbID, 10)
}

// AccountKey is a plex.tv account's key in clustarr-recommend-history.
func AccountKey(account int64) string { return strconv.FormatInt(account, 10) }

// History is one person's: what the manager's pass writes to
// clustarr-recommend-history, and every list and collection reads.
type History struct {
	Account int64 `json:"account"`
	// Username is the person's plex.tv username, which a list or a
	// collection names them by.
	Username string `json:"username,omitempty"`
	// Owner is set on the server owner's, whom a list or collection that
	// names nobody is for.
	Owner   bool      `json:"owner,omitempty"`
	BuiltAt time.Time `json:"builtAt"`
	// Recent are their most recently watched titles, newest first.
	Recent []Watched `json:"recent"`
	// Candidates are MaxCandidates of each shelf, best first.
	Candidates []Candidate `json:"candidates"`
}

// Ask is one question to the model: up to Limit titles of Kind for the
// people whose Recent it shows, chosen among Candidates (grounded) or, with
// none, named by the model (freeform). Prompt, when set, is what they want.
type Ask struct {
	Kind Kind `json:"kind"`
	// InLibrary says the candidates are the library's own, which the
	// people have not watched.
	InLibrary  bool        `json:"inLibrary,omitempty"`
	Prompt     string      `json:"prompt,omitempty"`
	Recent     []Watched   `json:"recent,omitempty"`
	Candidates []Candidate `json:"candidates,omitempty"`
	Limit      int         `json:"limit"`
}

// Task is a recommended collection's question: what the manager hands the
// recommend agent, which answers it in clustarr-recommend under
// Collection.
type Task struct {
	// Collection is the PlexCollection's UID; Namespace and Name name it
	// in logs.
	Collection string `json:"collection"`
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	// URL and Model are the collection's model; empty is the agent's.
	URL   string `json:"url,omitempty"`
	Model string `json:"model,omitempty"`
	Ask   Ask    `json:"ask"`
	// Inputs is the Digest of what the model is shown.
	Inputs string `json:"inputs"`
}

// Pick is one title the model chose or named.
type Pick struct {
	Kind   Kind   `json:"kind"`
	Title  string `json:"title"`
	Year   int32  `json:"year,omitempty"`
	TmdbID int64  `json:"tmdbID,omitempty"`
	TvdbID int64  `json:"tvdbID,omitempty"`
	Poster string `json:"poster,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Because are the watched titles a grounded pick is recommended beside.
	Because []string `json:"because,omitempty"`
	// Rank is the pick's place, from 1.
	Rank int `json:"rank"`
}

// Key is the pick's identity.
func (p Pick) Key() string { return Key(p.Kind, p.TmdbID) }

// Picks is a collection's answer: what the recommend agent writes.
type Picks struct {
	Collection string    `json:"collection"`
	BuiltAt    time.Time `json:"builtAt"`
	// Model is the model that chose them; empty when the model could not
	// be asked and the picks are the candidates in score order.
	Model string `json:"model,omitempty"`
	Picks []Pick `json:"picks"`
	// Inputs is the Digest of the task they were built from.
	Inputs string `json:"inputs,omitempty"`
}
