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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
)

// TestObjectStoresCarryTheirKeyScheme: every object store records its key
// scheme and the version of its objects' metadata set in the bucket's own
// metadata, which Ensure writes (artwork design §B.2 as amended 2026-10-07,
// ADR-0021 §2): the scheme, not a claim that any backfill finished.
func TestObjectStoresCarryTheirKeyScheme(t *testing.T) {
	want := map[string]map[string]string{
		events.BucketArtwork: {
			events.BucketMetaKeyKeyScheme: events.ArtworkKeyScheme,
			events.ArtworkMetaKeyVersion:  events.ArtworkMetaVersion,
		},
		events.ObjectStoreFingerprints: {
			events.BucketMetaKeyKeyScheme: events.FingerprintKeyScheme,
			events.ObjectMetaKeyVersion:   events.FingerprintMetaVersion,
		},
		events.BucketLiveTV: {
			events.BucketMetaKeyKeyScheme: events.LiveTVKeyScheme,
			events.ObjectMetaKeyVersion:   events.LiveTVMetaVersion,
		},
		events.BucketRecommendModels: {
			events.BucketMetaKeyKeyScheme: events.RecommendModelsKeyScheme,
			events.ObjectMetaKeyVersion:   events.RecommendModelsMetaVersion,
		},
		events.BucketPayloads: {
			events.BucketMetaKeyKeyScheme: events.PayloadsKeyScheme,
			events.ObjectMetaKeyVersion:   events.PayloadsMetaVersion,
		},
	}
	got := map[string]bool{}
	for _, o := range events.Default().ObjectStores {
		got[o.Name] = true
		assert.Equal(t, want[o.Name], o.Metadata, o.Name)
		cfg := events.KeyValueConfig(o.IndexBucket())
		assert.Equal(t, o.Metadata, cfg.Metadata, "%s: its index carries the store's metadata", o.Name)
		cfg.Metadata[events.BucketMetaKeyKeyScheme] = "changed"
		assert.Equal(t, want[o.Name][events.BucketMetaKeyKeyScheme], o.Metadata[events.BucketMetaKeyKeyScheme],
			"%s: the index's config copies the map, so a caller's edit never reaches the topology", o.Name)
	}
	assert.Len(t, got, len(want))
}

// TestValidateRefusesAChunkOverOneMiB is ADR-0020 §5: a chunk is at most an
// eighth of the servers' 8 MiB max_payload, a store's and a Put's alike;
// artwork writes 1 MiB chunks and the fingerprints keep nats.go's default.
// TestAnObjectStoreIsItsIndexAndItsBlobBucket: ADR-0029. Every object
// store's index is a durable, single-history KV bucket named after it that
// ages records out at the store's MaxAge, and a topology lists it among its
// KV buckets, so agents await it like any bucket.
func TestAnObjectStoreIsItsIndexAndItsBlobBucket(t *testing.T) {
	top := events.Default()
	require.NoError(t, top.Validate())
	objects := map[string]bool{}
	for _, o := range top.Objects() {
		objects[o.String()] = true
	}
	for _, o := range top.ObjectStores {
		b := o.IndexBucket()
		assert.Equal(t, o.Name+"-index", b.Name)
		assert.True(t, b.Durable, "%s: a record lost with NATS would orphan its bytes", o.Name)
		assert.EqualValues(t, 1, b.History, o.Name)
		assert.Equal(t, o.MaxAge, b.TTL, o.Name)
		assert.Equal(t, o.Replicas, b.Replicas, o.Name)
		assert.True(t, objects["kv "+b.Name], "%s: its index is a topology object", o.Name)
	}
	single := top.ForSingleNode()
	for _, o := range single.ObjectStores {
		assert.Equal(t, 1, o.Replicas, o.Name)
		assert.Equal(t, events.StorageFile, o.IndexBucket().Storage, "%s: its index stays on file", o.Name)
	}
}

// TestValidateRefusesAnObjectStoreNameS3Refuses: a store's name is its S3
// bucket's, and its index must not shadow a declared bucket.
func TestValidateRefusesAnObjectStoreNameS3Refuses(t *testing.T) {
	for _, name := range []string{"ab", "Clustarr-artwork", "clustarr.artwork", "-clustarr", "clustarr_artwork"} {
		top := events.Default()
		top.ObjectStores = append(top.ObjectStores, events.ObjectStoreSpec{Name: name})
		err := top.Validate()
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "S3 bucket", name)
	}
	top := events.Default()
	top.Buckets = append(top.Buckets, events.BucketSpec{Name: events.ObjectIndexBucket(events.BucketArtwork), History: 1})
	err := top.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "also a declared bucket")
}
