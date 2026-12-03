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

package librelay

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// The event outbox's relay: library.event's rows (a typed column of the
// registry that names an event moved, pkg/library/typed_events.go) become one
// message each, schema.LibraryEvent on events.LibraryEventSubject(kind,
// event), under the Msg-Id events.MsgIDForLibraryEvent.
//
// One cursor per kind, "relay-events/<Kind>" in library.cursor, not one
// global one. Rows of one kind are written behind the head row's lock, so
// within a kind seq order is commit order and a reader past seq N has missed
// nothing below it; across kinds it is not (bigserial allocates before
// commit), and a global cursor could step over a row that commits late.
//
// Unlike the change feed the outbox has no floor and no relist: an event is
// a notice, not state, and one the trim removed (the relay away longer than
// the feed's retention, one hour) is gone, as the notice of something that
// happened while nobody was listening. A first start, with no position
// recorded, begins at the kind's newest row, as the change relay does at its
// head.

// EventConsumer names the event relay among the feed's followers
// (clustarr_library_feed_lag_seconds{consumer="relay-events"}).
const EventConsumer = "relay-events"

// EventPositionSource is a kind's event cursor's name in library.cursor.
func EventPositionSource(kind string) string { return "relay-events/" + kind }

// eventWindow is how many outbox rows one read takes.
const eventWindow = 200

// eventKind is one kind's event relay.
type eventKind struct {
	r        *Relay
	sch      *library.Schema
	source   string
	log      *slog.Logger
	cursor   int64
	recorded int64
	at       time.Time
}

func (r *Relay) runEvents(ctx context.Context, sch *library.Schema) {
	k := &eventKind{
		r: r, sch: sch, source: EventPositionSource(sch.GVK.Kind),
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
	poll := r.Poll
	if poll <= 0 {
		poll = library.DefaultPollInterval
	}
	wake, stop := r.Store.SubscribeEvents(sch.GVK.Kind)
	defer stop()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	lag := metrics.LibraryFeedLag.WithLabelValues(sch.GVK.Kind, EventConsumer)
	atHead := time.Now()
	for ctx.Err() == nil {
		for ctx.Err() == nil {
			batch, err := r.Store.Events(ctx, sch.GVK.Kind, k.cursor, eventWindow)
			if err != nil {
				lag.Set(time.Since(atHead).Seconds())
				if ctx.Err() == nil {
					k.log.ErrorContext(ctx, "library relay: reading the event outbox failed; it is read again", "err", err)
				}
				break
			}
			if len(batch) == 0 {
				atHead = time.Now()
				lag.Set(0)
				k.record(ctx, every)
				break
			}
			lag.Set(time.Since(atHead).Seconds())
			if err := k.publishAll(ctx, batch); err != nil {
				if ctx.Err() == nil {
					k.log.ErrorContext(ctx, "library relay: an event was not published; the batch is read again", "cursor", k.cursor, "err", err)
				}
				break
			}
			k.record(ctx, every)
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-ticker.C:
		}
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopRecord)
	defer cancel()
	k.record(stopCtx, 0)
}

// publishAll publishes batch in order, moving the cursor past each row as it
// goes: a failure leaves the cursor at the last row published.
func (k *eventKind) publishAll(ctx context.Context, batch []library.OutboxEvent) error {
	for _, e := range batch {
		if err := k.publish(ctx, e); err != nil {
			return err
		}
		k.cursor = e.Seq
	}
	return nil
}

func (k *eventKind) publish(ctx context.Context, e library.OutboxEvent) error {
	ev := schema.LibraryEvent{
		Kind: e.Kind, Ref: schema.Ref{Namespace: e.Namespace, Name: e.Name},
		Event: e.Event, Old: e.Old, New: e.New, Version: e.Version,
	}
	name, data, err := schema.Encode(ev)
	if err != nil {
		return err
	}
	receipt, err := k.r.Bus.Publish(ctx, events.LibraryEventSubject(e.Kind, e.Event), &events.Envelope{
		ID: events.MsgIDForLibraryEvent(e.Kind, e.Seq), Type: "library.Event", Schema: name, Source: k.r.Source,
		Key: ev.Ref.Key(), Time: e.At, Data: data,
	})
	if err != nil {
		return fmt.Errorf("library relay: publish event %s of %s %s at %d: %w", e.Event, e.Kind, ev.Ref.Key(), e.Version, err)
	}
	outcome := "published"
	if receipt.Duplicate {
		outcome = "duplicate"
	}
	metrics.LibraryEventsRelayed.WithLabelValues(e.Kind, e.Event, outcome).Inc()
	return nil
}

// position is where the kind's events are relayed from: the recorded
// position, or on a first start the outbox's newest row for the kind,
// recorded. ok is false when ctx ended first.
func (k *eventKind) position(ctx context.Context) (int64, bool) {
	for {
		from, found, err := k.r.Positions.Position(ctx, k.source)
		if err == nil && !found {
			if from, err = k.r.Store.EventHead(ctx, k.sch.GVK.Kind); err == nil {
				err = k.r.Positions.SetPosition(ctx, k.source, from)
			}
			if err == nil {
				k.log.InfoContext(ctx, "library relay: no event position recorded; relaying events from the outbox's newest row", "head", from)
			}
		}
		if err == nil {
			return from, true
		}
		if ctx.Err() != nil {
			return 0, false
		}
		k.log.ErrorContext(ctx, "library relay: the kind's event position could not be read; asked again", "err", err)
		select {
		case <-ctx.Done():
			return 0, false
		case <-time.After(retry):
		}
	}
}

// record writes the cursor when it has moved and the last write is at least
// every ago (0: whenever it has moved). A failed write is tried at the next:
// until then a restart only publishes more again, inside the dedupe window.
func (k *eventKind) record(ctx context.Context, every time.Duration) {
	if k.cursor == k.recorded || k.r.now().Sub(k.at) < every {
		return
	}
	if err := k.r.Positions.SetPosition(ctx, k.source, k.cursor); err != nil {
		k.log.WarnContext(ctx, "library relay: the kind's event position was not recorded; a restart publishes more again", "err", err)
		return
	}
	k.recorded, k.at = k.cursor, k.r.now()
}
