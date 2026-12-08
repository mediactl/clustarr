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

package libfeed

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strconv"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// A feed source (the ADR-0025 batch, E1): a library kind's change feed as a
// controller source, in place of an informer and its cache of every
// object. A handler compared an object's old and new states; here it reads
// which projections of the object changed, from a hash the source keeps per
// object and projection -- and the old value itself for a projection that
// keeps it (a parent reference, a rollup key) -- so no old object is held.

// Projection is one comparison a handler makes between an object's
// last-seen state and its current one.
type Projection struct {
	Name string
	Of   func(client.Object) string
	// Read, when set, is Of with a context, for a projection that reads
	// other state (a map that asks the store): the source evaluates it with
	// its own context, and the seed after its snapshot closes, never while
	// the snapshot's connection is held, against the state then current; a
	// later change diffs against that. Of must still answer the same, for a
	// caller with no context.
	Read func(context.Context, client.Object) string
	// Keep stores the value itself, which an event's Previous carries
	// when it changes and at a delete; otherwise only its hash is kept.
	Keep bool
}

// Value is the projection's value of obj.
func (p Projection) Value(ctx context.Context, obj client.Object) string {
	if p.Read != nil {
		return p.Read(ctx, obj)
	}
	return p.Of(obj)
}

// Event is one change of an object as the source saw it.
type Event struct {
	// Type is Added at the object's first sight, Modified after, Deleted at
	// its delete. A source that follows from the head has seen every row
	// that existed at its start (seed), so its first sight of a row is the
	// row's creation; a source resumed from a recorded position has seen
	// none, and a row it first meets is Added whatever its entry.
	Type watch.EventType
	Key  types.NamespacedName
	// Object is the object as it stands (as it was, at a delete); nil for a
	// delete a catch-up found by its consumer's anti-join, whose row is gone.
	Object client.Object
	// Seq is the change's sequence number.
	Seq int64
	// Changed names each projection whose value moved: every one at a
	// first sight and at a delete.
	Changed map[string]bool
	// Previous is each kept projection's value before this change, when it
	// changed, and at a delete.
	Previous map[string]string
}

// SourceOptions configure a feed source.
type SourceOptions[R comparable] struct {
	Store  *library.Store
	Schema *library.Schema
	// New is a new typed object of the kind.
	New func() client.Object
	// Consumer names the source in its counts and logs.
	Consumer    string
	Projections []Projection
	// Handle turns an event into requests.
	Handle func(ctx context.Context, e Event, q workqueue.TypedRateLimitingInterface[R])
	// From is the consumer's recorded position and whether it has one; the
	// source starts at the head when it has none (A1-1). nil starts at the
	// head. A source that starts at the head first seeds what it compares
	// from the rows that exist (seed), waking nothing; one that resumes from
	// a position seeds nothing, and every row it first meets is new to it.
	From func(ctx context.Context) (int64, bool, error)
	// Gone is the consumer's own keys with no row: the deletes a catch-up
	// past the trim finds (A1-2). nil finds none.
	Gone func(ctx context.Context) ([]types.NamespacedName, error)
	// Poll is the feed's fallback read; zero is the store's default.
	Poll time.Duration

	// afterSeedRow, in a test, runs after each row the seed reads.
	afterSeedRow func()
}

// seedSlots bounds the seeds running at once in a process, so a start never
// takes more than a few of the store's connections for its snapshots.
var seedSlots = make(chan struct{}, 2)

// memo is what the source keeps of one object: a hash per projection, and
// the kept projections' values.
//
// kept holds one string per Keep projection, in the order those projections
// appear in Projections (a slot, not a map: a map of two entries cost more
// than the values did, per row). Of a row's kept values the ones that are
// equal share one string (see memoOf).
type memo struct {
	hashes []uint64
	kept   []string
}

type feedSource[R comparable] struct {
	o      SourceOptions[R]
	mu     sync.Mutex
	seen   map[types.NamespacedName]*memo
	cursor int64
	// slot is each projection's place in a memo's kept, -1 for one that
	// keeps no value; keeps is how many have one.
	slot  []int
	keeps int
}

