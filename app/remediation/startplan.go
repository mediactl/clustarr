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

package remediation

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"k8s.io/apimachinery/pkg/types"
)

// The start planner (the ADR-0025 batch, D2b; the architect, before D): a
// start's decision -- every key it passes, each with its reason, and each
// kind that falls back to a whole pass -- as a pure function of what the
// store holds. ReadStartState reads it, keys only; PlanStart decides, and
// reads a row's body only through name, for the rows changed past a floor.
// The full start's judge measures the plan's resume names against what
// wrote (shadow.go); the resumed start (D3) passes them.

// Reasons a start plans a key for: the trigger its pass is made under.
const (
	reasonStart    = "start"    // a full start: every key (the start-up pass)
	reasonOwed     = "owed"     // asked for and not yet passed
	reasonInFlight = "inflight" // work in flight (D2)
	reasonChange   = "change"   // a row written past its kind's floor
	reasonGone     = "gone"     // a row deleted while no manager ran, and the keys it last woke
	reasonCatchUp  = "catchup"  // the same, past a floor the feed was trimmed beyond (A1-2)
	reasonResource = "resource" // a custom resource changed or deleted while no manager ran
	reasonFallback = "fallback" // a kind passed whole
	// reasonUnrecorded is a key no pass was ever recorded for: invisible to
	// a resumed start's plan, the version lane and the audit lane, which
	// all read the keys' progress (the architect's condition A,
	// 2026-12-02). One pass records it, so the reason empties itself.
	reasonUnrecorded = "unrecorded"
)

// Reasons a kind falls back to a whole pass (clustarr_start_fallback_total).
const (
	fallbackNoCursor      = "no_cursor"          // never recorded: what changed is unknown
	fallbackBackwards     = "versions_backwards" // its sequence is behind its stored floor
	fallbackCatchUpBudget = "catchup_budget"     // a catch-up past the trim larger than catchUpBudget
	fallbackReckonFailed  = "reckon_failed"      // the state could not be read
	fallbackReckonLate    = "reckon_late"        // read after the first passes stopped waiting
)

// catchUpBudget is the most rows written and deleted past a trimmed-over
// floor a kind catches up by; above it the kind is passed whole: about
// half an hour at the fan-out's 25 a second, against a whole kind's
// 35,000 MediaFiles on talos.
const catchUpBudget = 50000

// RowAt is a library row written past its kind's floor, at its version.
type RowAt struct {
	NN      types.NamespacedName
	Version int64
}

// KindState is what a start reads of one library kind.
type KindState struct {
	Kind string
	// Cursor is the kind's stored floor; nil when none was ever recorded.
	Cursor *StoredCursor
	// Head is the kind's last sequence; Trim the oldest its feed holds.
	Head, Trim int64
	// Changed is the rows written past the floor (every row when the kind
	// is replayed whole), Gone the keys with progress and no row, Replaced
	// those whose live row is another object (made again under the name).
	Changed        []RowAt
	Gone, Replaced []types.NamespacedName
	// All is every key of the kind, read for a full start alone.
	All []types.NamespacedName
	// Unrecorded is the kind's keys no pass was ever recorded for.
	Unrecorded []types.NamespacedName
}

// StartState is what a start reads of the store.
type StartState struct {
	Mode  StartMode
	Kinds []KindState
	// Owed is the keys asked for and not yet passed; InFlight those with
	// work in flight; Resources the custom resources' keys changed or
	// deleted while no manager ran.
	Owed, InFlight, Resources []Key
	// Failed is set when the start could not read its state in time: every
	// kind falls back (reckon_failed, reckon_late).
	Failed string
}

// PlannedHold holds a kind's floor below a replayed row's version until
// the key it names is passed.
type PlannedHold struct {
	Key     Key
	Kind    string
	Version int64
}

// StartPlan is a start's decision.
type StartPlan struct {
	// Keys is every key this start passes, with its reason: under full
	// every key (reason start, the start-up pass) and the named; under
	// resume the named alone.
	Keys map[Key]string
	// Named is what a resumed start passes for what changed: the full
	// start's judge reads it as its reckoning, and the restart line counts
	// it.
	Named map[Key]string
	// Unrecorded is the keys no pass was ever recorded for and nothing
	// named, in Keys under the reason unrecorded: counted apart from Named.
	Unrecorded []Key
	// Holds are the replayed rows' keys at their versions.
	Holds []PlannedHold
	// Fallback is each kind passed whole, with its reason.
	Fallback map[string]string
	// CatchUps is the kinds caught up past a trimmed-over floor.
	CatchUps []string
	// Counting is whether this start counts toward the start's acceptance:
	// not when a kind fell back, nor while any key has no pass on record (a
	// full start cut short leaves such keys). A full start counts: its
	// judge measures Named against what wrote.
	Counting bool
}

// NameFunc is a library row's keys: live, those its kind's sources name for
// the object as it stands and those its events last woke; gone, the last
// alone. It is the one place a row's body is read.
type NameFunc func(kind string, nn types.NamespacedName, live bool) []Key

// kindFallback is why ks is passed whole, "" when it is not.
func kindFallback(ks KindState) string {
	switch {
	case ks.Cursor == nil && ks.Head == 0:
		return "" // never written: nothing can have changed
	case ks.Cursor == nil:
		return fallbackNoCursor
	case ks.Head < ks.Cursor.Floor:
		return fallbackBackwards
	case caughtUp(ks) && len(ks.Changed)+len(ks.Gone)+len(ks.Replaced) > catchUpBudget:
		return fallbackCatchUpBudget
	}
	return ""
}

