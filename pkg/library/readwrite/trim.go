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

package readwrite

import (
	"context"
	"time"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

const (
	// FeedRetention is how long a change stays in the library's feed. A
	// watcher further behind than this lists again, which costs one read of
	// its kind; nothing is lost.
	FeedRetention = time.Hour
	// trimInterval is how often the leader trims the feed.
	trimInterval = 10 * time.Minute
	// notifySampleInterval is how often the leader samples the
	// notification queue's usage.
	notifySampleInterval = 30 * time.Second
)

// TrimFeed trims the library's change feed until ctx ends: the manager's
// leader's, since one trimmer is enough and the trim is a write.
func TrimFeed(ctx context.Context, store *library.Store) error {
	ctx = logging.Subsystem(ctx, "library.feed")
	log := logging.FromContext(ctx)
	t := time.NewTicker(trimInterval)
	defer t.Stop()
	for {
		if err := store.Trim(ctx, FeedRetention); err != nil && ctx.Err() == nil {
			log.Warn("trimming the library's change feed failed; it is tried again", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// SampleNotifyQueue reports the library database's LISTEN/NOTIFY queue
// usage (clustarr_library_notify_queue_usage_ratio) every 30 s until ctx
// ends: the leader's, since the queue is the database's, not a replica's.
// A listener that stops reading holds the queue's tail; the queue fills
// behind it, slowing every notifying commit and failing them all once full
// (measured 2026-12-03: a stalled listener made each write 6-10 times
// slower). ClustarrLibraryNotifyQueueBacklog alerts on it.
func SampleNotifyQueue(ctx context.Context, store *library.Store) error {
	ctx = logging.Subsystem(ctx, "library.feed")
	log := logging.FromContext(ctx)
	t := time.NewTicker(notifySampleInterval)
	defer t.Stop()
	for {
		usage, err := store.NotifyQueueUsage(ctx)
		switch {
		case err == nil:
			metrics.LibraryNotifyQueueUsage.WithLabelValues().Set(usage)
		case ctx.Err() == nil:
			log.Warn("sampling the library's notification queue failed; it is tried again", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}
