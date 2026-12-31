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

// Package memory is one person's persistent context beside their signals
// (the recommender design, 2026-12-16, §7.1): the pool registry, the model's
// pinned regroupings, its notes, the rows it has kept, the titles it passed
// over, the journal of its turns and the weekly ledger. One Record per
// plex.tv account in clustarr-recommend-memory, key the account as a
// decimal, written with compare-and-swap.
//
// The signals are the truth and are rebuilt from Plex; nothing here is
// needed to work a taste out, only to keep what a pool was called and what
// the model concluded. A lost memory is written again by a rebuild turn.
package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// The caps of §7.1.
const (
	// MaxNotes is the most notes a person has.
	MaxNotes = 24
	// MaxNoteText is the longest a note's text may be, in characters.
	MaxNoteText = 200
	// MaxPassed is the most passed-over titles kept.
	MaxPassed = 60
	// PassedLapse is how long a passed-over title stays passed over.
	PassedLapse = 180 * 24 * time.Hour
	// MaxJournal is how many turns the journal keeps: one entry for each
	// collection of a turn, so 60 covers about a fortnight of a person's
	// turns.
	MaxJournal = 60
	// NoteLikeness is the Jaccard likeness of two notes' significant words
	// from which they are one note said twice.
	NoteLikeness = 0.6
	// FirmHits is how many hits make a note firm.
	FirmHits = 2
	// MaxPins is the most regroupings the model may have pinned.
	MaxPins = 60
	// MaxRowPicks is the most picks kept for one row.
	MaxRowPicks = 200
)

// The strengths of a note.
const (
	Tentative = "tentative"
	Firm      = "firm"
)

// The ops of a Pin.
const (
	PinMove  = "move"
	PinSplit = "split"
	PinMerge = "merge"
)

// Key is account's key in clustarr-recommend-memory.
func Key(account int64) string { return strconv.FormatInt(account, 10) }

// Record is one person's memory.
type Record struct {
	Account   int64     `json:"account"`
	UpdatedAt time.Time `json:"updatedAt"`

	// Pools is the registry of the person's pools; NextPool numbers the
	// next one new, so "p1", "p2" are never reused. PoolsAt is when the
	// grouping was last done from nothing (the weekly repair); between
	// repairs the standing pools take new titles by fit.
	Pools    []Pool    `json:"pools,omitempty"`
	NextPool int       `json:"nextPool,omitempty"`
	PoolsAt  time.Time `json:"poolsAt,omitzero"`
	// Pins are the model's regroupings, which a repair does not undo.
	// PinsAt is when the registry last had them applied: a pin made after
	// it is not yet in the pools.
	Pins   []Pin     `json:"pins,omitempty"`
	PinsAt time.Time `json:"pinsAt,omitzero"`

	Notes []Note `json:"notes,omitempty"`
	// Rows are the picks kept for each row: by the declared collection's
	// UID, then the row's key ("top", "next", "far", "seed-m603",
	// "pool-p3").
	Rows    map[string]map[string][]Pick `json:"rows,omitempty"`
	Passed  []Passed                     `json:"passed,omitempty"`
	Journal []Turn                       `json:"journal,omitempty"`

	// Ledger is the §4.5 text the model was last shown, LedgerAt when it
	// was written; §7.2 rewrites it weekly.
	Ledger   string    `json:"ledger,omitempty"`
	LedgerAt time.Time `json:"ledgerAt,omitzero"`
}

// Pool is the registry's entry for one pool.
type Pool struct {
	ID      string         `json:"id"`
	Section string         `json:"section"`
	Kind    recommend.Kind `json:"kind"`
	// Members are the pool's TitleIDs.
	Members []string `json:"members"`
	// Name, Ethos and EthosKeywords are the model's; NamedAt is when it
	// last wrote any of the three.
	Name          string    `json:"name,omitempty"`
	Ethos         string    `json:"ethos,omitempty"`
	EthosKeywords []string  `json:"ethosKeywords,omitempty"`
	NamedAt       time.Time `json:"namedAt,omitzero"`
}

