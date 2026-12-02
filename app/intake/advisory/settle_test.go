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
