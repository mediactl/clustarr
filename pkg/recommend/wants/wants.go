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
// language model from their taste, and for films from what public people's
// likes resemble (pkg/recommend/linear/lead), and kept for the ImportList
// whose source is spec.recommended. One Record per plex.tv account in
// clustarr-recommend-wants, key the account as a decimal, written by the
// recommend agent with compare-and-swap and read by the import agent.
//
// The record keeps everything a list with the lowest bar could ask for
// (Floor and above); each list takes the titles at or above its own
// minScore. A person's record is rewritten only when it changes.
package wants

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/score"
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
	Version = 3
	// MaxNewCrowd is the most new films the crowd may put on a person's
	// wants in any NewCrowdWindow. A want is downloaded with nobody
	// watching; its film then leaves the leads, the next one moves up and the
	// person is settled again, so without a count the crowd would walk down
	// its whole file on no play at all.
	MaxNewCrowd    = 5
	NewCrowdWindow = 7 * 24 * time.Hour
	// MinVotes is the fewest provider votes behind the rating of a film the
	// crowd found: a film with no rating, or a handful of votes, reads as an
	// average one (score.Community) and would pass MinCommunity unjudged.
	MinVotes = 100
	// MinCommunity is the least community rating, steadied by its votes, of a
	// film the crowd found: what is wanted is downloaded, and a poor film
	// costs more than a missing one (a call).
	MinCommunity = 6.0
	// MinEvidence is the fewest of a person's positives that speak for a film
	// the crowd found: one shared title is a coincidence.
	MinEvidence = 2
	// evidenceHalf is the evidence at which a crowd want's confidence is one
	// half (design section 5.6).
	evidenceHalf = 3.0
)

// The sources of a want, Want.Source.
const (
	// SourceCrowd is a film the public's likes put forward.
	SourceCrowd = "crowd"
	// SourceLists is every other want: the catalog's own titles with no file
	// and what the provider lists beside what the person is for.
	SourceLists = "lists"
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
	// resembles, the most alike first; for a crowd want, of those that carry
	// it in the crowd, the largest share first.
	Nearest []string `json:"nearest,omitempty"`
	// Source is what found it, SourceCrowd or SourceLists.
	Source string `json:"source,omitempty"`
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
	// CrowdNew is the films the crowd put on the wants within NewCrowdWindow,
	// at most MaxNewCrowd. It is kept after a want leaves the record, as a
	// downloaded one does.
	CrowdNew []Admitted `json:"crowdNew,omitempty"`
}

// Admitted is a film the crowd newly put on the wants, and when.
type Admitted struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
}

