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
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
)

// What a test needs to hold a library kind's watch on its feed to what its
// informer handler woke (ADR-0030): the two answers to one transition.

// feedEventOf is the event a feed source delivers for old becoming nw:
// each projection changed when its value moved (every one at a create and
// a delete), and a kept one's old value in Previous -- libfeed's rule. A
// Modified with no old object is a change at the source's first sight of the
// row: every projection changed, no Previous.
func feedEventOf(projs []libfeed.Projection, typ watch.EventType, old, nw client.Object) libfeed.Event {
	obj := nw
	if typ == watch.Deleted {
		obj = old
	}
	e := libfeed.Event{Type: typ, Key: types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}, Object: obj, Changed: map[string]bool{}}
	for _, p := range projs {
		if typ != watch.Modified || old == nil || p.Of(old) != p.Of(nw) {
			e.Changed[p.Name] = true
			if p.Keep && typ != watch.Added && old != nil {
				if e.Previous == nil {
					e.Previous = map[string]string{}
				}
				e.Previous[p.Name] = p.Of(old)
			}
		}
	}
	return e
}

// recorder is a queue that remembers what was added.
type recorder struct {
	workqueue.TypedRateLimitingInterface[Key]
	mu   sync.Mutex
	keys []Key
}

func (q *recorder) Add(k Key)                       { q.mu.Lock(); q.keys = append(q.keys, k); q.mu.Unlock() }
func (q *recorder) AddAfter(k Key, _ time.Duration) { q.Add(k) }

// WatchWakes is an item kind's own watch w, answered both ways: informer is
// what its handler wakes for a transition, behind w's predicates; fed is
// what the loop's feed wakes for it. typ is Added (old nil), Modified or
// Deleted (nw nil); a deleted object that is gone (the anti-join) is
// Deleted with deletedBodyless set. An error says the watch answers no feed.
func WatchWakes(kind KeyKind, w rollup.Watch) (informer, fed func(typ watch.EventType, old, nw client.Object, deletedBodyless bool) []Key, err error) {
	h := Pure(watchHandler(kind, w))
	projs, feed, err := feedOf("own/watch", h, w.Predicates, nil, nil)
	if err != nil {
		return nil, nil, err
	}
	informer = func(typ watch.EventType, old, nw client.Object, _ bool) []Key {
		ctx, q := context.Background(), &recorder{}
		passes := func(f func(predicate.Predicate) bool) bool {
			for _, p := range w.Predicates {
				if !f(p) {
					return false
				}
			}
			return true
		}
		switch typ {
		case watch.Added:
			if passes(func(p predicate.Predicate) bool { return p.Create(event.CreateEvent{Object: nw}) }) {
				h.Create(ctx, event.TypedCreateEvent[client.Object]{Object: nw}, q)
			}
		case watch.Modified:
			if passes(func(p predicate.Predicate) bool { return p.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: nw}) }) {
				h.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: old, ObjectNew: nw}, q)
			}
		case watch.Deleted:
			if passes(func(p predicate.Predicate) bool { return p.Delete(event.DeleteEvent{Object: old}) }) {
				h.Delete(ctx, event.TypedDeleteEvent[client.Object]{Object: old}, q)
			}
		}
		return q.keys
	}
	fed = func(typ watch.EventType, old, nw client.Object, bodyless bool) []Key {
		q := &recorder{}
		e := feedEventOf(projs, typ, old, nw)
		if bodyless {
			e.Object = nil
		}
		feed(context.Background(), e, q)
		return q.keys
	}
	return informer, fed, nil
}
