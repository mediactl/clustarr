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

package data

import (
	"context"
	"errors"
	"fmt"
	"sync"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// The layer's change subscriptions (ADR-0028): every change of a kind, with
// the object's new value, to whoever follows the kind. A library kind's
// changes come from its change feed, read by one follower per kind that
// runs only while the kind has a subscriber; a custom resource's from the
// manager's informer of it.

// EventType is what happened to an object.
type EventType int

// The three changes.
const (
	Added EventType = iota + 1
	Modified
	// Deleted carries the object as it last was.
	Deleted
)

// Event is one change: what happened, and the object's new value.
type Event struct {
	Type   EventType
	Object Object
}

// Selector picks the objects of one kind a subscription follows.
type Selector struct {
	GVK schema.GroupVersionKind
	// Namespace and Name, when set, are the one namespace and the one name
	// followed.
	Namespace, Name string
	// Labels, when set, picks by the object's labels.
	Labels labels.Selector
}

func (s Selector) matches(obj Object, objLabels func() labels.Set) bool {
	if s.Namespace != "" && s.Namespace != obj.Namespace {
		return false
	}
	if s.Name != "" && s.Name != obj.Name {
		return false
	}
	if s.Labels != nil && !s.Labels.Empty() && !s.Labels.Matches(objLabels()) {
		return false
	}
	return true
}

// ErrSlow ends a subscription whose reader fell SubscriptionBuffer events
// behind: it subscribes again and reads what it shows again (slow
// consumers are shed, ADR-0020).
var ErrSlow = errors.New("data: the subscriber fell behind its buffer")

// ErrStopped ends a subscription when the layer stops, and refuses one
// before it starts.
var ErrStopped = errors.New("data: the layer is not running")

// ErrExpired ends a kind's subscriptions when its feed was trimmed past the
// follower: changes were lost, and a subscriber reads again.
var ErrExpired = errors.New("data: the kind's feed was trimmed past the subscription")

// SubscriptionBuffer is how many events a subscription holds for a reader
// that is not reading.
const SubscriptionBuffer = 256

// Subscription is a stream of the changes its selectors pick.
type Subscription struct {
	h      *hub
	sels   map[schema.GroupVersionKind][]Selector
	events chan Event

	mu     sync.Mutex
	closed bool
	err    error
}

// Events is the subscription's changes. It is closed when the subscription
// ends; Err then says why.
func (s *Subscription) Events() <-chan Event { return s.events }

// Err is why the subscription ended: nil after Close.
func (s *Subscription) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close ends the subscription.
func (s *Subscription) Close() { s.h.remove(s, nil) }

// end closes the events once; it reports whether this call did.
func (s *Subscription) end(err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.closed, s.err = true, err
	close(s.events)
	return true
}

type topic struct {
	subs map[*Subscription]struct{}
	stop func()
}

type hub struct {
	l *Layer

	// subMu serialises the starting and stopping of sources; mu guards the
	// topics, and is all a publish holds.
	subMu  sync.Mutex
	mu     sync.Mutex
	ctx    context.Context
	topics map[schema.GroupVersionKind]*topic
}

func (h *hub) init(l *Layer) {
	h.l = l
	h.topics = map[schema.GroupVersionKind]*topic{}
}

func (h *hub) start(ctx context.Context) {
	h.mu.Lock()
	h.ctx = ctx
	h.mu.Unlock()
}

// stop ends every subscription.
func (h *hub) stop() {
	h.subMu.Lock()
	defer h.subMu.Unlock()
	h.mu.Lock()
	var stops []func()
	for gvk, t := range h.topics {
		for sub := range t.subs {
			if sub.end(ErrStopped) {
				for k := range sub.sels {
					metrics.DataWatchers.WithLabelValues(k.Kind).Dec()
				}
			}
		}
		stops = append(stops, t.stop)
		delete(h.topics, gvk)
	}
	h.mu.Unlock()
	for _, stop := range stops {
		stop()
	}
}

// Subscribe follows what sels pick. When it returns, every later change is
// sent: a caller subscribes, then reads what it shows.
func (l *Layer) Subscribe(ctx context.Context, sels []Selector) (*Subscription, error) {
	if len(sels) == 0 {
		return nil, apierrors.NewBadRequest("data: a subscription names what it follows")
	}
	sub := &Subscription{h: &l.hub, sels: map[schema.GroupVersionKind][]Selector{}, events: make(chan Event, SubscriptionBuffer)}
	for _, s := range sels {
		if _, err := l.served(s.GVK); err != nil {
			return nil, err
		}
		sub.sels[s.GVK] = append(sub.sels[s.GVK], s)
	}
	h := &l.hub
	h.subMu.Lock()
	defer h.subMu.Unlock()
	h.mu.Lock()
	base := h.ctx
	h.mu.Unlock()
	if base == nil || base.Err() != nil {
		return nil, ErrStopped
	}
	var joined []schema.GroupVersionKind
	for gvk := range sub.sels {
		h.mu.Lock()
		t := h.topics[gvk]
		h.mu.Unlock()
		if t == nil {
			// The source is started with no lock a publish takes: it may
			// read the store, or wait for an informer to sync.
			stop, err := h.follow(ctx, base, gvk)
			if err != nil {
				h.leave(sub, joined)
				return nil, err
			}
			t = &topic{subs: map[*Subscription]struct{}{}, stop: stop}
		}
		h.mu.Lock()
		h.topics[gvk] = t
		t.subs[sub] = struct{}{}
		h.mu.Unlock()
		joined = append(joined, gvk)
		metrics.DataWatchers.WithLabelValues(gvk.Kind).Inc()
	}
	return sub, nil
}

// remove ends sub (with err, nil for its own Close) and stops the sources
// it was the last subscriber of.
func (h *hub) remove(sub *Subscription, err error) {
	h.subMu.Lock()
	defer h.subMu.Unlock()
	if !sub.end(err) {
		// Ended already (a drop, or the layer's stop): its topics may still
		// name it.
		h.leaveQuiet(sub)
		return
	}
	kinds := make([]schema.GroupVersionKind, 0, len(sub.sels))
	for gvk := range sub.sels {
		kinds = append(kinds, gvk)
	}
	h.leave(sub, kinds)
}

// leave takes sub out of the topics of kinds, counting it out, and stops
// each source left with no subscriber. subMu is held.
func (h *hub) leave(sub *Subscription, kinds []schema.GroupVersionKind) {
	var stops []func()
	h.mu.Lock()
	for _, gvk := range kinds {
		t := h.topics[gvk]
		if t == nil {
			continue
		}
		if _, ok := t.subs[sub]; ok {
			delete(t.subs, sub)
			metrics.DataWatchers.WithLabelValues(gvk.Kind).Dec()
		}
		if len(t.subs) == 0 {
			delete(h.topics, gvk)
			stops = append(stops, t.stop)
		}
	}
	h.mu.Unlock()
	for _, stop := range stops {
		stop()
	}
}

// leaveQuiet stops the sources no subscriber is left on, after a
// subscription a publish dropped. subMu is held.
func (h *hub) leaveQuiet(*Subscription) {
	var stops []func()
	h.mu.Lock()
	for gvk, t := range h.topics {
		if len(t.subs) == 0 {
			delete(h.topics, gvk)
			stops = append(stops, t.stop)
		}
	}
	h.mu.Unlock()
	for _, stop := range stops {
		stop()
	}
}

// reap stops the sources a dropped subscription left with no subscriber.
func (h *hub) reap() {
	h.subMu.Lock()
	defer h.subMu.Unlock()
	h.leaveQuiet(nil)
}

// drop ends sub because of err, from a publish: mu is held.
func (h *hub) drop(sub *Subscription, err error) {
	if !sub.end(err) {
		return
	}
	for gvk := range sub.sels {
		if t := h.topics[gvk]; t != nil {
			if _, ok := t.subs[sub]; ok {
				delete(t.subs, sub)
				metrics.DataWatchers.WithLabelValues(gvk.Kind).Dec()
			}
		}
	}
	go h.reap()
}

// watched says gvk has a subscriber: a source asks before it encodes an
// object nobody follows.
func (h *hub) watched(gvk schema.GroupVersionKind) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.topics[gvk]
	return t != nil && len(t.subs) > 0
}

