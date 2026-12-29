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

// Package why explains a recommended collection to the person who reads
// the page behind its "Why these titles" link: for each person it is for,
// their rows with each pick's reason and the basis behind it made readable,
// their notes, their last turns and their wants. It reads what the
// recommender keeps (memory, picks, signals, catalog, wants) and writes
// nothing; the data service serves it (clustarr.v1.RecommendService).
//
// A basis is the ids the model leaned on: a pool ("p3"), a note ("n2") or a
// title ("m603"). The model's ids mean nothing to a person, so each is
// turned into the pool's name (or its heaviest two titles), the note's text,
// or the title with what the person did with it, in the phrases the taste
// ledger uses ("rated 9", "2 plays").
package why

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/taste"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
)

// The caps of an answer.
const (
	MaxRows   = 12
	MaxPicks  = recommend.MaxLimit
	MaxBasis  = 8
	MaxNotes  = memory.MaxNotes
	MaxTurns  = 10
	MaxWants  = 10
	PoolNames = 2
)

// The kinds of a Basis.
const (
	BasisTitle = "title"
	BasisPool  = "pool"
	BasisNote  = "note"
	BasisOther = "other"
)

// TopKey is the key of Top picks among a person's rows.
const TopKey = "top"

// Status is one row as the declared collection's status lists it: the keys
// it is shown by, in Plex's order.
type Status struct {
	Key, Title, Collection string
}

// Input is what one person's section is made of.
type Input struct {
	Now time.Time
	// Name is the person's display name.
	Name string
	// UID is the declared collection's UID, the key of the person's rows in
	// their memory.
	UID string
	// Memory, Signals, Picks and Wants are the person's records; nil for
	// none.
	Memory  *memory.Record
	Signals *signals.Record
	Picks   *recommend.Picks
	Wants   *wants.Record
	// Status lists the rows the collection shows, in order; none lists
	// every row the picks hold.
	Status []Status
	// Title is the catalog's title by TitleID.
	Title func(id string) (recommend.Title, bool)
}

// Answer types.
type (
	// Person is one person's section.
	Person struct {
		Name      string
		HasRecord bool
		Rows      []Row
		Notes     []Note
		Turns     []Turn
		// WantsTotal counts the wants scoring wants.DefaultMinScore or
		// more; Wants are the first of them.
		WantsTotal int
		Wants      []Want
	}
	// Row is one row.
	Row struct {
		Key, Title, Collection string
		Picks                  []Pick
	}
	// Pick is one title on a row.
	Pick struct {
		Title           string
		Year            int32
		Reason          string
		Basis           []Basis
		Shares, Differs string
		AddedAt         time.Time
		Source          string
	}
	// Basis is one thing a pick rests on.
	Basis struct{ Kind, Text, Detail string }
	// Note is one of the person's notes.
	Note struct {
		Text string
		Firm bool
		Hits int
		Pool string
	}
	// Turn is one entry of the journal.
	Turn struct {
		At               time.Time
		Collection, Kind string
		Outcome          string
		Seconds          float64
		Tokens           int
	}
	// Want is one title the server lacks.
	Want struct {
		Title   string
		Year    int32
		Score   float64
		Nearest []string
	}
)

// Build is the person's section.
func Build(in Input) Person {
	b := &builder{in: in, entries: map[string]signals.Entry{}}
	if in.Signals != nil {
		for _, e := range in.Signals.Entries {
			b.entries[e.ID] = e
		}
	}
	p := Person{Name: in.Name}
	if in.Memory != nil {
		p.HasRecord = true
		b.mem = in.Memory
		b.sources()
		p.Rows = b.rows()
		p.Notes = b.notes()
		p.Turns = b.turns()
	}
	if in.Wants != nil {
		p.WantsTotal, p.Wants = b.wants()
	}
	return p
}

type builder struct {
	in      Input
	mem     *memory.Record
	entries map[string]signals.Entry
	// source is where each title was last put on a row from, in words
	// (SourceLabel), by the journal's "+id via source".
	source map[string]string
}

// sources reads where the model first saw each title put on a row from the
// journal's entries: "+m603 via pool-p3". The journal keeps the last turns
// only, so an older pick has none.
func (b *builder) sources() {
	b.source = map[string]string{}
	for _, t := range b.mem.Journal {
		for _, c := range t.Changed {
			id, src, ok := strings.Cut(strings.TrimPrefix(c, "+"), " via ")
			// A row's line names the row: "+m603 on next via window".
			id, _, _ = strings.Cut(id, " ")
			if strings.HasPrefix(c, "+") && ok && id != "" && src != "" {
				b.source[id] = SourceLabel(src)
			}
		}
	}
}

