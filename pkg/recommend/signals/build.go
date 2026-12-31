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

package signals

import (
	"cmp"
	"slices"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
)

// A series is watched through, and a Finished event says so, at four
// fifths of the episodes held.
const (
	throughNum = 4
	throughDen = 5
)

// Cleared is an Event: a title the person no longer has any standing
// with, unmarked in Plex or gone from the library.
const Cleared = "cleared"

// Item is a Movie or Series of the library that a row of Plex's names.
type Item struct {
	Kind   recommend.Kind
	Name   string
	TmdbID int64
	TvdbID int64
	Title  string
	Year   int32
}

// ID is the item's title id, "" for one with no TMDB id.
func (i Item) ID() string { return recommend.TitleID(i.Kind, i.TmdbID) }

// Play is one play, or one mark as watched, of a film or of an episode.
type Play struct {
	// ID is the title's: the film, or the episode's series.
	ID string
	At time.Time
	// Marked is a mark as watched, which is no play.
	Marked bool
	// Season and Episode are an episode's numbers; a film has neither.
	Season, Episode int32
}

// Standing is Plex's settings row for a person and a film, a series or an
// episode: their rating, how often they played it through and where they
// stopped.
type Standing struct {
	// ID is the title's: the film, the series, or the episode's series.
	ID string
	// OfEpisode says the row is an episode's, Season and Episode its
	// numbers.
	OfEpisode       bool
	Season, Episode int32
	// Rated, Rating (Plex's 0 to 10) and RatedAt are the person's own.
	Rated   bool
	Rating  int32
	RatedAt time.Time
	// Count is how often it was played through; Offset where they stopped
	// and Length how long it is, in milliseconds; LastAt when they last
	// played any of it.
	Count          int32
	Offset, Length int64
	LastAt         time.Time
}

// Input is everything of one person's activity in Plex that names a title
// of the library.
type Input struct {
	// Items are the titles the plays and standings name, by title id.
	Items     map[string]Item
	Plays     []Play
	Standings []Standing
	// Held is how many episodes with a file Plex holds of each season of
	// a series, by title id and season.
	Held map[string]map[int32]int32
	// Arrived is when Plex first held an episode of each of those seasons;
	// a season it does not name arrived at no known time.
	Arrived map[string]map[int32]time.Time
	// Wanted are the titles on their watchlists, by TitleID, each with when
	// it was first seen there; its Items carry each one.
	Wanted map[string]time.Time
}

// episode is one episode of a series a person has seen.
type episode struct {
	season, number int32
}

// working is an entry being built.
type working struct {
	item    Item
	first   time.Time
	last    time.Time
	plays   int32
	marks   int32
	counted bool
	// A film's stopping point.
	offset, length int64
	standingAt     time.Time
	rated          bool
	rating         int32
	ratedAt        time.Time
	// A series: the episodes seen, and of each those played, when.
	seen   map[episode]bool
	played map[episode][]time.Time
}

func (w *working) at(t time.Time) {
	if t.IsZero() {
		return
	}
	if w.first.IsZero() || t.Before(w.first) {
		w.first = t
	}
	if t.After(w.last) {
		w.last = t
	}
}

