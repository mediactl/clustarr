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
	"time"

	"k8s.io/client-go/util/workqueue"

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
func (w *wakeTable) resume(bucket, created string, last uint64) uint64 {
	sh := w.shadowOf()
	if sh == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cursors, err := sh.cursors(ctx)
	c, ok := cursors[bucketSource(bucket)]
	if err != nil || !ok || c.Created != created {
		sh.mu.Lock()
		sh.blind = append(sh.blind, bucket)
		sh.mu.Unlock()
		metrics.StartShadowBucketBehind.WithLabelValues(bucket).Set(-1)
		return 0
	}
	floor := uint64(max(c.Floor, 0)) //nolint:gosec // a stream sequence
	if floor >= last {
		metrics.StartShadowBucketBehind.WithLabelValues(bucket).Set(0)
		return 0
	}
	metrics.StartShadowBucketBehind.WithLabelValues(bucket).Set(float64(last - floor))
	return floor + 1
}

// behindQueue takes the keys of one bucket entry written while no manager
// ran: each is named in the reckoning and holds the entry's revision.
type behindQueue struct {
	workqueue.TypedRateLimitingInterface[Key]
	w   *wakeTable
	src uint8
	seq int64
}

func (q behindQueue) Add(k Key) {
	metrics.StartShadowKeys.WithLabelValues("behind").Inc()
	q.w.mu.Lock()
	q.w.holdLocked(k, q.src, q.seq)
	q.w.mu.Unlock()
	if sh := q.w.shadowOf(); sh != nil {
		sh.name(k)
	}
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
