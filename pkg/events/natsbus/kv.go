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

package natsbus

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/internal/evqueue"
)

// KV binds to a bucket. The binding is lazy and cached: the first call
// resolves the bucket, so a bus created before Ensure still works.
func (b *Bus) KV(name string) events.KV { return &kvHandle{bus: b, name: name} }

type kvHandle struct {
	bus  *Bus
	name string
}

// DefaultKVCallTimeout bounds one single-key key/value call. JetStream
// answers one in milliseconds, but a request sent as the connection drops
// can be lost, and nats.go puts its own default deadline on a call only
// when the caller's context carries none: a reconcile's carries five
// minutes, so on talos (2026-12-08, the roll to sha-7dad128) the manager's
// DownloadClient reconcile waited all five on one engine-record read after
// its connection dropped at start, holding the usenet engines' roll.
// Bounded, the call fails in seconds and its caller retries on the
// reconnected bus. Listing, Entries and Watch take as long as the bucket
// does, and are not bounded.
const DefaultKVCallTimeout = 10 * time.Second

// bounded is ctx with at most the bus's KV call timeout left, the
// earlier of the two deadlines.
func (k *kvHandle) bounded(ctx context.Context) (context.Context, context.CancelFunc) {
	d := k.bus.opts.kvCallTimeout
	if d <= 0 {
		d = DefaultKVCallTimeout
	}
	return context.WithTimeout(ctx, d)
}

var _ events.KV = (*kvHandle)(nil)

func (k *kvHandle) resolve(ctx context.Context) (jetstream.KeyValue, error) {
	k.bus.mu.Lock()
	if k.bus.closed {
		k.bus.mu.Unlock()
		return nil, events.ErrClosed
	}
	if kv, ok := k.bus.buckets[k.name]; ok {
		k.bus.mu.Unlock()
		return kv, nil
	}
	k.bus.mu.Unlock()

	kv, err := k.bus.js.KeyValue(ctx, k.name)
	if err != nil {
		if errors.Is(err, jetstream.ErrBucketNotFound) {
			return nil, fmt.Errorf("natsbus: bucket %q: %w", k.name, events.ErrBucketNotFound)
		}
		return nil, fmt.Errorf("natsbus: bind bucket %q: %w", k.name, err)
	}
	k.bus.mu.Lock()
	k.bus.buckets[k.name] = kv
	k.bus.mu.Unlock()
	return kv, nil
}

// kvError maps JetStream key/value failures onto the package sentinels.
//
// The order matters. JetStream reports both "key already exists" and "the
// revision you passed is stale" with wrong-last-sequence, so jetstream
// .ErrKeyExists matches a compare-and-swap conflict too. Only Create can
// legitimately mean "exists"; for every other operation the same code means
// the revision moved.
func kvError(op, bucket, key string, err error) error {
	switch {
	case errors.Is(err, jetstream.ErrKeyRevisionMismatch):
		return fmt.Errorf("natsbus: %s %s/%s: %w", op, bucket, key, events.ErrRevisionMismatch)
	case errors.Is(err, jetstream.ErrKeyExists) && op != "create":
		return fmt.Errorf("natsbus: %s %s/%s: %w", op, bucket, key, events.ErrRevisionMismatch)
	case errors.Is(err, jetstream.ErrKeyNotFound):
		return fmt.Errorf("natsbus: %s %s/%s: %w", op, bucket, key, events.ErrKeyNotFound)
	case errors.Is(err, jetstream.ErrKeyExists):
		return fmt.Errorf("natsbus: %s %s/%s: %w", op, bucket, key, events.ErrKeyExists)
	case errors.Is(err, jetstream.ErrBucketNotFound):
		return fmt.Errorf("natsbus: %s %s: %w", op, bucket, events.ErrBucketNotFound)
	default:
		return fmt.Errorf("natsbus: %s %s/%s: %w", op, bucket, key, err)
	}
}

func entryOf(bucket string, e jetstream.KeyValueEntry) events.Entry {
	op := events.KVPut
	switch e.Operation() {
	case jetstream.KeyValueDelete:
		op = events.KVDelete
	case jetstream.KeyValuePurge:
		op = events.KVPurge
	}
	return events.Entry{
		Bucket:    bucket,
		Key:       e.Key(),
		Value:     e.Value(),
		Revision:  e.Revision(),
		Created:   e.Created(),
		Delta:     e.Delta(),
		Operation: op,
	}
}