// SourceLabel says in words where a pick came from, by the journal's word
// for it: where the turn first showed the title to the model
// (media.Shown), or how it came on the row with no model. A word it does
// not know is given as it is.
func SourceLabel(src string) string {
	switch src {
	case "window":
		return "chosen from the titles laid out for the model"
	case "rows":
		return "chosen from the row's candidates"
	case "far":
		return "chosen from titles unlike what they watch that share its themes"
	case "shelf":
		return "kept from the shelf as it stood"
	case "fill":
		return "filled in by score, not chosen by the model"
	case "library":
		return "from the library's best and newest, with no model"
	case "similar_titles":
		return "the model found it beside another title"
	case "search_library", "search_titles":
		return "the model searched for it"
	case "get_titles":
		return "the model looked it up"
	case "fit_titles":
		return "the model checked how it fits"
	case "watch_history":
		return "the model read it in their history"
	}
	return "first seen in " + src
}

// rows are the person's rows, in Plex's order: Top picks, then the rows the
// collection's status lists, or with none the rows the picks record holds,
// then Something different.
func (b *builder) rows() []Row {
	held := b.mem.Rows[b.in.UID]
	type ref struct{ key, title, coll string }
	var order []ref
	add := func(key, title, coll string) {
		if key != "" && !slices.ContainsFunc(order, func(r ref) bool { return r.key == key }) {
			order = append(order, ref{key, title, coll})
		}
	}
	add(TopKey, "Top picks", "")
	titles := map[string]string{}
	if b.in.Picks != nil {
		for _, r := range b.in.Picks.Rows {
			titles[r.Key] = r.Title
		}
		if f := b.in.Picks.Far; f != nil {
			titles[f.Key] = f.Title
		}
	}
	switch {
	case len(b.in.Status) > 0:
		for _, s := range b.in.Status {
			if s.Collection == "" && s.Key != TopKey {
				continue // too few titles to be shown
			}
			t := titles[s.Key]
			if t == "" {
				t = s.Title
			}
			add(s.Key, t, s.Collection)
		}
	case b.in.Picks != nil:
		for _, r := range b.in.Picks.Rows {
			add(r.Key, r.Title, "")
		}
		if f := b.in.Picks.Far; f != nil {
			add(f.Key, f.Title, "")
		}
	default:
		var keys []string
		for k := range held {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			add(k, k, "")
		}
	}
	var out []Row
	for _, r := range order {
		picks := held[r.key]
		if len(picks) == 0 || len(out) == MaxRows {
			continue
		}
		row := Row{Key: r.key, Title: r.title, Collection: r.coll}
		if row.Title == "" {
			row.Title = r.key
		}
		for _, pk := range picks {
			if len(row.Picks) == MaxPicks {
				break
			}
			row.Picks = append(row.Picks, b.pick(pk))
		}
		out = append(out, row)
	}
	return out
}

func (b *builder) pick(pk memory.Pick) Pick {
	t, year := b.name(pk.ID)
	out := Pick{Title: t, Year: year, Reason: pk.Reason, Shares: pk.Shares, Differs: pk.Differs, AddedAt: pk.AddedAt, Source: b.source[pk.ID]}
	for _, id := range pk.Basis {
		if len(out.Basis) == MaxBasis {
			break
		}
		if bs, ok := b.readable(id); ok {
			out.Basis = append(out.Basis, bs)
		}
	}
	return out
}

// name is a title's name and year: the catalog's, else the one the person's
// signals hold, else its id.
func (b *builder) name(id string) (string, int32) {
	if b.in.Title != nil {
		if t, ok := b.in.Title(id); ok && t.Title != "" {
			return t.Title, t.Year
		}
	}
	if e, ok := b.entries[id]; ok && e.Title != "" {
		return e.Title, e.Year
	}
	return id, 0
}

