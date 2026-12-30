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

// Package wants is the titles the server lacks that a person would be
// glad of (the recommender design, 2026-12-16, §10), worked out with no
// model from their taste and kept for the ImportList whose source is
// spec.recommended. One Record per plex.tv account in
// clustarr-recommend-wants, key the account as a decimal, written by the
// recommend agent with compare-and-swap and read by the import agent.
//
// The record keeps everything a list with the lowest bar could ask for
// (Floor and above); each list takes the titles at or above its own
// minScore. A person's record is rewritten only when it changes.
package wants

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/topics"
)

const (
	// DefaultMinScore is the owner's bar (design §10, "Weight should be >=
	// 8/10 - no upper limit"): the steadied score a want has at least.
	DefaultMinScore = 8.0
	// Floor is the lowest steadied score the record keeps: a list whose
	// bar is lower than the owner's 8.0 (down to 7.0) finds what it asks
	// for here. A list may name a bar under Floor, and then is given what
	// the record has.
	Floor = 7.0
	// MinConfidence is how much evidence a want has behind its score, 0 to
	// 1. With no evidence the steadied score is the community rating alone,
	// and a title nothing the person watched resembles is no
	// recommendation for them however well rated. This is a call the owner
	// may overturn: design §10 says "the bar is the score, and nothing
	// else". Set it to 0 to take the score alone.
	MinConfidence = 0.2
	// Max is the most wants kept for one person, best first.
	Max = 200
	// MaxNearest is how many of the watched titles a want names as the
	// ones it most resembles.
	MaxNearest = 3
	// Version is raised when the way wants are worked out changes, so the
	// record is written again for everyone though no signal changed.
	Version = 2
)

// Key is account's key in clustarr-recommend-wants.
func Key(account int64) string { return strconv.FormatInt(account, 10) }

// Want is one title the server lacks.
type Want struct {
	ID     string         `json:"id"`
	Kind   recommend.Kind `json:"kind"`
	TmdbID int64          `json:"tmdbID"`
	TvdbID int64          `json:"tvdbID,omitempty"`
	ImdbID string         `json:"imdbID,omitempty"`
	Title  string         `json:"title"`
	Year   int32          `json:"year,omitempty"`
	// Score is the title's steadied score for the person, to 0.01, and
	// Confidence the evidence behind it.
	Score      float64 `json:"score"`
	Confidence float64 `json:"confidence"`
	// Nearest are up to MaxNearest TitleIDs of the watched titles it most
	// resembles, the most alike first.
	Nearest []string `json:"nearest,omitempty"`
	// At is when the title was first wanted; a rewrite keeps it.
	At time.Time `json:"at"`
}

// Record is one person's wants.
type Record struct {
	Account int64 `json:"account"`
	// Username is the name an ImportList's spec.recommended.user names the
	// person by (recommend.PersonName).
	Username     string    `json:"username,omitempty"`
	UpdatedAt    time.Time `json:"updatedAt"`
	TasteVersion int       `json:"tasteVersion"`
	Wants        []Want    `json:"wants"`
}

// Same says two records say the same, whenever they were written.
func Same(a, b Record) bool {
	return a.Account == b.Account && a.Username == b.Username && a.TasteVersion == b.TasteVersion &&
		slices.EqualFunc(a.Wants, b.Wants, func(x, y Want) bool {
			return x.At.Equal(y.At) && slices.Equal(x.Nearest, y.Nearest) &&
				x.ID == y.ID && x.Kind == y.Kind && x.TmdbID == y.TmdbID && x.TvdbID == y.TvdbID &&
				x.ImdbID == y.ImdbID && x.Title == y.Title && x.Year == y.Year &&
				x.Score == y.Score && x.Confidence == y.Confidence
		})
}

