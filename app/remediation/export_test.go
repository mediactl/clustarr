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
	"maps"
	"slices"

	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// Reckoned is the start's reckoning for a test of the package from outside
// it: whether it was made, whether every watched library kind had a cursor
// to reckon from, and the keys it named.
func (r *Reconciler) Reckoned() (made, armed bool, wake []Key) {
	sh := r.wakes.shadowOf()
	if sh == nil {
		return false, false, nil
	}
	select {
	case <-sh.done:
	default:
		return false, false, nil
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	return true, sh.armed, slices.Collect(maps.Keys(sh.wake))
}

// Held is how many keys hold a floor: none once a start has settled and
// every key its reckoning named has been passed.
func (r *Reconciler) Held() int {
	r.wakes.mu.Lock()
	defer r.wakes.mu.Unlock()
	return len(r.wakes.seqs)
}

// KindWatchForTest is the loop's watch of obj's kind over c, with h as the
// kind's one source: the source the controller is given, and whether its
// handler has dealt with the informer's whole initial list.
func KindWatchForTest(c cache.Cache, obj client.Object, h handler.TypedEventHandler[client.Object, Key]) (source.TypedSyncingSource[Key], func() bool) {
	ws := newWatches(nil)
	ws.add("test", obj, h)
	m := ws.by[ws.order[0]]
	m.watch = &kindWatch{cache: c, mux: m}
	return m.watch, m.watch.listed
}

// EventsOf is how many Events notes counts about o.
func EventsOf(notes *EventNotes, o client.Object) uint64 { return notes.of(o.GetUID()) }
