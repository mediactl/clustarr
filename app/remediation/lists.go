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
//     the highest version it carried: every key it woke has been passed;
//   - a later list freezes the kind's cursor until every key of the list
//     has reached the kind's one watch, in any event at any version -- both
//     informers notify for every item of a list, a watch event merged onto
//     a listed key is still a delivery of it, and a key deleted first
//     arrives as a delete -- and then lets it follow the watch again from
//     the list's version;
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
func (r *Reconciler) ListObserver() library.ListObserver { return listObserver{w: r.wakes} }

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
		s.frozen, s.listed, s.awaited = true, false, map[rowName]struct{}{}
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

func (o listObserver) ListKey(kind, namespace, name string) {
	w := o.w
	w.mu.Lock()
	defer w.mu.Unlock()
	if s, _, ok := w.kindOf(kind); ok && s.frozen {
		s.awaited[rowName{namespace, name}] = struct{}{}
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
	s.seen = max(s.seen, s.listVersion)
	return w.tellLocked(map[uint8]struct{}{src: {}})
}

// arrived records that the kind's watch received an event for one of its
// objects: while a list is being delivered, that is the object's delivery.
// first is the cache's initial list, whose highest version is kept for the
// lift once the start has settled.
func (w *wakeTable) arrived(src uint8, namespace, name string, seq int64, first bool) {
	w.mu.Lock()
	s := w.sources[src]
	if first && seq > s.first {
		s.first = seq
	}
	var told []toldFloor
	if s.frozen {
		delete(s.awaited, rowName{namespace, name})
		told = w.thawLocked(s, src)
	}
	progress := w.progress
	w.mu.Unlock()
	for _, t := range told {
		progress.Floor(t.name, t.created, t.floor)
	}
}

// settledFloors lifts each kind's cursor to the highest version its first list
// carried: the start has passed every key that list woke. A kind that was
// listed again meanwhile, or has started over, is left as it is.
func (w *wakeTable) settledFloors() {
	w.mu.Lock()
	moved := map[uint8]struct{}{}
	for i, s := range w.sources {
		if s.seenBy != nil || s.frozen || s.restart || s.first <= s.seen {
			continue
		}
		s.seen = s.first
		moved[uint8(i)] = struct{}{} //nolint:gosec // tens of sources
	}
	told := w.tellLocked(moved)
	progress := w.progress
	w.mu.Unlock()
	for _, t := range told {
		progress.Floor(t.name, t.created, t.floor)
	}
}
