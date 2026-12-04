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

// Package libfeed follows a library kind's change feed (pkg/library's
// Changes): the leader's indexer reads it (the ADR-0025 batch, B2), and the
// manager's feed sources will (E1).
package libfeed

import (
	"context"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// Follower follows one kind's feed from a cursor until its context ends.
type Follower struct {
	Store  *library.Store
	Schema *library.Schema
	// Consumer names the follower in its catch-up count and its logs
	// (clustarr_library_feed_catchups_total's consumer).
	Consumer string
	// Poll is the fallback read when no notification comes; zero is
	// library.DefaultPollInterval.
	Poll time.Duration
	// Handle takes each window of changes and the cursor the read reached;
	// an error leaves the cursor where it was, to be read again.
	Handle func(ctx context.Context, changes []library.Change, next int64) error
	// Expired catches up by other means when the feed answers that the
	// cursor is behind its trim (or the table behind the cursor), and
	// answers the cursor to follow from.
	Expired func(ctx context.Context) (int64, error)
	// Idle, when set, is called each time a read reaches the head.
	Idle func()
	// KeysOnly reads each change's key, version and op with no body
	// (Store.ChangeKeys).
	KeysOnly bool
}

// Run follows the feed from cursor: at each write notification and every
// poll it reads every window to the head. An error is logged and read again
// at the next wake: it never ends the follow before ctx does.
func (f *Follower) Run(ctx context.Context, cursor int64) {
	log := logging.FromContext(ctx)
	wake, stop := f.Store.Subscribe(f.Schema.GVK.Kind)
	defer stop()
	poll := f.Poll
	if poll <= 0 {
		poll = library.DefaultPollInterval
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	read := f.Store.Changes
	if f.KeysOnly {
		read = f.Store.ChangeKeys
	}
	// The follower's lag (H2): since its last read that reached the head.
	lag := metrics.LibraryFeedLag.WithLabelValues(f.Schema.GVK.Kind, f.Consumer)
	atHead := time.Now()
	for {
		for ctx.Err() == nil {
			changes, next, err := read(ctx, f.Schema, cursor)
			if err != nil || next != cursor || len(changes) > 0 {
				lag.Set(time.Since(atHead).Seconds())
			}
			if apierrors.IsResourceExpired(err) {
				// Behind the trim: never skipped silently (the ADR-0025
				// batch, A1-2). Counted when the catch-up begins, so one
				// that keeps failing still shows.
				metrics.LibraryFeedCatchups.WithLabelValues(f.Schema.GVK.Kind, f.Consumer, "expired").Inc()
				log.Info("the cursor is behind the feed's trim; catching up by version", "kind", f.Schema.GVK.Kind, "consumer", f.Consumer, "cursor", cursor)
				caught, err := f.Expired(ctx)
				if err != nil {
					log.Error("the feed's catch-up failed; it is tried again", "kind", f.Schema.GVK.Kind, "consumer", f.Consumer, "err", err)
					break
				}
				if caught == cursor {
					// The catch-up reached no further (the head is behind the
					// cursor, as after a failover that lost commits): read
					// again at the next wake, not at once, or this loop spins.
					break
				}
				cursor = caught
				continue
			}
			if err != nil {
				if ctx.Err() == nil {
					log.Error("reading the feed failed; it is read again", "kind", f.Schema.GVK.Kind, "consumer", f.Consumer, "err", err)
				}
				break
			}
			if next == cursor && len(changes) == 0 {
				atHead = time.Now()
				lag.Set(0)
				if f.Idle != nil {
					f.Idle()
				}
				break
			}
			if err := f.Handle(ctx, changes, next); err != nil {
				if ctx.Err() == nil {
					// The error names the change that failed; a change that
					// never succeeds holds the kind here, and the consumer's
					// lag shows it.
					log.Error("a window of the feed was not taken; it is read again", "kind", f.Schema.GVK.Kind, "consumer", f.Consumer, "cursor", cursor, "err", err)
				}
				break
			}
			cursor = next
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
		}
	}
}
