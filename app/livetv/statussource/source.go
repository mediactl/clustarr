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

// Package statussource is the manager's view of what the Live TV executor
// serves (ADR-0025 part 8): it follows the status records the executor
// writes, holds each provider's latest, and wakes the IPTV controllers when
// one moves. The controllers read it where they once asked the tuner in
// their own process.
package statussource

import (
	"context"
	"reflect"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/event"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/records"
)

const (
	refollowInitial = time.Second
	refollowMax     = 30 * time.Second
)

// Source follows the status records.
type Source struct {
	// Status is the clustarr-livetv-status bucket.
	Status events.KV
	// Providers, Channels and Lineups are told of a provider whose record
	// moved, as the tuner's notices once were: a snapshot that moved wakes
	// all three, and a change only the provider's status shows -- its tuners
	// in use, its account's report, a plan the executor could not apply --
	// wakes Providers alone. No notice is lost: the notices are a set of
	// providers owed to each controller, handed over as fast as it takes
	// them, so a controller that is behind gets each provider once, not a
	// dropped notice (a dropped one left a quiet provider's served plan
	// unread until its next change, perhaps hours later).
	Providers, Channels, Lineups chan<- event.GenericEvent

	once   sync.Once
	synced chan struct{}
	signal chan struct{}

	mu   sync.Mutex
	held map[types.NamespacedName]livetvstatus.Record
	// owed is, per controller (0 the provider's, 1 the channels', 2 the
	// lineup's), the providers it is still to be told of.
	owed [3]map[types.NamespacedName]struct{}
}

func (s *Source) init() {
	s.once.Do(func() {
		s.synced = make(chan struct{})
		s.signal = make(chan struct{}, 1)
		s.held = map[types.NamespacedName]livetvstatus.Record{}
		for i := range s.owed {
			s.owed[i] = map[types.NamespacedName]struct{}{}
		}
	})
}

// NeedLeaderElection is false: the source only reads, and a manager that
// takes the lease then already holds every record.
func (s *Source) NeedLeaderElection() bool { return false }

// Start follows the records until ctx ends. A watch that closes is opened
// again and the bucket handed on again.
func (s *Source) Start(ctx context.Context) error {
	s.init()
	log := logging.FromContext(logging.Subsystem(ctx, "livetv.iptvprovider"))
	reader := records.NewReader(s.Status, livetvstatus.Spec())
	delivered := make(chan struct{})
	go func() {
		defer close(delivered)
		s.deliver(ctx)
	}()
	defer func() { <-delivered }()
	wait := refollowInitial
	for {
		began := time.Now()
		err := reader.Follow(ctx, s.handle, s.markSynced)
		if ctx.Err() != nil {
			return nil
		}
		if time.Since(began) > refollowMax {
			wait = refollowInitial
		}
		log.Warn("livetv: the status records' watch closed; following again", "err", err, "in", wait)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		wait = min(wait*2, refollowMax)
	}
}

func (s *Source) markSynced() {
	select {
	case <-s.synced:
	default:
		close(s.synced)
	}
}

func (s *Source) isSynced() bool {
	select {
	case <-s.synced:
		return true
	default:
		return false
	}
}

// handle takes one record. Before the bucket is held nothing is woken: a
// manager's start reconciles every provider and channel anyway, and each
// read waits for the bucket.
func (s *Source) handle(_ string, rec *livetvstatus.Record, ok bool) {
	if !ok || rec.Item == nil {
		return
	}
	key := types.NamespacedName{Namespace: rec.Item.Namespace, Name: rec.Item.Name}
	s.mu.Lock()
	prev, had := s.held[key]
	if had && prev.Seq == rec.Seq && prev.Digest == rec.Digest && prev.Item.UID == rec.Item.UID {
		s.mu.Unlock()
		return // the bucket handed on again
	}
	if had && prev.Item.UID != rec.Item.UID && prev.ObservedAt.After(rec.ObservedAt) {
		// Another provider's record under the same name, and an older one:
		// the provider was deleted and made again.
		s.mu.Unlock()
		return
	}
	s.held[key] = *rec
	s.mu.Unlock()
	if !s.isSynced() {
		return
	}
	s.owe(key, !had || !sameLineup(prev.Snapshot, rec.Snapshot))
}

