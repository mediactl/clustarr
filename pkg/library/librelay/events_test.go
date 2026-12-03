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

package librelay_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/library/librelay"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// sent is a relayed event with the subject and Msg-Id it went under.
type sent struct {
	subject, id string
	ev          schema.LibraryEvent
}

// sentEvents are the event messages the stream holds, in order: those on a
// four-token subject.
func (r *rig) sentEvents() []sent {
	r.t.Helper()
	fill, err := r.bus.StreamFill(r.t.Context(), events.StreamLibrary)
	require.NoError(r.t, err)
	var out []sent
	for seq := uint64(1); seq <= fill.Messages; seq++ {
		subject, env, err := r.bus.Message(r.t.Context(), events.StreamLibrary, seq)
		require.NoError(r.t, err)
		if env.Schema != (schema.LibraryEvent{}).Schema() {
			continue
		}
		var e schema.LibraryEvent
		require.NoError(r.t, schema.Decode(env.Schema, env.Data, &e))
		out = append(out, sent{subject: subject, id: env.ID, ev: e})
	}
	return out
}

func (r *rig) waitForEvents(n int) []sent {
	r.t.Helper()
	var got []sent
	require.Eventually(r.t, func() bool { got = r.sentEvents(); return len(got) >= n }, 10*time.Second, 20*time.Millisecond,
		"wanted %d relayed events", n)
	return got
}

// startWithEvents is start, which also waits for the issue kind's event
// position: until it is recorded the relay may not have read the outbox.
func (r *rig) startWithEvents(recordEvery time.Duration) func() {
	r.t.Helper()
	stop := r.start(recordEvery)
	require.Eventually(r.t, func() bool {
		_, ok, err := r.positions.Position(r.t.Context(), librelay.EventPositionSource("Issue"))
		return err == nil && ok
	}, 10*time.Second, 20*time.Millisecond)
	return stop
}

func (r *rig) setDownloadPhase(name, phase string) {
	r.t.Helper()
	sch := r.store.Schemas().For(catalogv1.GroupVersion.WithKind("Issue"))
	_, err := r.store.Patch(r.t.Context(), sch, "default", name, []byte(`{"status":{"downloadPhase":"`+phase+`"}}`), "catalog", true)
	require.NoError(r.t, err)
}

// TestAnOutboxRowIsOneMessageOnItsEventsSubject: a write that moves an
// evented column is published once, on clustarr.library.<kind>.<event>,
// with the outbox's sequence in its Msg-Id and both values in its payload;
// a write that moves none is no event. Falsify by publishing on the kind's
// own subject, or by relaying no event.
func TestAnOutboxRowIsOneMessageOnItsEventsSubject(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	stop := r.startWithEvents(0)
	defer stop()

	_, err := r.store.Create(ctx, issue("a"), "clustarr")
	require.NoError(t, err)
	r.waitFor(1)
	assert.Empty(t, r.sentEvents(), "a create with no value for an evented column")

	r.setDownloadPhase("a", "Downloading")
	r.setDownloadPhase("a", "Completed")
	got := r.waitForEvents(2)
	time.Sleep(150 * time.Millisecond)
	got = r.sentEvents()
	require.Len(t, got, 2)

	seqs := []int64{}
	evs, err := r.store.Events(ctx, "Issue", 0, 10)
	require.NoError(t, err)
	for _, e := range evs {
		seqs = append(seqs, e.Seq)
	}
	require.Len(t, seqs, 2)
	for i, want := range []struct{ old, new string }{{"", "Downloading"}, {"Downloading", "Completed"}} {
		assert.Equal(t, "clustarr.library.issue.download-phase", got[i].subject)
		assert.Equal(t, events.MsgIDForLibraryEvent("Issue", seqs[i]), got[i].id)
		assert.Equal(t, schema.LibraryEvent{
			Kind: "Issue", Ref: schema.Ref{Namespace: "default", Name: "a"}, Event: "download-phase",
			Old: want.old, New: want.new, Version: evs[i].Version,
		}, got[i].ev)
	}
	assert.Less(t, got[0].ev.Version, got[1].ev.Version)

	// Another write to the object moves no evented column.
	created, err := r.store.Create(ctx, issue("b"), "clustarr")
	require.NoError(t, err)
	created.SetLabels(map[string]string{"x": "y"})
	_, err = r.store.Update(ctx, created, "clustarr", false)
	require.NoError(t, err)
	time.Sleep(300 * time.Millisecond)
	assert.Len(t, r.sentEvents(), 2)
}

// TestTheEventCursorSurvivesARestart: a relay stopped and started again
// publishes the events written while it was away and none it had published:
// nothing is published again (not even into the stream's duplicate window).
// Falsify by not recording the position when the relay stops.
func TestTheEventCursorSurvivesARestart(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	_, err := r.store.Create(ctx, issue("a"), "clustarr")
	require.NoError(t, err)
	stop := r.startWithEvents(time.Hour) // only the stop records
	r.setDownloadPhase("a", "Queued")
	r.waitForEvents(1)
	stop()

	r.setDownloadPhase("a", "Downloading")
	before := value(metrics.LibraryEventsRelayed.WithLabelValues("Issue", "download-phase", "duplicate"))
	stop = r.start(0)
	defer stop()
	got := r.waitForEvents(2)
	time.Sleep(200 * time.Millisecond) // a republish of the first would show by now
	got = r.sentEvents()
	require.Len(t, got, 2)
	assert.Equal(t, []string{"Queued", "Downloading"}, []string{got[0].ev.New, got[1].ev.New})
	assert.InDelta(t, before, value(metrics.LibraryEventsRelayed.WithLabelValues("Issue", "download-phase", "duplicate")), 0,
		"nothing was published again")
}

// TestAFirstStartRelaysNoEventsFromBefore: with no position recorded the
// relay begins at the outbox's newest row, as the change relay begins at its
// head.
func TestAFirstStartRelaysNoEventsFromBefore(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	_, err := r.store.Create(ctx, issue("a"), "clustarr")
	require.NoError(t, err)
	r.setDownloadPhase("a", "Queued")
	stop := r.startWithEvents(0)
	defer stop()
	r.setDownloadPhase("a", "Downloading")
	got := r.waitForEvents(1)
	time.Sleep(200 * time.Millisecond)
	got = r.sentEvents()
	require.Len(t, got, 1)
	assert.Equal(t, "Downloading", got[0].ev.New)
}
