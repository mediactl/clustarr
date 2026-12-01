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

package events_test

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
)

// TestAResetConsumerRedeliversWhatTheLastLeaderHeld is the test the
// resumable-reconcile design's §3.6 step 2 waits on: a work-queue
// consumer reset on the server fork redelivers at once what a leader that
// died held unacknowledged, where it would wait out AckWait (30 s).
func TestAResetConsumerRedeliversWhatTheLastLeaderHeld(t *testing.T) {
	for _, tc := range []struct {
		name  string
		acked int
	}{{"nothing acked", 0}, {"one acked before the reset", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			js := embeddedJetStream(t)
			_, err := js.CreateStream(ctx, jetstream.StreamConfig{
				Name: "WORK", Subjects: []string{"work.>"}, Retention: jetstream.WorkQueuePolicy, Storage: jetstream.FileStorage,
			})
			require.NoError(t, err)
			cons, err := js.CreateOrUpdateConsumer(ctx, "WORK", jetstream.ConsumerConfig{
				Durable: "intake", AckPolicy: jetstream.AckExplicitPolicy, AckWait: 30 * time.Second, MaxDeliver: -1,
			})
			require.NoError(t, err)
			for i := range 3 {
				_, err := js.Publish(ctx, "work.item", []byte(strconv.Itoa(i)))
				require.NoError(t, err)
			}
			held := fetch(t, cons, 3)
			require.Len(t, held, 3, "setup: the last leader holds three")
			for _, m := range held[:tc.acked] {
				require.NoError(t, m.Ack())
			}

			require.NoError(t, events.ResetConsumer(ctx, js, "WORK", "intake"))

			began := time.Now()
			again := fetch(t, cons, 3)
			assert.Less(t, time.Since(began), 5*time.Second, "at once, not after AckWait")
			require.Len(t, again, 3-tc.acked, "what the last leader held unacknowledged comes again at once")
			for _, m := range again {
				md, err := m.Metadata()
				require.NoError(t, err)
				// The reset clears the consumer's delivery state, so the
				// count starts again: MaxDeliver counts a leader's tries,
				// not a message's (a poison message gets MaxDeliver more
				// at each reset; a reset is a lease change, rare).
				assert.Equal(t, uint64(1), md.NumDelivered, "the reset starts the delivery count again")
				assert.GreaterOrEqual(t, string(m.Data()), strconv.Itoa(tc.acked), "an acked message is not redelivered")
			}
		})
	}
}

// fetch takes up to n messages within two seconds.
func fetch(t *testing.T, c jetstream.Consumer, n int) []jetstream.Msg {
	t.Helper()
	batch, err := c.Fetch(n, jetstream.FetchMaxWait(2*time.Second))
	require.NoError(t, err)
	var out []jetstream.Msg
	for m := range batch.Messages() {
		out = append(out, m)
	}
	return out
}

func embeddedJetStream(t *testing.T) jetstream.JetStream {
	t.Helper()
	dir, err := os.MkdirTemp(t.TempDir(), "jetstream")
	require.NoError(t, err)
	srv, err := natsserver.NewServer(&natsserver.Options{
		ServerName: "clustarr-reset", Host: "127.0.0.1", Port: -1,
		JetStream: true, StoreDir: dir, NoLog: true, NoSigs: true, JetStreamMaxStore: 1 << 30,
	})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(20*time.Second), "embedded NATS server did not become ready")
	t.Cleanup(srv.Shutdown)
	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	require.NoError(t, err)
	return js
}
