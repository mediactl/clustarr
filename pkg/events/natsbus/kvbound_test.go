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

// A single-key call made while the connection is down -- buffered for the
// reconnect, its answer never coming -- fails within the bus's KV call
// timeout, under a caller whose own deadline is a reconcile's five minutes
// (talos, 2026-12-08: a DownloadClient's engine-record read waited all
// five after the manager's connection dropped at start).
func TestAKVCallTheServerNeverAnswersFailsWithinItsBound(t *testing.T) {
	srv := startServer(t)
	nc, err := nats.Connect(srv.ClientURL(), nats.MaxReconnects(-1), nats.ReconnectWait(time.Hour))
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	bus, err := natsbus.New(nc, natsbus.WithKVCallTimeout(200*time.Millisecond))
	require.NoError(t, err)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))
	kv := bus.KV(events.BucketEngines)
	rev, err := kv.Put(t.Context(), "k", []byte("v"))
	require.NoError(t, err, "bound and written while the server is up")

	srv.Shutdown()
	require.Eventually(t, func() bool { return !nc.IsConnected() }, 10*time.Second, 10*time.Millisecond)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	calls := map[string]func() error{
		"get":    func() error { _, err := kv.Get(ctx, "k"); return err },
		"create": func() error { _, err := kv.Create(ctx, "new", []byte("v")); return err },
		"update": func() error { _, err := kv.Update(ctx, "k", []byte("w"), rev); return err },
		"put":    func() error { _, err := kv.Put(ctx, "k", []byte("w")); return err },
		"delete": func() error { return kv.Delete(ctx, "k") },
		"deleteRevision": func() error {
			return kv.DeleteRevision(ctx, "k", rev)
		},
	}
	for name, call := range calls {
		start := time.Now()
		require.Errorf(t, call(), "%s answered with no server", name)
		require.Lessf(t, time.Since(start), 5*time.Second, "%s is bounded by the KV call timeout, not the caller's deadline", name)
	}
	require.NoError(t, ctx.Err(), "the caller's own context is untouched")
}
