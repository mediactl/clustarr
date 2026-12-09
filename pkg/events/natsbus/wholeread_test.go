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

package natsbus_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/natsbus"
)

// wholeReadBus is a bus over a real server with two buckets: one holding
// n keys of size bytes, "x.<i>", and another holding one key.
func wholeReadBus(t *testing.T, n, size int) (bus *natsbus.Bus, many, one events.KV) {
	t.Helper()
	srv := startServer(t)
	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	bus, err = natsbus.New(nc)
	require.NoError(t, err)
	t.Cleanup(func() { _ = bus.Close() })
	top := events.Default().ForSingleNode()
	require.NoError(t, bus.Ensure(t.Context(), top))
	many = bus.KV(events.BucketEngines)
	var other string
	for _, b := range top.Buckets {
		if b.Name != events.BucketEngines && b.MaxBytes == 0 {
			other = b.Name
			break
		}
	}
	require.NotEmpty(t, other)
	one = bus.KV(other)
	val := []byte(strings.Repeat("v", size))
	for i := range n {
		_, err := many.Put(t.Context(), fmt.Sprintf("x.%d", i), val)
		require.NoError(t, err)
	}
	_, err = one.Put(t.Context(), "only", []byte("v"))
	require.NoError(t, err)
	return bus, many, one
}

// waits asserts read is still waiting when its short deadline passes.
func waits(t *testing.T, what string, read func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	assert.ErrorIsf(t, read(ctx), context.DeadlineExceeded, "%s answered while a whole read held the gate", what)
}

// goes asserts read answers.
func goes(t *testing.T, what string, read func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	assert.NoErrorf(t, read(ctx), "%s", what)
}

func watch(kv events.KV, pattern string, opts ...events.WatchOption) func(context.Context) error {
	return func(ctx context.Context) error { _, err := kv.Watch(ctx, pattern, opts...); return err }
}

// TestABusMakesOneWholeReadAtATime: while a whole read holds the bus's
// gate, a replay of a wildcard's keys, Entries and Keys -- of any bucket --
// wait for it; a Get, a watch of one key and an updates-only watch do not.
// nats-server sends each whole read up to its 32 MiB flow-control window
// ahead of the client and cuts a client past 64 MiB as a slow consumer:
// two at once cut the manager at every start on talos until 2026-12-08.
func TestABusMakesOneWholeReadAtATime(t *testing.T) {
	bus, many, one := wholeReadBus(t, 3, 8)
	release, err := natsbus.HoldWholeRead(t.Context(), bus)
	require.NoError(t, err)

	waits(t, "a replay of every key", watch(many, ">"))
	waits(t, "a replay of a wildcard", watch(many, "x.*"))
	waits(t, "a replay from a revision", watch(many, ">", events.WatchFromRevision(1)))
	waits(t, "Entries of another bucket", func(ctx context.Context) error { _, err := one.Entries(ctx); return err })
	waits(t, "Keys of another bucket", func(ctx context.Context) error { _, err := one.Keys(ctx); return err })
	goes(t, "a Get", func(ctx context.Context) error { _, err := many.Get(ctx, "x.1"); return err })
	goes(t, "a watch of one key", watch(many, "x.1"))
	goes(t, "an updates-only watch", watch(many, ">", events.WatchUpdatesOnly()))

	release()
	goes(t, "Entries once the read ended", func(ctx context.Context) error {
		got, err := one.Entries(ctx)
		if err == nil && len(got) != 1 {
			err = fmt.Errorf("read %d entries, want 1", len(got))
		}
		return err
	})
}

// TestAnUnreadReplayLetsTheNextReadThroughOnceOffTheWire: a replay holds
// the gate until its initial values are off the wire, not until its reader
// reads them -- the bus's pump drains nats.go at once -- so a caller that
// leaves a replay unread holds up no other whole read, its own included.
func TestAnUnreadReplayLetsTheNextReadThroughOnceOffTheWire(t *testing.T) {
	_, many, one := wholeReadBus(t, 2000, 512)
	wctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := many.Watch(wctx, ">") // never read
	require.NoError(t, err)
	start := time.Now()
	goes(t, "Entries of another bucket while a replay is unread", func(ctx context.Context) error {
		_, err := one.Entries(ctx)
		return err
	})
	assert.Less(t, time.Since(start), 5*time.Second, "waited on the unread replay")
}

// TestAWholeReadHoldsTheGateOnlyForItsBound: a whole read the broker never
// finishes lets the next through once the gate's hold has passed, rather
// than stop every other.
func TestAWholeReadHoldsTheGateOnlyForItsBound(t *testing.T) {
	bus, _, one := wholeReadBus(t, 1, 8)
	natsbus.SetWholeReadHold(bus, 200*time.Millisecond)
	_, err := natsbus.HoldWholeRead(t.Context(), bus) // never released
	require.NoError(t, err)
	start := time.Now()
	goes(t, "Entries past the hold", func(ctx context.Context) error { _, err := one.Entries(ctx); return err })
	assert.GreaterOrEqual(t, time.Since(start), 150*time.Millisecond, "went through before the hold")
}
