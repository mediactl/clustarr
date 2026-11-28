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
	"time"

	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// A record bucket at a start (the resumable-reconcile design §3.3, §8
// item 3). A records waker opened its first watch at the bucket's end, so
// what an agent wrote while no manager ran was never delivered: the pass
// every key gets at a start read it. The bucket's floor moved past those
// revisions all the same, with the first entry the new watch delivered.
//
// The waker now asks the loop where to open (recordsource.Resumer). With a
// stored floor of the bucket's own incarnation it opens there, and the
// entries from the floor to the bucket's end -- what was written while no
// manager ran -- are dealt with before any worker runs. In the shadow start
// their keys are named in the reckoning and not queued: the start-up pass
// passes them as it passes every key, and a pass of one that writes is
// explained. Each holds its entry's revision until it is passed, as a key
// woken by a live entry does, so the bucket's floor does not pass what a
// manager killed before its start-up pass ended had not reached. Step 2.4
// queues them, and removes the start-up pass with that.
// A bucket whose cursor is missing, or another incarnation's, cannot say
// what was written to it: the start is not compared.

// cursors is the cursors the store held when this manager started, read
// once for the reckoning and for each bucket's waker.
func (sh *shadowStart) cursors(ctx context.Context) (map[string]StoredCursor, error) {
	sh.storedOnce.Do(func() { sh.stored, sh.storedErr = sh.reader.Cursors(ctx) })
	return sh.stored, sh.storedErr
}

// name adds keys to the reckoning: before it is made they are kept for it.
func (sh *shadowStart) name(keys ...Key) {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.closed {
		return
	}
	for _, k := range keys {
		if sh.wake == nil {
			sh.early = append(sh.early, k)
		} else if _, ok := sh.wake[k]; !ok {
			sh.wake[k] = false
		}
	}
}

// resume answers a records waker's first open of bucket: the revision to
// open at and the queue that takes the keys of what was written while no
// manager ran, or 0 for the bucket's end.
func (w *wakeTable) resume(waker, bucket, created string, first, last uint64) uint64 {
	sh := w.shadowOf()
	if sh == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cursors, err := sh.cursors(ctx)
	c, ok := cursors[bucketSource(bucket)]
	if err != nil || !ok || c.Created != created {
		// No cursor of this incarnation. A floor is otherwise first told
		// when a waker deals with an entry, so a bucket nothing wrote to
		// while a manager ran never had one (talos' image sets and NFO
		// buckets at set 7's start). The waker opens at the bucket's end;
		// once a start that passed every key has settled, what the bucket
		// held when it opened is dealt with, and that is its first cursor.
		w.mu.Lock()
		w.opened = append(w.opened, bucketOpening{bucket: bucket, created: created, waker: waker, last: int64(last)}) //nolint:gosec // a stream sequence
		w.mu.Unlock()
		if last == 0 && err == nil {
			// Nothing was ever written to it: nothing to answer for.
			metrics.StartShadowBucketBehind.WithLabelValues(bucket).Set(0)
			return 0
		}
		w.uncompared("bucket/" + bucket)
		metrics.StartShadowBucketBehind.WithLabelValues(bucket).Set(-1)
		return 0
	}
	floor := uint64(max(c.Floor, 0)) //nolint:gosec // a stream sequence
	if floor >= last {
		metrics.StartShadowBucketBehind.WithLabelValues(bucket).Set(0)
		return 0
	}
	if first > floor+1 {
		// Every entry the bucket held at the floor has been written again
		// or is gone. One written again is delivered at its new revision;
		// one that was written and went (expired, deleted) while no
		// manager ran is delivered by nothing, and is what this counts
		// the chance of.
		metrics.StartShadowBucketTrimmedTotal.WithLabelValues(bucket).Inc()
	}
	metrics.StartShadowBucketBehind.WithLabelValues(bucket).Set(float64(last - floor))
	return floor + 1
}

// bucketOpening is a waker's first watch of a bucket that had no cursor:
// opened at the bucket's end, last.
type bucketOpening struct {
	bucket, created, waker string
	last                   int64
}

// uncompared notes a source this start cannot answer for: it is named
// when the comparison ends, and the start does not count among those that
// show the cursors miss nothing.
func (w *wakeTable) uncompared(source string) {
	sh := w.shadowOf()
	if sh == nil {
		return
	}
	sh.mu.Lock()
	if !slices.Contains(sh.blind, source) {
		sh.blind = append(sh.blind, source)
	}
	n := len(sh.blind)
	sh.mu.Unlock()
	metrics.StartShadowUncompared.WithLabelValues().Set(float64(n))
}