// Source is a feed source of o's kind.
func Source[R comparable](o SourceOptions[R]) source.TypedSource[R] {
	s := &feedSource[R]{o: o, seen: map[types.NamespacedName]*memo{}, slot: make([]int, len(o.Projections))}
	for i, p := range o.Projections {
		s.slot[i] = -1
		if p.Keep {
			s.slot[i] = s.keeps
			s.keeps++
		}
	}
	return s
}

// keptOf is the kept value of projection i in m: "" when m has none.
func (m *memo) keptOf(slot int) string {
	if slot < 0 || slot >= len(m.kept) {
		return ""
	}
	return m.kept[slot]
}

// keep stores v in slot, sharing the string of an earlier slot of the row
// that holds the same bytes (the items' keys and a map's keys are built by
// the same function and are mostly equal).
func (m *memo) keep(slot int, v string) {
	if v != "" {
		for _, e := range m.kept[:slot] {
			if e == v {
				v = e
				break
			}
		}
	}
	m.kept[slot] = v
}

func (s *feedSource[R]) String() string {
	return "library feed " + s.o.Schema.GVK.Kind + " (" + s.o.Consumer + ")"
}

// Start implements source.TypedSource: the source follows the feed until
// ctx ends.
func (s *feedSource[R]) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[R]) error {
	from, err := s.start(ctx)
	if err != nil {
		return err
	}
	s.cursor = from
	f := &Follower{
		Store: s.o.Store, Schema: s.o.Schema, Consumer: s.o.Consumer, Poll: s.o.Poll,
		Handle: func(ctx context.Context, changes []library.Change, next int64) error {
			// The byte cache drops what changed and the index holds it
			// before a pass is woken by it (H1).
			s.o.Store.Barrier(ctx, s.o.Schema, changes, next)
			for _, c := range changes {
				if err := s.deliver(ctx, c, q); err != nil {
					return err
				}
			}
			s.cursor = next
			s.gauge()
			return nil
		},
		Expired: func(ctx context.Context) (int64, error) { return s.catchUp(ctx, q) },
	}
	go f.Run(ctx, from)
	return nil
}

// start is where the source begins: the consumer's recorded position, else
// the head after a seed. A seed reads every row that exists whole (a mask of
// the projected paths was measured and is slower: the database builds each
// masked object, 1.9 s against 0.7 s for 35k MediaFiles of 4 KB), in one
// snapshot, keeping each one's projections without waking anything, and the
// feed is followed from the snapshot's own sequence number: a write that
// committed after the snapshot is in the feed past it, one before is in the
// seed, so the first change to a row after the start is a diff against its
// seeded values and none is lost between the two.
func (s *feedSource[R]) start(ctx context.Context) (int64, error) {
	if s.o.From != nil {
		pos, ok, err := s.o.From(ctx)
		if err != nil {
			return 0, fmt.Errorf("libfeed: %s's position: %w", s.o.Consumer, err)
		}
		if ok {
			return pos, nil
		}
	}
	return s.seed(ctx)
}

