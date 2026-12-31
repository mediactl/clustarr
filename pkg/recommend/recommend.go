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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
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

// MaxLimit is the most titles one Ask may want.
const MaxLimit = 100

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
	// Score and Parts are what the person's list kept of the title (the
	// recommendation engine design, section 7); absent on a pick that came
	// from no list.
	Score float64 `json:"score,omitempty"`
	Parts *Parts  `json:"parts,omitempty"`
	// Source is SourceTurn's "turn" on a pick the model's answer to the
	// person's packet moved or gave its reason, and Moved how many places up
	// (design, section 8); both are zero on any other pick.
	Source string `json:"source,omitempty"`
	Moved  int    `json:"moved,omitempty"`
}

// Parts are each source's scaled value and each crowd table's rank, as
// pkg/recommend/merge's Parts, which converts to it.
type Parts struct {
	Crowd   float64 `json:"crowd"`
	Ease    int     `json:"ease"`
	Walk    int     `json:"walk"`
	Content float64 `json:"content"`
	Prior   float64 `json:"prior"`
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
	// Account is the person the family of rows is for, their plex.tv
	// account id; 0 on a collection for several people, which has no rows
	// beside Top picks (the recommender design, 2026-12-16, §5.10).
	Account int64 `json:"account,omitempty"`
	// Rows are the family's rows beside Top picks, in the order Plex
	// shows them: Up next, the panels, Something different. Picks above is
	// Top picks, the declared collection's own members.
	Rows []Row `json:"rows,omitempty"`
	// Far is Something different (§5.8), the model's alone: a turn's far
	// ask writes it, while the turn's near ask and the settling write Rows
	// whole and so cannot carry it. The keeper shows it last, from
	// rows.FarFromRows rows.
	Far *Row `json:"far,omitempty"`
}

// UpdatePicks changes a collection's answer in kv (clustarr-recommend)
// under its UID by compare-and-swap: fn is given the record as it stands,
// a zero one with Collection set when there is none, and what it leaves is
// written. The recommend agent's turn writes Picks and its settling writes
// Rows, so neither may put the record whole.
func UpdatePicks(ctx context.Context, kv events.KV, uid string, fn func(*Picks) error) (Picks, error) {
	for range 5 {
		var p Picks
		e, err := kv.Get(ctx, uid)
		switch {
		case errors.Is(err, events.ErrKeyNotFound):
		case err != nil:
			return p, fmt.Errorf("recommend: the picks of %s: %w", uid, err)
		default:
			if json.Unmarshal(e.Value, &p) != nil {
				p = Picks{}
			}
		}
		p.Collection = uid
		if err := fn(&p); err != nil {
			return p, err
		}
		b, err := json.Marshal(p)
		if err != nil {
			return p, err
		}
		if e.Revision == 0 {
			_, err = kv.Create(ctx, uid, b)
		} else {
			_, err = kv.Update(ctx, uid, b, e.Revision)
		}
		if errors.Is(err, events.ErrRevisionMismatch) || errors.Is(err, events.ErrKeyExists) {
			continue
		}
		if err != nil {
			return p, fmt.Errorf("recommend: write the picks of %s: %w", uid, err)
		}
		return p, nil
	}
	return Picks{}, fmt.Errorf("recommend: the picks of %s kept changing", uid)
}