// caughtUp reports a floor the kind's feed was trimmed beyond while no
// manager ran: its writes are read from the rows by version and its
// deletes by the anti-join all the same (A1-2), and the catch-up counted.
func caughtUp(ks KindState) bool {
	return ks.Cursor != nil && ks.Trim > 0 && ks.Cursor.Floor+1 < ks.Trim
}

// PlanStart decides a start from st. Each key keeps the first reason it is
// planned for: in flight, owed, a replacement's (the old object's keys gone,
// the new one changed), gone, changed, then a resource's.
func PlanStart(st StartState, name NameFunc) StartPlan {
	p := StartPlan{Named: map[Key]string{}, Fallback: map[string]string{}, Counting: true}
	add := func(k Key, reason string) {
		if _, ok := p.Named[k]; !ok {
			p.Named[k] = reason
		}
	}
	for _, k := range st.InFlight {
		add(k, reasonInFlight)
	}
	for _, k := range st.Owed {
		add(k, reasonOwed)
	}
	for _, ks := range st.Kinds {
		fall := kindFallback(ks)
		if st.Failed != "" && ks.Head > 0 {
			fall = st.Failed
		}
		change, gone := reasonChange, reasonGone
		switch {
		case fall != "":
			p.Fallback[ks.Kind] = fall
			p.Counting = false
			change, gone = reasonFallback, reasonFallback
		case caughtUp(ks):
			p.CatchUps = append(p.CatchUps, ks.Kind)
			change, gone = reasonCatchUp, reasonCatchUp
		}
		self := func(nn types.NamespacedName) Key {
			return Key{Kind: KeyKind(ks.Kind), Namespace: nn.Namespace, Name: nn.Name}
		}
		for _, nn := range ks.Replaced {
			for _, k := range name(ks.Kind, nn, false) {
				add(k, gone)
			}
			add(self(nn), change)
		}
		for _, nn := range ks.Gone {
			add(self(nn), gone)
			for _, k := range name(ks.Kind, nn, false) {
				add(k, gone)
			}
		}
		for _, r := range ks.Changed {
			for _, k := range name(ks.Kind, r.NN, true) {
				add(k, change)
				p.Holds = append(p.Holds, PlannedHold{Key: k, Kind: ks.Kind, Version: r.Version})
			}
		}
	}
	for _, k := range st.Resources {
		add(k, reasonResource)
	}
	for _, ks := range st.Kinds {
		for _, nn := range ks.Unrecorded {
			if k := (Key{Kind: KeyKind(ks.Kind), Namespace: nn.Namespace, Name: nn.Name}); p.Named[k] == "" {
				p.Unrecorded = append(p.Unrecorded, k)
			}
		}
	}
	slices.SortFunc(p.Unrecorded, compareKeys)
	if len(p.Unrecorded) > 0 {
		p.Counting = false
	}
	p.Keys = p.Named
	if !st.Mode.PassesAll() && len(p.Unrecorded) > 0 {
		p.Keys = maps.Clone(p.Named)
		for _, k := range p.Unrecorded {
			p.Keys[k] = reasonUnrecorded
		}
	}
	if st.Mode.PassesAll() {
		p.Keys = make(map[Key]string, len(p.Named))
		for _, ks := range st.Kinds {
			for _, nn := range ks.All {
				p.Keys[Key{Kind: KeyKind(ks.Kind), Namespace: nn.Namespace, Name: nn.Name}] = reasonStart
			}
		}
		for k, reason := range p.Named {
			p.Keys[k] = reason
		}
	}
	return p
}

// ReadStartState reads a start's state of kinds from r: each kind's stored
// floor (cursors, by kindSource), head and trim, the rows written past the
// floor -- every row of a kind replayed whole -- the deleted and remade
// keys, keys only; the owed keys; the in-flight keys from inflight (nil:
// none); the keys no pass was ever recorded for; and under full every key.
func ReadStartState(ctx context.Context, r StartReader, cursors map[string]StoredCursor, kinds []string, mode StartMode,
	inflight func(context.Context) ([]Key, error),
) (StartState, error) {
	st := StartState{Mode: mode}
	var err error
	if st.Owed, err = r.Owed(ctx); err != nil {
		return st, err
	}
	if inflight != nil {
		if st.InFlight, err = inflight(ctx); err != nil {
			return st, fmt.Errorf("remediation: the in-flight keys: %w", err)
		}
	}
	for _, kind := range kinds {
		ks := KindState{Kind: kind}
		if c, ok := cursors[kindSource(kind)]; ok {
			ks.Cursor = &c
		}
		if ks.Head, err = r.Head(ctx, kind); err != nil {
			return st, err
		}
		if ks.Trim, err = r.Trim(ctx, kind); err != nil {
			return st, err
		}
		floor := int64(0)
		if ks.Cursor != nil && ks.Head >= ks.Cursor.Floor {
			floor = ks.Cursor.Floor
		}
		if ks.Cursor != nil || ks.Head > 0 {
			rows, versions, err := r.RowsSince(ctx, kind, floor)
			if err != nil {
				return st, err
			}
			for i, nn := range rows {
				ks.Changed = append(ks.Changed, RowAt{NN: nn, Version: versions[i]})
			}
		}
		if ks.Gone, err = r.RowsGone(ctx, kind); err != nil {
			return st, err
		}
		if ks.Replaced, err = r.RowsReplaced(ctx, kind); err != nil {
			return st, err
		}
		if ks.Unrecorded, err = r.Unrecorded(ctx, kind); err != nil {
			return st, err
		}
		if mode.PassesAll() {
			if ks.All, err = r.AllKeys(ctx, kind); err != nil {
				return st, err
			}
		}
		st.Kinds = append(st.Kinds, ks)
	}
	return st, nil
}
