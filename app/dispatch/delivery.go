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

package dispatch

import (
	"sync"
	"time"
	"unicode/utf8"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

// Field caps of a Dispatch block (§8.3; the CRD's MaxLength).
const (
	maxDestination = 253
	maxReason      = 64
	maxMessage     = 256
)

// deliveryEntry is the book's state for one key: the newest dispatch seq an
// advisory named, and what it said.
type deliveryEntry struct {
	seq   int64
	state catalogv1alpha1.DeliveryState
	// recorded is when the state was last set, and rendered whether a pass
	// of the key's object that began after it has ended well, rendering it
	// into status (the architect's M1 on the ADR-0025 batch).
	recorded time.Time
	rendered bool
}

// DeliveryBook is the leader-local record of nak and term advisories
// (ruling R8): the advisory intake (app/intake/advisory) writes it and wakes
// the owning key; planners render Dispatch.delivery from it. It is history,
// not state: lost with the leader, and a missed advisory leaves delivery
// stale only until the next transition (§8.4).
type DeliveryBook struct {
	mu sync.Mutex
	m  map[Key]deliveryEntry
	// settles is the kinds whose passes render the book into status and
	// say so (Passed); waiters the advisories waiting for such a pass (the
	// ADR-0025 batch, D6).
	settles map[string]bool
	waiters map[objectRef][]passWaiter
	// unrendered is each object's entries no pass has rendered yet.
	unrendered map[objectRef]map[Key]struct{}
}

// record sets k's entry, not yet rendered.
func (b *DeliveryBook) record(k Key, e deliveryEntry, at time.Time) {
	e.recorded, e.rendered = at, false
	b.m[k] = e
	if b.unrendered == nil {
		b.unrendered = map[objectRef]map[Key]struct{}{}
	}
	ref := objectRef{k.Kind, k.Namespace, k.Name}
	if b.unrendered[ref] == nil {
		b.unrendered[ref] = map[Key]struct{}{}
	}
	b.unrendered[ref][k] = struct{}{}
}

// Rendered reports whether the book's entry of k at seq has been rendered
// into status by a pass of its object (M1): a redelivered advisory of it
// is acked at once only then; otherwise it waits for that pass again.
func (b *DeliveryBook) Rendered(k Key, seq int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.m[k]
	return ok && e.seq == seq && e.rendered
}

// objectRef is a dispatch's object, its Sub aside.
type objectRef struct{ kind, namespace, name string }

// passWaiter is an advisory waiting for its object's next pass.
type passWaiter struct {
	at time.Time
	ch chan struct{}
}

// SettleKinds declares the kinds whose passes render the book into status
// and report it through Passed: the remediation loop's.
func (b *DeliveryBook) SettleKinds(kinds ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.settles == nil {
		b.settles = map[string]bool{}
	}
	for _, k := range kinds {
		b.settles[k] = true
	}
}

// AwaitPass is a channel closed by the first pass of k's object that began
// after at and ended well -- the pass that renders what the book holds for
// k into status -- and false for a kind no such pass reports (D6).
func (b *DeliveryBook) AwaitPass(k Key, at time.Time) (<-chan struct{}, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.settles[k.Kind] {
		return nil, false
	}
	if b.waiters == nil {
		b.waiters = map[objectRef][]passWaiter{}
	}
	ref := objectRef{k.Kind, k.Namespace, k.Name}
	w := passWaiter{at: at, ch: make(chan struct{})}
	b.waiters[ref] = append(b.waiters[ref], w)
	return w.ch, true
}

// Passed reports a pass of an object that began at began and ended well: it
// marks the object's entries recorded before it began rendered, and
// releases the waiters registered before it began.
func (b *DeliveryBook) Passed(kind, namespace, name string, began time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ref := objectRef{kind, namespace, name}
	for k := range b.unrendered[ref] {
		if e, ok := b.m[k]; ok && e.recorded.Before(began) {
			e.rendered = true
			b.m[k] = e
			delete(b.unrendered[ref], k)
		}
	}
	if len(b.unrendered[ref]) == 0 {
		delete(b.unrendered, ref)
	}
	ws := b.waiters[ref]
	if len(ws) == 0 {
		return
	}
	kept := ws[:0]
	for _, w := range ws {
		if w.at.Before(began) {
			close(w.ch)
			continue
		}
		kept = append(kept, w)
	}
	if len(kept) == 0 {
		delete(b.waiters, ref)
		return
	}
	b.waiters[ref] = kept
}

// dropWaiter forgets a waiter that gave up.
func (b *DeliveryBook) dropWaiter(k Key, ch <-chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ref := objectRef{k.Kind, k.Namespace, k.Name}
	ws := b.waiters[ref]
	for i := range ws {
		if ws[i].ch == ch {
			b.waiters[ref] = append(ws[:i], ws[i+1:]...)
			break
		}
	}
	if len(b.waiters[ref]) == 0 {
		delete(b.waiters, ref)
	}
}

// GiveUp forgets a wait AwaitPass gave whose advisory stopped waiting.
func (b *DeliveryBook) GiveUp(k Key, ch <-chan struct{}) { b.dropWaiter(k, ch) }

// NewDeliveryBook is an empty book.
func NewDeliveryBook() *DeliveryBook { return &DeliveryBook{m: map[Key]deliveryEntry{}} }

// Newer reports whether the book holds a dispatch of k later than seq: an
// advisory for seq is then stale.
func (b *DeliveryBook) Newer(k Key, seq int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.m[k]
	return ok && e.seq > seq
}

// Retrying records a nak of k's dispatch at seq (§8.3): the intake calls it
// for the first nak it sees of a dispatch and for the nak at MaxDeliver - 1
// (last), never for the others. deliveries is the advisory's delivery
// count. A dead-lettered dispatch stays dead-lettered.
func (b *DeliveryBook) Retrying(k Key, seq int64, deliveries int32, at time.Time, last bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.m[k]
	if ok && e.seq > seq {
		return
	}
	if ok && e.seq == seq && e.state.State == catalogv1alpha1.DeliveryDeadLettered {
		return
	}
	t := metav1.NewTime(at)
	st := catalogv1alpha1.DeliveryState{
		State:     catalogv1alpha1.DeliveryRetrying,
		Reason:    catalogv1alpha1.DeliveryReasonNak,
		Attempts:  deliveries,
		LastNakAt: &t,
	}
	if last {
		st.Message = "the next delivery is the last before the task is dead-lettered"
	}
	b.record(k, deliveryEntry{seq: seq, state: st}, at)
}

// Seen reports whether the book already recorded a nak or a term of k at
// seq: the intake's "first nak" test.
func (b *DeliveryBook) Seen(k Key, seq int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.m[k]
	return ok && e.seq == seq
}

// DeadLettered records a term (or a dead-letter copy) of k's dispatch at seq.
func (b *DeliveryBook) DeadLettered(k Key, seq int64, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e, ok := b.m[k]; ok && e.seq > seq {
		return
	}
	t := metav1.NewTime(at)
	prev := b.m[k]
	st := catalogv1alpha1.DeliveryState{State: catalogv1alpha1.DeliveryDeadLettered, DeadLetteredAt: &t}
	if prev.seq == seq {
		st.Attempts, st.LastNakAt = prev.state.Attempts, prev.state.LastNakAt
	}
	b.record(k, deliveryEntry{seq: seq, state: st}, at)
}

// Lookup is the book's delivery state of k's dispatch at exactly seq.
func (b *DeliveryBook) Lookup(k Key, seq int64) (catalogv1alpha1.DeliveryState, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.m[k]
	if !ok || e.seq != seq {
		return catalogv1alpha1.DeliveryState{}, false
	}
	return *e.state.DeepCopy(), true
}

// Forget drops k's entry at or below seq: the dispatch was answered, or the
// CR is gone (seq math.MaxInt64).
func (b *DeliveryBook) Forget(k Key, seq int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e, ok := b.m[k]; ok && e.seq <= seq {
		delete(b.m, k)
		ref := objectRef{k.Kind, k.Namespace, k.Name}
		delete(b.unrendered[ref], k)
		if len(b.unrendered[ref]) == 0 {
			delete(b.unrendered, ref)
		}
	}
}

// Render sets d's destination and delivery after §8.3's table, from the
// planner's admission decision for this pass (nil when it asked none) and
// the book:
//
//   - a refused admission: waiting, with the decision's reason and message;
//   - not in flight (seq == answeredSeq), no refusal: no delivery (answered);
//   - in flight: the book's retrying or deadLettered at seq, else a claimed
//     state the planner already rendered from its record, else published.
//
// Reason is clamped to 64 bytes and Message to 256, on rune boundaries;
// destination to 253.
func Render(d *catalogv1alpha1.Dispatch, destination string, dec *Decision, book *DeliveryBook, k Key) {
	if d == nil {
		return
	}
	if destination != "" {
		d.Destination = clamp(destination, maxDestination)
	}
	switch {
	case dec != nil && !dec.Admitted:
		d.Delivery = &catalogv1alpha1.DeliveryState{
			State:   catalogv1alpha1.DeliveryWaiting,
			Reason:  clamp(dec.Reason, maxReason),
			Message: clamp(dec.Message, maxMessage),
		}
	case !d.InFlight():
		d.Delivery = nil
	default:
		if book != nil {
			if st, ok := book.Lookup(k, d.Seq); ok {
				st.Reason = clamp(st.Reason, maxReason)
				st.Message = clamp(st.Message, maxMessage)
				d.Delivery = &st
				return
			}
		}
		if d.Delivery != nil && d.Delivery.State == catalogv1alpha1.DeliveryClaimed {
			return
		}
		d.Delivery = &catalogv1alpha1.DeliveryState{State: catalogv1alpha1.DeliveryPublished}
	}
}

// clamp cuts s to at most n bytes on a rune boundary.
func clamp(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
