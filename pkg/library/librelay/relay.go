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

// Package librelay relays the library store's change feed to the bus
// (events.StreamLibrary): one message per change, for whatever runs outside
// the manager (the data service design's §5, phase 5; owner, 2026-12-03).
//
// The feed (library.change: an entry per write, made by each kind table's
// trigger, in commit order per kind, the NOTIFY a wake-up only) stays the
// one source of order; the relay is one more of its followers, the leader's
// alone. Each kind is followed from a position recorded in library.cursor
// under "relay/<Kind>", so a restart or a new leader resumes where the last
// left off. A change is published under a Msg-Id of its kind and sequence
// (events.MsgIDForLibraryChange): what is published again after a restart
// -- at most the recording period's worth -- is absorbed in the stream's
// duplicate window, and a consumer is idempotent besides, since a message
// says what changed and to what version, never the object.
//
// A kind whose feed was trimmed past the relay's position (the manager away
// longer than the feed's retention) is not skipped silently: a relist
// marker (schema.LibraryRelist, at the kind's head) tells every consumer to
// list the kind again, and the relay follows on from that head.
//
// The typed columns that name an event are relayed the same way from the
// event outbox, one message per move (events.go).
//
// A first start, with no position recorded, begins at the head: a consumer
// lists before it follows, so nothing before the relay existed is owed.
package librelay

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// Consumer names the relay among the feed's followers
// (clustarr_library_feed_lag_seconds{consumer="relay"}).
const Consumer = "relay"

// PositionSource is a kind's position's name in library.cursor.
func PositionSource(kind string) string { return "relay/" + kind }

// defaults.
const (
	// recordEvery is Relay.RecordEvery's default: what a restart publishes
	// again is at most this much of the feed, well inside the stream's
	// duplicate window.
	recordEvery = 10 * time.Second
	// retry is how long a kind waits after a failed read of its position or
	// head before it asks again.
	retry = time.Second
	// stopRecord bounds the last recording when the relay stops.
	stopRecord = 5 * time.Second
)

// Relay follows every library kind's feed and publishes each change. Run
// it on the manager's leader only: one publisher keeps each subject in the
// feed's order.
type Relay struct {
	Store *library.Store
	// Positions keeps each kind's position (readwrite.Progress).
	Positions libfeed.Positions
	Bus       events.Publisher
	// Source is the envelopes' Clustarr-Source, "manager@<version>".
	Source string
	// Poll is the feed's fallback read; zero is the store's default.
	Poll time.Duration
	// RecordEvery is how often a kind's position is written; zero is 10 s.
	RecordEvery time.Duration
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Start relays every kind until ctx ends.
func (r *Relay) Start(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "library.relay")
	var wg sync.WaitGroup
	for _, sch := range r.Store.Schemas().Sorted() {
		wg.Go(func() { r.run(ctx, sch) })
		if len(sch.EventColumns()) > 0 {
			wg.Go(func() { r.runEvents(ctx, sch) })
		}
	}
	wg.Wait()
	return nil
}

func (r *Relay) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// kind is one kind's relay: its cursor (the feed position every change
// before which is published) and what of it is recorded.
type kind struct {
	r        *Relay
	sch      *library.Schema
	source   string
	log      *slog.Logger
	cursor   int64
	recorded int64
	at       time.Time
}

func (r *Relay) run(ctx context.Context, sch *library.Schema) {
	k := &kind{
		r: r, sch: sch, source: PositionSource(sch.GVK.Kind),
		log: logging.FromContext(ctx).With("kind", sch.GVK.Kind),
	}
	from, ok := k.position(ctx)
	if !ok {
		return
	}
	k.cursor, k.recorded, k.at = from, from, r.now()
	every := r.RecordEvery
	if every <= 0 {
		every = recordEvery
	}
	f := &libfeed.Follower{
		Store: r.Store, Schema: sch, Consumer: Consumer, Poll: r.Poll, KeysOnly: true,
		Handle: func(ctx context.Context, changes []library.Change, next int64) error {
			for _, c := range changes {
				if err := k.publish(ctx, change(sch.GVK.Kind, c)); err != nil {
					return err
				}
			}
			k.cursor = next
			k.record(ctx, every)
			return nil
		},
		Idle:    func() { k.record(ctx, every) },
		Expired: k.relist,
	}
	f.Run(ctx, from)
	// The last position: what this leader published, so the next one
	// publishes again as little as it can.
	stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopRecord)
	defer cancel()
	k.record(stop, 0)
}