// Pin is one regrouping the model made (§5.3). For PinMove, Title goes to
// the pool To names, a pool id or a title in it; for PinSplit, Title leaves
// its pool to head a new one; for PinMerge, the pools holding Title and To
// become one. Why is the model's reason.
type Pin struct {
	Op    string    `json:"op"`
	Title string    `json:"title"`
	To    string    `json:"to,omitempty"`
	Why   string    `json:"why,omitempty"`
	At    time.Time `json:"at"`
}

// Note is one observation of the model's about a pool or the person (§7.1).
type Note struct {
	N        int       `json:"n"`
	Text     string    `json:"text"`
	Evidence []string  `json:"evidence,omitempty"`
	Strength string    `json:"strength"`
	Since    time.Time `json:"since"`
	Hits     int       `json:"hits,omitempty"`
	// Pool is the pool the note is about, "" for the person as a whole.
	Pool string `json:"pool,omitempty"`
}

// Pick is one title a row holds.
type Pick struct {
	ID     string `json:"id"`
	Reason string `json:"reason,omitempty"`
	// Basis is the pool, the ledger titles and the note behind the pick.
	Basis   []string  `json:"basis,omitempty"`
	AddedAt time.Time `json:"addedAt"`
	// Shares and Differs are a complement's: what it shares with the
	// ethos and how it differs (§5.8).
	Shares  string `json:"shares,omitempty"`
	Differs string `json:"differs,omitempty"`
	// Source is what ordered the person's list the pick was taken from
	// (pkg/recommend/list's Source constants), which the picks counters are
	// labelled by; "" for a pick taken from no list.
	Source string `json:"source,omitempty"`
}

// Passed is a title considered and left out.
type Passed struct {
	ID  string    `json:"id"`
	Why string    `json:"why,omitempty"`
	At  time.Time `json:"at"`
}

// Turn is one entry of the journal.
type Turn struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
	// Collection is the name of the declared collection the entry is for:
	// a turn writes one entry for each.
	Collection string   `json:"collection,omitempty"`
	Reasons    []string `json:"reasons,omitempty"`
	// Tools counts the tool calls the collection's asks made.
	Tools     int      `json:"tools,omitempty"`
	Changed   []string `json:"changed,omitempty"`
	Tokens    int      `json:"tokens,omitempty"`
	Seconds   float64  `json:"seconds,omitempty"`
	PromptVer string   `json:"promptVersion,omitempty"`
	TasteVer  string   `json:"tasteVersion,omitempty"`
}

// ---- helpers that keep the caps ----

// Pool returns the registry's pool by id.
func (r *Record) Pool(id string) (*Pool, bool) {
	for i := range r.Pools {
		if r.Pools[i].ID == id {
			return &r.Pools[i], true
		}
	}
	return nil, false
}

// NewPoolID is the next pool id, "p<NextPool>", and counts it.
func (r *Record) NewPoolID() string {
	if r.NextPool < 0 {
		r.NextPool = 0
	}
	r.NextPool++
	return "p" + strconv.Itoa(r.NextPool)
}

// ClipNote cuts a note's text to MaxNoteText characters.
func ClipNote(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= MaxNoteText {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:MaxNoteText]))
}

// AddNote adds a note, numbering it past every number given, and makes room
// when the person has MaxNotes: the weakest, then oldest, tentative note
// goes first. A note that says what a note of the same pool already says
// (NoteLikeness of significant words) replaces that note's text instead,
// keeping its number and its older Since, its greater Hits and its
// stronger strength. It returns the note as kept.
func (r *Record) AddNote(n Note, now time.Time) Note {
	n.Text = ClipNote(n.Text)
	if n.Strength != Firm {
		n.Strength = Tentative
	}
	if n.Since.IsZero() {
		n.Since = now
	}
	words := noteWords(n.Text)
	for i := range r.Notes {
		if r.Notes[i].Pool == n.Pool && alike(noteWords(r.Notes[i].Text), words) {
			mergeNote(&r.Notes[i], n)
			return r.Notes[i]
		}
	}
	top := 0
	for _, x := range r.Notes {
		top = max(top, x.N)
	}
	n.N = top + 1
	r.Notes = append(r.Notes, n)
	r.CapNotes()
	return n
}

