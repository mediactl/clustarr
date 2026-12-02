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

package segmentplan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jonboulle/clockwork"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// Sweeper deletes the clustarr-segments record of a MediaFile that is gone
// (loop spec §4.11): the bucket's TTL is 0, so nothing else does. It lives
// here, not in app/catalog/segmenting, which F3.4 deletes (D-F3-2).
//
// The delete is the event (the ADR-0025 batch, E7): a MediaFile's delete
// from its change feed, through a follower whose position holds each
// delete through its grace, removes the file's record; the whole sweep runs
// only at the follower's first start or after it fell behind the feed's
// trim -- never on a clock.
type Sweeper struct {
	KV     events.KV
	Reader client.Reader // the manager's client, with mfindex.UID: the whole sweep's
	// Library and Positions follow the MediaFiles' deletes.
	Library   *library.Store
	Positions libfeed.Positions
	// Grace is how long after a file's delete its record goes, past an
	// analysis in flight at the delete; zero is DefaultGrace.
	Grace time.Duration
	Clock clockwork.Clock
}

// DefaultGrace is Sweeper.Grace's default.
const DefaultGrace = 30 * time.Minute

// Run follows the MediaFiles' deletes until ctx ends; it is added
// k8s.LeaderOnly.
func (s *Sweeper) Run(ctx context.Context) error {
	sch := s.Library.Schemas().For(catalogv1alpha1.GroupVersion.WithKind("MediaFile"))
	if sch == nil {
		return fmt.Errorf("segmentplan: MediaFile is no library kind")
	}
	grace := s.Grace
	if grace <= 0 {
		grace = DefaultGrace
	}
	return libfeed.RunDeletes(ctx, libfeed.DeleteOptions{
		Store: s.Library, Schema: sch, Source: libfeed.DeleteSource("segments", "MediaFile"), Positions: s.Positions,
		Grace: grace, Clock: s.Clock,
		Handle: func(ctx context.Context, d libfeed.Deleted) error { return s.OnDelete(ctx, d.UID) },
		Sweep: func(ctx context.Context) error {
			n, err := s.Sweep(ctx)
			if n > 0 {
				logging.FromContext(ctx).Info("segmentplan: deleted the segments records of files that are gone", "records", n)
			}
			return err
		},
	})
}

// OnDelete deletes the record of the file uid: idempotent, a record
// already gone is no error.
func (s *Sweeper) OnDelete(ctx context.Context, uid types.UID) error {
	if uid == "" {
		return nil
	}
	if err := s.KV.Delete(ctx, events.KVKeyToken(string(uid))); err != nil && !errors.Is(err, events.ErrKeyNotFound) {
		return fmt.Errorf("segmentplan: delete the segments record of %s: %w", uid, err)
	}
	return nil
}

// Sweep deletes, at the revision it read, each record whose UID (v2: its
// File.UID; v1: its key, ParseKVKeyToken) no MediaFile in the cache has.
func (s *Sweeper) Sweep(ctx context.Context) (int, error) {
	keys, err := s.KV.Keys(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, k := range keys {
		e, err := s.KV.Get(ctx, k)
		if errors.Is(err, events.ErrKeyNotFound) {
			continue
		}
		if err != nil {
			return n, err
		}
		uid, err := events.ParseKVKeyToken(k)
		var r struct {
			File schema.Ref `json:"file"`
		}
		if json.Unmarshal(e.Value, &r) == nil && r.File.UID != "" {
			uid, err = r.File.UID, nil
		}
		if err != nil {
			continue // not a record key: never guess
		}
		var files catalogv1alpha1.MediaFileList
		if err := s.Reader.List(ctx, &files, client.MatchingFields{mfindex.UID: uid}, client.UnsafeDisableDeepCopy); err != nil {
			return n, err
		}
		if len(files.Items) > 0 {
			continue
		}
		switch err := s.KV.DeleteRevision(ctx, k, e.Revision); {
		case errors.Is(err, events.ErrRevisionMismatch):
			continue // written since it was read: its writer knows a file we do not yet
		case err != nil:
			return n, err
		}
		n++
	}
	return n, nil
}