// Same says two records say the same, whenever they were written.
func Same(a, b Record) bool {
	return a.Account == b.Account && a.Username == b.Username && a.TasteVersion == b.TasteVersion &&
		slices.EqualFunc(a.CrowdNew, b.CrowdNew, func(x, y Admitted) bool { return x.ID == y.ID && x.At.Equal(y.At) }) &&
		slices.EqualFunc(a.Wants, b.Wants, func(x, y Want) bool {
			return x.At.Equal(y.At) && slices.Equal(x.Nearest, y.Nearest) &&
				x.ID == y.ID && x.Kind == y.Kind && x.TmdbID == y.TmdbID && x.TvdbID == y.TvdbID &&
				x.ImdbID == y.ImdbID && x.Title == y.Title && x.Year == y.Year && x.Source == y.Source &&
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

// Crowd is a film the catalog does not hold as the crowd sees it for one
// person (pkg/recommend/linear/lead).
type Crowd struct {
	ID     string
	TmdbID int64
	// Value is the crowd's, scaled: the best lead 1, falling to 0.
	Value float64
	// Evidence is how many of the person's positives speak for it.
	Evidence int
	// Because are TitleIDs of the positives that carry it, the largest first.
	Because []string
	// Held says the catalog holds it or the person has touched it. It keeps
	// its place among the crowd's and is not looked up, so that a film that
	// arrives does not let the next one in.
	Held bool
	// Listed says the provider's lists put it forward too, so that the taste
	// may want it on its own when the crowd's gates do not pass it.
	Listed bool
}

// Rank is one ranking of the crowd's leads from each library's: a film of two
// keeps the larger value, and on a tie the larger evidence. The best first.
func Rank(libraries ...[]Crowd) []Crowd {
	best := map[string]Crowd{}
	for _, l := range libraries {
		for _, c := range l {
			had, ok := best[c.ID]
			if !ok || c.Value > had.Value || (c.Value == had.Value && c.Evidence > had.Evidence) {
				best[c.ID] = c
			}
		}
	}
	out := slices.Collect(maps.Values(best))
	slices.SortFunc(out, func(a, b Crowd) int {
		return cmp.Or(cmp.Compare(b.Value, a.Value), cmp.Compare(b.Evidence, a.Evidence), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// Places says which titles outside the catalog are looked up, and in what
// order, MaxLeads at most. lists are all of Leads(t, 0); crowd the person's
// whole ranking of the crowd's leads (Rank), held films included.
//
// With no crowd lead it is the lists' first MaxLeads. With some, the series of
// those keep their places and come first, and the places left are the films':
// half for the crowd and half for the lists' films, which reach films newer
// than the dataset, a half that is not filled going to the other. The crowd's
// places are the top of its ranking as it stands: a held film there is dropped
// afterwards and its place is not filled from further down. It answers the
// lookups and the crowd leads among them, by id.
func Places(crowd []Crowd, lists []Lead) ([]Lead, map[string]Crowd) {
	today := lists[:min(len(lists), MaxLeads)]
	if len(crowd) == 0 {
		return today, nil
	}
	listed := map[string]bool{}
	var out []Lead
	for _, l := range today {
		listed[l.ID] = true
		if l.Kind != recommend.KindMovie {
			out = append(out, l)
		}
	}
	room := MaxLeads - len(out)
	// films are the lists' that the first n of the crowd do not already take.
	films := func(n int) []Lead {
		taken := map[string]bool{}
		for _, c := range crowd[:n] {
			taken[c.ID] = true
		}
		var f []Lead
		for _, l := range lists {
			if l.Kind == recommend.KindMovie && !taken[l.ID] {
				f = append(f, l)
			}
		}
		return f
	}
	nc := min(len(crowd), room/2)
	nl := min(len(films(nc)), room-nc)
	nc = min(len(crowd), room-nl)
	f := films(nc)
	f = f[:min(len(f), room-nc)]
	chosen := make(map[string]Crowd, nc)
	// Turn about, so that a budget that ends early cuts both halves alike.
	for i := range max(nc, len(f)) {
		if i < nc && !crowd[i].Held {
			c := crowd[i]
			c.Listed = listed[c.ID]
			chosen[c.ID] = c
			out = append(out, Lead{ID: c.ID, Kind: recommend.KindMovie, TmdbID: c.TmdbID})
		}
		if i < len(f) {
			out = append(out, f[i])
		}
	}
	return out, chosen
}

// Work is the record for the person the taste is of: every title of titles
// the server lacks that they have no entry for, are not ruled out of, may
// play, and whose steadied score and confidence reach Floor and
// MinConfidence. prev, the record as it stands (nil for none), keeps each
// want's At. UpdatedAt is now.
func Work(t recommend.Taste, rec signals.Record, titles []recommend.Title, prev *Record, now time.Time) Record {
	return WorkCrowd(t, rec, titles, nil, prev, now)
}

// WorkCrowd is Work with the films among titles that the crowd found, by id.
// Such a film is wanted only with a crowd value over 0, a community rating of
// MinCommunity from MinVotes or more and the evidence of MinEvidence
// positives; its score is the larger of the taste's and the crowd's, community
// + score.Gain x value x confidence, with confidence evidence / (evidence +
// 3). Likeness is not asked of it (MinConfidence, Taste.Reasoned): the crowd
// finds what resembles nothing watched. Floor and everything that keeps a
// title from the person stand. At most MaxNewCrowd of them are new to the
// record in any NewCrowdWindow, the best first; one past that is wanted only
// as the lists would want it.
func WorkCrowd(
	t recommend.Taste, rec signals.Record, titles []recommend.Title, crowd map[string]Crowd, prev *Record, now time.Time,
) Record {
	out := Record{Account: rec.Account, Username: rec.Username, UpdatedAt: now.UTC(), TasteVersion: Version, Wants: []Want{}}
	touched := make(map[string]bool, len(rec.Entries))
	for _, e := range rec.Entries {
		touched[e.ID] = true
	}
	was := map[string]time.Time{}
	// counted are the films that are not new: a standing crowd want, and one
	// the crowd put on the wants within the window.
	counted := map[string]bool{}
	// listedBefore are the standing wants the crowd did not put there.
	listedBefore := map[string]bool{}
	if prev != nil {
		for _, w := range prev.Wants {
			was[w.ID] = w.At
			if w.Source == SourceCrowd {
				counted[w.ID] = true
			} else {
				listedBefore[w.ID] = true
			}
		}
		for _, a := range prev.CrowdNew {
			if now.Sub(a.At) < NewCrowdWindow {
				out.CrowdNew = append(out.CrowdNew, a)
				counted[a.ID] = true
			}
		}
	}
	var watched []recommend.Weighted
	for _, w := range t.Watched() {
		if w.Lasting > 0 {
			watched = append(watched, w)
		}
	}
	// fromCrowd are what the crowd would have wanted, and otherwise what the
	// lists would of those, by id.
	var fromCrowd []Want
	otherwise := map[string]Want{}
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
		// Nothing ruled out and nothing they avoid.
		if t.RuledOut(ti.ID) || avoids(rec, ti) {
			continue
		}
		at, ok := was[ti.ID]
		if !ok {
			at = now.UTC()
		}
		want := func(steadied, confidence float64, source string, near []string) Want {
			return Want{
				ID: ti.ID, Kind: ti.Kind, TmdbID: ti.TmdbID, TvdbID: ti.TvdbID, ImdbID: ti.ImdbID,
				Title: ti.Title, Year: ti.Year, Score: cut2(steadied), Confidence: round2(confidence),
				Nearest: slices.Clone(near), Source: source, At: at,
			}
		}
		sc := t.Score(ti.ID)
		// As the lists want a title: only what has a reason in the person.
		listed := sc.Steadied >= Floor && sc.Confidence >= MinConfidence && t.Reasoned(ti.ID)
		found, byCrowd := crowd[ti.ID]
		if !byCrowd {
			if listed {
				out.Wants = append(out.Wants, want(sc.Steadied, sc.Confidence, SourceLists, nearest(t, ti.ID, watched)))
			}
			continue
		}
		if listed && (found.Listed || listedBefore[ti.ID]) {
			otherwise[ti.ID] = want(sc.Steadied, sc.Confidence, SourceLists, nearest(t, ti.ID, watched))
		}
		community := score.Community(ti.Rating, ti.Votes)
		steadied, confidence := sc.Steadied, sc.Confidence
		crowdConfidence := float64(found.Evidence) / (float64(found.Evidence) + evidenceHalf)
		if v := community + score.Gain*found.Value*crowdConfidence; v > steadied {
			steadied, confidence = v, crowdConfidence
		}
		passes := found.Value > 0 && found.Evidence >= MinEvidence &&
			ti.Rating > 0 && ti.Votes >= MinVotes && community >= MinCommunity && steadied >= Floor
		if !passes {
			// The crowd may not: it is the lists' or nobody's.
			if w, ok := otherwise[ti.ID]; ok && found.Listed {
				out.Wants = append(out.Wants, w)
			}
			continue
		}
		fromCrowd = append(fromCrowd, want(steadied, confidence, SourceCrowd, found.Because[:min(len(found.Because), MaxNearest)]))
	}
	slices.SortFunc(fromCrowd, byScore)
	fresh := map[string]bool{}
	room := MaxNewCrowd - len(out.CrowdNew)
	for _, w := range fromCrowd {
		switch {
		case counted[w.ID]:
		case len(fresh) < room:
			fresh[w.ID] = true
		default:
			if l, ok := otherwise[w.ID]; ok {
				out.Wants = append(out.Wants, l)
			}
			continue
		}
		out.Wants = append(out.Wants, w)
	}
	order(&out)
	for _, w := range out.Wants {
		if fresh[w.ID] {
			out.CrowdNew = append(out.CrowdNew, Admitted{ID: w.ID, At: now.UTC()})
		}
	}
	return out
}

// Standing adds to places the lookups of the standing crowd wants of ws that
// the catalog has not come to hold, first and within MaxLeads: they have the
// crowd's half of the places the series leave, and the lists' films give way
// past the other half. One left out for want of a place is kept unjudged.
func Standing(places []Lead, ws []Want, catalog map[string]bool) []Lead {
	there := map[string]bool{}
	room := MaxLeads
	for _, l := range places {
		there[l.ID] = true
		if l.Kind != recommend.KindMovie {
			room--
		}
	}
	var out []Lead
	for _, w := range ws {
		if w.Source == SourceCrowd && !catalog[w.ID] && !there[w.ID] && len(out) < room/2 {
			out = append(out, Lead{ID: w.ID, Kind: w.Kind, TmdbID: w.TmdbID})
		}
	}
	films := room - len(out)
	for _, l := range places {
		if l.Kind == recommend.KindMovie {
			if films == 0 {
				continue
			}
			films--
		}
		out = append(out, l)
	}
	return out
}

// KeepCrowd is r with the crowd wants of prev as they stood, for a settle that
// could not ask the crowd of every film library. One the person has since
// touched, or ruled out, or that the catalog has come to hold is not kept. t
// judges what it has a document of.
func KeepCrowd(
	r Record, prev *Record, t recommend.Taste, rec signals.Record, catalog map[string]bool,
) Record {
	if prev == nil {
		return r
	}
	gone := map[string]bool{}
	for _, e := range rec.Entries {
		gone[e.ID] = true
	}
	var stood []Want
	kept := map[string]bool{}
	for _, w := range prev.Wants {
		if w.Source != SourceCrowd || gone[w.ID] || catalog[w.ID] || t.RuledOut(w.ID) {
			continue
		}
		if _, seen := t.Weight(w.ID); seen {
			continue
		}
		if ti, ok := t.Title(w.ID); ok && (!Playable(rec.Access, ti.Kind, ti.Certification) || avoids(rec, ti)) {
			continue
		}
		stood = append(stood, w)
		kept[w.ID] = true
	}
	r.Wants = append(slices.DeleteFunc(r.Wants, func(w Want) bool { return kept[w.ID] }), stood...)
	order(&r)
	return r
}

// byScore orders wants, the best first.
func byScore(a, b Want) int { return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.ID, b.ID)) }

// order sorts r's wants and cuts them to Max.
func order(r *Record) {
	slices.SortFunc(r.Wants, byScore)
	if len(r.Wants) > Max {
		r.Wants = r.Wants[:Max]
	}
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

// Retire takes away all of account's wants at now. The count of the crowd's
// new films stands while any of it is inside NewCrowdWindow, in a record with
// no want, so that a person who is wanted for again gets no second five in a
// week. With none inside, the record is deleted.
func (s Store) Retire(ctx context.Context, account int64, now time.Time) error {
	recent := func(as []Admitted) []Admitted {
		return slices.DeleteFunc(slices.Clone(as), func(a Admitted) bool { return now.Sub(a.At) >= NewCrowdWindow })
	}
	e, err := s.KV.Get(ctx, Key(account))
	if errors.Is(err, events.ErrKeyNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("wants: the record of %d: %w", account, err)
	}
	var r Record
	if json.Unmarshal(e.Value, &r) != nil || len(recent(r.CrowdNew)) == 0 {
		return s.Delete(ctx, account)
	}
	_, _, err = s.Replace(ctx, account, func(prev *Record) Record {
		out := Record{UpdatedAt: now.UTC(), TasteVersion: Version, Wants: []Want{}}
		if prev != nil {
			out.Username, out.CrowdNew = prev.Username, recent(prev.CrowdNew)
		}
		return out
	})
	return err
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
