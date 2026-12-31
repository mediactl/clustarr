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

// Package rows forms a person's rows beside Top picks with no model (the
// recommender design, 2026-12-16, §5.6, §5.7 and §5.10): Up next, one panel
// for each of the heaviest seeds and a pool's own panel in place of its
// seeds'. Everything here reads a recommend.Taste and answers the same
// thing for the same input, so it can run within a minute of a finish. The
// model orders the rows and writes their reasons at the person's next turn.
//
// Something different (§5.8) is the model's work and is not formed here: its
// place in the budget is left out until it is built (ReserveFar).
package rows

import (
	"slices"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
)

// The numbers of §5.6 and §5.7 are calls the owner may overturn: named, not
// scattered.
const (
	// NextKey is Up next's row key; LeftKey the pseudo-row of Standing that
	// remembers what left a row.
	NextKey = "next"
	LeftKey = "left"
	// DropRest is how long a title the model dropped from a row stays off
	// it; the entry in LeftKey is "<row key>/<title id>".
	DropRest = 30 * 24 * time.Hour

	// NextWindow is how far back Up next reads the finishes and ratings,
	// each counting half as much after NextFresh. At least NextAtLeast
	// finishes are read, up to NextReach old.
	NextWindow  = 14 * 24 * time.Hour
	NextFresh   = 5 * 24 * time.Hour
	NextAtLeast = 3
	NextReach   = 60 * 24 * time.Hour
	// NextLiking is what an unrated finish says of the mood, against a
	// seed's 1.
	NextLiking = 0.6
	// NextPerTitle is the most titles one recent title brings.
	NextPerTitle = 3
	// NextStay is how long a title stands on Up next unwatched; NextRest how
	// long it then stays off it.
	NextStay = 14 * 24 * time.Hour
	NextRest = 30 * 24 * time.Hour
	// TurnedOffFor is how long a film turned off takes its kind out of the
	// row, kind meaning a likeness of TurnedOffLikeness or more.
	TurnedOffFor      = 7 * 24 * time.Hour
	TurnedOffLikeness = 0.4
	// NextFromRows is the fewest rows an Up next is given from.
	NextFromRows = 3
	// NewSeasonWithin is how long a new season of a series they had watched
	// through is news: the series is "up next" again for that long after it
	// arrived.
	NewSeasonWithin = 30 * 24 * time.Hour

	// PanelSize is the most titles in a panel; PanelMinNew the neighbours a
	// seed needs for a new panel, MinRowPicks to keep one it has.
	PanelSize   = 12
	PanelMinNew = 6
	// Neighbour is the likeness to a seed at which a title is its neighbour.
	Neighbour = 0.3
	// PoolPanelFrom is how many seeds a pool needs for one panel of its own.
	PoolPanelFrom = 3
	// PoolNameFrom is how many seeds a pool needs for the model's name to
	// replace the listing of its seeds.
	PoolNameFrom = 4
	// PanelStale is how long a panel stands with none of its titles watched
	// before it gives up its place; PanelRest how long the seed then waits.
	PanelStale = 42 * 24 * time.Hour
	PanelRest  = 42 * 24 * time.Hour
	// FarFromRows is the fewest rows Something different is given from.
	FarFromRows = 5
	// ReserveFar says Something different holds a place in the budget. It is
	// the model's work and not built yet, so its place goes to the panels.
	ReserveFar = false
)

// Standing is what a family's rows held when they were last formed: the
// row's key, then each title's id to when it came on the row. LeftKey holds
// what left: a title that left Up next, or the key of a panel that gave up
// its place, to when.
type Standing map[string]map[string]time.Time

// Input is everything a family's rows are formed from.
type Input struct {
	Taste    recommend.Taste
	Declared recommend.Declared
	// Top are Top picks as they stand: their titles are claimed.
	Top []recommend.Pick
	// Managed says the person is given rows at all: the owner or an active
	// PlexUser (signals.Record.Managed). Make forms none for anyone else.
	Managed bool
	// Was is the rows as they stood; nil for none.
	Was Standing
	// Passed says a title is on the person's passed-over list; nil for
	// none.
	Passed func(id string) bool
	// Answer is what the model's standing answer says of the titles of the
	// person's list (packet.Answer.Titles), applied to the list's head before
	// TopFromList and FromList read it; nil for none.
	Answer map[string]packet.Change
	// Beside are the titles beside a title in the library's model, nearest
	// first (serve.Near through the person's view); nil with no model. A
	// seed's panel cut from a list is filled from them first.
	Beside func(id string) []string
	Now    time.Time
}

// Result is the rows formed and what the next forming has to remember.
type Result struct {
	// Rows are the rows in display order, each with at least MinRowPicks
	// titles.
	Rows []recommend.Row
	// Left is Standing's LeftKey entries for the next forming: those still
	// resting and those that left now.
	Left map[string]time.Time
	// Recent are the recent titles Up next is for, the most recent first:
	// what a pick of Up next may say it follows.
	Recent []string
	// Source is the Source of the list the rows were cut from
	// (list.Record.Source), "" for rows formed with none.
	Source string
}

// Build is Make's rows.
func Build(in Input) []recommend.Row { return Make(in).Rows }

// Slots are how the declared collection's rows are spent: one for Top
// picks, one for Up next from NextFromRows, one for Something different
// from FarFromRows when ReserveFar, and the rest for panels.
func Slots(rows int) (next bool, panels int, far bool) {
	rows = min(max(rows, 1), recommend.MaxRows)
	places := rows - 1
	if rows >= NextFromRows {
		next = true
		places--
	}
	if ReserveFar && rows >= FarFromRows {
		far = true
		places--
	}
	return next, max(places, 0), far
}

