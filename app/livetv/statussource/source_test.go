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

package statussource_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/event"

	"github.com/mediactl/clustarr/app/livetv/statussource"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
	"github.com/mediactl/clustarr/pkg/records"
)

const wait = 5 * time.Second

var (
	key      = types.NamespacedName{Namespace: "media", Name: "argon"}
	provider = schema.Ref{Namespace: "media", Name: "argon", UID: "0b0e7c6a-6d0e-4b58-9f0a-5a0c7c0f3d11"}
)

type rig struct {
	kv                           events.KV
	pub                          *livetvstatus.Publisher
	src                          *statussource.Source
	providers, channels, lineups chan event.GenericEvent
	now                          time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))
	g := &rig{
		kv:        bus.KV(events.BucketLiveTVStatus),
		providers: make(chan event.GenericEvent, 8), channels: make(chan event.GenericEvent, 8), lineups: make(chan event.GenericEvent, 8),
		now: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC),
	}
	// The executor's publisher, as it writes the records.
	g.pub = &livetvstatus.Publisher{
		W:   records.NewWriter(g.kv, livetvstatus.Spec(), "livetv-0", "v-test"),
		Now: func() time.Time { g.now = g.now.Add(time.Second); return g.now },
	}
	g.src = &statussource.Source{Status: g.kv, Providers: g.providers, Channels: g.channels, Lineups: g.lineups}
	return g
}

func (g *rig) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- g.src.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
}

func (g *rig) publish(t *testing.T, s livetvstatus.Snapshot) {
	t.Helper()
	_, err := g.pub.Publish(t.Context(), provider, livetvstatus.Report{Snapshot: s})
	require.NoError(t, err)
}

func snapshot() livetvstatus.Snapshot {
	return livetvstatus.Snapshot{
		PlaylistFetched: true,
		Blocks:          []livetvstatus.BlockState{{Start: "1", DeviceID: "c1u57a22", Active: 2, LineupHash: "aa", GuideHash: "bb"}},
		Channels:        map[string]livetvstatus.ChannelState{"argon-news": {Guide: "xmltv/news.uk"}, "argon-gone": {Missing: true}},
		Tuners:          2, Plan: "plan-1",
	}
}

func woken(t *testing.T, ch chan event.GenericEvent) bool {
	t.Helper()
	select {
	case ev := <-ch:
		assert.Equal(t, key, types.NamespacedName{Namespace: ev.Object.GetNamespace(), Name: ev.Object.GetName()})
		return true
	case <-time.After(200 * time.Millisecond):
		return false
	}
}

// TestAWrittenRecordWakesTheProvider: a record whose snapshot moved wakes
// the three controllers; one that differs only in what the provider's
// status shows -- its tuners in use -- wakes the provider's alone, as the
// tuner's two notices did. Falsify by waking every controller for every
// record.
func TestAWrittenRecordWakesTheProvider(t *testing.T) {
	g := newRig(t)
	g.start(t)
	require.True(t, g.src.WaitForSync(t.Context()))
	_, ok := g.src.Snapshot(key)
	require.False(t, ok, "nothing is published yet")

	g.publish(t, snapshot())
	require.True(t, woken(t, g.providers), "the provider's controller was not woken")
	assert.True(t, woken(t, g.channels), "the channels' controller was not woken")
	assert.True(t, woken(t, g.lineups), "the lineup's controller was not woken")
	got, ok := g.src.Snapshot(key)
	require.True(t, ok)
	assert.Equal(t, snapshot(), got)

	s := snapshot()
	s.TunersInUse = 1
	g.publish(t, s)
	require.True(t, woken(t, g.providers), "a stream starting did not wake the provider's controller")
	assert.False(t, woken(t, g.channels), "a stream starting woke every channel")
	assert.False(t, woken(t, g.lineups))
	got, _ = g.src.Snapshot(key)
	assert.Equal(t, 1, got.TunersInUse)

	// The plan served is the provider's to read too: a Secret whose
	// metadata was touched moves it and reconciles no channel.
	s.Plan = "plan-2"
	g.publish(t, s)
	require.True(t, woken(t, g.providers), "a plan served did not wake the provider's controller")
	assert.False(t, woken(t, g.channels), "a plan served woke every channel")
}

