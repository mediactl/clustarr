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
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// The hollow-record guard: a pass that would remove at least
// hollowGuardMin records, and more than one in hollowGuardShare of them,
// removes none. A blob store that lists less than it holds -- a filer
// started with an empty store, still learning its peers' -- would otherwise
// have every record removed, and every writer would write its object again.
const (
	hollowGuardMin   = 100
	hollowGuardShare = 4
)

// PurgeOrphanBlobs is events.ObjectStoreAdmin's purge of one store:
//
//   - a blob no record names, written more than grace ago (a Put writes its
//     blob before its record), is deleted -- unless it was written before
//     the index was created: an index lost and created again names none of
//     the bytes, and those are kept and counted;
//   - a record older than grace whose blob the store neither lists nor
//     reads is deleted (by compare-and-swap), so its writer finds the
//     object missing and writes it again.
func (s *Store) PurgeOrphanBlobs(ctx context.Context, grace time.Duration) (events.OrphanPurge, error) {
	out := events.OrphanPurge{Bucket: s.name}
	if err := s.usable(); err != nil {
		return out, err
	}
	st, err := s.index.Status(ctx)
	if err != nil {
		return out, fmt.Errorf("objects: purge %s: %w", s.name, err)
	}
	all, err := s.entries(ctx)
	if err != nil {
		return out, err
	}
	named := make(map[string]bool, len(all))
	for _, e := range all {
		named[e.rec.Blob] = true
	}
	now := s.now()
	held := make(map[string]bool, len(all))
	var errs []error
	err = s.blobs.ListBlobs(ctx, s.name, func(b events.BlobInfo) error {
		held[b.Key] = true
		if named[b.Key] || now.Sub(b.ModTime) < grace {
			return nil
		}
		if b.ModTime.Before(st.Created) {
			out.Kept++
			return nil
		}
		if err := s.blobs.DeleteBlob(ctx, s.name, b.Key); err != nil {
			errs = append(errs, fmt.Errorf("delete blob %s: %w", b.Key, err))
			return nil
		}
		out.Blobs++
		out.Bytes += uint64(max(b.Size, 0))
		return nil
	})
	if err != nil {
		return out, fmt.Errorf("objects: purge %s: list its blobs: %w", s.name, err)
	}
	metrics.ObjectOrphanBlobsPurgedTotal.WithLabelValues(s.name).Add(float64(out.Blobs))
	metrics.ObjectOrphanBytesPurgedTotal.WithLabelValues(s.name).Add(float64(out.Bytes))
	if out.Kept > 0 {
		logging.FromContext(ctx).Warn("objects: blobs no record names were written before the index was created; kept",
			"bucket", s.name, "blobs", out.Kept, "indexCreated", st.Created)
	}

	var hollow []entry
	for _, e := range all {
		if !held[e.rec.Blob] && now.Sub(e.at) >= grace {
			hollow = append(hollow, e)
		}
	}
	if len(hollow) >= hollowGuardMin && len(hollow)*hollowGuardShare > len(all) {
		logging.FromContext(ctx).Warn("objects: the blob store lists too few of the blobs the index names to remove records on its word; removing none",
			"bucket", s.name, "hollow", len(hollow), "records", len(all))
		return out, errors.Join(errs...)
	}
	for _, e := range hollow {
		// The listing may trail a write another filer took: read the blob
		// itself before the record goes.
		if rc, err := s.blobs.GetBlob(ctx, s.name, e.rec.Blob); err == nil {
			_ = rc.Close()
			continue
		} else if !errors.Is(err, events.ErrObjectNotFound) {
			errs = append(errs, fmt.Errorf("read blob %s: %w", e.rec.Blob, err))
			continue
		}
		err := s.index.DeleteRevision(ctx, e.key, e.rev)
		if errors.Is(err, events.ErrRevisionMismatch) {
			continue // written again meanwhile
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("delete the record of %s: %w", e.name, err))
			continue
		}
		out.Records++
		logging.FromContext(ctx).Warn("objects: removed a record whose blob the store does not hold",
			"bucket", s.name, "object", e.name, "blob", e.rec.Blob)
	}
	metrics.ObjectHollowRecordsRemovedTotal.WithLabelValues(s.name).Add(float64(out.Records))
	return out, errors.Join(errs...)
}