// MergeNotes merges the notes of one pool that say nearly the same thing
// (AddNote's rule) into the earliest of them, the later text replacing the
// earlier. It reports how many notes it merged away.
func (r *Record) MergeNotes() int {
	merged := 0
	var out []Note
	var words [][]string
	for _, n := range r.Notes {
		w := noteWords(n.Text)
		into := -1
		for i := range out {
			if out[i].Pool == n.Pool && alike(words[i], w) {
				into = i
				break
			}
		}
		if into < 0 {
			out = append(out, n)
			words = append(words, w)
			continue
		}
		mergeNote(&out[into], n)
		words[into] = w
		merged++
	}
	if merged > 0 {
		r.Notes = out
	}
	return merged
}

// mergeNote folds n into old: n's text, old's number and the older Since,
// the greater Hits, the stronger strength and both notes' evidence.
func mergeNote(old *Note, n Note) {
	if n.Text != "" {
		old.Text = n.Text
	}
	if !n.Since.IsZero() && (old.Since.IsZero() || n.Since.Before(old.Since)) {
		old.Since = n.Since
	}
	old.Hits = max(old.Hits, n.Hits)
	if n.Strength == Firm {
		old.Strength = Firm
	}
	for _, e := range n.Evidence {
		if !slices.Contains(old.Evidence, e) && len(old.Evidence) < 6 {
			old.Evidence = append(old.Evidence, e)
		}
	}
}

// NoteHit adds delta to note n's hits; a note with FirmHits or more is firm.
func (r *Record) NoteHit(n, delta int) {
	for i := range r.Notes {
		if r.Notes[i].N != n {
			continue
		}
		r.Notes[i].Hits += delta
		if r.Notes[i].Hits >= FirmHits {
			r.Notes[i].Strength = Firm
		}
	}
}

