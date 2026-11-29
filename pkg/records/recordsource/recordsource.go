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

// Package recordsource wakes the remediation loop from a records bucket
// (loop spec 2026-10-06 §4.9): a controller source, so leader-only, that
// watches one bucket from its current end, enqueues the file a worker's
// record names and skips the loop's own writes. It writes nothing and decides
// nothing; every pass reads its records itself, and a dropped wake costs
// latency, never correctness. It links controller-runtime, so only the
// manager uses it; workers write through pkg/records.
package recordsource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/records"
)

// Timers; the tests shorten them.
var (
	// openDeadline bounds Start's first open, retried with backoff.
	openDeadline = 60 * time.Second
	// reopenInitial and reopenMax bound the reopen backoff, doubling.
	reopenInitial = time.Second
	reopenMax     = 30 * time.Second
	// recreateCheck is how often an open watch checks that its bucket is
	// still the one it opened: nats.go's ordered consumer can outlive a
	// stream deleted and created again without closing (defect D8).
	recreateCheck = 30 * time.Second
)

// Bus is what a source needs of the bus. Every events.Bus is one.
type Bus interface {
	KV(bucket string) events.KV
}

// Decoder reads which file a record names, and its state.
type Decoder func(value []byte) (file schema.Ref, state string, ok bool)

// HeaderDecoder reads schema.RecordHeader's mediaFile and state: every
// records bucket but clustarr-segments, whose v2 records name their file
// under another key (F3.4 passes its own Decoder).
func HeaderDecoder(value []byte) (schema.Ref, string, bool) {
	var h struct {
		MediaFile schema.Ref `json:"mediaFile"`
		State     string     `json:"state"`
	}
	if err := json.Unmarshal(value, &h); err != nil || h.MediaFile.Name == "" {
		return schema.Ref{}, "", false
	}
	return h.MediaFile, h.State, true
}

// ItemDecoder reads which item an item-keyed record names (ADR-0019 §4.3:
// RecordHeader.item), and its state.
type ItemDecoder func(value []byte) (item schema.ItemRef, state string, ok bool)

// ItemHeaderDecoder reads schema.RecordHeader's item and state, and nothing
// else: every ADR-0019 agent-written bucket. A record with no item is not
// ok.
var ItemHeaderDecoder ItemDecoder = func(value []byte) (schema.ItemRef, string, bool) {
	var h struct {
		Item  *schema.ItemRef `json:"item"`
		State string          `json:"state"`
	}
	if err := json.Unmarshal(value, &h); err != nil || h.Item == nil || h.Item.Name == "" {
		return schema.ItemRef{}, "", false
	}
	return *h.Item, h.State, true
}

// Stamp reads when the request a record answers was made; false when the
// record carries no such stamp.
type Stamp func(value []byte) (time.Time, bool)

// HeaderStamp reads schema.RecordHeader's requestedAt: the moment the loop
// wrote the request every header bucket's record answers.
func HeaderStamp(value []byte) (time.Time, bool) {
	var h struct {
		RequestedAt time.Time `json:"requestedAt"`
	}
	if err := json.Unmarshal(value, &h); err != nil || h.RequestedAt.IsZero() {
		return time.Time{}, false
	}
	return h.RequestedAt, true
}

// Option configures a Source.
type Option[K comparable] func(*Source[K])

// WithStamp replaces HeaderStamp: a bucket whose records name their request
// another way (clustarr-segments).
func WithStamp[K comparable](s Stamp) Option[K] { return func(src *Source[K]) { src.stamp = s } }

// WithDecoder replaces HeaderDecoder.
func WithDecoder[K comparable](d Decoder) Option[K] { return func(s *Source[K]) { s.decode = d } }

// WithItemDecoder replaces ItemHeaderDecoder on a NewItems source.
func WithItemDecoder[K comparable](d ItemDecoder) Option[K] {
	return func(s *Source[K]) { s.decodeItem = d }
}

// OnRecreated is called when the bucket was deleted and created again under
// the source; enqueue adds at low priority. The loop enqueues, from its cache,
// every file whose status shows an outstanding request of this remediation.
func OnRecreated[K comparable](f func(ctx context.Context, enqueue func(K))) Option[K] {
	return func(s *Source[K]) { s.recreated = f }
}