// Playable says the person's share lets them play a title of kind with
// certification. It is the check profile.Candidates makes of a library
// title (signals.Access.Plays) less the section: a title the server lacks
// is in none, so only the content-rating filter can refuse it.
func Playable(a *signals.Access, kind recommend.Kind, certification string) bool {
	if a == nil {
		return true
	}
	open := *a
	open.Sections = nil
	return open.Plays(kind, "", certification)
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

// cut2 is f to 0.01, never more than f: a score kept in the record does not
// reach a bar the title is under.
func cut2(f float64) float64 { return math.Floor(f*100+1e-9) / 100 }

// MaxLeads is how many titles outside the catalog are looked up for a
// person at a time.
const MaxLeads = 40

// Lead is a title the catalog does not hold that the provider lists beside
// titles the person is for.
type Lead struct {
	ID     string
	Kind   recommend.Kind
	TmdbID int64
	// Vote is the lasting pull of the titles that list it, summed.
	Vote float64
}

// Leads are where wants are found (§10: "The provider lists of a person's
// seeds name titles the server lacks"): the titles the catalog does not
// hold that the provider lists beside a title the person is for, a seed or
// an edge, the most voted for first, at most limit. The catalog's own
// titles the server lacks are library rows waiting for their files, which
// some list already asked for; a lead is a title nothing has asked for.
// Each is to be looked up (the metadata gateway's document, in the
// catalog's shape) and scored like any other title.
func Leads(t recommend.Taste, limit int) []Lead {
	votes := map[string]float64{}
	for _, w := range t.Watched() {
		if w.Role != recommend.RoleSeed && w.Role != recommend.RoleEdge {
			continue
		}
		pull := w.Pull()
		if pull <= 0 {
			continue
		}
		title, ok := t.Title(w.ID)
		if !ok {
			continue
		}
		for _, id := range title.Similar {
			if _, held := t.Title(id); held {
				continue
			}
			if _, seen := t.Weight(id); seen {
				continue
			}
			votes[id] += pull
		}
	}
	out := make([]Lead, 0, len(votes))
	for id, v := range votes {
		kind, tmdb, ok := recommend.ParseTitleID(id)
		if !ok || (kind != recommend.KindMovie && kind != recommend.KindSeries) {
			continue
		}
		out = append(out, Lead{ID: id, Kind: kind, TmdbID: tmdb, Vote: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Vote != out[j].Vote {
			return out[i].Vote > out[j].Vote
		}
		return out[i].ID < out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Work is the record for the person the taste is of: every title of titles
// the server lacks that they have no entry for, are not ruled out of, may
// play, and whose steadied score and confidence reach Floor and
// MinConfidence. prev, the record as it stands (nil for none), keeps each
// want's At. UpdatedAt is now.
func Work(t recommend.Taste, rec signals.Record, titles []recommend.Title, prev *Record, now time.Time) Record {
	out := Record{Account: rec.Account, Username: rec.Username, UpdatedAt: now.UTC(), TasteVersion: Version, Wants: []Want{}}
	touched := make(map[string]bool, len(rec.Entries))
	for _, e := range rec.Entries {
		touched[e.ID] = true
	}
	was := map[string]time.Time{}
	if prev != nil {
		for _, w := range prev.Wants {
			was[w.ID] = w.At
		}
	}
	var watched []recommend.Weighted
	for _, w := range t.Watched() {
		if w.Lasting > 0 {
			watched = append(watched, w)
		}
	}
	for _, ti := range titles {
		if ti.ID == "" || ti.OnServer || (ti.Kind != recommend.KindMovie && ti.Kind != recommend.KindSeries) {
			continue
		}
		if touched[ti.ID] {
			continue
		}
		if _, seen := t.Weight(ti.ID); seen {
			continue
		}
		if !Playable(rec.Access, ti.Kind, ti.Certification) {
			continue
		}
		sc := t.Score(ti.ID)
		if sc.Steadied < Floor || sc.Confidence < MinConfidence {
			continue
		}
		score, conf := cut2(sc.Steadied), round2(sc.Confidence)
		if t.RuledOut(ti.ID) {
			continue
		}
		// Nothing they avoid, and only what has a reason in them: a want
		// is a title they would be glad of.
		if avoids(rec, ti) || !t.Reasoned(ti.ID) {
			continue
		}
		at, ok := was[ti.ID]
		if !ok {
			at = now.UTC()
		}
		out.Wants = append(out.Wants, Want{
			ID: ti.ID, Kind: ti.Kind, TmdbID: ti.TmdbID, TvdbID: ti.TvdbID, ImdbID: ti.ImdbID,
			Title: ti.Title, Year: ti.Year, Score: score, Confidence: conf,
			Nearest: nearest(t, ti.ID, watched), At: at,
		})
	}
	sort.Slice(out.Wants, func(i, j int) bool {
		a, b := out.Wants[i], out.Wants[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return a.ID < b.ID
	})
	if len(out.Wants) > Max {
		out.Wants = out.Wants[:Max]
	}
	return out
}

// avoids says one of the person's declared avoids matches the title's genres
// or keywords.
func avoids(rec signals.Record, t recommend.Title) bool {
	return rec.Profile != nil && len(topics.Matching(rec.Profile.Avoids, t.Genres, t.Keywords)) > 0
}

// nearest is the MaxNearest watched titles most alike to id.
func nearest(t recommend.Taste, id string, watched []recommend.Weighted) []string {
	type near struct {
		id string
		l  float64
	}
	var ns []near
	for _, w := range watched {
		if l := t.Likeness(id, w.ID); l > 0 {
			ns = append(ns, near{w.ID, l})
		}
	}
	sort.Slice(ns, func(i, j int) bool {
		if ns[i].l != ns[j].l {
			return ns[i].l > ns[j].l
		}
		return ns[i].id < ns[j].id
	})
	if len(ns) > MaxNearest {
		ns = ns[:MaxNearest]
	}
	var out []string
	for _, n := range ns {
		out = append(out, n.id)
	}
	return out
}

// Store is the wants bucket, clustarr-recommend-wants.
type Store struct{ KV events.KV }

// Read is account's record; false for none.
func (s Store) Read(ctx context.Context, account int64) (Record, bool, error) {
	e, err := s.KV.Get(ctx, Key(account))
	if errors.Is(err, events.ErrKeyNotFound) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, fmt.Errorf("wants: the record of %d: %w", account, err)
	}
	var r Record
	if err := json.Unmarshal(e.Value, &r); err != nil {
		return Record{}, false, fmt.Errorf("wants: the record of %d: %w", account, err)
	}
	return r, true, nil
}

// Delete removes account's record; none is no error.
func (s Store) Delete(ctx context.Context, account int64) error {
	if err := s.KV.Delete(ctx, Key(account)); err != nil && !errors.Is(err, events.ErrKeyNotFound) {
		return fmt.Errorf("wants: delete %d: %w", account, err)
	}
	return nil
}

// All is every person's record. A record that does not read is skipped:
// the recommend agent's next settle writes it again.
func (s Store) All(ctx context.Context) ([]Record, error) {
	keys, err := s.KV.Keys(ctx)
	if err != nil {
		return nil, fmt.Errorf("wants: the records: %w", err)
	}
	slices.Sort(keys)
	var out []Record
	for _, k := range keys {
		account, err := strconv.ParseInt(k, 10, 64)
		if err != nil || account <= 0 {
			continue
		}
		if r, ok, err := s.Read(ctx, account); err == nil && ok {
			out = append(out, r)
		}
	}
	return out, nil
}

// Replace writes the record next makes of the one that stands (nil for
// none) by compare-and-swap, unless it is Same as it. The bool says it
// was written. A record that does not read is replaced.
func (s Store) Replace(ctx context.Context, account int64, next func(prev *Record) Record) (Record, bool, error) {
	for range 5 {
		var prev *Record
		e, err := s.KV.Get(ctx, Key(account))
		switch {
		case errors.Is(err, events.ErrKeyNotFound):
		case err != nil:
			return Record{}, false, fmt.Errorf("wants: the record of %d: %w", account, err)
		default:
			var r Record
			if json.Unmarshal(e.Value, &r) == nil {
				prev = &r
			}
		}
		r := next(prev)
		r.Account = account
		if prev != nil && Same(*prev, r) {
			return *prev, false, nil
		}
		b, err := json.Marshal(r)
		if err != nil {
			return r, false, err
		}
		if e.Revision == 0 {
			_, err = s.KV.Create(ctx, Key(account), b)
		} else {
			_, err = s.KV.Update(ctx, Key(account), b, e.Revision)
		}
		if errors.Is(err, events.ErrRevisionMismatch) || errors.Is(err, events.ErrKeyExists) {
			continue
		}
		if err != nil {
			return r, false, fmt.Errorf("wants: write the record of %d: %w", account, err)
		}
		return r, true, nil
	}
	return Record{}, false, fmt.Errorf("wants: the record of %d kept changing", account)
}