// noteWords are a note's significant words: lowercased, four letters or
// more, each once.
func noteWords(s string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if utf8.RuneCountInString(w) >= 4 && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// alike says two notes' words overlap with a Jaccard likeness of
// NoteLikeness or more.
func alike(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	both := 0
	for _, w := range a {
		if slices.Contains(b, w) {
			both++
		}
	}
	return float64(both)/float64(len(a)+len(b)-both) >= NoteLikeness
}

// CapNotes keeps at most MaxNotes, dropping tentative notes before firm
// ones, and within a strength the fewest hits, then the oldest.
func (r *Record) CapNotes() {
	for i := range r.Notes {
		r.Notes[i].Text = ClipNote(r.Notes[i].Text)
	}
	for len(r.Notes) > MaxNotes {
		worst := 0
		for i, n := range r.Notes {
			w := r.Notes[worst]
			switch {
			case n.Strength != w.Strength:
				if n.Strength == Tentative {
					worst = i
				}
			case n.Hits != w.Hits:
				if n.Hits < w.Hits {
					worst = i
				}
			case n.Since.Before(w.Since):
				worst = i
			}
		}
		r.Notes = slices.Delete(r.Notes, worst, worst+1)
	}
}

// Pass records a title as passed over, replacing an earlier entry for it,
// and drops the oldest when there are MaxPassed.
func (r *Record) Pass(id, why string, at time.Time) {
	r.Passed = slices.DeleteFunc(r.Passed, func(p Passed) bool { return p.ID == id })
	r.Passed = append(r.Passed, Passed{ID: id, Why: why, At: at})
	r.CapPassed()
}

// Unpass takes a title off the passed-over list: it stands on Top picks,
// which the list is of titles left off.
func (r *Record) Unpass(id string) {
	r.Passed = slices.DeleteFunc(r.Passed, func(p Passed) bool { return p.ID == id })
}

// IsPassed says the title is on the passed-over list.
func (r *Record) IsPassed(id string) bool {
	return slices.ContainsFunc(r.Passed, func(p Passed) bool { return p.ID == id })
}

// Lapse drops passed-over entries older than PassedLapse at now.
func (r *Record) Lapse(now time.Time) {
	r.Passed = slices.DeleteFunc(r.Passed, func(p Passed) bool { return now.Sub(p.At) > PassedLapse })
}

// CapPassed keeps the newest MaxPassed entries.
func (r *Record) CapPassed() {
	if len(r.Passed) <= MaxPassed {
		return
	}
	slices.SortStableFunc(r.Passed, func(a, b Passed) int { return a.At.Compare(b.At) })
	r.Passed = slices.Clone(r.Passed[len(r.Passed)-MaxPassed:])
}

// AddTurn appends a turn to the journal, keeping the last MaxJournal.
func (r *Record) AddTurn(t Turn) {
	r.Journal = append(r.Journal, t)
	r.CapJournal()
}

// CapJournal keeps the last MaxJournal turns.
func (r *Record) CapJournal() {
	if len(r.Journal) > MaxJournal {
		r.Journal = slices.Clone(r.Journal[len(r.Journal)-MaxJournal:])
	}
}

// AddPin keeps a regrouping, dropping the oldest past MaxPins.
func (r *Record) AddPin(p Pin) {
	r.Pins = append(r.Pins, p)
	if len(r.Pins) > MaxPins {
		r.Pins = slices.Clone(r.Pins[len(r.Pins)-MaxPins:])
	}
}

// SetRow keeps a row's picks, at most MaxRowPicks, under the declared
// collection's uid and the row's key; no picks removes the row.
func (r *Record) SetRow(uid, key string, picks []Pick) {
	if len(picks) == 0 {
		delete(r.Rows[uid], key)
		if len(r.Rows[uid]) == 0 {
			delete(r.Rows, uid)
		}
		return
	}
	if r.Rows == nil {
		r.Rows = map[string]map[string][]Pick{}
	}
	if r.Rows[uid] == nil {
		r.Rows[uid] = map[string][]Pick{}
	}
	if len(picks) > MaxRowPicks {
		picks = picks[:MaxRowPicks]
	}
	r.Rows[uid][key] = picks
}

// Normalise enforces every cap and drops what lapsed at now.
func (r *Record) Normalise(now time.Time) {
	r.CapNotes()
	r.Lapse(now)
	r.CapPassed()
	r.CapJournal()
	if len(r.Pins) > MaxPins {
		r.Pins = slices.Clone(r.Pins[len(r.Pins)-MaxPins:])
	}
	for uid, rows := range r.Rows {
		for k, p := range rows {
			if len(p) > MaxRowPicks {
				rows[k] = p[:MaxRowPicks]
			}
		}
		if len(rows) == 0 {
			delete(r.Rows, uid)
		}
	}
}

// ---- the store ----

// Store is the memory bucket, clustarr-recommend-memory.
type Store struct{ KV events.KV }

// Read is account's record; false for none.
func (s Store) Read(ctx context.Context, account int64) (Record, bool, error) {
	e, err := s.KV.Get(ctx, Key(account))
	if errors.Is(err, events.ErrKeyNotFound) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, fmt.Errorf("memory: the record of %d: %w", account, err)
	}
	var r Record
	if err := json.Unmarshal(e.Value, &r); err != nil {
		return Record{}, false, fmt.Errorf("memory: the record of %d: %w", account, err)
	}
	return r, true, nil
}

// Update changes account's record by compare-and-swap: fn is given the
// record as it stands (a zero one with Account set when there is none, or
// when the stored one does not read) and what it leaves is capped and
// written. The record is created when absent.
func (s Store) Update(ctx context.Context, account int64, fn func(*Record) error) (Record, error) {
	for range 5 {
		r := Record{Account: account}
		e, err := s.KV.Get(ctx, Key(account))
		switch {
		case errors.Is(err, events.ErrKeyNotFound):
		case err != nil:
			return r, fmt.Errorf("memory: the record of %d: %w", account, err)
		default:
			if json.Unmarshal(e.Value, &r) != nil {
				r = Record{Account: account}
			}
		}
		r.Account = account
		if err := fn(&r); err != nil {
			return r, err
		}
		now := time.Now().UTC()
		r.UpdatedAt = now
		r.Normalise(now)
		b, err := json.Marshal(r)
		if err != nil {
			return r, err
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
			return r, fmt.Errorf("memory: write the record of %d: %w", account, err)
		}
		return r, nil
	}
	return Record{}, fmt.Errorf("memory: the record of %d kept changing", account)
}