// Source is one bucket's waker.
type Source[K comparable] struct {
	bus       Bus
	bucket    string
	toKey     func(schema.Ref) (K, bool)
	decode    Decoder
	stamp     Stamp
	recreated func(ctx context.Context, enqueue func(K))
	// toKeys and decodeItem replace toKey and decode on a NewItems source.
	toKeys     func(item schema.ItemRef, value []byte) []K
	decodeItem ItemDecoder

	// lastRev and created belong to the run goroutine once Start returns.
	lastRev uint64
	created time.Time
	// behindThrough, when set, is the revision the bucket ended at when the
	// first watch opened behind it: the entries up to it were written
	// while no waker watched (Resumer).
	behindThrough uint64
}

// Sequenced is a queue that takes, with each add, the revision of the
// bucket entry the add answers (ADR-0025, part 3): the remediation loop's
// queue, which keeps a floor per bucket -- the revision up to which every
// entry's wakes have been passed -- so that a manager that starts can
// replay the bucket from there. A waker started with one hands every entry
// to it: At before the entry's adds, Dealt once it has dealt with the
// entry, added anything or not. created names the bucket's incarnation.
type Sequenced[K comparable] interface {
	At(bucket, created string, revision uint64) workqueue.TypedRateLimitingInterface[K]
	Dealt(bucket, created string, revision uint64)
}

// Resumer is a Sequenced queue that says where a waker's first watch of a
// bucket opens. Without one a waker opens at the bucket's end, and what was
// written while no waker watched is never delivered: the pass each key gets
// at a manager's start reads it. A queue that keeps the bucket's floor can
// have the watch opened from it instead.
type Resumer[K comparable] interface {
	Sequenced[K]
	// Resume is asked once, before the first watch of bucket's incarnation
	// created, which holds revisions first to last. It answers the
	// revision to open at, 0 for the bucket's end. With one, the entries
	// from there up to last are what was written while no waker watched:
	// each is handed to Behind in place of At, and Start returns only
	// once the bucket says they have all been delivered, so the queue's
	// owner has them before any worker runs.
	Resume(bucket, created string, first, last uint64) (from uint64)
	// Behind is At for an entry written while no waker watched.
	Behind(bucket, created string, revision uint64) workqueue.TypedRateLimitingInterface[K]
	// CaughtUp is told how many entries the catch-up delivered and how
	// long it took; complete is false when it ended on behindDeadline.
	CaughtUp(bucket string, entries int, took time.Duration, complete bool)
}

// Stamped is a Sequenced queue that also takes, with an entry delivered
// live, when the request the entry answers was made (the record's own
// stamp, Stamp): the remediation loop's, whose start tells a worker's
// answer to a request made before it from one its own passes asked for.
// Requested is called on the queue At returned.
type Stamped[K comparable] interface {
	Requested(at time.Time) workqueue.TypedRateLimitingInterface[K]
}

// behindDeadline bounds how long Start waits for the entries written while
// no waker watched.
const behindDeadline = 30 * time.Second

// Bucket is the bucket the waker watches.
func (s *Source[K]) Bucket() string { return s.bucket }

// New is bucket's waker: toKey maps a record's file to the loop's key, false
// to skip it.
func New[K comparable](bus Bus, bucket string, toKey func(schema.Ref) (K, bool), opts ...Option[K]) *Source[K] {
	s := &Source[K]{bus: bus, bucket: bucket, toKey: toKey, decode: HeaderDecoder, stamp: HeaderStamp}
	for _, o := range opts {
		o(s)
	}
	return s
}

// NewItems is the waker of an item-keyed bucket (ADR-0019 §8.1, S25 and
// S27-S29): the same watch, reopen and recreate handling as New, but each
// worker write is decoded with ItemHeaderDecoder (or WithItemDecoder) and
// enqueues every key toKeys returns for its item: a search record of an
// Episode wakes the Episode and its Series. A record with no item enqueues
// nothing.
func NewItems[K comparable](bus Bus, bucket string, toKeys func(item schema.ItemRef, value []byte) []K, opts ...Option[K]) *Source[K] {
	s := &Source[K]{bus: bus, bucket: bucket, toKeys: toKeys, decodeItem: ItemHeaderDecoder, stamp: HeaderStamp}
	for _, o := range opts {
		o(s)
	}
	return s
}

func (s *Source[K]) String() string { return "records source " + s.bucket }

