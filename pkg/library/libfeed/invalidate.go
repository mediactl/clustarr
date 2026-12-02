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

package libfeed

import (
	"context"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/bytecache"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// InvalidatorConsumer names the byte cache's followers in the feed's counts.
const InvalidatorConsumer = "bytecache"

// invalidatorRetry is how long a kind's follower waits after a failed read
// of its head before it asks again.
const invalidatorRetry = time.Second

// Invalidator keeps the manager's byte cache by every library kind's change
// feed (the ADR-0025 batch, E4): each kind is armed once its feed is
// followed from the head, each write invalidates its object, and a feed
// found behind its trim purges the kind. A kind is disarmed when its follow
// ends, so the cache takes no fill no feed would correct.
type Invalidator struct {
	Store *library.Store
	Cache *bytecache.Cache
	// Poll is the feed's fallback read; zero is the store's default.
	Poll time.Duration
}

// Start follows every kind until ctx ends.
func (v *Invalidator) Start(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "library.feed")
	var wg sync.WaitGroup
	for _, sch := range v.Store.Schemas().Sorted() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v.run(ctx, sch)
		}()
	}
	wg.Wait()
	return nil
}

func (v *Invalidator) run(ctx context.Context, sch *library.Schema) {
	kind := sch.GVK.Kind
	defer v.Cache.Disarm(kind)
	// The head is read before the kind is armed: every write after it is
	// delivered, and a fill begun after the arm reads every write up to it.
	var head int64
	for {
		var err error
		if head, err = v.Store.Head(ctx, sch); err == nil {
			break
		}
		logging.FromContext(ctx).Error("libfeed: the byte cache's follower could not read the feed's head", "kind", kind, "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(invalidatorRetry):
		}
	}
	v.Cache.Arm(kind)
	f := &Follower{
		Store: v.Store, Schema: sch, Consumer: InvalidatorConsumer, Poll: v.Poll,
		Handle: func(_ context.Context, changes []library.Change, _ int64) error {
			for _, c := range changes {
				version := c.Version
				if c.Op == 'D' {
					version = bytecache.Deleted
				}
				v.Cache.Invalidate(kind, c.Namespace, c.Name, version)
			}
			return nil
		},
		// The head first, then the purge: a write the follow lost is
		// committed before the purge, so a fill begun after it reads it.
		Expired: func(ctx context.Context) (int64, error) {
			head, err := v.Store.Head(ctx, sch)
			if err != nil {
				return 0, err
			}
			v.Cache.Purge(kind)
			return head, nil
		},
	}
	f.Run(ctx, head)
}
