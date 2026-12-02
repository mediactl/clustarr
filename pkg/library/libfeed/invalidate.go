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
//
// It fails closed (the architect's H2): it reads keys alone, so no body can
// stall it, and a kind whose last good read is older than Stale is
// disarmed and purged -- every Get of it reads the store -- until a read
// reaches the head again and arms it.
type Invalidator struct {
	Store *library.Store
	Cache *bytecache.Cache
	// Poll is the feed's fallback read; zero is invalidatorPoll.
	Poll time.Duration
	// Stale is how old a kind's last good read may be before the kind is
	// disarmed; zero is invalidatorStale.
	Stale time.Duration
}

// invalidatorPoll and invalidatorStale are the Invalidator's defaults: a
// read every 5 s even with no write, so a kind's last good read is never
// older than its stale bound while its reads succeed.
const (
	invalidatorPoll  = 5 * time.Second
	invalidatorStale = 30 * time.Second
)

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
	poll, stale := v.Poll, v.Stale
	if poll <= 0 {
		poll = invalidatorPoll
	}
	if stale <= 0 {
		stale = invalidatorStale
	}
	var (
		mu     sync.Mutex
		lastOK = time.Now()
		armed  = true
	)
	v.Cache.Arm(kind)
	good := func(atHead bool) {
		mu.Lock()
		defer mu.Unlock()
		lastOK = time.Now()
		if atHead && !armed {
			// The read reached the head: every later write is delivered,
			// so the kind takes fills again.
			v.Cache.Arm(kind)
			armed = true
			logging.FromContext(ctx).Info("libfeed: the byte cache's follower is at the head again; the kind is cached", "kind", kind)
		}
	}
	go func() {
		check := time.NewTicker(poll)
		defer check.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-check.C:
			}
			mu.Lock()
			if armed && time.Since(lastOK) > stale {
				v.Cache.Disarm(kind)
				armed = false
				logging.FromContext(ctx).Warn("libfeed: the byte cache's follower has read nothing good in its bound; the kind is read from the store until it recovers",
					"kind", kind, "since", time.Since(lastOK).Round(time.Second).String())
			}
			mu.Unlock()
		}
	}()
	f := &Follower{
		Store: v.Store, Schema: sch, Consumer: InvalidatorConsumer, Poll: poll, KeysOnly: true,
		Handle: func(_ context.Context, changes []library.Change, _ int64) error {
			for _, c := range changes {
				version := c.Version
				if c.Op == 'D' {
					version = bytecache.Deleted
				}
				v.Cache.Invalidate(kind, c.Namespace, c.Name, version)
			}
			good(false)
			return nil
		},
		Idle: func() { good(true) },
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
