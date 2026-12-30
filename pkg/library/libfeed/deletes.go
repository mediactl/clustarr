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
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jonboulle/clockwork"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// Positions are the feed consumers' recorded positions (library.cursor):
// readwrite.Progress.
type Positions interface {
	Position(ctx context.Context, source string) (int64, bool, error)
	SetPosition(ctx context.Context, source string, floor int64) error
}

// Deleted is one object a kind's feed says was deleted.
type Deleted struct {
	Key types.NamespacedName
	UID types.UID
	// Seq is the delete's sequence number.
	Seq int64
}

// DeleteOptions configure a durable follower of a kind's deletes.
type DeleteOptions struct {
	Store  *library.Store
	Schema *library.Schema
	// Source names the consumer's position in library.cursor.
	Source    string
	Positions Positions
	// Grace is how long after its sight a delete is handled.
	Grace time.Duration
	// Handle acts on one delete; it is idempotent: a restart replays every
	// delete past the recorded position. An error keeps the delete pending,
	// to be handled again.
	Handle func(ctx context.Context, d Deleted) error
	// Sweep is the whole sweep: run when the consumer has no position (its
	// first deploy) and when its follow lost deletes behind the feed's trim,
	// never at an ordinary start.
	Sweep func(ctx context.Context) error
	Clock clockwork.Clock
	// Poll is the feed's fallback read; zero is the store's default.
	Poll time.Duration
	// RecordEvery is how often the position is written; zero is 10 s.
	RecordEvery time.Duration
}

// deleteRetry is how long a failed whole sweep or handle waits.
const deleteRetry = time.Minute

// deleteRecordEvery is DeleteOptions.RecordEvery's default.
const deleteRecordEvery = 10 * time.Second

type pendingDelete struct {
	d   Deleted
	due time.Time
}

// deletes is a running follower's state.
type deletes struct {
	o       DeleteOptions
	mu      sync.Mutex
	pending []pendingDelete // in sequence order
	cursor  int64
	kick    chan struct{}
}

// RunDeletes follows o's kind's deletes until ctx ends (the ADR-0025 batch,
// E7; the architect's four conditions on C8). It resumes from its recorded
// position, replaying every delete made while no manager ran; with no
// position, it records the head and runs the whole sweep once. Each delete
// is held Grace and then handled; the recorded position is the low
// watermark, which never passes a delete not yet handled, so a restart in
// its grace replays it. A follow that lost deletes behind the trim runs the
// whole sweep, counted.
func RunDeletes(ctx context.Context, o DeleteOptions) error {
	if o.Clock == nil {
		o.Clock = clockwork.NewRealClock()
	}
	if o.RecordEvery <= 0 {
		o.RecordEvery = deleteRecordEvery
	}
	log := logging.FromContext(ctx).With("consumer", o.Source)
	from, ok, err := o.Positions.Position(ctx, o.Source)
	for err != nil {
		log.Error("libfeed: a delete follower's position could not be read", "err", err)
		if !sleep(ctx, o.Clock, deleteRetry) {
			return nil
		}
		from, ok, err = o.Positions.Position(ctx, o.Source)
	}
	if !ok {
		if from, ok = firstSweep(ctx, o, log); !ok {
			return nil
		}
	}
	s := &deletes{o: o, cursor: from, kick: make(chan struct{}, 1)}
	f := &Follower{
		Store: o.Store, Schema: o.Schema, Consumer: o.Source, Poll: o.Poll,
		Handle: s.window,
		Expired: func(ctx context.Context) (int64, error) {
			head, err := o.Store.Head(ctx, o.Schema)
			if err != nil {
				return 0, err
			}
			log.Warn("libfeed: a delete follower fell behind the feed's trim; sweeping whole", "kind", o.Schema.GVK.Kind)
			if err := o.Sweep(ctx); err != nil {
				return 0, err
			}
			s.mu.Lock()
			s.cursor = head
			s.mu.Unlock()
			return head, nil
		},
	}
	go f.Run(ctx, from)
	s.loop(ctx, log)
	return nil
}

