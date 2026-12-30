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
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/dispatch"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
)

// oneMessage is a stream admin holding one dispatched search task.
type oneMessage struct {
	events.StreamAdmin
	env *events.Envelope
}

func (a oneMessage) Message(context.Context, string, uint64) (string, *events.Envelope, error) {
	return "work.search.normal.media.heat", a.env, nil
}

// advisoryMessage is a delivery of one advisory.
type advisoryMessage struct {
	events.Message
	subject string
	env     *events.Envelope
}

func (m advisoryMessage) Subject() string            { return m.subject }
func (m advisoryMessage) Envelope() *events.Envelope { return m.env }

// TestATaskEventIsAckedAfterItsDeliveryIsInStatus (the ADR-0025 batch,
// D6): a nak the book records is acked only once a pass of its object that
// began after it has ended well -- the pass that renders the retrying
// delivery into status -- and asked for again when none does in time, so a
// manager that stops before that pass loses no delivery state.
func TestATaskEventIsAckedAfterItsDeliveryIsInStatus(t *testing.T) {
	data, err := json.Marshal(schema.SearchTask{Item: schema.ItemRef{Kind: "Movie", Ref: schema.Ref{Namespace: "media", Name: "heat"}}, Seq: 3})
	require.NoError(t, err)
	task := &events.Envelope{Schema: schema.SearchTask{}.Schema(), Data: data, ID: "task-1"}
	adv, err := json.Marshal(advisory{Stream: "work", Consumer: "catalog-search-normal", StreamSeq: 7, Deliveries: 1})
	require.NoError(t, err)
	nak := advisoryMessage{subject: events.SubjectNakAdvisoryPrefix + ".work.catalog-search-normal", env: &events.Envelope{Data: adv}}

	handle := func(t *testing.T, book *dispatch.DeliveryBook, pass func()) error {
		t.Helper()
		i := &Intake{Book: book, Admin: oneMessage{env: task}, SettleBudget: 300 * time.Millisecond}
		done := make(chan error, 1)
		go func() { done <- i.Handle(t.Context(), nak) }()
		select {
		case <-i.Wakes(): // the intake woke the Movie
		case <-time.After(time.Second):
			t.Fatal("the nak woke nothing")
		}
		if pass != nil {
			pass()
		}
		return <-done
	}

	t.Run("no pass in time: asked for again", func(t *testing.T) {
		book := dispatch.NewDeliveryBook()
		book.SettleKinds("Movie")
		err := handle(t, book, nil)
		require.Error(t, err)
		assert.True(t, errors.Is(err, errNotSettled), "redelivered: %v", err)
	})
	t.Run("the Movie's pass renders it: acked", func(t *testing.T) {
		book := dispatch.NewDeliveryBook()
		book.SettleKinds("Movie")
		assert.NoError(t, handle(t, book, func() { book.Passed("Movie", "media", "heat", time.Now()) }))
	})
	t.Run("a pass that began before it does not", func(t *testing.T) {
		book := dispatch.NewDeliveryBook()
		book.SettleKinds("Movie")
		before := time.Now().Add(-time.Hour)
		err := handle(t, book, func() { book.Passed("Movie", "media", "heat", before) })
		assert.True(t, errors.Is(err, errNotSettled))
	})
	t.Run("a kind no loop pass reports: acked at once", func(t *testing.T) {
		assert.NoError(t, handle(t, dispatch.NewDeliveryBook(), nil))
	})
}

// beatingMessage is an advisory delivery that counts its heartbeats.
type beatingMessage struct {
	advisoryMessage
	mu    sync.Mutex
	beats int
}

func (m *beatingMessage) InProgress(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.beats++
	return nil
}

func (m *beatingMessage) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.beats
}

// TestARedeliveredAdvisoryWaitsForItsPass (the architect's M1 on the
// ADR-0025 batch): a recorded nak whose pass is slower than the ack wait
// keeps its delivery alive with InProgress and is acked only after the
// pass; and a redelivery of a nak the book recorded but no pass has
// rendered waits for that pass again instead of being acked on sight.
// Falsify by acking on Seen.
func TestARedeliveredAdvisoryWaitsForItsPass(t *testing.T) {
	data, err := json.Marshal(schema.SearchTask{Item: schema.ItemRef{Kind: "Movie", Ref: schema.Ref{Namespace: "media", Name: "heat"}}, Seq: 3})
	require.NoError(t, err)
	task := &events.Envelope{Schema: schema.SearchTask{}.Schema(), Data: data, ID: "task-1"}
	delivery := func(n uint64) *beatingMessage {
		adv, err := json.Marshal(advisory{Stream: "work", Consumer: "catalog-search-normal", StreamSeq: 7, Deliveries: n})
		require.NoError(t, err)
		return &beatingMessage{advisoryMessage: advisoryMessage{
			subject: events.SubjectNakAdvisoryPrefix + ".work.catalog-search-normal",
			env:     &events.Envelope{Data: adv},
		}}
	}
	book := dispatch.NewDeliveryBook()
	book.SettleKinds("Movie")
	handle := func(i *Intake, m *beatingMessage) chan error {
		done := make(chan error, 1)
		go func() { done <- i.Handle(t.Context(), m) }()
		return done
	}

	t.Run("a slow pass: kept alive, acked after it", func(t *testing.T) {
		i := &Intake{Book: book, Admin: oneMessage{env: task}, SettleBudget: 10 * time.Second, SettleHeartbeat: 20 * time.Millisecond}
		m := delivery(1)
		done := handle(i, m)
		<-i.Wakes()
		require.Never(t, func() bool { return len(done) > 0 }, 450*time.Millisecond, 20*time.Millisecond, "acked before the pass")
		assert.GreaterOrEqual(t, m.count(), 5, "the delivery was not kept alive while it waited")
		book.Passed("Movie", "media", "heat", time.Now())
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(2 * time.Second):
			t.Fatal("not acked after its pass")
		}
	})

	book = dispatch.NewDeliveryBook()
	book.SettleKinds("Movie")
	t.Run("redelivered before its pass: waits again", func(t *testing.T) {
		i := &Intake{Book: book, Admin: oneMessage{env: task}, SettleBudget: 100 * time.Millisecond, SettleHeartbeat: 20 * time.Millisecond}
		first := handle(i, delivery(1))
		<-i.Wakes()
		require.True(t, errors.Is(<-first, errNotSettled), "setup: the first delivery gave up")
		again := handle(&Intake{Book: book, Admin: oneMessage{env: task}, SettleBudget: 10 * time.Second, SettleHeartbeat: 20 * time.Millisecond}, delivery(2))
		require.Never(t, func() bool { return len(again) > 0 }, 300*time.Millisecond, 20*time.Millisecond,
			"the redelivery was acked though no pass had rendered it")
		book.Passed("Movie", "media", "heat", time.Now())
		select {
		case err := <-again:
			assert.NoError(t, err)
		case <-time.After(2 * time.Second):
			t.Fatal("the redelivery was not acked after its pass")
		}
		// Rendered now: a later redelivery of it is acked at once.
		assert.NoError(t, <-handle(&Intake{Book: book, Admin: oneMessage{env: task}}, delivery(2)))
	})
}
