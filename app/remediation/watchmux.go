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
	"reflect"
	"slices"
	"strconv"

	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
)

// One watch a kind (the resumable-reconcile design §3.3, step 2.2). The
// loop's sources each watched the kinds they read, so a MediaFile's event
// reached ten handlers on ten of the informer's goroutines, in no order
// and with no moment at which all of them had dealt with it. A floor needs
// that moment: a kind's cursor may pass an event only once every source
// has added what the event wakes. So the loop registers one handler a
// watched kind, which hands each event to that kind's sources in the order
// they were registered, each behind its own predicates and with the queue
// tagged with its name; when it returns, the event is dealt with.
//
// Nothing a source does with an event changes: the same predicates decide,
// the same handler runs with the same queue behind the same tag. What
// changes is that a kind's sources run one after another on one goroutine
// where they ran side by side.

// watchSub is one source's watch of a kind.
type watchSub struct {
	name       string
	predicates []predicate.Predicate
	handler    handler.TypedEventHandler[client.Object, Key]
	// replay, when set, answers a start's replay in place of handler
	// (Source.Replay).
	replay func(ctx context.Context, o client.Object) []Key
	// projections and feed answer a library kind's feed events in place of
	// handler and predicates (E2); feedErr says why a source has none.
	projections []libfeed.Projection
	feed        FeedFunc
	feedErr     error
}

// watchMux is the one handler of a watched kind.
type watchMux struct {
	w    *wakeTable
	obj  client.Object
	subs []watchSub
	// kind is the watched kind's name. row says it is a library kind, whose
	// rows carry their kind's sequence as their version: its watch events
	// are an ordered source (src, floors.go). Any other kind is a resource
	// with no sequence to rely on: what its events wake is written down as
	// owed, and then the resourceVersion as handled.
	kind string
	row  bool
	src  uint8
	// watch is the kind's registration with its informer, once the watches
	// are registered (kindwatch.go).
	watch *kindWatch
}

// libraryKinds are the kinds that are rows of the library store (ADR-0024),
// by name; TestTheLoopKnowsTheLibraryKinds holds it to the store's schemas.
var libraryKinds = map[string]bool{
	"MediaFile": true, "Episode": true, "Album": true, "Book": true, "Audiobook": true, "Issue": true,
	"Movie": true, "Series": true, "Artist": true, "Author": true, "Comic": true,
}

// LibraryKinds is the kinds the loop treats as rows, sorted.
func LibraryKinds() []string { return slices.Sorted(maps.Keys(libraryKinds)) }

// refsCap is the most keys an object's refs name. An event that woke more
// (a profile's edit reaching every file) is recorded as the one key
// fanOutRef: at a replay of the object, its kind's sources are run on it,
// or on a stub of it when it is gone, in place of a list of the library.
const refsCap = 256

// fanOutRef is the kind of the key that stands in a stored refs for "more
// than refsCap keys".
const fanOutRef KeyKind = "fan-out"

// cappedRefs is keys as an object's refs are stored.
func cappedRefs(keys []Key) []Key {
	if len(keys) > refsCap {
		return []Key{{Kind: fanOutRef}}
	}
	return keys
}

// kindSourcePrefix begins the name of a library kind's ordered source.
const kindSourcePrefix = "kind/"

// kindSource names a library kind as an ordered source.
func kindSource(kind string) string { return kindSourcePrefix + kind }

// KindSource is the cursor source a library kind's floor is stored under.
func KindSource(kind string) string { return kindSource(kind) }

// watches collects the loop's object watches by the kind watched, in the
// order the kinds were first named.
type watches struct {
	w     *wakeTable
	order []reflect.Type
	by    map[reflect.Type]*watchMux
	// lib feeds the library kinds from their change feeds (E2): the
	// manager's cache holds none, so a loop watching one needs it.
	lib *library.Store
	// planned says a start plan replays what changed before the feeds
	// were first read, so each is followed from its head. A loop with none
	// (the item path alone, a test rig) follows each from its floor in
	// floors, read before anything it must see was written; a kind with
	// neither is refused (the architect, 2026-12-02: a floor, never the
	// feed's first change, which replays a shared store's history).
	planned bool
	floors  map[string]int64
}

