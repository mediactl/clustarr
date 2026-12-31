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

// Package signals is what Plex knows of each person's watching (the
// recommender design, 2026-12-16, §4.1): one Record per plex.tv account in
// clustarr-recommend-signals, an Entry for every Movie and Series of the
// library they played, finished, rated or marked. The manager's feed
// (app/recommend/controller) is the bucket's only writer, from Plex's own
// tables through cluster-plex's activity route; the recommend agent reads
// it, and pkg/recommend/taste weighs it.
package signals

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// MaxUnrated is how many unrated entries a record keeps, the most recently
// watched; every rated one is kept.
const MaxUnrated = 500

// MaxWanted is how many wanted-only entries (wanted, never touched) a
// record keeps, the most recently wanted; they never count toward
// MaxUnrated.
const MaxWanted = 200

// CursorKey is the feed's cursor in the bucket, beside the records. A
// record's key is all digits, so no account collides with it.
const CursorKey = "feed.cursor"

// Key is account's key in clustarr-recommend-signals.
func Key(account int64) string { return strconv.FormatInt(account, 10) }

// Record is one person's signals.
type Record struct {
	// Account is the person's plex.tv account id; Local their id on the
	// Plex server, which is 1 for the server's owner.
	Account int64 `json:"account"`
	Local   int64 `json:"local,omitempty"`
	// Username is the name a collection names them by
	// (recommend.PersonName): their plex.tv username, or the name the
	// owner's Plex Home gives a member that has none.
	Username string `json:"username,omitempty"`
	// Owner is the server's owner; Home a member of the owner's Plex Home.
	Owner bool `json:"owner,omitempty"`
	Home  bool `json:"home,omitempty"`
	// Managed says clustarr keeps what they see of the server: the owner,
	// and anyone an Active PlexUser declares. Only the managed are given
	// rows and wants (§5.10): for anyone else clustarr can neither hide
	// other people's rows nor read their content-rating limit.
	Managed bool `json:"managed,omitempty"`
	// BuiltAt is when the record was last written, from a rebuild out of
	// Plex that changed it; ChangedAt when a rebuild last changed an entry.
	BuiltAt   time.Time `json:"builtAt"`
	ChangedAt time.Time `json:"changedAt"`
	// Access is what they may play; nil is everything, as for the owner.
	Access *Access `json:"access,omitempty"`
	// Profile is what they declared about themselves (PlexUser
	// spec.profile; the owner's PlexSharing spec.ownerProfile); nil for none.
	Profile *recommend.PersonProfile `json:"profile,omitempty"`
	// Entries are the titles they touched, most recently touched first.
	Entries []Entry `json:"entries"`
}

// Access is what a share lets a person play.
type Access struct {
	// Sections are the Plex libraries shared with them, by title; none is
	// every library.
	Sections []string `json:"sections,omitempty"`
	// AllowRatings and ExcludeRatings are the share's content-rating
	// filter for a kind of library ("movie", "show"): with Allow set only
	// those certifications are played, and never one in Exclude.
	AllowRatings   map[string][]string `json:"allowRatings,omitempty"`
	ExcludeRatings map[string][]string `json:"excludeRatings,omitempty"`
}

// Shares says whether the library section is shared with them at all: one
// that is not plays them nothing, whatever its titles are rated. A nil
// Access holds every library.
func (a *Access) Shares(section string) bool {
	return a == nil || len(a.Sections) == 0 || slices.Contains(a.Sections, section)
}

// Plays says whether the access lets a title of kind, in section, with
// certification, be played. A nil Access plays everything.
func (a *Access) Plays(kind recommend.Kind, section, certification string) bool {
	if a == nil {
		return true
	}
	if !a.Shares(section) {
		return false
	}
	lib := "movie"
	if kind == recommend.KindSeries {
		lib = "show"
	}
	has := func(list []string) bool {
		return slices.ContainsFunc(list, func(r string) bool { return strings.EqualFold(r, certification) })
	}
	if has(a.ExcludeRatings[lib]) {
		return false
	}
	if allow := a.AllowRatings[lib]; len(allow) > 0 && !has(allow) {
		return false
	}
	return true
}

// Entry is one Movie or Series of the library a person has touched.
type Entry struct {
	// ID is the title's recommend.TitleID.
	ID   string         `json:"id"`
	Kind recommend.Kind `json:"kind"`
	// Name is the library item's name; TmdbID and TvdbID its ids.
	Name   string `json:"name"`
	TmdbID int64  `json:"tmdbID"`
	TvdbID int64  `json:"tvdbID,omitempty"`
	Title  string `json:"title"`
	Year   int32  `json:"year,omitempty"`

	// FirstAt and LastAt are their first and latest play, or mark. Plays
	// counts a film's plays through, or a series' episode plays.
	FirstAt time.Time `json:"firstAt,omitzero"`
	LastAt  time.Time `json:"lastAt,omitzero"`
	Plays   int32     `json:"plays,omitempty"`
	// Rated says they rated it; Rating is theirs, Plex's 0 to 10 (two a
	// star), and RatedAt when.
	Rated   bool      `json:"rated,omitempty"`
	Rating  int32     `json:"rating,omitempty"`
	RatedAt time.Time `json:"ratedAt,omitzero"`
	// Progress is how far into an unfinished film they are, in
	// thousandths; 0 once it is finished or was never started.
	Progress int32 `json:"progress,omitempty"`
	// ProgressAt is when they last stopped there.
	ProgressAt time.Time `json:"progressAt,omitzero"`
	// Marked says they marked it as watched and never played it here: for
	// a series, that every episode they have seen was marked.
	Marked bool `json:"marked,omitempty"`
	// Wanted says the title is on one of their Plex watchlists, as an
	// import list last read it; WantedAt is when the feed first saw it so.
	Wanted   bool      `json:"wanted,omitempty"`
	WantedAt time.Time `json:"wantedAt,omitzero"`

	// A series: Plays are its episodes' plays, Episodes the distinct
	// episodes they watched or marked, Held the episodes Plex held when
	// the record was built, Seasons the seasons they watched or marked
	// every held episode of, and BusiestDays the fewest days one of those
	// seasons took them to play, 0 for none. Specials count for nothing.
	Episodes    int32 `json:"episodes,omitempty"`
	Held        int32 `json:"held,omitempty"`
	Seasons     int32 `json:"seasons,omitempty"`
	BusiestDays int32 `json:"busiestDays,omitempty"`
	// NewSeasonAt is when a season arrived that follows the last one they
	// watched, for a series they had watched every held episode of up to
	// then: the first episode of it Plex held, after their latest play.
	// Zero when they are part way through a season, when the season was
	// there already as they stopped, or when nothing follows.
	NewSeasonAt time.Time `json:"newSeasonAt,omitzero"`
}