// readable makes one id of a basis readable; false for one that names
// nothing the person's records hold.
func (b *builder) readable(id string) (Basis, bool) {
	id = strings.TrimSpace(id)
	switch {
	case id == "":
		return Basis{}, false
	case isNumbered(id, 'p'):
		p, ok := b.mem.Pool(id)
		if !ok {
			return Basis{}, false
		}
		return Basis{Kind: BasisPool, Text: b.poolName(*p)}, true
	case isNumbered(id, 'n'):
		n, _ := strconv.Atoi(id[1:])
		for _, note := range b.mem.Notes {
			if note.N == n {
				return Basis{Kind: BasisNote, Text: note.Text}, true
			}
		}
		return Basis{}, false
	}
	if _, _, ok := recommend.ParseTitleID(id); ok {
		t, _ := b.name(id)
		return Basis{Kind: BasisTitle, Text: t, Detail: b.did(id)}, true
	}
	return Basis{Kind: BasisOther, Text: id}, true
}

// isNumbered says id is letter and a number: "p3", "n2".
func isNumbered(id string, letter byte) bool {
	if len(id) < 2 || id[0] != letter {
		return false
	}
	_, err := strconv.Atoi(id[1:])
	return err == nil
}

// did is what the person did with a title, in the taste ledger's phrases.
func (b *builder) did(id string) string {
	e, ok := b.entries[id]
	if !ok {
		return ""
	}
	if ev := taste.Weigh(e, taste.Scale{}, b.in.Now); ev.Basis != "" {
		return ev.Basis
	}
	switch {
	case e.Marked:
		return "marked as watched"
	case e.Watched():
		return "watched"
	case e.Touched():
		return "started"
	}
	return ""
}

// poolName is the pool's name, or with none its PoolNames heaviest
// members: what the person leaned on most.
func (b *builder) poolName(p memory.Pool) string {
	if p.Name != "" {
		return p.Name
	}
	type member struct {
		id string
		w  float64
	}
	var ms []member
	for _, id := range p.Members {
		w := 0.0
		if e, ok := b.entries[id]; ok {
			ev := taste.Weigh(e, taste.Scale{}, b.in.Now)
			w = ev.Weight * ev.Confidence
		}
		ms = append(ms, member{id, w})
	}
	slices.SortStableFunc(ms, func(a, c member) int {
		switch {
		case a.w > c.w:
			return -1
		case a.w < c.w:
			return 1
		}
		return 0
	})
	var names []string
	for _, m := range ms[:min(len(ms), PoolNames)] {
		n, _ := b.name(m.id)
		names = append(names, n)
	}
	if len(names) == 0 {
		return p.ID
	}
	return strings.Join(names, ", ")
}

func (b *builder) notes() []Note {
	var out []Note
	for _, n := range b.mem.Notes {
		if len(out) == MaxNotes {
			break
		}
		note := Note{Text: n.Text, Firm: n.Strength == memory.Firm, Hits: n.Hits}
		if n.Pool != "" {
			if p, ok := b.mem.Pool(n.Pool); ok {
				note.Pool = b.poolName(*p)
			}
		}
		out = append(out, note)
	}
	return out
}

// turns are the last MaxTurns of the journal, the newest first.
func (b *builder) turns() []Turn {
	j := b.mem.Journal
	var out []Turn
	for i := len(j) - 1; i >= 0 && len(out) < MaxTurns; i-- {
		t := j[i]
		added, removed := 0, 0
		for _, c := range t.Changed {
			switch {
			case strings.HasPrefix(c, "+"):
				added++
			case strings.HasPrefix(c, "-"):
				removed++
			}
		}
		outcome := "no change"
		if added+removed > 0 {
			outcome = "+" + strconv.Itoa(added) + " -" + strconv.Itoa(removed)
		}
		out = append(out, Turn{At: t.At, Collection: t.Collection, Kind: t.Kind, Outcome: outcome, Seconds: t.Seconds, Tokens: t.Tokens})
	}
	return out
}

// wants counts the wants at the owner's bar and gives the first MaxWants.
func (b *builder) wants() (int, []Want) {
	var total int
	var out []Want
	for _, w := range b.in.Wants.Wants {
		if w.Score < wants.DefaultMinScore {
			continue
		}
		total++
		if len(out) == MaxWants {
			continue
		}
		want := Want{Title: w.Title, Year: w.Year, Score: w.Score}
		for _, id := range w.Nearest {
			n, _ := b.name(id)
			want.Nearest = append(want.Nearest, n)
		}
		out = append(out, want)
	}
	return total, out
}
