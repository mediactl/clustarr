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

package harness

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
)

// Note ops (§7.3).
const (
	NoteAdd    = "add"
	NoteRevise = "revise"
	NoteDrop   = "drop"
)

type noteOp struct {
	Op       string
	N        int
	Text     string
	Evidence []string
	Strength string
}

type passedOp struct{ ID, Why string }

// change is what a turn decided for one shelf and its person. It is applied
// twice: to the working copy of the memory, so the session shows the model
// what became of its picks, and to the record as it stands when the turn
// stores, because a settling of the person's pools may have written
// another row meanwhile.
type change struct {
	uid string
	// ignored are the titles left on the shelf, which become passed over.
	ignored []string
	// watched are the titles of Top picks found watched when the turn
	// opened, each with its source label; ignored are those left on it too
	// long, with theirs in ignoredSource.
	watched       map[string]string
	ignoredSource []string
	// listed says the person has a list for the shelf's library: the list
	// task alone orders the shelf, and the turn takes off the memory what
	// was watched or ignored and adds its reasons (answers), nothing else.
	listed bool
	// stale says a list made the standing Top picks and none orders the shelf,
	// and chose that the turn has chosen Top picks of its own.
	stale, chose bool
	answers      map[string]answered
	// named are the titles the answer's Top picks named: one it also passed
	// over stays.
	named map[string]bool
	// hits is each note's gain or loss, by its number.
	hits map[int]int
	// top is Top picks, when hasTop.
	top    []memory.Pick
	hasTop bool
	// fallback says top was filled from the window with no model.
	fallback bool
	notes    []noteOp
	// dropNotes says the person's notes are all dropped (a thin person's).
	dropNotes bool
	passed    []passedOp
	// near is each row the model ordered, by row key; poolNames the names it
	// gave pools' own panels, by pool id.
	near      map[string]nearRow
	poolNames map[string]string
	// far is the far ask's sources and what its answer decided.
	far *farState
	// ledger is the ledger text written again, at ledgerAt.
	ledger   string
	ledgerAt time.Time
}

// answered is what the model's answer says of one title.
type answered struct {
	reason string
	basis  []string
}

// feedback works out, with no model, what became of the picks on the shelf
// (§7.1): the titles watched and how it went, and the titles ignored. It
// returns the shelf as it stands and the text the model is told.
func (ch *change) feedback(p *profile.Profile, mem memory.Record, d recommend.Declared, cands map[string]bool, now time.Time) ([]memory.Pick, string) {
	prev := mem.Rows[d.UID]["top"]
	rec := p.Record()
	onShelf := map[string]bool{}
	for _, pk := range prev {
		onShelf[pk.ID] = true
	}
	finishedSince := func(at time.Time) int {
		n := 0
		for _, e := range rec.Entries {
			if !onShelf[e.ID] && e.Watched() && e.LastAt.After(at) {
				n++
			}
		}
		return n
	}
	var kept []memory.Pick
	var lines []string
	removed := false
	for _, pk := range prev {
		e, ok := rec.Entry(pk.ID)
		name := titleName(p, pk.ID)
		switch {
		case ok && e.Touched():
			removed = true
			if ch.watched == nil {
				ch.watched = map[string]string{}
			}
			ch.watched[pk.ID] = rows.SourceLabel(pk.Source)
			class := ""
			if w, has := p.Weight(pk.ID); has {
				class = string(w.Class)
			}
			lines = append(lines, fmt.Sprintf("They watched %s %s: %s.", pk.ID, name, orStr(class, "seen")))
			delta := 0
			switch recommend.Class(class) {
			case recommend.ClassLoved, recommend.ClassLiked:
				delta = 1
			case recommend.ClassDropped, recommend.ClassDisliked:
				delta = -1
			}
			if delta != 0 {
				for _, b := range pk.Basis {
					if n, ok := noteNumber(b); ok {
						if ch.hits == nil {
							ch.hits = map[int]int{}
						}
						ch.hits[n] += delta
					}
				}
			}
		case !pk.AddedAt.IsZero() && now.Sub(pk.AddedAt) >= IgnoredAfter && finishedSince(pk.AddedAt) >= IgnoredFinished:
			removed = true
			ch.ignored = append(ch.ignored, pk.ID)
			ch.ignoredSource = append(ch.ignoredSource, rows.SourceLabel(pk.Source))
			lines = append(lines, fmt.Sprintf("%s %s stood on the shelf for 6 weeks while they finished %d other things; it is now passed over as ignored.", pk.ID, name, finishedSince(pk.AddedAt)))
		case !cands[pk.ID]:
			removed = true
		default:
			kept = append(kept, pk)
		}
	}
	if removed {
		ch.top, ch.hasTop = kept, true
	}
	if len(lines) == 0 {
		return kept, ""
	}
	return kept, "What became of your picks since the last turn:\n" + strings.Join(lines, "\n")
}

func orStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// noteNumber reads "n4" as 4.
func noteNumber(s string) (int, bool) {
	if len(s) < 2 || s[0] != 'n' {
		return 0, false
	}
	n, err := strconv.Atoi(s[1:])
	return n, err == nil && n > 0
}

func titleName(p *profile.Profile, id string) string {
	t, ok := p.Title(id)
	if !ok {
		return ""
	}
	if t.Year > 0 {
		return fmt.Sprintf("%s (%d)", t.Title, t.Year)
	}
	return t.Title
}

// apply makes the change to r.
func (ch *change) apply(r *memory.Record, now time.Time) {
	for _, id := range ch.ignored {
		r.Pass(id, "ignored", now)
	}
	for n, delta := range ch.hits {
		r.NoteHit(n, delta)
	}
	if ch.dropNotes {
		r.Notes = nil
	}
	for _, op := range ch.notes {
		switch op.Op {
		case NoteAdd:
			r.AddNote(memory.Note{Text: op.Text, Evidence: op.Evidence, Strength: op.Strength}, now)
		case NoteRevise:
			for i := range r.Notes {
				if r.Notes[i].N != op.N {
					continue
				}
				if op.Text != "" {
					r.Notes[i].Text = memory.ClipNote(op.Text)
				}
				if len(op.Evidence) > 0 {
					r.Notes[i].Evidence = op.Evidence
				}
				if op.Strength != "" {
					r.Notes[i].Strength = op.Strength
				}
			}
		case NoteDrop:
			r.Notes = slices.DeleteFunc(r.Notes, func(n memory.Note) bool { return n.N == op.N })
		}
	}
	for _, ps := range ch.passed {
		r.Pass(ps.ID, ps.Why, now)
	}
	for id, name := range ch.poolNames {
		if p, ok := r.Pool(id); ok && p.Name == "" {
			p.Name, p.NamedAt = name, now
		}
	}
	switch {
	case ch.listed, ch.stale && !ch.chose:
		// What the answer passed over leaves a listed shelf though no ask
		// chose its Top picks; left in the record, it would be unpassed
		// below.
		if ch.hasTop || len(ch.dropped()) > 0 {
			r.SetRow(ch.uid, "top", ch.reasoned(r.Rows[ch.uid]["top"]))
		}
	case !ch.hasTop:
	default:
		top := slices.Clone(ch.top)
		for i := range top {
			top[i].Source = rows.SourceTurn
		}
		r.SetRow(ch.uid, "top", top)
	}
	// A title on Top picks is not passed over: the list is of titles left
	// off the row, and one on both is refused by the next turn, which takes
	// it off the row it stands on for as long as it stays passed over. This
	// is made on the record as a turn reads it (newCase) and on every write,
	// so a record that holds one on both reads whole.
	//
	// talos, 2026-12-16: nothing told the model what passed is for, and it
	// answered a restricted Home member's row of six with all six under
	// passed as well ("Held ...", "Promoted to first ...", "Relegated ...")
	// and another person's with one ("kept as a pick, but ..."). That one
	// left its row on the next turn; the row of six could not be answered at
	// all, every title its person may play being on it and refused.
	for _, pk := range r.Rows[ch.uid]["top"] {
		r.Unpass(pk.ID)
	}
	if ch.ledger != "" {
		r.Ledger, r.LedgerAt = ch.ledger, ch.ledgerAt
	}
}

// dropped are the titles the turn takes off a shelf the list orders: those
// left on it too long, and those the answer passed over without naming them.
func (ch *change) dropped() map[string]bool {
	out := map[string]bool{}
	for _, id := range ch.ignored {
		out[id] = true
	}
	for _, ps := range ch.passed {
		if !ch.named[ps.ID] {
			out[ps.ID] = true
		}
	}
	return out
}

// reasoned is Top picks as the list task wrote it, less what the turn found
// watched, ignored or passed over, with the model's reasons on the titles it named: the
// turn neither reorders it nor adds to it.
func (ch *change) reasoned(standing []memory.Pick) []memory.Pick {
	dropped := ch.dropped()
	out := make([]memory.Pick, 0, len(standing))
	for _, pk := range standing {
		if _, ok := ch.watched[pk.ID]; ok || dropped[pk.ID] {
			continue
		}
		if a, ok := ch.answers[pk.ID]; ok {
			pk.Reason = a.reason
			pk.Basis = slices.Clone(a.basis)
			if !slices.Contains(pk.Basis, rows.ModelBasis) {
				pk.Basis = append(pk.Basis, rows.ModelBasis)
			}
		}
		out = append(out, pk)
	}
	return out
}
