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

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// A list and a kind's cursor (the resumable-reconcile design §9). A kind's
// watch delivers in version order, and its floor follows the highest
// version every source has dealt with. A list does not: an informer hands
// a list's objects on in key order, so a version above the cursor can
// arrive while lower ones of the same list still wait, and a cursor that
// followed it would pass them; a crash then loses their wakes. So the
// store tells the loop of each list before any of it reaches an informer
// (library.ListObserver), with its keys:
//
//   - the first list of a process moves nothing (the cache's initial list
//     never does), and once the start has settled the cursor is lifted to
//     the list's version: every row at or below it was in the list, and
//     every key the list woke has been passed;
//   - a later list freezes the kind's cursor until every key of the list
//     has reached the kind's one watch at the version it was listed at or a
//     later one, or as a delete -- both informers notify for every item of
//     a list, and a watch event merged onto a listed key carries at least
//     the list's data -- and then lets it follow the watch again from the
//     list's version. An event for a listed key at an OLDER version is not
//     its delivery: it was queued before the relist, the informer hands it
//     on just ahead of the list's own, and a cursor let go on it would be
//     told past the version the list is about to deliver;
//   - a list after the kind's versions went backwards (a failover that
//     lost commits, a table made again) starts the kind over: versions
//     below the old floor are reused, so its cursor is written at 0 under a
//     new incarnation and held there, and the next start replays the kind
//     whole, once.

// rowName is a library object's key within its kind.
type rowName struct{ namespace, name string }

// listObserver is the loop's library.ListObserver.
type listObserver struct{ w *wakeTable }

// ListObserver is what the library store tells of its informers' lists
// (Store.ObserveLists), which holds a kind's cursor while one is delivered.
func (r *Reconciler) ListObserver() library.ListObserver {
	r.wakes.mu.Lock()
	r.wakes.listsObserved = true
	r.wakes.mu.Unlock()
	return listObserver{w: r.wakes}
}

// listedFirst waits until the kind's list has been read whole, when the
// store tells the loop of its lists. A start reads the rows past a kind's
// floor only after it: a row written while no manager ran is then in that
// read, and one written since reaches the watch; read before the list, a
// row written between the two would be in neither.
func (w *wakeTable) listedFirst(ctx context.Context, src uint8) error {
	for {
		w.mu.Lock()
		s := w.sources[src]
		ok := !w.listsObserved || s.lists > 0 && s.listed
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

// kindOf is kind's source, when the loop watches the kind.
func (w *wakeTable) kindOf(kind string) (*floorSource, uint8, bool) {
	i, ok := w.srcIndex[kindSource(kind)+"\x00"]
	if !ok {
		return nil, 0, false
	}
	return w.sources[i], i, true
}

func (o listObserver) ListBegan(kind string, cause library.ListCause) {
	w := o.w
	w.mu.Lock()
	s, _, ok := w.kindOf(kind)
	if !ok {
		w.mu.Unlock()
		return
	}
	s.lists++
	var told []toldFloor
	switch {
	case cause == library.ListBackwards:
		// Start over: whatever the kind's keys hold is of versions that may
		// be reused, and the stored floor is above writes still to come.
		s.restart, s.frozen, s.seen, s.told = true, false, 0, 0
		s.created = time.Now().UTC().Format(time.RFC3339Nano)
		s.out, s.low = map[int64]int32{}, nil
		if w.progress != nil {
			told = []toldFloor{{name: s.name, created: s.created, floor: 0}}
		}
	case s.lists > 1 && !s.restart:
		s.frozen, s.listed, s.awaited = true, false, map[rowName]int64{}
	}
	progress := w.progress
	w.mu.Unlock()
	if s.lists > 1 {
		metrics.LibraryRelistsTotal.WithLabelValues(kind, string(cause)).Inc()
	}
	for _, t := range told {
		progress.Floor(t.name, t.created, t.floor)
	}
}

func (o listObserver) ListKey(kind, namespace, name string, version int64) {
	w := o.w
	w.mu.Lock()
	defer w.mu.Unlock()
	if s, _, ok := w.kindOf(kind); ok && s.frozen {
		s.awaited[rowName{namespace, name}] = version
	}
}

func (o listObserver) ListEnded(kind string, version int64) {
	w := o.w
	w.mu.Lock()
	s, src, ok := w.kindOf(kind)
	if !ok {
		w.mu.Unlock()
		return
	}
	s.listed, s.listVersion = true, version
	if s.lists == 1 {
		s.first = version // the first list: lifted to once the start has settled
	}
	told := w.thawLocked(s, src)
	progress := w.progress
	w.mu.Unlock()
	for _, t := range told {
		progress.Floor(t.name, t.created, t.floor)
	}
}

// thawLocked lets a kind's cursor follow its watch again once its list has
// been read whole and every key of it has arrived; w.mu is held.
func (w *wakeTable) thawLocked(s *floorSource, src uint8) []toldFloor {
	if !s.frozen || !s.listed || len(s.awaited) > 0 {
		return nil
	}
	s.frozen, s.awaited = false, nil
	if !s.open {
		// Delivered whole, in a start that holds nothing of what changed
		// while no manager ran: the list's version is where the kind's
		// cursor is lifted to once the start has settled, not before.
		s.first = max(s.first, s.listVersion)
		return nil
	}
	s.seen = max(s.seen, s.listVersion)
	return w.tellLocked(map[uint8]struct{}{src: {}})
}

// arrived records that the kind's watch received an event for one of its
// objects, at version or as a delete. While a list is being delivered that
// is the object's delivery when it carries at least what the list does:
// the listed version or a later one, or the object's deletion.
func (w *wakeTable) arrived(src uint8, namespace, name string, version int64, deleted bool) {
	w.mu.Lock()
	s := w.sources[src]
	var told []toldFloor
	if s.frozen {
		key := rowName{namespace, name}
		if listed, ok := s.awaited[key]; ok && (deleted || version >= listed) {
			delete(s.awaited, key)
			told = w.thawLocked(s, src)
		}
	}
	progress := w.progress
	w.mu.Unlock()
	for _, t := range told {
		progress.Floor(t.name, t.created, t.floor)
	}
}

// settledFloors lifts each kind's cursor to its first list's version: the
// start has passed every key that list woke, and a kind with no rows gets
// a floor too. A kind that was listed again meanwhile, or has started
// over, is left as it is.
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
		// The first list's version, and what the watch delivered since
		// while the kind was closed.
		to := max(s.first, s.pending)
		if s.frozen || s.restart {
			continue
		}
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