// Get returns the current revision of key.
func (k *kvHandle) Get(ctx context.Context, key string) (events.Entry, error) {
	ctx, cancel := k.bounded(ctx)
	defer cancel()
	kv, err := k.resolve(ctx)
	if err != nil {
		return events.Entry{}, err
	}
	e, err := kv.Get(ctx, key)
	if err != nil {
		return events.Entry{}, kvError("get", k.name, key, err)
	}
	return entryOf(k.name, e), nil
}

// Create writes key only if it is absent. WithTTL needs the bucket to have a
// non-zero LimitMarkerTTL, which events.Default sets on every bucket.
func (k *kvHandle) Create(ctx context.Context, key string, val []byte,
	opts ...events.KVOption,
) (uint64, error) {
	ctx, cancel := k.bounded(ctx)
	defer cancel()
	kv, err := k.resolve(ctx)
	if err != nil {
		return 0, err
	}
	o := events.ResolveKVOptions(opts)
	var copts []jetstream.KVCreateOpt
	if o.TTL > 0 {
		copts = append(copts, jetstream.KeyTTL(o.TTL))
	}
	rev, err := kv.Create(ctx, key, val, copts...)
	if err != nil {
		return 0, kvError("create", k.name, key, err)
	}
	return rev, nil
}

// Update writes key only if its current revision is rev.
func (k *kvHandle) Update(ctx context.Context, key string, val []byte,
	rev uint64,
) (uint64, error) {
	ctx, cancel := k.bounded(ctx)
	defer cancel()
	kv, err := k.resolve(ctx)
	if err != nil {
		return 0, err
	}
	next, err := kv.Update(ctx, key, val, rev)
	if err != nil {
		return 0, kvError("update", k.name, key, err)
	}
	return next, nil
}

// Put writes key unconditionally.
func (k *kvHandle) Put(ctx context.Context, key string, val []byte) (uint64, error) {
	ctx, cancel := k.bounded(ctx)
	defer cancel()
	kv, err := k.resolve(ctx)
	if err != nil {
		return 0, err
	}
	rev, err := kv.Put(ctx, key, val)
	if err != nil {
		return 0, kvError("put", k.name, key, err)
	}
	return rev, nil
}

// Delete places a delete marker on key.
func (k *kvHandle) Delete(ctx context.Context, key string) error {
	ctx, cancel := k.bounded(ctx)
	defer cancel()
	kv, err := k.resolve(ctx)
	if err != nil {
		return err
	}
	if err := kv.Delete(ctx, key); err != nil {
		if errors.Is(err, jetstream.ErrKeyNotFound) {
			return nil
		}
		return kvError("delete", k.name, key, err)
	}
	return nil
}

// DeleteRevision places a delete marker on key only if key's last revision is
// rev. JetStream enforces it with the expected-last-subject-sequence header,
// so a key rewritten, deleted or expired since rev fails the same way.
func (k *kvHandle) DeleteRevision(ctx context.Context, key string, rev uint64) error {
	if rev == 0 {
		// jetstream.LastRevision(0) means "no expectation": an
		// unconditional delete. No stored revision is 0.
		return fmt.Errorf("natsbus: delete %s/%s at revision 0: %w",
			k.name, key, events.ErrRevisionMismatch)
	}
	ctx, cancel := k.bounded(ctx)
	defer cancel()
	kv, err := k.resolve(ctx)
	if err != nil {
		return err
	}
	if err := kv.Delete(ctx, key, jetstream.LastRevision(rev)); err != nil {
		return kvError("delete", k.name, key, err)
	}
	return nil
}

