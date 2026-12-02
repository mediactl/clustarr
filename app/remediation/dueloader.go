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
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// The due loader (the ADR-0025 batch, C2; R§3.4): a key's next due time is
// on its progress row, and a pass's requeue beyond dueWindow is not queued
// in memory (Reconcile), so the dues a start would otherwise lose -- and
// the long ones a process would hold for hours -- come back through here.
const (
	// dueEvery is how often the loader reads the keys coming due.
	dueEvery = time.Minute
	// dueWindow is how far ahead a read reaches, and the longest requeue
	// the loop queues in memory.
	dueWindow = 2 * time.Minute
	// dueRate is the most keys a second the loader releases
	// (DefaultBulkWritesPerSecond): a backlog after an outage, or many keys
	// given one due time, never comes as one burst (A1-8; the owner
	// overrode R§3.4's accepted burst, 2026-12-01).
	dueRate = 25
	// dueBatch is the most keys one read takes: a minute at dueRate.
	dueBatch = int(dueEvery/time.Second) * dueRate
)

// DueReader reads the keys due by until, earliest first, with their due
// times: the loader's view of the progress rows (manager's storeStart).
type DueReader interface {
	DueAt(ctx context.Context, until time.Time, limit int) ([]Key, []time.Time, error)
}

// dueSource is the loader: every dueEvery it reads up to dueBatch keys due
// within dueWindow and adds each at its due time at the timed priority --
// an overdue one paced at dueRate behind the ones before it -- under the
// trigger the wake table tags it with (TriggerDue).
type dueSource struct {
	reader DueReader
	// now is the clock; nil is time.Now.
	now func() time.Time
}

var _ source.TypedSource[Key] = (*dueSource)(nil)

// Start implements source.TypedSource: the loader runs until ctx ends.
func (s *dueSource) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	go func() {
		ticker := time.NewTicker(dueEvery)
		defer ticker.Stop()
		for {
			s.tick(ctx, q)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return nil
}

// String implements fmt.Stringer for the controller's logs.
func (*dueSource) String() string { return "remediation due keys" }

// tick reads the keys due within the window and adds them. The i-th is
// added at max(its due, i/dueRate from now): released at most dueRate a
// second, in due order. A key read again before its pass flushed is added
// again; the queue keeps its earliest time.
func (s *dueSource) tick(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) {
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	keys, dues, err := s.reader.DueAt(ctx, now.Add(dueWindow), dueBatch)
	if err != nil {
		if ctx.Err() == nil {
			logging.FromContext(ctx).Warn("remediation: the due keys could not be read; read again in a minute", "err", err)
		}
		return
	}
	lag := time.Duration(0)
	if len(dues) > 0 && dues[0].Before(now) {
		lag = now.Sub(dues[0])
	}
	metrics.RemediationDueLagSeconds.WithLabelValues().Set(lag.Seconds())
	pq, prioritised := q.(priorityqueue.PriorityQueue[Key])
	for i, k := range keys {
		after := dues[i].Sub(now)
		if pace := time.Duration(i) * time.Second / dueRate; after < pace {
			after = pace
		}
		if prioritised {
			pq.AddWithOpts(priorityqueue.AddOpts{After: after, Priority: new(PriorityTimed)}, k)
		} else {
			q.AddAfter(k, after)
		}
	}
	metrics.RemediationDueReleasedTotal.WithLabelValues().Add(float64(len(keys)))
}
