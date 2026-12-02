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
	"strings"
	"time"
)

// A library kind's watch is its change feed (E2), which delivers in
// version order from the head it began at: a start reads the rows past a
// kind's floor only once its feed has begun (listedFirst), and a start that
// passed every key lifts each kind's cursor once it has settled
// (settledFloors). The informers' lists, delivered in key order and held
// a kind's cursor while they arrived, went with the informers (the owner's
// ruling of 2026-12-02).

// listedFirst waits until the kind's watch -- its change feed -- has begun
// (listedFeed). A start reads the rows past a kind's floor only after it: a
// row written while no manager ran is then in that read, and one written
// since reaches the watch; read before the watch began, a row written
// between the two would be in neither.
func (w *wakeTable) listedFirst(ctx context.Context, src uint8) error {
	for {
		w.mu.Lock()
		s := w.sources[src]
		ok := s.lists > 0 && s.listed
		w.mu.Unlock()
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// listedFeed marks a library kind fed by its change feed listed: it has no
// initial list to wait for (E2).
func (w *wakeTable) listedFeed(src uint8) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if s := w.sources[src]; s != nil {
		s.lists, s.listed = max(s.lists, 1), true
	}
}

// settledFloors lifts each kind's cursor to what its watch delivered while
// it was closed: the start has passed every key, and a kind with no rows
// gets a floor too.
//
// It lifts only what the start accounts for (the architect's gate,
// 2026-11-28): a kind the reckoning opened, whose changed rows' keys were
// held and are now passed, or any kind when the start passed every key
// (wakeTable.passesAll), which opens it here. A kind of a start that
// neither replayed it nor passed everything stays at its stored floor, and
// closed, for the life of the process: the next start replays from there.
func (w *wakeTable) settledFloors() {
	w.mu.Lock()
	moved := map[uint8]struct{}{}
	var (
		left []string
		zero []toldFloor
	)
	for i, s := range w.sources {
		if s.seenBy != nil || !strings.HasPrefix(s.name, kindSourcePrefix) {
			continue
		}
		if !s.open {
			if !w.passesAll {
				left = append(left, s.name)
				continue
			}
			s.open = true
		}
		// What the watch delivered while the kind was closed.
		to := s.pending
		if to > s.seen {
			s.seen = to
			moved[uint8(i)] = struct{}{} //nolint:gosec // tens of sources
			continue
		}
		if s.seen == 0 && s.told == 0 && !s.atZero && len(s.out) == 0 {
			// A kind with no row ever written: its floor is 0, and that
			// is a cursor too -- without one the next start cannot say
			// that nothing changed in it.
			s.atZero = true
			zero = append(zero, toldFloor{name: s.name, created: s.created, floor: 0})
		}
	}
	// The buckets that had no cursor: each waker opened at the bucket's
	// end, and a start that passed every key has read what lay before it.
	if w.passesAll {
		for _, o := range w.opened {
			src := w.sourceOf(bucketSource(o.bucket), o.created, w.bucketWakers[o.bucket])
			s := w.sources[src]
			if s.seenBy == nil {
				s.seenBy = map[string]int64{}
			}
			if o.last > s.seenBy[o.waker] {
				s.seenBy[o.waker] = o.last
			}
			moved[src] = struct{}{}
		}
		w.opened = nil
	}
	told := append(w.tellLocked(moved), zero...)
	progress := w.progress
	log := w.log
	w.mu.Unlock()
	if len(left) > 0 && log != nil {
		log.Warn("remediation: the start neither replayed these kinds nor passed every key; their cursors stay where the store has them", "sources", strings.Join(left, " "))
	}
	if progress == nil {
		return // a loop that records nothing (no library store): nothing to tell
	}
	for _, t := range told {
		progress.Floor(t.name, t.created, t.floor)
	}
}
