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

package advisory

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/dispatch"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/test/starttest"
)

// TestARedeliveredAdvisoryWaitsForItsPassThroughTheConsumer (the
// architect's review of the ADR-0025 batch, envtest 6; M1), through
// JetStream: an agent naks a dispatched search task, JetStream's nak
// advisory reaches the real clustarr-task-events consumer, and the intake
// holds it -- never acked -- while no pass of its Movie has rendered it,
// across its own budget's redelivery, and acks it once the pass comes.
// Falsify by acking on Seen.
func TestARedeliveredAdvisoryWaitsForItsPassThroughTheConsumer(t *testing.T) {
	bus := starttest.JetStreamBus(t)
	ctx := t.Context()
	top := events.Default().ForSingleNode()
	book := dispatch.NewDeliveryBook()
	book.SettleKinds("Movie")
	in := &Intake{Bus: bus, Admin: bus, Book: book, Topology: top, SettleBudget: time.Second, SettleHeartbeat: 200 * time.Millisecond}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	go func() { _ = in.Start(runCtx) }()
	go func() {
		for {
			select {
			case <-runCtx.Done():
				return
			case <-in.Wakes():
			}
		}
	}()

	data, err := json.Marshal(schema.SearchTask{Item: schema.ItemRef{Kind: "Movie", Ref: schema.Ref{Namespace: "media", Name: "heat"}}, Seq: 3})
	require.NoError(t, err)
	_, err = bus.Publish(ctx, events.WorkSearchSubject(events.PriorityNormal, events.MediaKey("movie", "media", "heat")),
		&events.Envelope{Schema: schema.SearchTask{}.Schema(), Data: data, ID: "task-1"})
	require.NoError(t, err)

	js := bus.JetStream()
	work, err := js.Consumer(ctx, events.StreamWorkCatalog, events.ConsumerCatalogSearchNorm)
	require.NoError(t, err)
	batch, err := work.Fetch(1, jetstream.FetchMaxWait(5*time.Second))
	require.NoError(t, err)
	var naked bool
	for m := range batch.Messages() {
		require.NoError(t, m.Nak()) // the agent could not take it
		naked = true
	}
	require.True(t, naked, "setup: the task was not delivered")

	advisories, err := js.Consumer(ctx, events.StreamTaskEvents, events.ConsumerTaskEvents)
	require.NoError(t, err)
	held := func() (pending int, delivered uint64) {
		info, err := advisories.Info(ctx)
		require.NoError(t, err)
		return info.NumAckPending, info.Delivered.Consumer
	}
	require.Eventually(t, func() bool { p, _ := held(); return p == 1 }, 10*time.Second, 50*time.Millisecond,
		"the nak's advisory never reached the intake")
	// Past its budget the intake asks for it again; the redelivery is seen
	// and not yet rendered, so it is held again.
	require.Eventually(t, func() bool { _, d := held(); return d >= 2 }, 30*time.Second, 200*time.Millisecond,
		"the advisory was never redelivered")
	time.Sleep(time.Second)
	p, _ := held()
	assert.Equal(t, 1, p, "the redelivered advisory was acked though no pass had rendered it")

	book.Passed("Movie", "media", "heat", time.Now())
	// A pass that comes while the advisory waits out settleRetry acks it when
	// it comes again.
	require.Eventually(t, func() bool { p, _ := held(); return p == 0 }, settleRetry+20*time.Second, 50*time.Millisecond,
		"the advisory was not acked after its pass")
	info, err := advisories.Info(ctx)
	require.NoError(t, err)
	assert.Equal(t, info.Delivered.Stream, info.AckFloor.Stream, "the advisory ended unacked")
}
