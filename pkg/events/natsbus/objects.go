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

package natsbus

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/objects"
)

// defaultTopology is events.Default(), built once: the object store specs a
// bus that never ensured a topology (an agent, markers) binds with.
var defaultTopology = sync.OnceValue(events.Default)

// objectStoreSpec is bucket's spec in the topology this bus ensured, else in
// the default topology every agent awaits; a spec of its name alone for a
// bucket in neither.
func (b *Bus) objectStoreSpec(bucket string) events.ObjectStoreSpec {
	b.mu.Lock()
	top := b.topology
	b.mu.Unlock()
	if spec, ok := top.ObjectStore(bucket); ok {
		return spec
	}
	if spec, ok := defaultTopology().ObjectStore(bucket); ok {
		return spec
	}
	return events.ObjectStoreSpec{Name: bucket}
}

// WithBlobs is where the bus's object stores keep their bytes (ADR-0029);
// pkg/busconn passes the S3 CLUSTARR_S3_ENDPOINT names. Without it every
// object store method is events.ErrNoBlobStore.
func WithBlobs(blobs events.BlobStore) Option {
	return func(o *options) { o.blobs = blobs }
}

// ObjectStore binds bucket: its records in the KV bucket
// events.ObjectIndexBucket(bucket), created by Ensure, its bytes in the
// bus's BlobStore (ADR-0029).
func (b *Bus) ObjectStore(bucket string) events.ObjectStore {
	return b.objectStore(bucket)
}

func (b *Bus) objectStore(bucket string) *objects.Store {
	return objects.New(b.objectStoreSpec(bucket), b.KV(events.ObjectIndexBucket(bucket)), b.opts.blobs)
}

// ensureBlobBuckets creates every object store's blob bucket, before Ensure
// creates its index: an index that exists names a bucket that does. A bus
// with no BlobStore ensures the indexes alone.
func (b *Bus) ensureBlobBuckets(ctx context.Context, t events.Topology) error {
	if b.opts.blobs == nil {
		return nil
	}
	for _, o := range t.ObjectStores {
		if err := b.opts.blobs.EnsureBucket(ctx, o.Name); err != nil {
			return fmt.Errorf("natsbus: ensure the blob bucket of object store %s: %w", o.Name, err)
		}
	}
	return nil
}

var _ events.ObjectStoreAdmin = (*Bus)(nil)

// PurgeOrphanBlobs is events.ObjectStoreAdmin's purge (objects.Store).
func (b *Bus) PurgeOrphanBlobs(ctx context.Context, bucket string, grace time.Duration) (events.OrphanPurge, error) {
	return b.objectStore(bucket).PurgeOrphanBlobs(ctx, grace) //nolint:wrapcheck // objects names the bucket
}
