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

package livetvstatus_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
	"github.com/mediactl/clustarr/pkg/iptv/plexguide"
	"github.com/mediactl/clustarr/pkg/records"
	"github.com/mediactl/clustarr/pkg/records/recordsource"
)

const uid = "0b0e7c6a-6d0e-4b58-9f0a-5a0c7c0f3d11"

var provider = schema.Ref{Namespace: "media", Name: "argon", UID: uid}

type rig struct {
	kv  events.KV
	pub *livetvstatus.Publisher
	r   *records.Reader[*livetvstatus.Record]
	now time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))
	kv := bus.KV(events.BucketLiveTVStatus)
	g := &rig{kv: kv, now: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)}
	g.pub = g.publisher()
	g.r = records.NewReader(kv, livetvstatus.Spec())
	return g
}

// publisher is a new Publisher on the rig's bucket and clock: an executor
// that has just started, remembering nothing.
func (g *rig) publisher() *livetvstatus.Publisher {
	return &livetvstatus.Publisher{
		W:   records.NewWriter(g.kv, livetvstatus.Spec(), "livetv-0", "v-test"),
		Now: func() time.Time { return g.now },
	}
}

// snapshot is a provider's snapshot with n channels, each named by 64 bytes.
func snapshot(n int) livetvstatus.Snapshot {
	s := livetvstatus.Snapshot{
		PlaylistFetched: true,
		Playlist:        livetvstatus.PlaylistState{Entries: n, Groups: 12, Candidates: n, FetchedAt: time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC), Hash: "9f2c"},
		Guide:           livetvstatus.GuideState{Channels: n, Programmes: 40 * n},
		Lineup:          livetvstatus.LineupState{Active: n, First: "1", Last: fmt.Sprint(n)},
		Blocks:          []livetvstatus.BlockState{{Start: "1", DeviceID: "c1u57a22", Active: n, LineupHash: "aa", GuideHash: "bb"}},
		Tuners:          4,
		Channels:        map[string]livetvstatus.ChannelState{},
	}
	for i := range n {
		name := fmt.Sprintf("%05d-%s", i, strings.Repeat("c", 58))
		s.Channels[name] = livetvstatus.ChannelState{
			Guide: "epg/" + name,
			Plex:  &plexguide.Pairing{Lineup: "lineup-a", Station: plexguide.Station{}},
		}
	}
	return s
}

func (g *rig) stored(t *testing.T) []byte {
	t.Helper()
	e, err := g.kv.Get(t.Context(), livetvstatus.Key(uid))
	require.NoError(t, err)
	return e.Value
}

// TestASnapshotIsPublishedOnlyWhenItChanges (the executor design §3: the
// record is written when the snapshot's digest changes, never per render).
// Falsify by writing at every Publish.
func TestASnapshotIsPublishedOnlyWhenItChanges(t *testing.T) {
	g := newRig(t)
	s := snapshot(3)
	written, err := g.pub.Publish(t.Context(), provider, livetvstatus.Report{Snapshot: s})
	require.NoError(t, err)
	assert.True(t, written, "the first snapshot is written")

	written, err = g.pub.Publish(t.Context(), provider, livetvstatus.Report{Snapshot: snapshot(3)})
	require.NoError(t, err)
	assert.False(t, written, "the same snapshot is not written again")

	// An executor that has just started remembers nothing, and still writes
	// nothing for the snapshot the bucket already holds.
	written, err = g.publisher().Publish(t.Context(), provider, livetvstatus.Report{Snapshot: snapshot(3)})
	require.NoError(t, err)
	assert.False(t, written, "a restarted executor rewrote the snapshot on record")

	s.TunersInUse = 1
	written, err = g.pub.Publish(t.Context(), provider, livetvstatus.Report{Snapshot: s})
	require.NoError(t, err)
	assert.True(t, written, "a stream starting is a change")
}

// TestAPlanErrorIsAChange: a plan the executor could not apply is said in
// the record though the snapshot of what it still serves holds still, and
// said once. Falsify by leaving the plan error out of the digest.
func TestAPlanErrorIsAChange(t *testing.T) {
	g := newRig(t)
	_, err := g.pub.Publish(t.Context(), provider, livetvstatus.Report{Snapshot: snapshot(3)})
	require.NoError(t, err)

	refused := livetvstatus.Report{Snapshot: snapshot(3), PlanError: "the Secret media/argon-account does not exist"}
	written, err := g.pub.Publish(t.Context(), provider, refused)
	require.NoError(t, err)
	assert.True(t, written, "a plan that could not be applied is a change")
	written, err = g.pub.Publish(t.Context(), provider, refused)
	require.NoError(t, err)
	assert.False(t, written, "the same refusal is said once")
	rec, ok, err := livetvstatus.Read(t.Context(), g.r, uid)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, refused.PlanError, rec.PlanError)

	written, err = g.pub.Publish(t.Context(), provider, livetvstatus.Report{Snapshot: snapshot(3)})
	require.NoError(t, err)
	assert.True(t, written, "a plan applied after all clears the refusal")
}

