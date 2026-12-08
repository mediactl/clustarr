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
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/natsbus"
)

// A JetStream API call the bus makes while the connection is down --
// buffered for the reconnect, its answer never coming -- fails within the
// bus's call timeout, under a caller whose own deadline is a reconcile's
// five minutes. On talos on 2026-12-08 the manager's connection dropped
// seconds after each start: a DownloadClient reconcile waited all five
// minutes on an engine-record read (the roll to sha-7dad128), then, with
// key/value calls bounded, on EnsureConsumer (the roll to sha-a169676).
func TestABusCallTheServerNeverAnswersFailsWithinItsBound(t *testing.T) {
	srv := startServer(t)
	nc, err := nats.Connect(srv.ClientURL(), nats.MaxReconnects(-1), nats.ReconnectWait(time.Hour))
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	bus, err := natsbus.New(nc, natsbus.WithCallTimeout(200*time.Millisecond))
	require.NoError(t, err)
	t.Cleanup(func() { _ = bus.Close() })
	top := events.Default().ForSingleNode()
	require.NoError(t, bus.Ensure(t.Context(), top))
	kv := bus.KV(events.BucketEngines)
	rev, err := kv.Put(t.Context(), "k", []byte("v"))
	require.NoError(t, err, "bound and written while the server is up")
	var unbound string
	for _, b := range top.Buckets {
		if b.Name != events.BucketEngines {
			unbound = b.Name
			break
		}
	}
	require.NotEmpty(t, unbound)

	srv.Shutdown()
	require.Eventually(t, func() bool { return !nc.IsConnected() }, 10*time.Second, 10*time.Millisecond)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	consumer := events.ConsumerSpec{Name: "nb-bound", Stream: events.StreamWorkIndex, Filters: []string{events.FilterIndexRSS}}
	calls := map[string]func() error{
		"kv get":    func() error { _, err := kv.Get(ctx, "k"); return err },
		"kv create": func() error { _, err := kv.Create(ctx, "new", []byte("v")); return err },
		"kv update": func() error { _, err := kv.Update(ctx, "k", []byte("w"), rev); return err },
		"kv put":    func() error { _, err := kv.Put(ctx, "k", []byte("w")); return err },
		"kv delete": func() error { return kv.Delete(ctx, "k") },
		"kv deleteRevision": func() error {
			return kv.DeleteRevision(ctx, "k", rev)
		},
		"kv bind":        func() error { _, err := bus.KV(unbound).Get(ctx, "k"); return err },
		"ensureConsumer": func() error { return bus.EnsureConsumer(ctx, consumer) },
		"consumerState": func() error {
			_, err := bus.ConsumerState(ctx, consumer.Stream, consumer.Name)
			return err
		},
		"streamFill": func() error { _, err := bus.StreamFill(ctx, consumer.Stream); return err },
		"deleteSubscription": func() error {
			return bus.DeleteSubscription(ctx, consumer.Stream, consumer.Name)
		},
		"missing": func() error { _, err := bus.Missing(ctx, top); return err },
		"publish": func() error {
			_, err := bus.Publish(ctx, events.WorkRSSSubject("idx-1"), &events.Envelope{ID: "bound", Data: []byte(`{}`)})
			return err
		},
	}
	for name, call := range calls {
		start := time.Now()
		require.Errorf(t, call(), "%s answered with no server", name)
		require.Lessf(t, time.Since(start), 5*time.Second, "%s is bounded by the call timeout, not the caller's deadline", name)
	}
	require.NoError(t, ctx.Err(), "the caller's own context is untouched")
}