// Keep adds back to the rows formed the standing ones the forming did not
// give, so that a thin forming empties no row: a standing row is kept while a
// place of the declared rows is free for it, it did not give up its place (at
// rest), and recommend.MinRowPicks of its titles may still be shown (shows),
// are on no other row and have not left it.
func Keep(res Result, standing []recommend.Row, top []recommend.Pick, declared int, shows func(recommend.Pick) bool) []recommend.Row {
	out := res.Rows
	places := min(max(declared, 1), recommend.MaxRows) - 1
	taken, have := map[string]bool{}, map[string]bool{}
	for _, p := range top {
		taken[recommend.TitleID(p.Kind, p.TmdbID)] = true
	}
	for _, row := range out {
		have[row.Key] = true
		for _, p := range row.Picks {
			taken[recommend.TitleID(p.Kind, p.TmdbID)] = true
		}
	}
	for _, row := range standing {
		if len(out) >= places {
			break
		}
		if _, rests := res.Left[row.Key]; rests || have[row.Key] || !ownsRow(row.Key) {
			continue
		}
		var picks []recommend.Pick
		for _, p := range row.Picks {
			id := recommend.TitleID(p.Kind, p.TmdbID)
			_, left := res.Left[id]
			_, dropped := res.Left[row.Key+"/"+id]
			if !left && !dropped && !taken[id] && shows(p) {
				picks = append(picks, p)
			}
		}
		if len(picks) < recommend.MinRowPicks {
			continue
		}
		for _, p := range picks {
			taken[recommend.TitleID(p.Kind, p.TmdbID)] = true
		}
		have[row.Key] = true
		row.Picks = ranked(picks)
		out = append(out, row)
	}
	return out
}

// Ranked numbers picks from 1, in their order.
func Ranked(ps []recommend.Pick) []recommend.Pick { return ranked(ps) }

// Make forms the rows.
func Make(in Input) Result { return form(in, nil) }

// newBuilder is what a forming starts from: the limit, what still rests, what
// is claimed and the candidates. l is the person's list, nil for none.
func newBuilder(in Input, l *listed) *builder {
	b := &builder{in: in, listed: l, claimed: map[string]bool{}, left: map[string]time.Time{}}
	d := in.Declared
	b.kind = d.Kind
	b.limit = d.Limit
	if b.limit <= 0 {
		b.limit = recommend.MaxLimit
	}
	for id, at := range in.Was[LeftKey] {
		if in.Now.Sub(at) < restOf(id) {
			b.left[id] = at
		}
	}
	for _, p := range in.Top {
		if id := recommend.TitleID(p.Kind, p.TmdbID); id != "" {
			b.claimed[id] = true
		}
	}
	b.candidates = in.Taste.Candidates(d.Section, d.Kind)
	if in.Passed != nil {
		b.candidates = slices.DeleteFunc(slices.Clone(b.candidates), in.Passed)
	}
	return b
}

func form(in Input, l *listed) Result {
	if !in.Managed {
		return Result{}
	}
	b := newBuilder(in, l)
	wantNext, panels, _ := Slots(in.Declared.Rows)
	var out []recommend.Row
	// Up next claims first: what follows, then Top picks (already claimed
	// above) and the rest of Up next, then the panels.
	var next *recommend.Row
	if wantNext {
		next = b.upNext()
		if next != nil {
			out = append(out, *next)
		} else {
			// Its place passes to the next seed.
			panels++
		}
	}
	out = append(out, b.panels(panels)...)
	return Result{Rows: out, Left: b.left, Recent: b.recent}
}

// restOf is how long what left stays off: a row key is a panel's.
func restOf(id string) time.Duration {
	if strings.Contains(id, "/") {
		return DropRest
	}
	if strings.HasPrefix(id, "seed-") || strings.HasPrefix(id, "pool-") {
		return PanelRest
	}
	return NextRest
}

type builder struct {
	in         Input
	kind       recommend.Kind
	limit      int
	candidates []string
	claimed    map[string]bool
	left       map[string]time.Time
	recent     []string
	// listed is the person's list the rows are cut from; nil forms them by
	// likeness alone.
	listed *listed
}

// dropped says the model dropped title id from row key lately.
func (b *builder) dropped(key, id string) bool {
	_, ok := b.left[key+"/"+id]
	return ok
}

func (b *builder) t() recommend.Taste { return b.in.Taste }

// free are the candidates no row has claimed.
func (b *builder) free() []string {
	return slices.DeleteFunc(slices.Clone(b.candidates), func(id string) bool { return b.claimed[id] })
}

// pick is title id as a row's pick; false for one the taste does not know.
func (b *builder) pick(id, reason string) (recommend.Pick, bool) {
	ti, ok := b.t().Title(id)
	if !ok || ti.TmdbID <= 0 {
		return recommend.Pick{}, false
	}
	p := recommend.Pick{
		Kind: ti.Kind, Title: ti.Title, Year: ti.Year, TmdbID: ti.TmdbID, TvdbID: ti.TvdbID,
		Poster: ti.Poster, Reason: reason,
	}
	if b.listed != nil {
		b.listed.score(&p)
	}
	return p, true
}

// name is a title's name for a row's title or a reason.
func (b *builder) name(id string) string {
	if ti, ok := b.t().Title(id); ok && ti.Title != "" {
		return ti.Title
	}
	return id
}

// ranked numbers picks from 1.
func ranked(ps []recommend.Pick) []recommend.Pick {
	for i := range ps {
		ps[i].Rank = i + 1
	}
	return ps
}
