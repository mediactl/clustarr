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

package hold_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/inference"
	"github.com/mediactl/clustarr/pkg/inference/hold"
)

func client(t *testing.T) *hold.Client {
	t.Helper()
	bus := membus.New(clockwork.NewRealClock())
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	t.Cleanup(func() { _ = bus.Close() })
	return &hold.Client{
		Holds: bus.KV(events.BucketProgress), States: bus.KV(events.BucketModels),
		Namespace: "ns", Who: "tester", Interval: 20 * time.Millisecond,
	}
}

func say(t *testing.T, c *hold.Client, phase, reason string, holders ...string) {
	t.Helper()
	b, err := json.Marshal(inference.State{Namespace: "ns", Name: "m", Phase: phase, Reason: reason, URL: "http://m", Holders: holders})
	require.NoError(t, err)
	_, err = c.States.Put(t.Context(), inference.StateKey("ns", "m"), b)
	require.NoError(t, err)
}

// A hold is rewritten while it stands and gone when it is let go, by
// Release or by the end of the context it was taken with.
func TestAHoldIsKeptAndLetGo(t *testing.T) {
	c := client(t)
	ctx, cancel := context.WithCancel(t.Context())
	h, err := c.Take(ctx, "m", "a turn")
	require.NoError(t, err)
	key := events.HoldKey("m", h.ID)
	first, err := c.Holds.Get(t.Context(), key)
	require.NoError(t, err)
	var got schema.ModelHold
	require.NoError(t, json.Unmarshal(first.Value, &got))
	assert.Equal(t, []string{"m", h.ID, "tester", "a turn"}, []string{got.Model, got.ID, got.Who, got.Why})
	require.Eventually(t, func() bool {
		e, err := c.Holds.Get(t.Context(), key)
		return err == nil && e.Revision > first.Revision
	}, 5*time.Second, 5*time.Millisecond, "never rewritten")
	h.Release()
	h.Release()
	_, err = c.Holds.Get(t.Context(), key)
	require.ErrorIs(t, err, events.ErrKeyNotFound)

	h2, err := c.Take(ctx, "m", "a turn")
	require.NoError(t, err)
	assert.NotEqual(t, h.ID, h2.ID, "a hold taken again is another hold")
	cancel()
	require.Eventually(t, func() bool {
		_, err := c.Holds.Get(t.Context(), events.HoldKey("m", h2.ID))
		return err != nil
	}, 5*time.Second, 5*time.Millisecond, "the context's end lets go")
}

// Only a state that names the hold answers it: a Ready or Failed one that
// does not was decided without it.
func TestWaitBelievesOnlyAStateThatNamesTheHold(t *testing.T) {
	c := client(t)
	say(t, c, inference.PhaseReady, "", "somebody-else")
	h, err := c.Take(t.Context(), "m", "a turn")
	require.NoError(t, err)
	defer h.Release()

	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = h.Wait(short)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "the manager has not answered the hold")

	type answer struct {
		st  inference.State
		err error
	}
	ch := make(chan answer, 1)
	wait := func() {
		st, err := h.Wait(t.Context())
		ch <- answer{st, err}
	}
	go wait()
	say(t, c, inference.PhaseFailed, "for another")
	say(t, c, inference.PhaseWaking, "starting", h.ID)
	select {
	case a := <-ch:
		t.Fatalf("answered before it was ready: %+v", a)
	case <-time.After(100 * time.Millisecond):
	}
	say(t, c, inference.PhaseReady, "", "a", h.ID)
	a := <-ch
	require.NoError(t, a.err)
	assert.Equal(t, "http://m", a.st.URL)

	say(t, c, inference.PhaseWaking, "no GPU is free", h.ID)
	short, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = h.Wait(short)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "no GPU is free", "a wait that ran out says what it waited on")

	say(t, c, inference.PhaseFailed, "no GPU is free", h.ID)
	_, err = h.Wait(t.Context())
	require.ErrorIs(t, err, hold.ErrFailed)
	assert.Contains(t, err.Error(), "no GPU is free")
	say(t, c, inference.PhaseAsleep, "set so", h.ID)
	_, err = h.Wait(t.Context())
	require.ErrorIs(t, err, hold.ErrAsleep)
	require.NoError(t, c.States.Delete(t.Context(), inference.StateKey("ns", "m")))
	_, err = h.Wait(t.Context())
	require.ErrorIs(t, err, hold.ErrUnknown)
}

// A hold whose wait failed does not keep the model awake.
func TestAcquireLetsGoWhenItFails(t *testing.T) {
	c := client(t)
	_, _, err := c.Acquire(t.Context(), "nobody", "a turn")
	require.ErrorIs(t, err, hold.ErrUnknown)
	keys, err := c.Holds.Keys(t.Context())
	require.NoError(t, err)
	assert.Empty(t, keys)
}