// needStore is an error when a library kind is watched with no store to
// follow its feed from, or, with no start plan, with no floor to follow it
// from.
func (ws *watches) needStore() error {
	for _, t := range ws.order {
		m := ws.by[t]
		if !m.row {
			continue
		}
		if ws.lib == nil {
			return fmt.Errorf("remediation: the library kind %s is watched through its change feed, and the loop has no library store", m.kind)
		}
		if _, ok := ws.floors[m.kind]; !ws.planned && !ok {
			return fmt.Errorf("remediation: the library kind %s's feed has no start plan and no floor to be followed from", m.kind)
		}
	}
	return nil
}

func newWatches(w *wakeTable) *watches {
	return &watches{w: w, by: map[reflect.Type]*watchMux{}}
}

// addSource registers s's watch of its object's kind.
func (ws *watches) addSource(s Source) {
	ws.addFeed(s.Name, s.Object, s.Handler, s.Feed, s.Projections, s.Predicates...)
	m := ws.by[reflect.TypeOf(s.Object)]
	m.subs[len(m.subs)-1].replay = s.Replay
}

// add registers name's watch of obj's kind: h behind predicates.
func (ws *watches) add(name string, obj client.Object, h handler.TypedEventHandler[client.Object, Key], predicates ...predicate.Predicate) {
	ws.addFeed(name, obj, h, nil, nil, predicates...)
}

// addFeed is add with a library kind's feed, when the source has its own
// (Source.Feed); a map handler's is worked out from its map and predicates.
func (ws *watches) addFeed(name string, obj client.Object, h handler.TypedEventHandler[client.Object, Key], feed FeedFunc, projs []libfeed.Projection, predicates ...predicate.Predicate) {
	t := reflect.TypeOf(obj)
	m, ok := ws.by[t]
	if !ok {
		m = &watchMux{w: ws.w, obj: obj, kind: t.Elem().Name()}
		if m.row = libraryKinds[m.kind]; m.row && ws.w != nil {
			m.src = ws.w.source(kindSource(m.kind))
		}
		ws.by[t] = m
		ws.order = append(ws.order, t)
	}
	if ws.w != nil {
		ws.w.named(name)
	}
	sub := watchSub{name: name, predicates: predicates, handler: h}
	if m.row {
		sub.projections, sub.feed, sub.feedErr = feedOf(name, h, predicates, feed, projs)
	}
	m.subs = append(m.subs, sub)
}

// register adds one watch a kind to b, each a source of the loop's own
// over c's informer (kindwatch.go): the controller waits for every one of
// them as it waits for its own, and the loop keeps their registrations.
func (ws *watches) register(b *builder.TypedBuilder[Key], c cache.Cache) *builder.TypedBuilder[Key] {
	for _, t := range ws.order {
		m := ws.by[t]
		m.watch = &kindWatch{cache: c, mux: m, lib: ws.lib}
		if floor, ok := ws.floors[m.kind]; ok && !ws.planned {
			m.watch.from = &floor
		}
		b = b.WatchesRawSource(m.watch)
	}
	return b
}

// at is what the adds answering one event of o carry. The cache's initial
// list carries nothing: what changed while no manager ran is the start's
// to replay from the floor, and the stored cursors stand until it has.
func (m *watchMux) at(o client.Object, initial bool, named *[]Key) (wakeAt, int64) {
	at := wakeAt{named: named}
	if m.w == nil || initial {
		return at, 0
	}
	if !m.row {
		at.owe = true
		return at, 0
	}
	seq, err := strconv.ParseInt(o.GetResourceVersion(), 10, 64)
	if err != nil {
		return at, 0
	}
	at.hasSeq, at.src, at.seq = true, m.src, seq
	return at, seq
}