// WakeProvider has the provider's controller told of key: the lineup
// controller's notice that it wrote the provider's plan object.
func (s *Source) WakeProvider(key types.NamespacedName) {
	s.init()
	s.owe(key, false)
}

// owe notes that the provider's controller, and with all the channels' and
// the lineup's too, is to be told of key.
func (s *Source) owe(key types.NamespacedName, all bool) {
	s.mu.Lock()
	s.owed[0][key] = struct{}{}
	if all {
		s.owed[1][key], s.owed[2][key] = struct{}{}, struct{}{}
	}
	s.mu.Unlock()
	select {
	case s.signal <- struct{}{}:
	default:
	}
}

// deliver hands each controller the providers it is owed, waiting for a
// controller that is behind rather than dropping what it is owed.
func (s *Source) deliver(ctx context.Context) {
	targets := [3]chan<- event.GenericEvent{s.Providers, s.Channels, s.Lineups}
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.signal:
		}
		for i, ch := range targets {
			s.mu.Lock()
			keys := make([]types.NamespacedName, 0, len(s.owed[i]))
			for key := range s.owed[i] {
				keys = append(keys, key)
			}
			clear(s.owed[i])
			s.mu.Unlock()
			if ch == nil {
				continue
			}
			for _, key := range keys {
				ev := event.GenericEvent{Object: &clustarrv1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}}}
				select {
				case ch <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
	}
}

// sameLineup reports whether b differs from a only in what the provider's
// status alone shows: the tuners in use and their limit, the account's
// report, and the plan served (the provider controller's hold-back reads
// it; a Secret whose metadata was touched moves it and nothing else). No channel and no lineup reads those, and waking every channel of
// a provider for them reconciled 749 channels an hour on talos (2026-11-28).
func sameLineup(a, b livetvstatus.Snapshot) bool {
	a.TunersInUse, b.TunersInUse = 0, 0
	a.Tuners, b.Tuners = 0, 0
	a.Account, b.Account = livetvstatus.AccountState{}, livetvstatus.AccountState{}
	a.Plan, b.Plan = "", ""
	return reflect.DeepEqual(a, b)
}

// WaitForSync returns once the bucket's records are held (true), or ctx
// ends (false). Each controller waits here before it reads, so a manager
// that has just started reads what the executor last wrote and never
// nothing: a provider read as unserved would have its planned blocks
// published before any render serves them.
func (s *Source) WaitForSync(ctx context.Context) bool {
	s.init()
	select {
	case <-s.synced:
		return true
	case <-ctx.Done():
		return false
	}
}

// Record is the latest record of the provider named key; false when the
// executor has published none, and before the bucket is held.
func (s *Source) Record(key types.NamespacedName) (livetvstatus.Record, bool) {
	s.init()
	if !s.isSynced() {
		return livetvstatus.Record{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.held[key]
	return rec, ok
}

// Snapshot is what the executor's tuner knows of the provider; false when
// it has published nothing of it.
func (s *Source) Snapshot(key types.NamespacedName) (livetvstatus.Snapshot, bool) {
	rec, ok := s.Record(key)
	return rec.Snapshot, ok
}

// Channel is one channel's view; false for a provider the executor has
// published nothing of. A record that had to leave channels out to fit its
// value (ChannelsDropped) says nothing of a channel it does not hold: that
// channel reads as not rendered yet, and keeps the status it has.
func (s *Source) Channel(key types.NamespacedName, object string) (livetvstatus.ChannelView, bool) {
	s.init()
	if !s.isSynced() {
		return livetvstatus.ChannelView{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.held[key]
	if !ok {
		return livetvstatus.ChannelView{}, false
	}
	st, listed := rec.Snapshot.Channels[object]
	if !listed && rec.ChannelsDropped > 0 {
		return livetvstatus.ChannelView{}, true
	}
	return livetvstatus.ChannelView{State: st, Listed: listed, PlaylistFetched: rec.Snapshot.PlaylistFetched}, true
}
