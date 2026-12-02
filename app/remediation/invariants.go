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
	"hash/fnv"
	"time"

	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// The structural invariants (the ADR-0025 batch, C4; A1-11): drift found
// by an anti-join over keys and index rows, not by visiting objects. Each
// runs once an hour at a minute of its own; each key it finds is counted
// as drift under its reason; an orphaned index row is deleted, any other
// key passed (FanOut, trigger invariant).
const (
	driftIndexOrphan      = "index_orphan"
	driftProgressOrphan   = "progress_orphan"
	driftOwedOrphan       = "owed_orphan"
	driftMediaRefDangling = "media_ref_dangling"
	driftDuplicatePath    = "duplicate_path"
	driftIndexStale       = "index_stale"
	// driftProgressMissing is a key no pass was ever recorded for: only an
	// event would reach it (the architect's condition A, 2026-12-02).
	driftProgressMissing = "progress_missing"

	// invariantEvery is how often each invariant runs.
	invariantEvery = time.Hour
	// invariantLimit is the most keys one run of one invariant answers.
	invariantLimit = 100
)

// invariant is one structural invariant: what it is counted against, and
// whether the store repairs what it finds (else each key is passed).
type invariant struct {
	reason, planner string
	repaired        bool
}

// invariants is the closed list; driftReasons names each one's mapping.
var invariants = []invariant{
	{reason: driftIndexOrphan, planner: "index", repaired: true},
	{reason: driftProgressOrphan, planner: "progress"},
	{reason: driftOwedOrphan, planner: "progress"},
	{reason: driftMediaRefDangling, planner: "import"},
	{reason: driftDuplicatePath, planner: "import"},
	{reason: driftIndexStale, planner: "index"},
	{reason: driftProgressMissing, planner: "progress"},
}

// InvariantReader answers the keys that break an invariant, and repairs
// the index rows of objects gone (the manager's storeStart).
type InvariantReader interface {
	Invariant(ctx context.Context, reason string, limit int) ([]Key, error)
	RepairIndexOrphans(ctx context.Context) error
}

// invariantRunner runs the closed list, each reason at its minute.
type invariantRunner struct {
	reader InvariantReader
	fanOut *FanOut
	// now is the clock; nil is time.Now.
	now  func() time.Time
	last map[string]time.Time
}

var _ source.TypedSource[Key] = (*invariantRunner)(nil)

// minuteOf is reason's minute of the hour: never all on the hour.
func minuteOf(reason string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(reason))
	return int(h.Sum32() % 60)
}

// Start implements source.TypedSource; the runner adds through the fan-out.
func (r *invariantRunner) Start(ctx context.Context, _ workqueue.TypedRateLimitingInterface[Key]) error {
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.tick(ctx)
			}
		}
	}()
	return nil
}

// String implements fmt.Stringer for the controller's logs.
func (*invariantRunner) String() string { return "remediation invariants" }

// tick runs each invariant whose minute it is and which has not run within
// most of an hour.
func (r *invariantRunner) tick(ctx context.Context) {
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}
	if r.last == nil {
		r.last = map[string]time.Time{}
	}
	for _, inv := range invariants {
		if now.Minute() != minuteOf(inv.reason) || (!r.last[inv.reason].IsZero() && now.Sub(r.last[inv.reason]) < invariantEvery-10*time.Minute) {
			continue
		}
		r.last[inv.reason] = now
		r.run(ctx, inv)
	}
}

func (r *invariantRunner) run(ctx context.Context, inv invariant) {
	began := time.Now()
	keys, err := r.reader.Invariant(ctx, inv.reason, invariantLimit)
	metrics.AuditInvariantSeconds.WithLabelValues(inv.reason).Observe(time.Since(began).Seconds())
	if err != nil {
		logging.FromContext(ctx).Warn("remediation: an invariant could not be read; read again in an hour", "reason", inv.reason, "err", err)
		return
	}
	for _, k := range keys {
		countDrift(ctx, k, inv.planner, inv.reason, nil)
	}
	switch {
	case len(keys) == 0:
	case inv.repaired:
		if err := r.reader.RepairIndexOrphans(ctx); err != nil {
			logging.FromContext(ctx).Warn("remediation: the index orphans could not be dropped; tried again in an hour", "err", err)
		}
	default:
		r.fanOut.Add(TriggerInvariant, keys)
	}
}

// InvariantReasons is the closed list's reasons, in order.
func InvariantReasons() []string {
	out := make([]string, 0, len(invariants))
	for _, inv := range invariants {
		out = append(out, inv.reason)
	}
	return out
}