// Watch streams the current value of every key matching pattern and then
// every subsequent change. The JetStream end-of-initial-values marker is
// swallowed, because events.Entry has no nil form. A pump drains nats.go's
// channel at once into an unbounded queue (evqueue) and a relay hands it on
// at the reader's pace, so a slow reader neither loses an update nor stalls
// the ordered consumer (loop spec 2026-10-06 §4.15). An Updates channel that
// closes while ctx is live means nats.go gave up resetting the consumer: the
// queue closes, the channel closes once drained, and the reader reopens.
func (k *kvHandle) Watch(ctx context.Context, pattern string, opts ...events.WatchOption) (<-chan events.Entry, error) {
	kv, err := k.resolve(ctx)
	if err != nil {
		return nil, err
	}
	var wopts []jetstream.WatchOpt
	o := events.ResolveWatchOptions(opts)
	switch {
	case o.UpdatesOnly:
		wopts = append(wopts, jetstream.UpdatesOnly())
	case o.FromRevision > 0:
		wopts = append(wopts, jetstream.ResumeFromRevision(o.FromRevision))
	}
	w, err := kv.Watch(ctx, pattern, wopts...)
	if err != nil {
		return nil, kvError("watch", k.name, pattern, err)
	}
	out := make(chan events.Entry)
	q := evqueue.New[events.Entry]()
	go func() {
		defer q.Close()
		defer func() { _ = w.Stop() }()
		for {
			select {
			case <-ctx.Done():
				return
			case e, ok := <-w.Updates():
				if !ok {
					return
				}
				if e == nil {
					// The watcher's own mark that the initial values are
					// delivered.
					if o.MarkSynced {
						q.Push(events.Entry{Bucket: k.name, Operation: events.KVSynced})
					}
					continue
				}
				q.Push(entryOf(k.name, e))
			}
		}
	}()
	go q.Relay(ctx, out)
	return out, nil
}

// Keys lists every live key, sorted (nats.go's Keys ignores deletes).
func (k *kvHandle) Keys(ctx context.Context) ([]string, error) {
	kv, err := k.resolve(ctx)
	if err != nil {
		return nil, err
	}
	keys, err := kv.Keys(ctx)
	if errors.Is(err, jetstream.ErrNoKeysFound) {
		return nil, nil
	}
	if err != nil {
		return nil, kvError("keys", k.name, ">", err)
	}
	return keys, nil
}

// Entries reads every live key's current entry through one watch, which it
// stops at JetStream's end-of-initial-values marker: one ordered consumer
// delivers the bucket, where Keys and a Get per key is a request per key.
func (k *kvHandle) Entries(ctx context.Context) ([]events.Entry, error) {
	kv, err := k.resolve(ctx)
	if err != nil {
		return nil, err
	}
	w, err := kv.WatchAll(ctx, jetstream.IgnoreDeletes())
	if err != nil {
		return nil, kvError("entries", k.name, ">", err)
	}
	defer func() { _ = w.Stop() }()
	var out []events.Entry
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("natsbus: entries %s: %w", k.name, ctx.Err())
		case e, ok := <-w.Updates():
			if !ok {
				return nil, fmt.Errorf("natsbus: entries %s: the watch closed before the bucket was read", k.name)
			}
			if e == nil {
				return out, nil
			}
			out = append(out, entryOf(k.name, e))
		}
	}
}

// Status reads the bucket's backing stream: its last sequence (the last
// revision) and creation time.
func (k *kvHandle) Status(ctx context.Context) (events.KVStatus, error) {
	kv, err := k.resolve(ctx)
	if err != nil {
		return events.KVStatus{}, err
	}
	st, err := kv.Status(ctx)
	if err != nil {
		if errors.Is(err, jetstream.ErrStreamNotFound) || errors.Is(err, jetstream.ErrBucketNotFound) {
			return events.KVStatus{}, fmt.Errorf("natsbus: status %s: %w", k.name, events.ErrBucketNotFound)
		}
		return events.KVStatus{}, fmt.Errorf("natsbus: status %s: %w", k.name, err)
	}
	bs, ok := st.(*jetstream.KeyValueBucketStatus)
	if !ok || bs.StreamInfo() == nil {
		return events.KVStatus{}, fmt.Errorf("natsbus: status %s: %T carries no stream info", k.name, st)
	}
	info := bs.StreamInfo()
	return events.KVStatus{Bucket: k.name, LastRevision: info.State.LastSeq, FirstRevision: info.State.FirstSeq, Created: info.Created}, nil
}