// The things an Event says happened.
const (
	// Played is a play of a film through, or of an episode.
	Played = "played"
	// Finished is a series watched to 80% of what the library holds, or a
	// film played through for the first time.
	Finished = "finished"
	// Rated is a rating given or changed; Unrated one cleared.
	Rated   = "rated"
	Unrated = "unrated"
	// Marked is a title marked as watched.
	Marked = "marked"
	// Wanted is a title put on their watchlist.
	Wanted = "wanted"
	// Stopped is a film begun and not ended: told once as it begins, and
	// again when it is gone on with after a break.
	Stopped = "stopped"
	// Arrived is a new season of a series they had watched to its end
	// (Entry.NewSeasonAt): the one thing here the person did not do.
	Arrived = "arrived"
)

// Event is one thing a rebuild of a record found changed.
type Event struct {
	At   time.Time `json:"at"`
	ID   string    `json:"id"`
	What string    `json:"what"`
	// Rating is the new rating of a Rated event.
	Rating int32 `json:"rating,omitempty"`
}

// Entry is the record's entry for a title; false for none.
func (r *Record) Entry(id string) (Entry, bool) {
	for _, e := range r.Entries {
		if e.ID == id {
			return e, true
		}
	}
	return Entry{}, false
}

// Watched says the person has seen the title: a film played through or
// marked, a series with every held episode watched or marked. A film they
// stopped part way, or a series they are part way through, is not watched.
func (e Entry) Watched() bool {
	if e.Kind == recommend.KindSeries {
		return e.Held > 0 && e.Episodes >= e.Held
	}
	return e.Plays > 0 || e.Marked
}

// Touched says the person has played any of the title, marked it or rated
// it: it is theirs to weigh, and no longer a candidate.
func (e Entry) Touched() bool {
	return e.Plays > 0 || e.Marked || e.Rated || e.Episodes > 0 || e.Progress > 0
}

// Read is account's record in kv; false for none.
func Read(ctx context.Context, kv events.KV, account int64) (Record, bool, error) {
	e, err := kv.Get(ctx, Key(account))
	if errors.Is(err, events.ErrKeyNotFound) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, fmt.Errorf("signals: the record of %d: %w", account, err)
	}
	var r Record
	if err := json.Unmarshal(e.Value, &r); err != nil {
		return Record{}, false, fmt.Errorf("signals: the record of %d: %w: %w", account, ErrUndecodable, err)
	}
	return r, true, nil
}

// ErrUndecodable is a record that was read and is not one: the feed's next
// rebuild writes it again. It is not a read that failed.
var ErrUndecodable = errors.New("not a signals record")

// All is every person's record in kv, by account, as AllCounted reads
// them, for a caller that makes nothing of a record that is missing.
func All(ctx context.Context, kv events.KV) ([]Record, error) {
	out, _, err := AllCounted(ctx, kv)
	return out, err
}

// AllCounted is every person's record in kv, by account, and how many were
// there and are no record (ErrUndecodable: skipped, the feed's next rebuild
// writes them again). A record whose read fails, fails the whole reading:
// a caller that took the person for gone would delete what is theirs, as
// the keeper of people's collections would.
func AllCounted(ctx context.Context, kv events.KV) (records []Record, undecodable int, err error) {
	keys, err := kv.Keys(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("signals: the records: %w", err)
	}
	slices.Sort(keys)
	for _, k := range keys {
		account, err := strconv.ParseInt(k, 10, 64)
		if err != nil || account <= 0 {
			continue
		}
		r, ok, err := Read(ctx, kv, account)
		switch {
		case errors.Is(err, ErrUndecodable):
			undecodable++
		case err != nil:
			return nil, 0, err
		case ok:
			records = append(records, r)
		}
	}
	return records, undecodable, nil
}

// Evidence says the entry counts toward a person's evidence: touched or
// wanted.
func (e Entry) Evidence() bool { return e.Touched() || e.Wanted }

// EvidenceIn counts the record's evidence entries for which in is true.
func (r *Record) EvidenceIn(in func(id string) bool) int {
	n := 0
	for _, e := range r.Entries {
		if e.Evidence() && in(e.ID) {
			n++
		}
	}
	return n
}