// TestARecordFitsItsBudget (the plan's review focus 3): a provider with
// thousands of channels has its channel map cut to the bucket's value limit,
// the cut counted, and its write is never refused for size; the lineup talos
// runs (469 channels) loses none. Falsify by publishing the snapshot whole.
func TestARecordFitsItsBudget(t *testing.T) {
	g := newRig(t)
	cuts := map[string]int{}
	g.pub.OnWritten = func(_ context.Context, p schema.Ref, dropped int) { cuts[p.Name] = dropped }
	big := snapshot(5000)
	written, err := g.pub.Publish(t.Context(), provider, livetvstatus.Report{Snapshot: big})
	require.NoError(t, err, "a large lineup's write was refused")
	require.True(t, written)
	assert.LessOrEqual(t, len(g.stored(t)), livetvstatus.MaxValue)
	rec, ok, err := livetvstatus.Read(t.Context(), g.r, uid)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Positive(t, rec.ChannelsDropped)
	assert.Equal(t, 5000, rec.ChannelsDropped+len(rec.Snapshot.Channels), "every channel is kept or counted")
	assert.Contains(t, rec.Snapshot.Channels, fmt.Sprintf("%05d-%s", 0, strings.Repeat("c", 58)), "the cut takes the last names, never the first")
	assert.Equal(t, 5000, rec.Snapshot.Lineup.Active, "the counts are the whole lineup's")
	assert.Len(t, big.Channels, 5000, "the caller's snapshot is not cut")

	// The same large snapshot again is still no change.
	written, err = g.pub.Publish(t.Context(), provider, livetvstatus.Report{Snapshot: snapshot(5000)})
	require.NoError(t, err)
	assert.False(t, written)

	other := schema.Ref{Namespace: "media", Name: "talos", UID: "7d1b8f6e-52a4-4a8e-8f0e-3f1f6f3f9a20"}
	_, err = g.pub.Publish(t.Context(), other, livetvstatus.Report{Snapshot: snapshot(469)})
	require.NoError(t, err)
	rec, ok, err = livetvstatus.Read(t.Context(), g.r, other.UID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Zero(t, rec.ChannelsDropped)
	assert.Len(t, rec.Snapshot.Channels, 469)
	// Each record written says what it left out, so a cut is counted.
	assert.Positive(t, cuts["argon"])
	assert.Contains(t, cuts, "talos")
	assert.Zero(t, cuts["talos"])
}

// TestARecordRoundTrips: what the executor publishes is what the manager
// reads, field for field, and the record names its provider the way the
// manager's record source decodes one.
func TestARecordRoundTrips(t *testing.T) {
	g := newRig(t)
	s := snapshot(4)
	s.Account = livetvstatus.AccountState{Status: "Active", ExpiresAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), MaxConnections: 2, Active: 1}
	s.Plex = livetvstatus.PlexState{LineupID: "lineup-a", Title: "A", Stations: 400, Loaded: true}
	s.GuideSources = livetvstatus.GuideSourcesState{Lineups: 1, Stations: 400, Grids: 4, Error: "held"}
	s.GuideHash, s.Plan = "cc", "plan-digest"
	_, err := g.pub.Publish(t.Context(), provider, livetvstatus.Report{Snapshot: s})
	require.NoError(t, err)

	rec, ok, err := livetvstatus.Read(t.Context(), g.r, uid)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, s, rec.Snapshot)
	assert.Equal(t, g.now, rec.ObservedAt)
	assert.NotEmpty(t, rec.Digest)
	require.NotNil(t, rec.Item)
	assert.Equal(t, schema.ItemRef{Kind: livetvstatus.Kind, Ref: provider}, *rec.Item)

	item, state, ok := recordsource.ItemHeaderDecoder(g.stored(t))
	require.True(t, ok, "the manager's record source cannot read which provider the record names")
	assert.Equal(t, schema.ItemRef{Kind: livetvstatus.Kind, Ref: provider}, item)
	assert.Equal(t, records.StateAnswered, state)

	_, ok, err = livetvstatus.Read(t.Context(), g.r, "no-such-provider")
	require.NoError(t, err)
	assert.False(t, ok, "a provider nothing was published for has no record")
}