// firstSweep is a consumer's first start: the head, then the whole sweep,
// then the head recorded. It answers the position to follow from.
func firstSweep(ctx context.Context, o DeleteOptions, log interface {
	Info(string, ...any)
	Error(string, ...any)
},
) (int64, bool) {
	for {
		head, err := o.Store.Head(ctx, o.Schema)
		if err == nil {
			log.Info("libfeed: a delete follower with no position sweeps whole once", "kind", o.Schema.GVK.Kind)
			if err = o.Sweep(ctx); err == nil {
				if err = o.Positions.SetPosition(ctx, o.Source, head); err == nil {
					return head, true
				}
			}
		}
		log.Error("libfeed: a delete follower's first sweep failed", "err", err)
		if !sleep(ctx, o.Clock, deleteRetry) {
			return 0, false
		}
	}
}

// window takes one read's changes: each delete pending until its grace has
// passed.
func (s *deletes) window(_ context.Context, changes []library.Change, next int64) error {
	now := s.o.Clock.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range changes {
		if c.Op != 'D' {
			continue
		}
		d := Deleted{Key: types.NamespacedName{Namespace: c.Namespace, Name: c.Name}, Seq: c.Version}
		var meta struct {
			Metadata struct {
				UID types.UID `json:"uid"`
			} `json:"metadata"`
		}
		if json.Unmarshal(c.Body, &meta) == nil {
			d.UID = meta.Metadata.UID
		}
		s.pending = append(s.pending, pendingDelete{d: d, due: now.Add(s.o.Grace)})
	}
	s.cursor = next
	select {
	case s.kick <- struct{}{}:
	default:
	}
	return nil
}

// watermark is the position a restart resumes from: below the first delete
// not yet handled, else the follow's cursor.
func (s *deletes) watermark() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) > 0 {
		return s.pending[0].d.Seq - 1
	}
	return s.cursor
}

// loop handles the deletes as their grace passes and records the position.
func (s *deletes) loop(ctx context.Context, log interface{ Warn(string, ...any) }) {
	record := s.o.Clock.NewTicker(s.o.RecordEvery)
	defer record.Stop()
	recorded := int64(-1)
	for {
		next := s.handleDue(ctx, log)
		var due <-chan time.Time
		if !next.IsZero() {
			due = s.o.Clock.After(next.Sub(s.o.Clock.Now()))
		}
		select {
		case <-ctx.Done():
			return
		case <-s.kick:
		case <-due:
		case <-record.Chan():
			if w := s.watermark(); w != recorded {
				if err := s.o.Positions.SetPosition(ctx, s.o.Source, w); err != nil {
					if ctx.Err() == nil {
						log.Warn("libfeed: a delete follower's position was not recorded", "err", err)
					}
					continue
				}
				recorded = w
			}
		}
	}
}

// handleDue handles every pending delete whose grace has passed, and
// answers when the next one's does (zero: none pending).
func (s *deletes) handleDue(ctx context.Context, log interface{ Warn(string, ...any) }) time.Time {
	for {
		now := s.o.Clock.Now()
		s.mu.Lock()
		i := slices.IndexFunc(s.pending, func(p pendingDelete) bool { return !p.due.After(now) })
		if i < 0 {
			var next time.Time
			for _, p := range s.pending {
				if next.IsZero() || p.due.Before(next) {
					next = p.due
				}
			}
			s.mu.Unlock()
			return next
		}
		p := s.pending[i]
		s.mu.Unlock()
		if err := s.o.Handle(ctx, p.d); err != nil {
			if ctx.Err() != nil {
				return time.Time{}
			}
			log.Warn("libfeed: a delete was not handled; trying again", "kind", s.o.Schema.GVK.Kind, "seq", p.d.Seq, "err", err)
			s.mu.Lock()
			s.pending[i].due = now.Add(deleteRetry)
			s.mu.Unlock()
			continue
		}
		s.mu.Lock()
		s.pending = slices.DeleteFunc(s.pending, func(q pendingDelete) bool { return q.d == p.d })
		s.mu.Unlock()
	}
}

// sleep waits d on clock, false when ctx ends first.
func sleep(ctx context.Context, clock clockwork.Clock, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-clock.After(d):
		return true
	}
}

// DeleteSource names a delete follower's position in library.cursor.
func DeleteSource(consumer, kind string) string { return fmt.Sprintf("consumer/%s/%s", consumer, kind) }