// behindQueue takes the keys of one bucket entry written while no manager
// ran: each is named in the reckoning, and queued under triggerReckon
// holding the entry's revision, as a key woken by a live entry holds it.
// A key that holds a floor has a pass coming (the architect, 2026-11-28):
// the start-up pass leaves out an item it judges idle, and a hold nothing
// passes would pin the bucket's floor for the life of the process.
type behindQueue struct {
	workqueue.TypedRateLimitingInterface[Key]
	q taggedPriorityQueue
}

func (q behindQueue) Add(k Key) {
	metrics.StartShadowKeys.WithLabelValues("behind").Inc()
	if sh := q.q.w.shadowOf(); sh != nil {
		sh.name(k)
	}
	q.q.AddWithOpts(priorityqueue.AddOpts{Priority: new(handler.LowPriority)}, k)
}
func (q behindQueue) AddAfter(k Key, _ time.Duration) { q.Add(k) }
func (q behindQueue) AddRateLimited(k Key)            { q.Add(k) }

// An input's cursor. A shared input that is no object and no record -- the
// MAL-Dubs list -- moved every item it governs at its first read in a
// process: 16,937 passes of a start on talos (2026-11-28), though the list
// was the one the last manager's items were planned under. The loop keeps
// the name of the input whose wakes are durable (its content's digest, as
// the cursor's incarnation), written after the adds a change caused, each
// owed before it was made; a first read of the same input wakes only what
// this process asked of it before the read.

// dubsInput is the MAL-Dubs list's cursor.
const dubsInput = "input/dubs"

// inputIs reports whether the store holds name as the input source's.
func (w *wakeTable) inputIs(source, name string) bool {
	sh := w.shadowOf()
	if sh == nil || name == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cursors, err := sh.cursors(ctx)
	if err != nil {
		return false
	}
	c, ok := cursors[source]
	return ok && c.Created == name
}

// inputAt records name as the input whose wakes are durable.
func (w *wakeTable) inputAt(source, name string) {
	if p := w.writer(); p != nil && name != "" {
		p.Floor(source, name, 1)
	}
}

// The owed keys at a start. A key is owed when something that cannot be
// replayed asked for it -- a resource's event, a book's grant, the dubs
// list -- and stays owed until a pass of it that began afterwards. A start
// queues them, whatever else it does: the start-up pass does not reach
// every key (an item idle at a start is left to its watches), so a key
// owed when the last manager stopped could wait on nothing. Queued again,
// each is owed again until it is passed.

// triggerOwed is the trigger of a pass a start queued because the key was
// owed when the last manager stopped.
const triggerOwed = "owed"

// triggerReckon is the trigger of a pass a start queued because its
// reckoning named the key for something that changed while no manager ran:
// a row past its kind's floor, a bucket entry past its floor. Each such key
// holds that floor until passed, so each is queued: the start-up pass does
// not reach an item it judges idle. Step 2.4, with no start-up pass, makes
// this the whole of a start's work.
const triggerReckon = "reckon"

// reckonSource queues the keys the reckoning holds floors for, as it is
// told of them.
type reckonSource struct{ keys <-chan []Key }

var _ source.TypedSource[Key] = reckonSource{}

// Start implements source.TypedSource.
func (s reckonSource) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case keys := <-s.keys:
				if pq, ok := q.(priorityqueue.PriorityQueue[Key]); ok && len(keys) > 0 {
					pq.AddWithOpts(priorityqueue.AddOpts{Priority: new(handler.LowPriority)}, keys...)
					continue
				}
				for _, k := range keys {
					q.Add(k)
				}
			}
		}
	}()
	return nil
}

// String implements fmt.Stringer for the controller's logs.
func (reckonSource) String() string { return "remediation reckoned keys" }

// owedSource queues the keys the store holds as owed, once, when the
// controller starts.
type owedSource struct{ reader StartReader }

var _ source.TypedSource[Key] = owedSource{}

// Start implements source.TypedSource.
func (s owedSource) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	keys, err := s.reader.Owed(ctx)
	if err != nil {
		// Not a reason to keep the loop from starting: the keys stay owed,
		// and the next start reads them again.
		logging.FromContext(ctx).Warn("remediation: the owed keys could not be read; they are not queued by this start", "err", err)
		return nil
	}
	for _, k := range keys {
		q.Add(k)
	}
	return nil
}

// String implements fmt.Stringer for the controller's logs.
func (owedSource) String() string { return "remediation owed keys" }