// position is where the kind's relay starts: its recorded position, or --
// on a first start -- the kind's head, recorded. ok is false when ctx
// ended first.
func (k *kind) position(ctx context.Context) (int64, bool) {
	for {
		from, found, err := k.r.Positions.Position(ctx, k.source)
		if err == nil && !found {
			if from, err = k.r.Store.Head(ctx, k.sch); err == nil {
				err = k.r.Positions.SetPosition(ctx, k.source, from)
			}
			if err == nil {
				k.log.InfoContext(ctx, "library relay: no position recorded; relaying from the feed's head", "head", from)
			}
		}
		if err == nil {
			return from, true
		}
		if ctx.Err() != nil {
			return 0, false
		}
		k.log.ErrorContext(ctx, "library relay: the kind's position could not be read; asked again", "err", err)
		select {
		case <-ctx.Done():
			return 0, false
		case <-time.After(retry):
		}
	}
}

// record writes the cursor when it has moved and the last write is at
// least every ago (0: whenever it has moved). A failed write is logged and
// tried at the next: until then a restart only publishes more again.
func (k *kind) record(ctx context.Context, every time.Duration) {
	if k.cursor == k.recorded || k.r.now().Sub(k.at) < every {
		return
	}
	if err := k.r.Positions.SetPosition(ctx, k.source, k.cursor); err != nil {
		k.log.WarnContext(ctx, "library relay: the kind's position was not recorded; a restart publishes more again", "err", err)
		return
	}
	k.recorded, k.at = k.cursor, k.r.now()
}

// relist is the follow's catch-up when the feed was trimmed past the
// relay's position: a relist marker at the kind's head, the head recorded,
// and the follow on from it.
func (k *kind) relist(ctx context.Context) (int64, error) {
	head, err := k.r.Store.Head(ctx, k.sch)
	if err != nil {
		return 0, err
	}
	kindName := k.sch.GVK.Kind
	if err := k.publish(ctx, schema.LibraryChange{Kind: kindName, Version: head, Op: schema.LibraryRelist}); err != nil {
		return 0, err
	}
	metrics.LibraryRelayRelists.WithLabelValues(kindName).Inc()
	k.log.WarnContext(ctx, "library relay: the feed was trimmed past the relay's position; consumers were told to list the kind again",
		"position", k.cursor, "head", head)
	if err := k.r.Positions.SetPosition(ctx, k.source, head); err != nil {
		return 0, err
	}
	k.cursor, k.recorded, k.at = head, head, k.r.now()
	return head, nil
}

// publish sends one change to the kind's subject.
func (k *kind) publish(ctx context.Context, c schema.LibraryChange) error {
	name, data, err := schema.Encode(c)
	if err != nil {
		return err
	}
	id := events.MsgIDForLibraryChange(c.Kind, c.Version)
	if c.Op == schema.LibraryRelist {
		id = events.MsgIDForLibraryRelist(c.Kind, c.Version)
	}
	receipt, err := k.r.Bus.Publish(ctx, events.LibrarySubject(c.Kind), &events.Envelope{
		ID: id, Type: "library.Change", Schema: name, Source: k.r.Source,
		Key: c.Ref.Key(), Time: k.r.now(), Data: data,
	})
	if err != nil {
		return fmt.Errorf("library relay: publish %s %s %s at %d: %w", c.Op, c.Kind, c.Ref.Key(), c.Version, err)
	}
	outcome := "published"
	if receipt.Duplicate {
		outcome = "duplicate"
	}
	metrics.LibraryRelayed.WithLabelValues(c.Kind, outcome).Inc()
	return nil
}

// change is a feed change as the bus carries it.
func change(kind string, c library.Change) schema.LibraryChange {
	op := schema.LibraryModified
	switch c.Op {
	case 'A':
		op = schema.LibraryAdded
	case 'D':
		op = schema.LibraryDeleted
	}
	return schema.LibraryChange{
		Kind: kind, Ref: schema.Ref{Namespace: c.Namespace, Name: c.Name}, Version: c.Version, Op: op,
	}
}
