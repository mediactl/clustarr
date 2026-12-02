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
)

// Follower follows one kind's feed from a cursor until its context ends.
type Follower struct {
	Store  *library.Store
	Schema *library.Schema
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
	for {
		for ctx.Err() == nil {
			changes, next, err := f.Store.Changes(ctx, f.Schema, cursor)
			if apierrors.IsResourceExpired(err) {
				if cursor, err = f.Expired(ctx); err != nil {
					log.Error("the feed's catch-up failed; it is tried again", "kind", f.Schema.GVK.Kind, "err", err)
					break
				}
				continue
			}
			if err != nil {
				if ctx.Err() == nil {
					log.Error("reading the feed failed; it is read again", "kind", f.Schema.GVK.Kind, "err", err)
				}
				break
			}
			if next == cursor && len(changes) == 0 {
				if f.Idle != nil {
					f.Idle()
				}
				break
			}
			if err := f.Handle(ctx, changes, next); err != nil {
				if ctx.Err() == nil {
					log.Error("a window of the feed was not taken; it is read again", "kind", f.Schema.GVK.Kind, "err", err)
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