// seed keeps the projections of every row of the kind and answers the
// sequence number its snapshot was taken at.
func (s *feedSource[R]) seed(ctx context.Context) (int64, error) {
	select {
	case seedSlots <- struct{}{}:
		defer func() { <-seedSlots }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	rc := library.NewReadClient(nil, s.o.Store, false)
	meta, err := rc.ListBytes(ctx, s.o.Schema, library.RowQuery{}, func(raw library.Raw) error {
		obj := s.o.New()
		if err := json.Unmarshal(raw.Body, obj); err != nil {
			return fmt.Errorf("decode %s %s/%s: %w", s.o.Schema.GVK.Kind, raw.Namespace, raw.Name, err)
		}
		s.mu.Lock()
		s.seen[types.NamespacedName{Namespace: raw.Namespace, Name: raw.Name}] = s.memoOf(ctx, obj, true)
		s.mu.Unlock()
		if s.o.afterSeedRow != nil {
			s.o.afterSeedRow()
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("libfeed: seed %s's %s: %w", s.o.Consumer, s.o.Schema.GVK.Kind, err)
	}
	if err := s.seedReads(ctx); err != nil {
		return 0, fmt.Errorf("libfeed: seed %s's %s: %w", s.o.Consumer, s.o.Schema.GVK.Kind, err)
	}
	s.gauge()
	return meta.Version, nil
}

// seedReads fills the projections that read other state, for the rows the
// snapshot kept, in pages with no connection held between them: the rows
// as they stand now. A row written since the snapshot is in the feed past
// the snapshot's number and diffs against these values; one that went has
// no entry kept here and its delete is delivered from the feed.
func (s *feedSource[R]) seedReads(ctx context.Context) error {
	var reads []int
	for i, p := range s.o.Projections {
		if p.Read != nil {
			reads = append(reads, i)
		}
	}
	if len(reads) == 0 {
		return nil
	}
	since := int64(0)
	for {
		page, err := s.o.Store.RowsSince(ctx, s.o.Schema, since, catchUpPage)
		if err != nil {
			return err
		}
		for _, raw := range page {
			since = raw.Version
			key := types.NamespacedName{Namespace: raw.Namespace, Name: raw.Name}
			s.mu.Lock()
			m := s.seen[key]
			s.mu.Unlock()
			if m == nil {
				continue // made since the snapshot: the feed delivers it as new
			}
			obj := s.o.New()
			if err := json.Unmarshal(raw.Body, obj); err != nil {
				return fmt.Errorf("decode %s %s: %w", s.o.Schema.GVK.Kind, key, err)
			}
			hashes := make([]uint64, len(reads))
			kept := make([]string, len(reads))
			for j, i := range reads {
				kept[j] = s.o.Projections[i].Read(ctx, obj)
				hashes[j] = hash(kept[j])
			}
			s.mu.Lock()
			for j, i := range reads {
				m.hashes[i] = hashes[j]
				if sl := s.slot[i]; sl >= 0 {
					m.keep(sl, kept[j])
				}
			}
			s.mu.Unlock()
		}
		if len(page) < catchUpPage {
			return nil
		}
	}
}

// memoOf is what the source keeps of obj. In the seed's snapshot a projection that reads other state is left for seedReads.
func (s *feedSource[R]) memoOf(ctx context.Context, obj client.Object, snapshot bool) *memo {
	m := &memo{hashes: make([]uint64, len(s.o.Projections))}
	if s.keeps > 0 {
		m.kept = make([]string, s.keeps)
	}
	for i, p := range s.o.Projections {
		var v string
		switch {
		case p.Read == nil:
			v = p.Of(obj)
		case snapshot:
			continue
		default:
			v = p.Read(ctx, obj)
		}
		m.hashes[i] = hash(v)
		if sl := s.slot[i]; sl >= 0 {
			m.keep(sl, v)
		}
	}
	return m
}

// deliver hands one change to the handler as an event.
func (s *feedSource[R]) deliver(ctx context.Context, c library.Change, q workqueue.TypedRateLimitingInterface[R]) error {
	key := types.NamespacedName{Namespace: c.Namespace, Name: c.Name}
	var obj client.Object
	if len(c.Body) > 0 {
		obj = s.o.New()
		if err := json.Unmarshal(c.Body, obj); err != nil {
			return fmt.Errorf("libfeed: decode %s %s: %w", s.o.Schema.GVK.Kind, key, err)
		}
		obj.SetResourceVersion(strconv.FormatInt(c.Version, 10))
	}
	if c.Op == 'D' {
		s.deleted(ctx, key, obj, c.Version, q)
		return nil
	}
	if obj == nil {
		return nil // the row went within the window: its delete comes next
	}
	if c.Op == 'A' {
		// A row made: whatever is kept of one by this name is of a row that
		// went (deleted and made again within one window, or a delete a
		// trimmed gap hid), so this is its first sight.
		s.mu.Lock()
		delete(s.seen, key)
		s.mu.Unlock()
	}
	s.changed(ctx, key, obj, c.Version, q)
	return nil
}

// changed delivers an object written: Added at first sight, every
// projection changed; Modified after, the projections whose values moved. A
// row the seed read is not at first sight.
func (s *feedSource[R]) changed(ctx context.Context, key types.NamespacedName, obj client.Object, seq int64, q workqueue.TypedRateLimitingInterface[R]) {
	e := Event{Type: watch.Modified, Key: key, Object: obj, Seq: seq, Changed: map[string]bool{}}
	next := s.memoOf(ctx, obj, false)
	s.mu.Lock()
	old := s.seen[key]
	for i, p := range s.o.Projections {
		if old == nil || old.hashes[i] != next.hashes[i] {
			e.Changed[p.Name] = true
			if old != nil && p.Keep {
				if e.Previous == nil {
					e.Previous = map[string]string{}
				}
				e.Previous[p.Name] = old.keptOf(s.slot[i])
			}
		}
	}
	if old == nil {
		e.Type = watch.Added
	}
	s.seen[key] = next
	s.mu.Unlock()
	s.o.Handle(ctx, e, q)
}

// deleted delivers a delete with the kept values it had.
func (s *feedSource[R]) deleted(ctx context.Context, key types.NamespacedName, obj client.Object, seq int64, q workqueue.TypedRateLimitingInterface[R]) {
	e := Event{Type: watch.Deleted, Key: key, Object: obj, Seq: seq, Changed: map[string]bool{}}
	s.mu.Lock()
	old := s.seen[key]
	delete(s.seen, key)
	s.mu.Unlock()
	for i, p := range s.o.Projections {
		e.Changed[p.Name] = true
		if !p.Keep {
			continue
		}
		if e.Previous == nil {
			e.Previous = map[string]string{}
		}
		switch {
		case old != nil:
			e.Previous[p.Name] = old.keptOf(s.slot[i])
		case obj != nil:
			e.Previous[p.Name] = p.Value(ctx, obj)
		}
	}
	s.o.Handle(ctx, e, q)
}

// catchUpPage is how many rows one read of a catch-up takes.
const catchUpPage = 1000

// catchUp is the follow behind the feed's trim (A1-2): every row written
// past the cursor, by version, delivered as changed, and the consumer's
// keys with no row delivered as deleted; it answers the head to follow on
// from.
func (s *feedSource[R]) catchUp(ctx context.Context, q workqueue.TypedRateLimitingInterface[R]) (int64, error) {
	head, err := s.o.Store.Head(ctx, s.o.Schema)
	if err != nil {
		return 0, err
	}
	since, rows := s.cursor, 0
	for {
		page, err := s.o.Store.RowsSince(ctx, s.o.Schema, since, catchUpPage)
		if err != nil {
			return 0, err
		}
		window := make([]library.Change, len(page))
		for i, raw := range page {
			window[i] = library.Change{Raw: raw, Op: 'M'}
		}
		s.o.Store.Barrier(ctx, s.o.Schema, window, head)
		for _, raw := range page {
			obj := s.o.New()
			if err := json.Unmarshal(raw.Body, obj); err != nil {
				return 0, fmt.Errorf("libfeed: decode %s %s/%s: %w", s.o.Schema.GVK.Kind, raw.Namespace, raw.Name, err)
			}
			obj.SetResourceVersion(strconv.FormatInt(raw.Version, 10))
			s.changed(ctx, types.NamespacedName{Namespace: raw.Namespace, Name: raw.Name}, obj, raw.Version, q)
			since = raw.Version
			rows++
		}
		if len(page) < catchUpPage {
			break
		}
	}
	gone := 0
	if s.o.Gone != nil {
		keys, err := s.o.Gone(ctx)
		if err != nil {
			return 0, err
		}
		deletes := make([]library.Change, len(keys))
		for i, key := range keys {
			deletes[i] = library.Change{Raw: library.Raw{Namespace: key.Namespace, Name: key.Name, Version: head}, Op: 'D'}
		}
		s.o.Store.Barrier(ctx, s.o.Schema, deletes, head)
		for _, key := range keys {
			s.deleted(ctx, key, nil, head, q)
		}
		gone = len(keys)
	}
	logging.FromContext(ctx).Info("libfeed: caught up past the feed's trim by version", "kind", s.o.Schema.GVK.Kind, "consumer", s.o.Consumer,
		"rows", rows, "gone", gone)
	s.cursor = max(head, since)
	s.gauge()
	return s.cursor, nil
}

// gauge reports what the source holds (clustarr_library_projection_bytes).
func (s *feedSource[R]) gauge() {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, m := range s.seen {
		n += 8 * len(m.hashes)
		for _, v := range m.kept {
			n += len(v)
		}
	}
	metrics.LibraryProjectionBytes.WithLabelValues(s.o.Schema.GVK.Kind, s.o.Consumer).Set(float64(n))
}

func hash(v string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(v))
	return h.Sum64()
}
