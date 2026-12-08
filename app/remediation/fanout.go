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

package remediation

import (
	"context"
	"slices"
	"sync"
	"time"

	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// fanOutRate is the most keys a second a fan-out releases: the bulk
// limiter's rate (DefaultBulkWritesPerSecond).
const fanOutRate = 25

// FanOut is the loop's rate-limited enqueue for an event that names many
// keys -- a shared input's change, a profile edit (the ADR-0025 batch, C3;
// A1-13): event-driven work, so not the pacer's, released at fanOutRate a
// second in the order named, each key under the trigger of the event that
// named it. The pacer yields while it holds keys.
type FanOut struct {
	w *wakeTable

	mu      sync.Mutex
	pending []fanned // pending[head:] waits; the front is dropped by moving head
	head    int
	held    map[Key]struct{}
	q       workqueue.TypedRateLimitingInterface[Key]
}

type fanned struct {
	source string
	key    Key
}

var _ source.TypedSource[Key] = (*FanOut)(nil)

// Add holds keys for release under source's trigger. A key already held
// is held once, under the trigger of the event that named it first (the
// architect, on C3): two events naming one key pass it once.
func (f *FanOut) Add(source string, keys []Key) {
	if len(keys) == 0 {
		return
	}
	f.mu.Lock()
	if f.held == nil {
		f.held = map[Key]struct{}{}
	}
	added := 0
	for _, k := range keys {
		if _, ok := f.held[k]; ok {
			continue
		}
		f.held[k] = struct{}{}
		f.pending = append(f.pending, fanned{source: source, key: k})
		added++
	}
	f.mu.Unlock()
	metrics.RemediationFanOutKeysTotal.WithLabelValues(source).Add(float64(added))
}

// Pending is how many keys wait for release.
func (f *FanOut) Pending() int {
	if f == nil {
		return 0
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.pending) - f.head
}

// Start implements source.TypedSource: it releases until ctx ends.
func (f *FanOut) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	f.mu.Lock()
	f.q = q
	f.mu.Unlock()
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				f.release(fanOutRate)
			}
		}
	}()
	return nil
}

// String implements fmt.Stringer for the controller's logs.
func (*FanOut) String() string { return "remediation fan-out" }

// release adds up to n held keys, the first named first, at the low
// priority, each through its source's tagged queue.
func (f *FanOut) release(n int) {
	f.mu.Lock()
	q := f.q
	if q == nil {
		f.mu.Unlock()
		return
	}
	n = min(n, len(f.pending)-f.head)
	out := slices.Clone(f.pending[f.head : f.head+n])
	clear(f.pending[f.head : f.head+n]) // drop the released keys' references
	f.head += n
	for _, k := range out {
		delete(f.held, k.key)
	}
	switch {
	case f.head == len(f.pending):
		// Drained: free the slice and the set's buckets.
		f.pending, f.head, f.held = nil, 0, nil
	case f.head >= len(f.pending)/2:
		// Compact once the dead front is half the slice: amortised O(1).
		f.pending, f.head = slices.Clone(f.pending[f.head:]), 0
	}
	f.mu.Unlock()
	for _, k := range out {
		tagged := f.w.tag(q, k.source)
		if pq, ok := tagged.(priorityqueue.PriorityQueue[Key]); ok {
			pq.AddWithOpts(priorityqueue.AddOpts{Priority: new(handler.LowPriority)}, k.key)
			continue
		}
		tagged.Add(k.key)
	}
}