type watch struct {
	ch     <-chan events.Entry
	cancel context.CancelFunc
	// replayThrough marks a recreated bucket's replay: entries at or below
	// it are enqueued at low priority.
	replayThrough uint64
}

// Start opens the watch from the bucket's end, synchronously, retrying with
// backoff for up to openDeadline: controller-runtime starts workers only once
// every source started and every cache synced, so a record written before
// this open is read by the pass the informer's initial list enqueues, and one
// written after is delivered (§4.9). A goroutine forwards until ctx ends.
func (s *Source[K]) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[K]) error {
	kv := s.bus.KV(s.bucket)
	deadline := time.Now().Add(openDeadline)
	wait := reopenInitial
	for {
		w, _, err := s.open(ctx, kv, true, q)
		if err == nil {
			s.catchUp(ctx, w, q)
			go s.run(ctx, kv, w, q)
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().Add(wait).After(deadline) {
			return fmt.Errorf("recordsource: watch %s: %w", s.bucket, err)
		}
		logging.FromContext(ctx).Warn("recordsource: could not open the records watch; retrying", "bucket", s.bucket, "err", err, "in", wait)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = min(wait*2, reopenMax)
	}
}

// open reads the bucket's status, then watches: from its end on the first
// open, from lastRev+1 on a reopen, and from the start of a bucket that was
// recreated (its creation time changed, or its last revision fell below
// lastRev), which it reports.
func (s *Source[K]) open(ctx context.Context, kv events.KV, first bool, q workqueue.TypedRateLimitingInterface[K]) (watch, bool, error) {
	st, err := kv.Status(ctx)
	if err != nil {
		return watch{}, false, err
	}
	var opts []events.WatchOption
	var w watch
	recreated := false
	switch {
	case first:
		s.created = st.Created
		from := uint64(0)
		if rq, ok := q.(Resumer[K]); ok {
			from = rq.Resume(s.bucket, st.Created.UTC().Format(time.RFC3339Nano), st.FirstRevision, st.LastRevision)
		}
		if from == 0 || from > st.LastRevision {
			s.lastRev = max(s.lastRev, st.LastRevision)
			opts = append(opts, events.WatchUpdatesOnly())
			break
		}
		// From the queue's floor: the entries up to the bucket's end are
		// what was written while no waker watched (catchUp).
		s.behindThrough = st.LastRevision
		opts = append(opts, events.WatchFromRevision(from), events.WatchMarkSynced())
	case !st.Created.Equal(s.created) || st.LastRevision < s.lastRev:
		recreated = true
		s.created, s.lastRev, w.replayThrough = st.Created, 0, st.LastRevision
	default:
		opts = append(opts, events.WatchFromRevision(s.lastRev+1))
	}
	wctx, cancel := context.WithCancel(ctx)
	ch, err := kv.Watch(wctx, ">", opts...)
	if err != nil {
		cancel()
		return watch{}, false, err
	}
	w.ch, w.cancel = ch, cancel
	return w, recreated, nil
}

// catchUp deals with the entries written while no waker watched, when the
// first watch opened behind the bucket's end: it returns once the watch
// has marked that everything the bucket held is delivered (not at a
// revision: the bucket's last may be of an entry that has since expired),
// or after behindDeadline, and run takes the watch from there.
func (s *Source[K]) catchUp(ctx context.Context, w watch, q workqueue.TypedRateLimitingInterface[K]) {
	if s.behindThrough == 0 {
		return
	}
	began, entries, complete := time.Now(), 0, false
	defer func() {
		if rq, ok := q.(Resumer[K]); ok {
			rq.CaughtUp(s.bucket, entries, time.Since(began), complete)
		}
	}()
	deadline := time.NewTimer(behindDeadline)
	defer deadline.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			logging.FromContext(ctx).Warn("recordsource: the entries written while no waker watched were not all delivered in time; the watch goes on", "bucket", s.bucket, "at", s.lastRev, "through", s.behindThrough)
			return
		case e, ok := <-w.ch:
			if !ok {
				return
			}
			if e.Operation == events.KVSynced {
				complete = true
				return
			}
			entries++
			s.handle(e, w.replayThrough, q)
		}
	}
}

