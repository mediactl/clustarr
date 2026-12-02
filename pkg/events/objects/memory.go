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

package objects

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
)

// MemoryBlobs is an events.BlobStore in memory: membus's, and natsbus's in a
// test that runs no S3.
type MemoryBlobs struct {
	now func() time.Time

	mu      sync.Mutex
	buckets map[string]map[string]memBlob
}

type memBlob struct {
	data []byte
	at   time.Time
}

var _ events.BlobStore = (*MemoryBlobs)(nil)

// NewMemoryBlobs is an empty MemoryBlobs whose blobs are stamped by now
// (time.Now when nil).
func NewMemoryBlobs(now func() time.Time) *MemoryBlobs {
	if now == nil {
		now = time.Now
	}
	return &MemoryBlobs{now: now, buckets: map[string]map[string]memBlob{}}
}

// EnsureBucket creates bucket when it does not exist.
func (m *MemoryBlobs) EnsureBucket(_ context.Context, bucket string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.buckets[bucket]; !ok {
		m.buckets[bucket] = map[string]memBlob{}
	}
	return nil
}

func (m *MemoryBlobs) bucket(bucket string) (map[string]memBlob, error) {
	b, ok := m.buckets[bucket]
	if !ok {
		return nil, fmt.Errorf("objects: blob bucket %s: %w", bucket, events.ErrBucketNotFound)
	}
	return b, nil
}

// PutBlob reads r to its end and keeps it under key.
func (m *MemoryBlobs) PutBlob(ctx context.Context, bucket, key string, r io.Reader, _ int64, _ string) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("objects: read the blob %s/%s: %w", bucket, key, err)
	}
	if err := ctx.Err(); err != nil {
		return err //nolint:wrapcheck // the caller's own context
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := m.bucket(bucket)
	if err != nil {
		return err
	}
	b[key] = memBlob{data: data, at: m.now()}
	return nil
}

// GetBlob returns key's bytes.
func (m *MemoryBlobs) GetBlob(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err //nolint:wrapcheck // the caller's own context
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := m.bucket(bucket)
	if err != nil {
		return nil, err
	}
	blob, ok := b[key]
	if !ok {
		return nil, fmt.Errorf("objects: blob %s/%s: %w", bucket, key, events.ErrObjectNotFound)
	}
	return io.NopCloser(bytes.NewReader(blob.data)), nil
}

// DeleteBlob removes key.
func (m *MemoryBlobs) DeleteBlob(_ context.Context, bucket, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := m.bucket(bucket)
	if err != nil {
		return err
	}
	delete(b, key)
	return nil
}

// ListBlobs calls fn with every blob of bucket, by key.
func (m *MemoryBlobs) ListBlobs(ctx context.Context, bucket string, fn func(events.BlobInfo) error) error {
	m.mu.Lock()
	b, err := m.bucket(bucket)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	list := make([]events.BlobInfo, 0, len(b))
	for k, v := range b {
		list = append(list, events.BlobInfo{Key: k, Size: int64(len(v.data)), ModTime: v.at})
	}
	m.mu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].Key < list[j].Key })
	for _, bi := range list {
		if err := ctx.Err(); err != nil {
			return err //nolint:wrapcheck // the caller's own context
		}
		if err := fn(bi); err != nil {
			return err
		}
	}
	return nil
}

// Keys lists bucket's blob keys, sorted: a test's look at what is stored.
func (m *MemoryBlobs) Keys(bucket string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.buckets[bucket]))
	for k := range m.buckets[bucket] {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
