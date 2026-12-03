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

package events

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Segment detection (spec 2026-10-01): plans and analysis tasks ride the
// markers work stream; raw results and fingerprints are kept on file storage,
// since only re-analysis rebuilds them. A result is a clustarr-segments
// record cmd/markers writes by compare-and-swap (loop spec §4.12), so no
// result durable is left on the stream.
func TestSegmentsTopology(t *testing.T) {
	top := Default()
	require.NoError(t, top.Validate())

	for _, c := range []struct {
		name, filter string
		maxAck       int
	}{
		{ConsumerCatalogSegmentsPlan, FilterCatalogSegmentsPlan, 8},
		// A pod per node, up to AutoscaleReplicaCeiling nodes of up to
		// PerNodeSlotsCeiling slots (agentdomain.Domain.PerNode).
		{ConsumerMarkersAnalyze, FilterCatalogSegmentsAnalyze, AutoscaleReplicaCeiling * PerNodeSlotsCeiling},
	} {
		spec, ok := top.Consumer(c.name)
		require.True(t, ok, c.name)
		assert.Equal(t, StreamWorkMarkers, spec.Stream, c.name)
		assert.Equal(t, []string{c.filter}, spec.Filters, c.name)
		assert.Equal(t, c.maxAck, spec.MaxAckPending, c.name)
	}
	analyze, _ := top.Consumer(ConsumerMarkersAnalyze)
	assert.Equal(t, 30*time.Minute, analyze.AckWait, "a season task runs up to 30 min, with heartbeats")
	assert.Equal(t, 1, analyze.Slots)

	var onMarkers []string
	for _, c := range top.Consumers {
		if c.Stream == StreamWorkMarkers {
			onMarkers = append(onMarkers, c.Name)
		}
	}
	assert.ElementsMatch(t, []string{ConsumerCatalogMarkers, ConsumerCatalogSegmentsPlan, ConsumerMarkersAnalyze}, onMarkers,
		"the segment-result durable is gone: results are records")
	assert.Empty(t, top.Retired, "the cold cutover deletes the old durables; nothing is retired")

	assert.Equal(t, "clustarr.work.markers.plan.normal.media-dexter-s01", WorkSegmentsPlanSubject("media/dexter-s01"))
	assert.Equal(t, "clustarr.work.markers.analyze.normal.k", WorkSegmentsAnalyzeSubject("k"))
	assert.Equal(t, "clustarr.work.markers.markers.normal.k", WorkMarkersSubject("k"))
	markers, _ := top.Consumer(ConsumerCatalogMarkers)
	assert.Equal(t, StreamWorkMarkers, markers.Stream, "TheIntroDB's tasks, rescheduled by the thousand to an allowance reset, live beside the segment work")
	_, err := ScheduleSubject(WorkSegmentsPlanSubject("media/dexter-s01"))
	require.NoError(t, err, "a plan is scheduled 5 min ahead")

	var bucket *BucketSpec
	for i := range top.Buckets {
		if top.Buckets[i].Name == BucketSegments {
			bucket = &top.Buckets[i]
		}
	}
	require.NotNil(t, bucket, BucketSegments)
	assert.True(t, bucket.Durable)
	assert.True(t, bucket.Records, "clustarr-segments is a records bucket that keeps its records (loop spec §4.3)")
	assert.Zero(t, bucket.TTL)
	assert.EqualValues(t, 128*MiB, bucket.MaxBytes)
	assert.EqualValues(t, 16*KiB, bucket.MaxValueSize)

	var store *ObjectStoreSpec
	for i := range top.ObjectStores {
		if top.ObjectStores[i].Name == ObjectStoreFingerprints {
			store = &top.ObjectStores[i]
		}
	}
	require.NotNil(t, store, ObjectStoreFingerprints)
	assert.Equal(t, StorageFile, store.Storage)
	assert.EqualValues(t, 2*GiB, store.MaxBytes)
	assert.True(t, store.Cache, "a cache: evicted when nearly full, never left refusing writes at its limit")
	assert.Equal(t, 90*24*time.Hour, store.MaxAge)
	assert.Equal(t, 90*24*time.Hour, KeyValueConfig(store.IndexBucket()).TTL, "Ensure creates its index with the age limit")
}

// Segment work and TheIntroDB's rescheduled tasks run to thousands of
// messages: on single-node NATS they once filled catalog's 7 MiB memory
// work stream, whose discard-oldest then dropped catalog's own searches
// and grabs (2026-10-01). Their stream stays on file, at full size, outside
// the memory budget.
func TestMarkersStreamStaysOnFileOnASingleNode(t *testing.T) {
	var full, single StreamSpec
	for _, s := range Default().Streams {
		if s.Name == StreamWorkMarkers {
			full = s
		}
	}
	for _, s := range Default().ForSingleNode().Streams {
		if s.Name == StreamWorkMarkers {
			single = s
		}
	}
	require.Equal(t, StreamWorkMarkers, single.Name)
	assert.Equal(t, StorageFile, single.Storage)
	assert.EqualValues(t, 256*MiB, single.MaxBytes)
	assert.Equal(t, full.MaxBytes, single.MaxBytes)
	assert.Equal(t, 1, single.Replicas)
	assert.True(t, single.AllowMsgSchedules)
	assert.Equal(t, []string{FilterWorkMarkers}, single.Subjects)
}
