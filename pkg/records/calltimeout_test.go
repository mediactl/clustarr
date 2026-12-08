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

package records_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/records"
)

// lostKV is a bucket whose single-key calls, while lost, are never
// answered: a request sent as the connection dropped, which nats.go then
// waits on until its context ends. Each waits for its context, as the
// JetStream client does.
type lostKV struct {
	events.KV
	gets, writes atomic.Bool
}

func (k *lostKV) Get(ctx context.Context, key string) (events.Entry, error) {
	if k.gets.Load() {
		<-ctx.Done()
		return events.Entry{}, ctx.Err()
	}
	return k.KV.Get(ctx, key)
}

func (k *lostKV) Create(ctx context.Context, key string, val []byte, opts ...events.KVOption) (uint64, error) {
	if k.writes.Load() {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	return k.KV.Create(ctx, key, val, opts...)
}

func (k *lostKV) Update(ctx context.Context, key string, val []byte, rev uint64) (uint64, error) {
	if k.writes.Load() {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	return k.KV.Update(ctx, key, val, rev)
}

// A record read or write the bus never answers fails within the spec's
// call timeout, under a caller whose own deadline is a reconcile's five
// minutes (talos, 2026-12-08: a DownloadClient's engine-record read waited
// all five after the manager's NATS connection dropped at start, holding
// the usenet engines' roll), and the caller's context is left to read
// again once the bus answers.
func TestARecordCallTheBusNeverAnswersFailsWithinItsBound(t *testing.T) {
	bus := newBus(t)
	kv := &lostKV{KV: bus.KV(bucket)}
	var counted []string
	sp := spec()
	sp.CallTimeout = 50 * time.Millisecond
	sp.Errors = func(op string) { counted = append(counted, op) }
	r := records.NewReader(kv, sp)
	w := records.NewWriter(kv, sp, "w", "v1")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()

	kv.gets.Store(true)
	start := time.Now()
	_, _, _, err := r.Get(ctx, key)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 5*time.Second, "bounded by the call timeout, not the caller's deadline")

	start = time.Now()
	_, err = w.Write(ctx, key, at(1, records.StateRequested))
	require.ErrorIs(t, err, context.DeadlineExceeded, "a write's read is bounded too")
	require.Less(t, time.Since(start), 5*time.Second)

	kv.gets.Store(false)
	kv.writes.Store(true)
	start = time.Now()
	_, err = w.Write(ctx, key, at(1, records.StateRequested))
	require.ErrorIs(t, err, context.DeadlineExceeded, "and its create")
	require.Less(t, time.Since(start), 5*time.Second)

	seed(t, bus, at(1, records.StateRequested))
	start = time.Now()
	_, err = w.Write(ctx, key, at(2, records.StateRequested))
	require.ErrorIs(t, err, context.DeadlineExceeded, "and its compare-and-swap over a stored record")
	require.Less(t, time.Since(start), 5*time.Second)
	require.Equal(t, []string{"get", "get", "answer", "answer"}, counted, "each counted as its operation's error")

	kv.writes.Store(false)
	require.NoError(t, ctx.Err(), "the caller's context is its own")
	v, err := w.Write(ctx, key, at(3, records.StateRequested))
	require.NoError(t, err)
	require.Equal(t, records.Wrote, v)
	got, _, ok, err := r.Get(ctx, key)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, int64(3), got.Seq)
}

// A spec that names no call timeout takes DefaultCallTimeout: a read the
// bus never answers still ends before a reconcile's deadline.
func TestASpecWithoutACallTimeoutTakesTheDefault(t *testing.T) {
	require.Greater(t, records.DefaultCallTimeout, time.Duration(0))
	require.Less(t, records.DefaultCallTimeout, time.Minute, "far below a reconcile's five minutes")
}