// publish sends ev to the subscribers of its kind whose selectors pick it.
// A subscriber whose buffer is full is dropped: a publish never waits.
func (h *hub) publish(ev Event) {
	gvk := ev.Object.GVK
	var set labels.Set
	read := false
	objLabels := func() labels.Set {
		if !read {
			read = true
			if m, err := library.RowLabels(ev.Object.JSON); err == nil {
				set = m
			}
		}
		return set
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.topics[gvk]
	if t == nil {
		return
	}
	for sub := range t.subs {
		picked := false
		for _, s := range sub.sels[gvk] {
			if s.matches(ev.Object, objLabels) {
				picked = true
				break
			}
		}
		if !picked {
			continue
		}
		select {
		case sub.events <- ev:
			metrics.DataEvents.WithLabelValues(gvk.Kind).Inc()
		default:
			metrics.DataWatchDrops.WithLabelValues(gvk.Kind).Inc()
			h.drop(sub, ErrSlow)
		}
	}
}

// fail ends every subscription of gvk with err: its source lost changes.
func (h *hub) fail(gvk schema.GroupVersionKind, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t := h.topics[gvk]; t != nil {
		for sub := range t.subs {
			h.drop(sub, err)
		}
	}
}

// follow starts gvk's source under base and answers what stops it. ctx
// bounds the start alone.
func (h *hub) follow(ctx, base context.Context, gvk schema.GroupVersionKind) (func(), error) {
	if sch := h.l.schemaOf(gvk); sch != nil {
		return h.followFeed(ctx, base, gvk, sch)
	}
	return h.followInformer(ctx, gvk)
}

// FeedConsumer names the layer's followers in the library feed's counts.
const FeedConsumer = "data"

// followFeed follows a library kind's change feed from its head: every
// write committed after this answers is published.
func (h *hub) followFeed(ctx, base context.Context, gvk schema.GroupVersionKind, sch *library.Schema) (func(), error) {
	store := h.l.o.Store
	head, err := store.Head(ctx, sch)
	if err != nil {
		return nil, err
	}
	fctx, cancel := context.WithCancel(logging.Subsystem(base, "data.watch"))
	f := &libfeed.Follower{
		Store: store, Schema: sch, Consumer: FeedConsumer,
		Handle: func(ctx context.Context, changes []library.Change, next int64) error {
			// The byte cache drops what changed and the indexes hold it
			// before a subscriber is told (the manager's feed barrier), so
			// a read the event prompts sees the change.
			store.Barrier(ctx, sch, changes, next)
			for _, c := range changes {
				ev := Event{Type: Modified, Object: rowObject(gvk, c.Raw)}
				switch c.Op {
				case 'A':
					ev.Type = Added
				case 'D':
					ev.Type = Deleted
				}
				h.publish(ev)
			}
			return nil
		},
		Expired: func(ctx context.Context) (int64, error) {
			h.fail(gvk, ErrExpired)
			return store.Head(ctx, sch)
		},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.Run(fctx, head)
	}()
	return func() {
		cancel()
		<-done
	}, nil
}

// followInformer follows a custom resource through the manager's informer
// of it. What the informer already holds is not replayed.
func (h *hub) followInformer(ctx context.Context, gvk schema.GroupVersionKind) (func(), error) {
	if h.l.o.Informers == nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("data: changes of %s are not followed here", gvk.Kind))
	}
	obj, err := h.l.newObject(gvk)
	if err != nil {
		return nil, err
	}
	inf, err := h.l.o.Informers.GetInformer(ctx, obj)
	if err != nil {
		return nil, fmt.Errorf("data: the informer of %s: %w", gvk.Kind, err)
	}
	send := func(t EventType, o any) {
		if tomb, ok := o.(toolscache.DeletedFinalStateUnknown); ok {
			o = tomb.Obj
		}
		typed, ok := o.(client.Object)
		if !ok || !h.watched(gvk) {
			return
		}
		out, err := typedObject(gvk, typed)
		if err != nil {
			return
		}
		h.publish(Event{Type: t, Object: out})
	}
	reg, err := inf.AddEventHandler(toolscache.ResourceEventHandlerDetailedFuncs{
		AddFunc: func(o any, isInInitialList bool) {
			if !isInInitialList {
				send(Added, o)
			}
		},
		UpdateFunc: func(before, after any) {
			// A resync hands the same object over again.
			if b, ok := before.(client.Object); ok {
				if a, ok := after.(client.Object); ok && a.GetResourceVersion() == b.GetResourceVersion() {
					return
				}
			}
			send(Modified, after)
		},
		DeleteFunc: func(o any) { send(Deleted, o) },
	})
	if err != nil {
		return nil, fmt.Errorf("data: follow the informer of %s: %w", gvk.Kind, err)
	}
	return func() { _ = inf.RemoveEventHandler(reg) }, nil
}