// Build is who's record from in: who carries the person (Account, Local,
// Username, Owner, Home, Access), and the answer their entries, most
// recently touched first, every rated one and the MaxUnrated most recent
// of the rest. A special (season 0) counts for nothing.
func Build(who Record, in Input, now time.Time) Record {
	work := map[string]*working{}
	get := func(id string) *working {
		it, ok := in.Items[id]
		if !ok || id == "" {
			return nil
		}
		w := work[id]
		if w == nil {
			w = &working{item: it}
			if it.Kind == recommend.KindSeries {
				w.seen, w.played = map[episode]bool{}, map[episode][]time.Time{}
			}
			work[id] = w
		}
		return w
	}
	for _, p := range in.Plays {
		w := get(p.ID)
		if w == nil {
			continue
		}
		if w.item.Kind == recommend.KindSeries {
			if p.Season < 1 || p.Episode < 0 {
				continue
			}
			ep := episode{p.Season, p.Episode}
			w.seen[ep] = true
			if !p.Marked {
				w.plays++
				w.played[ep] = append(w.played[ep], p.At)
			}
			w.at(p.At)
			continue
		}
		if p.Marked {
			w.marks++
		} else {
			w.plays++
		}
		w.at(p.At)
	}
	for _, s := range in.Standings {
		w := get(s.ID)
		if w == nil {
			continue
		}
		if s.OfEpisode {
			// An episode Plex counts as played with no play or mark left
			// to show for it: watched elsewhere and synced, or history
			// since cleared.
			if w.item.Kind == recommend.KindSeries && s.Count > 0 && s.Season >= 1 && s.Episode >= 0 {
				ep := episode{s.Season, s.Episode}
				if !w.seen[ep] {
					w.seen[ep] = true
					w.at(s.LastAt)
				}
			}
			continue
		}
		if s.Rated {
			w.rated, w.rating, w.ratedAt = true, s.Rating, s.RatedAt
		}
		if w.item.Kind == recommend.KindMovie {
			w.counted = w.counted || s.Count > 0
			if s.LastAt.After(w.standingAt) || w.standingAt.IsZero() {
				w.offset, w.length, w.standingAt = s.Offset, s.Length, s.LastAt
			}
		}
	}

	// A wanted title the library holds has an entry, touched or not.
	for id := range in.Wanted {
		get(id)
	}

	out := who
	out.Entries = make([]Entry, 0, len(work))
	var wantedOnly []Entry
	for id, w := range work {
		e := Entry{
			ID: id, Kind: w.item.Kind, Name: w.item.Name, TmdbID: w.item.TmdbID, TvdbID: w.item.TvdbID,
			Title: w.item.Title, Year: w.item.Year,
			Rated: w.rated, Rating: w.rating, RatedAt: w.ratedAt,
		}
		if w.item.Kind == recommend.KindSeries {
			series(&e, w, in.Held[id], in.Arrived[id])
		} else {
			film(&e, w)
		}
		if !e.Rated {
			e.Rating, e.RatedAt = 0, time.Time{}
		}
		if at, ok := in.Wanted[id]; ok {
			e.Wanted, e.WantedAt = true, at.UTC()
		}
		switch {
		case e.Touched():
			out.Entries = append(out.Entries, e)
		case e.Wanted:
			// Only what the title is and when it was wanted: nothing was
			// played, so nothing of a series' holdings is kept either.
			wantedOnly = append(wantedOnly, Entry{
				ID: id, Kind: e.Kind, Name: e.Name, TmdbID: e.TmdbID, TvdbID: e.TvdbID,
				Title: e.Title, Year: e.Year, Wanted: true, WantedAt: e.WantedAt,
			})
		}
	}
	slices.SortFunc(out.Entries, func(a, b Entry) int {
		if c := b.touchedAt().Compare(a.touchedAt()); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	unrated := 0
	out.Entries = slices.DeleteFunc(out.Entries, func(e Entry) bool {
		if e.Rated {
			return false
		}
		unrated++
		return unrated > MaxUnrated
	})
	// Wanted-only entries follow the touched ones, the most recently
	// wanted first, and are capped on their own.
	slices.SortFunc(wantedOnly, func(a, b Entry) int {
		if c := b.WantedAt.Compare(a.WantedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	out.Entries = append(out.Entries, wantedOnly[:min(len(wantedOnly), MaxWanted)]...)
	out.BuiltAt = now.UTC()
	return out
}

// film fills a film's entry from its plays, marks and standing.
func film(e *Entry, w *working) {
	e.Plays = w.plays
	e.FirstAt, e.LastAt = w.first, w.last
	// Plex counts it played with no play here to show for it: a mark, or
	// a watch elsewhere that plex.tv synced.
	e.Marked = w.plays == 0 && (w.marks > 0 || w.counted)
	if e.Marked && e.LastAt.IsZero() {
		e.FirstAt, e.LastAt = w.standingAt, w.standingAt
	}
	if w.plays == 0 && !e.Marked && w.offset > 0 && w.length > 0 {
		e.Progress = int32(min(999, max(1, w.offset*1000/w.length)))
		e.ProgressAt = w.standingAt
	}
}

// series fills a series' entry from the episodes seen, what Plex holds of
// each season and when each season arrived.
func series(e *Entry, w *working, held map[int32]int32, arrived map[int32]time.Time) {
	e.Plays = w.plays
	e.FirstAt, e.LastAt = w.first, w.last
	e.Episodes = int32(len(w.seen))
	e.Marked = w.plays == 0 && e.Episodes > 0
	seenIn := map[int32]int32{}
	for ep := range w.seen {
		seenIn[ep.season]++
	}
	for season, n := range held {
		if season < 1 || n <= 0 {
			continue
		}
		e.Held += n
		if seenIn[season] < n {
			continue
		}
		e.Seasons++
		if days := daysOver(w, season); days > 0 && (e.BusiestDays == 0 || days < e.BusiestDays) {
			e.BusiestDays = days
		}
	}
	e.NewSeasonAt = newSeason(seenIn, held, arrived, e.LastAt)
}

// newSeason is when the season after the last one they watched arrived,
// when they had watched every held episode up to it and it arrived after
// their latest play; zero otherwise.
func newSeason(seenIn, held map[int32]int32, arrived map[int32]time.Time, last time.Time) time.Time {
	// seenIn holds no special: Build counts none.
	var reached int32
	for season := range seenIn {
		reached = max(reached, season)
	}
	if reached == 0 || last.IsZero() {
		return time.Time{}
	}
	var next int32
	for season, n := range held {
		switch {
		case season < 1 || n <= 0:
		case season <= reached && seenIn[season] < n:
			// Part way through what they have started: Plex's own
			// Continue Watching has it.
			return time.Time{}
		case season > reached && (next == 0 || season < next):
			next = season
		}
	}
	if at := arrived[next]; next > 0 && at.After(last) {
		return at.UTC()
	}
	return time.Time{}
}

// daysOver is how many days the person took over a season they played
// every seen episode of, counting each episode's first play; 0 when any of
// it was only marked.
func daysOver(w *working, season int32) int32 {
	var first, last time.Time
	for ep := range w.seen {
		if ep.season != season {
			continue
		}
		plays := w.played[ep]
		if len(plays) == 0 {
			return 0
		}
		at := slices.MinFunc(plays, func(a, b time.Time) int { return a.Compare(b) })
		if first.IsZero() || at.Before(first) {
			first = at
		}
		if at.After(last) {
			last = at
		}
	}
	if first.IsZero() {
		return 0
	}
	return int32(last.Sub(first)/(24*time.Hour)) + 1
}

// touchedAt is when the person last did anything with the title.
func (e Entry) touchedAt() time.Time {
	t := e.LastAt
	for _, c := range []time.Time{e.RatedAt, e.ProgressAt} {
		if c.After(t) {
			t = c
		}
	}
	return t
}

// through says a series was watched to four fifths of what is held.
func (e Entry) through() bool {
	return e.Kind == recommend.KindSeries && e.Held > 0 && int64(e.Episodes)*throughDen >= int64(e.Held)*throughNum
}

// Same says two records say the same of the person and their titles,
// whenever each was built.
func Same(a, b Record) bool {
	if a.Account != b.Account || a.Local != b.Local || a.Username != b.Username || a.Owner != b.Owner || a.Home != b.Home || a.Managed != b.Managed {
		return false
	}
	if !sameAccess(a.Access, b.Access) {
		return false
	}
	if !sameProfile(a.Profile, b.Profile) {
		return false
	}
	return slices.EqualFunc(a.Entries, b.Entries, sameEntry)
}

// sameProfile compares two profiles by what they say; nil and an empty
// one say the same.
func sameProfile(a, b *recommend.PersonProfile) bool {
	if a.Empty() || b.Empty() {
		return a.Empty() == b.Empty()
	}
	return a.BirthYear == b.BirthYear && a.Sex == b.Sex && a.Region == b.Region && a.Politics == b.Politics &&
		a.Notes == b.Notes && slices.Equal(a.Likes, b.Likes) && slices.Equal(a.Avoids, b.Avoids)
}

func sameEntry(a, b Entry) bool {
	return a.ID == b.ID && a.Kind == b.Kind && a.Name == b.Name && a.TmdbID == b.TmdbID && a.TvdbID == b.TvdbID &&
		a.Title == b.Title && a.Year == b.Year && a.FirstAt.Equal(b.FirstAt) && a.LastAt.Equal(b.LastAt) &&
		a.Plays == b.Plays && a.Rated == b.Rated && a.Rating == b.Rating && a.RatedAt.Equal(b.RatedAt) &&
		a.Progress == b.Progress && a.ProgressAt.Equal(b.ProgressAt) && a.Marked == b.Marked &&
		a.Episodes == b.Episodes && a.Held == b.Held && a.Seasons == b.Seasons && a.BusiestDays == b.BusiestDays &&
		a.NewSeasonAt.Equal(b.NewSeasonAt) && a.Wanted == b.Wanted && a.WantedAt.Equal(b.WantedAt)
}

func sameAccess(a, b *Access) bool {
	if a == nil || b == nil {
		return a == b
	}
	same := func(x, y map[string][]string) bool {
		if len(x) != len(y) {
			return false
		}
		for k, v := range x {
			if !slices.Equal(v, y[k]) {
				return false
			}
		}
		return true
	}
	return slices.Equal(a.Sections, b.Sections) && same(a.AllowRatings, b.AllowRatings) && same(a.ExcludeRatings, b.ExcludeRatings)
}

// stoppedAgain is how long a film's place must have stood before a move of it
// is another Stopped. While a film plays, its place moves at every look (half
// a minute, FeedEvery): told each time, one evening's film settled the
// person's lists some two hundred times (talos, 2026-12-31).
const stoppedAgain = 30 * time.Minute

// Diff is what changed from the record before to the one after, oldest
// first: what the person did in between, and a new season that Arrived for
// them. A title only the record before holds is Cleared, unless it fell to
// the cap on unrated entries.
func Diff(before, after Record) []Event {
	old := make(map[string]Entry, len(before.Entries))
	for _, e := range before.Entries {
		old[e.ID] = e
	}
	var evs []Event
	add := func(at time.Time, id, what string, rating int32) {
		if at.IsZero() {
			at = after.BuiltAt
		}
		evs = append(evs, Event{At: at, ID: id, What: what, Rating: rating})
	}
	now := make(map[string]bool, len(after.Entries))
	for _, n := range after.Entries {
		now[n.ID] = true
		o := old[n.ID]
		switch {
		case n.Rated && (!o.Rated || o.Rating != n.Rating):
			add(n.RatedAt, n.ID, Rated, n.Rating)
		case o.Rated && !n.Rated:
			add(after.BuiltAt, n.ID, Unrated, 0)
		}
		if n.Wanted && !o.Wanted {
			add(n.WantedAt, n.ID, Wanted, 0)
		}
		if o.Touched() && !n.Touched() {
			// Unmarked, with nothing else left of it.
			add(after.BuiltAt, n.ID, Cleared, 0)
		}
		if n.Kind == recommend.KindSeries {
			switch {
			case n.Plays > o.Plays:
				add(n.LastAt, n.ID, Played, 0)
			case n.Episodes > o.Episodes:
				add(n.LastAt, n.ID, Marked, 0)
			}
			if n.through() && !o.through() {
				add(n.LastAt, n.ID, Finished, 0)
			}
			if !n.NewSeasonAt.IsZero() && !n.NewSeasonAt.Equal(o.NewSeasonAt) {
				add(n.NewSeasonAt, n.ID, Arrived, 0)
			}
			continue
		}
		switch {
		case n.Plays > o.Plays && o.Plays == 0:
			add(n.LastAt, n.ID, Finished, 0)
		case n.Plays > o.Plays:
			add(n.LastAt, n.ID, Played, 0)
		case n.Marked && !o.Marked:
			add(n.LastAt, n.ID, Marked, 0)
		case n.Progress > 0 && n.Progress != o.Progress && (o.Progress == 0 || n.ProgressAt.Sub(o.ProgressAt) >= stoppedAgain):
			add(n.ProgressAt, n.ID, Stopped, 0)
		}
	}
	// The cap drops the oldest unrated entries; anything older than the
	// oldest unrated entry kept may have fallen to it.
	var floor time.Time
	unrated := 0
	for _, n := range after.Entries {
		if n.Touched() && !n.Rated {
			unrated++
			floor = n.touchedAt()
		}
	}
	for _, o := range before.Entries {
		if now[o.ID] || !o.Touched() {
			// A title only wanted that left the list says nothing.
			continue
		}
		if !o.Rated && unrated >= MaxUnrated && !o.touchedAt().After(floor) {
			continue
		}
		add(after.BuiltAt, o.ID, Cleared, 0)
	}
	slices.SortStableFunc(evs, func(a, b Event) int { return a.At.Compare(b.At) })
	return evs
}