func (s *Source[K]) run(ctx context.Context, kv events.KV, w watch, q workqueue.TypedRateLimitingInterface[K]) {
	log := logging.FromContext(ctx).With("bucket", s.bucket)
	tick := time.NewTicker(recreateCheck)
	defer tick.Stop()
	defer func() { w.cancel() }()
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-w.ch:
			if ok {
				s.handle(e, w.replayThrough, q)
				continue
			}
		case <-tick.C:
			st, err := kv.Status(ctx)
			if err != nil && !errors.Is(err, events.ErrBucketNotFound) {
				continue
			}
			if err == nil && st.Created.Equal(s.created) && st.LastRevision >= s.lastRev {
				continue
			}
		}
		w.cancel()
		next, ok := s.reopen(ctx, kv, q, log)
		if !ok {
			return
		}
		w = next
	}
}

// reopen opens the watch again after a backoff of reopenInitial doubling to
// reopenMax, until ctx ends.
func (s *Source[K]) reopen(ctx context.Context, kv events.KV, q workqueue.TypedRateLimitingInterface[K], log interface {
	Warn(msg string, args ...any)
},
) (watch, bool) {
	wait := reopenInitial
	for {
		select {
		case <-ctx.Done():
			return watch{}, false
		case <-time.After(wait):
		}
		w, recreated, err := s.open(ctx, kv, false, q)
		if err != nil {
			wait = min(wait*2, reopenMax)
			log.Warn("recordsource: could not reopen the records watch; retrying", "err", err, "in", wait)
			continue
		}
		if recreated {
			log.Warn("recordsource: the records bucket was recreated; replaying it and waking every outstanding request")
			if s.recreated != nil {
				s.recreated(ctx, func(k K) { addLow(q, k) })
			}
		}
		return w, true
	}
}

// handle enqueues the file of a worker's write; the loop's own writes
// (requested, withdrawn), deletes, purges and undecodable values only move
// lastRev.
func (s *Source[K]) handle(e events.Entry, replayThrough uint64, q workqueue.TypedRateLimitingInterface[K]) {
	if e.Operation == events.KVSynced {
		return // the catch-up's mark, read late: no entry of the bucket
	}
	s.lastRev = max(s.lastRev, e.Revision)
	if sq, ok := q.(Sequenced[K]); ok {
		// Every entry, whatever becomes of it: the queue's owner keeps the
		// bucket's floor, which may pass a revision only once this waker
		// has dealt with it.
		created := s.created.UTC().Format(time.RFC3339Nano)
		if rq, ok := q.(Resumer[K]); ok && e.Revision <= s.behindThrough {
			// Written while no waker watched.
			q = rq.Behind(s.bucket, created, e.Revision)
		} else {
			q = sq.At(s.bucket, created, e.Revision)
			// Delivered live: with the stamp of the request it answers.
			if st, ok := q.(Stamped[K]); ok && s.stamp != nil && e.Operation == events.KVPut {
				if at, ok := s.stamp(e.Value); ok {
					q = st.Requested(at)
				}
			}
		}
		defer sq.Dealt(s.bucket, created, e.Revision)
	}
	if e.Operation != events.KVPut {
		return
	}
	if s.toKeys != nil {
		item, state, ok := s.decodeItem(e.Value)
		if !ok || state == records.StateRequested || state == records.StateWithdrawn {
			return
		}
		for _, k := range s.toKeys(item, e.Value) {
			s.enqueue(q, k, e.Revision <= replayThrough)
		}
		return
	}
	ref, state, ok := s.decode(e.Value)
	if !ok || state == records.StateRequested || state == records.StateWithdrawn {
		return
	}
	k, ok := s.toKey(ref)
	if !ok {
		return
	}
	s.enqueue(q, k, e.Revision <= replayThrough)
}

// enqueue adds k, at low priority while a recreated bucket replays.
func (s *Source[K]) enqueue(q workqueue.TypedRateLimitingInterface[K], k K, replay bool) {
	if replay {
		addLow(q, k)
		return
	}
	q.Add(k)
}

// addLow enqueues k at controller-runtime's LowPriority when the queue is a
// priority queue (the default since v0.23), else plainly.
func addLow[K comparable](q workqueue.TypedRateLimitingInterface[K], k K) {
	if pq, ok := q.(priorityqueue.PriorityQueue[K]); ok {
		low := handler.LowPriority
		pq.AddWithOpts(priorityqueue.AddOpts{Priority: &low}, k)
		return
	}
	q.Add(k)
}