// dealt records that every source has dealt with one event of o: the keys
// it woke, if any, and the cursor that may now pass it -- the kind's sequence for
// a row, the resourceVersion for a resource -- after the adds, which held
// the sequence or were written down as owed before they were made.
func (m *watchMux) dealt(o client.Object, initial, deleted bool, seq int64, named []Key) {
	if m.w == nil {
		return
	}
	progress := m.w.writer()
	if progress != nil {
		switch {
		case deleted:
			progress.Forget(m.kind, o.GetNamespace(), o.GetName())
		case initial:
			// The version a start compares the resource at: the one this
			// handler was handed first (resources.go).
			if !m.row {
				m.w.foundFirst(m.kind, o.GetNamespace(), o.GetName(), o.GetResourceVersion())
			}
		default:
			// Only an event that woke something names its keys, and never
			// the initial list: an event a predicate filtered must not erase
			// what the object's events wake, and a stale key costs a wake
			// at a replay where a missing one loses it. A resource's are
			// what a start has of one deleted while no manager ran.
			if len(named) > 0 {
				progress.Named(m.kind, o.GetNamespace(), o.GetName(), cappedRefs(named))
			}
			// A resource's handled version, unless the start's reckoning
			// has yet to read the stored ones: then it is held for it.
			if !m.row && !m.w.handledLive(m.kind, o.GetNamespace(), o.GetName(), o.GetResourceVersion()) {
				progress.Handled(m.kind, o.GetNamespace(), o.GetName(), o.GetResourceVersion())
			}
		}
	}
	if !m.row {
		return
	}
	if !initial && seq > 0 {
		m.w.seen(m.src, seq)
	}
}

// Create hands an object that appeared, or the cache's initial list of one,
// to each source whose predicates pass it.
func (m *watchMux) Create(ctx context.Context, e event.TypedCreateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
	var named []Key
	at, seq := m.at(e.Object, e.IsInInitialList, &named)
	if e.IsInInitialList && !initialListWakes(m.w.startMode()) {
		// A resumed start's work is its plan (D4): the list is dealt with
		// -- its first versions and its floor's bookkeeping -- and wakes
		// nothing.
		m.dealt(e.Object, true, false, seq, named)
		return
	}
	for i := range m.subs {
		s := &m.subs[i]
		if !passes(s.predicates, func(p predicate.Predicate) bool { return p.Create(e) }) {
			continue
		}
		name := s.name
		if e.IsInInitialList {
			name += StartSuffix
		}
		s.handler.Create(ctx, e, m.w.tagAt(q, name, at))
	}
	m.dealt(e.Object, e.IsInInitialList, false, seq, named)
}

// Update hands a changed object to each source whose predicates pass it.
func (m *watchMux) Update(ctx context.Context, e event.TypedUpdateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
	var named []Key
	at, seq := m.at(e.ObjectNew, false, &named)
	for i := range m.subs {
		s := &m.subs[i]
		if passes(s.predicates, func(p predicate.Predicate) bool { return p.Update(e) }) {
			s.handler.Update(ctx, e, m.w.tagAt(q, s.name, at))
		}
	}
	m.dealt(e.ObjectNew, false, false, seq, named)
}

// Delete hands an object that went to each source whose predicates pass it.
func (m *watchMux) Delete(ctx context.Context, e event.TypedDeleteEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
	var named []Key
	at, seq := m.at(e.Object, false, &named)
	for i := range m.subs {
		s := &m.subs[i]
		if passes(s.predicates, func(p predicate.Predicate) bool { return p.Delete(e) }) {
			s.handler.Delete(ctx, e, m.w.tagAt(q, s.name, at))
		}
	}
	m.dealt(e.Object, false, true, seq, named)
}

// Generic hands a generic event to each source whose predicates pass it.
func (m *watchMux) Generic(ctx context.Context, e event.TypedGenericEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
	for i := range m.subs {
		s := &m.subs[i]
		if passes(s.predicates, func(p predicate.Predicate) bool { return p.Generic(e) }) {
			s.handler.Generic(ctx, e, m.w.tag(q, s.name))
		}
	}
}

// passes is controller-runtime's rule for a watch's predicates: every one
// must pass the event.
func passes(predicates []predicate.Predicate, ok func(predicate.Predicate) bool) bool {
	for _, p := range predicates {
		if !ok(p) {
			return false
		}
	}
	return true
}