// TestARestartedManagerReadsTheLatestRecord (the plan's review focus 5): a
// manager that starts while the executor runs reads what it last wrote --
// a read made before the bucket is held waits for it -- and is woken for
// none of it: its start reconciles every provider anyway. Falsify by
// answering a read before the bucket is held.
func TestARestartedManagerReadsTheLatestRecord(t *testing.T) {
	g := newRig(t)
	g.publish(t, snapshot())
	later := snapshot()
	later.Plan, later.Blocks[0].LineupHash = "plan-2", "cc"
	g.publish(t, later)

	_, ok := g.src.Record(key)
	require.False(t, ok, "a source that has not followed the bucket answered a record")
	held := make(chan bool, 1)
	go func() { held <- g.src.WaitForSync(t.Context()) }()
	select {
	case <-held:
		t.Fatal("the source said it held the bucket before it followed it")
	case <-time.After(50 * time.Millisecond):
	}
	g.start(t)
	select {
	case ok := <-held:
		require.True(t, ok)
	case <-time.After(wait):
		t.Fatal("the source never held the bucket")
	}
	rec, ok := g.src.Record(key)
	require.True(t, ok)
	assert.Equal(t, "plan-2", rec.Snapshot.Plan)
	assert.Equal(t, "cc", rec.Snapshot.Blocks[0].LineupHash)
	assert.Equal(t, provider.UID, rec.Item.UID)
	assert.False(t, woken(t, g.providers), "the records a start finds woke the provider")
}

// TestAChannelIsReadFromTheRecord: a channel's view is the record's, and a
// channel a capped record had to leave out reads as not rendered yet, never
// as out of the lineup.
func TestAChannelIsReadFromTheRecord(t *testing.T) {
	g := newRig(t)
	g.start(t)
	require.True(t, g.src.WaitForSync(t.Context()))
	_, ok := g.src.Channel(key, "argon-news")
	require.False(t, ok, "a provider nothing is published of has no view")

	g.publish(t, snapshot())
	require.True(t, woken(t, g.channels))
	view, ok := g.src.Channel(key, "argon-news")
	require.True(t, ok)
	assert.Equal(t, livetvstatus.ChannelView{State: livetvstatus.ChannelState{Guide: "xmltv/news.uk"}, Listed: true, PlaylistFetched: true}, view)
	view, ok = g.src.Channel(key, "argon-gone")
	require.True(t, ok)
	assert.True(t, view.State.Missing)
	view, ok = g.src.Channel(key, "argon-inactive")
	require.True(t, ok)
	assert.Equal(t, livetvstatus.ChannelView{PlaylistFetched: true}, view, "a channel the render does not list")

	// A record cut to fit its value.
	big := snapshot()
	for i := range 6000 {
		big.Channels[fmt.Sprintf("argon-%05d-padding-padding-padding-padding-padding", i)] = livetvstatus.ChannelState{Guide: "xmltv/some.channel.id"}
	}
	g.publish(t, big)
	require.True(t, woken(t, g.channels))
	rec, _ := g.src.Record(key)
	require.Positive(t, rec.ChannelsDropped, "the fixture did not overflow the record")
	view, ok = g.src.Channel(key, "zz-not-in-the-record")
	require.True(t, ok)
	assert.Equal(t, livetvstatus.ChannelView{}, view, "a channel a capped record leaves out is not said to be out of the lineup")
}

// TestNoWakeIsLostToAControllerThatIsBehind (the architect, 2026-12-02): the
// render that finally serves a new plan is one record, and its wake is the
// only thing that has the provider's controller publish the plan's blocks;
// dropped, a quiet provider waits for its next change, perhaps hours. A
// controller that takes nothing for a while is told of every provider it is
// owed once it does, each once. Falsify by dropping a notice the channel has
// no room for.
func TestNoWakeIsLostToAControllerThatIsBehind(t *testing.T) {
	g := newRig(t)
	// A controller that is behind: its channel holds one notice.
	providers := make(chan event.GenericEvent, 1)
	g.src = &statussource.Source{Status: g.kv, Providers: providers}
	g.start(t)
	require.True(t, g.src.WaitForSync(t.Context()))

	other := schema.Ref{Namespace: "media", Name: "talos", UID: "7d1b8f6e-52a4-4a8e-8f0e-3f1f6f3f9a20"}
	third := types.NamespacedName{Namespace: "media", Name: "xenon"}
	for i := range 5 {
		s := snapshot()
		s.TunersInUse = i
		g.publish(t, s)
		_, err := g.pub.Publish(t.Context(), other, livetvstatus.Report{Snapshot: s})
		require.NoError(t, err)
	}
	g.src.WakeProvider(third)
	// Nothing is taken until every record is held: the controller is behind.
	require.Eventually(t, func() bool {
		a, _ := g.src.Snapshot(key)
		b, _ := g.src.Snapshot(types.NamespacedName{Namespace: other.Namespace, Name: other.Name})
		return a.TunersInUse == 4 && b.TunersInUse == 4
	}, wait, 5*time.Millisecond)

	// Then it takes what it is owed, until nothing more comes.
	told := map[string]int{}
	for quiet := false; !quiet; {
		select {
		case ev := <-providers:
			told[ev.Object.GetName()]++
		case <-time.After(500 * time.Millisecond):
			quiet = true
		}
	}
	for _, name := range []string{"argon", "talos", "xenon"} {
		assert.Positive(t, told[name], "%s was never told of, though it moved while the controller was behind", name)
		// One notice may sit in the channel and one in the hand-over when the
		// rest arrive; everything after that is one notice.
		assert.LessOrEqual(t, told[name], 3, "%s: the notices owed are a set, not one per record", name)
	}
}
