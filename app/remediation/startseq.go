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

	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// The start sequence (the ADR-0025 batch, D3; R§3.6). Under resume a
// start runs in order: it reads the store and plans (D2b), queues the
// plan's keys each under its reason, and only then opens the start gate,
// which the records' wakers and the intake consumers wait on -- so nothing
// a stream or a bucket replays reaches a pass before the start has said
// what it owes. The due loader reads at once and the pacer waits on the
// gate. Under full the gate opens at once and the old order holds.

// StartGate is the start's gate: shared by the loop and the consumers
// that start after it (internal/cli/manager hands it to the intake).
type StartGate struct {
	once sync.Once
	ch   chan struct{}
}

// NewStartGate is a closed gate.
func NewStartGate() *StartGate { return &StartGate{ch: make(chan struct{})} }

// Open opens the gate, once.
func (g *StartGate) Open() {
	if g == nil {
		return
	}
	g.once.Do(func() { close(g.ch) })
}

// Wait waits for the gate to open, or ctx to end. A nil gate is open.
func (g *StartGate) Wait(ctx context.Context) error {
	if g == nil {
		return nil
	}
	select {
	case <-g.ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// IsOpen reports whether the gate has opened.
func (g *StartGate) IsOpen() bool {
	if g == nil {
		return true
	}
	select {
	case <-g.ch:
		return true
	default:
		return false
	}
}

// initialListWakes reports whether the cache's initial list wakes keys in a
// start of mode (D4): under full it does, the start-up pass; under resume
// the start's work is its plan, and the list wakes nothing.
func initialListWakes(mode StartMode) bool { return mode != StartResume }

// startMode is the table's start mode; full for a table no reconciler set.
func (w *wakeTable) startMode() StartMode {
	if w == nil || w.mode == "" {
		return StartFull
	}
	return w.mode
}

// planReasons is every reason a plan queues a key under: each is a trigger
// the loop registers (TriggerNames), and the recovery of each is the next
// start's plan.
var planReasons = []string{reasonOwed, reasonInFlight, reasonChange, reasonGone, reasonCatchUp, reasonResource, reasonFallback, reasonStart, reasonUnrecorded}

// planTrigger is the trigger a planned key of reason is passed under: a
// full start's start-up pass is a start's ("plan@start", which the judge
// reads as one), every other its reason.
func planTrigger(reason string) string {
	if reason == reasonStart {
		return "plan" + StartSuffix
	}
	return reason
}

// planSource queues a resumed start's planned keys, each under its reason:
// through the fan-out (25 a second, A1-13) when the loop has one, else at
// the low priority at once.
type planSource struct {
	w      *wakeTable
	keys   <-chan map[Key]string
	fanOut func() *FanOut
	done   chan<- struct{}
}

var _ source.TypedSource[Key] = planSource{}

// Start implements source.TypedSource.
func (s planSource) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	go func() {
		select {
		case <-ctx.Done():
			return
		case planned := <-s.keys:
			byReason := map[string][]Key{}
			for k, reason := range planned {
				byReason[reason] = append(byReason[reason], k)
			}
			for _, reason := range planReasons {
				keys := byReason[reason]
				if len(keys) == 0 {
					continue
				}
				slices.SortFunc(keys, compareKeys)
				// Every reason through the fan-out, 25 keys a second: a full
				// start's start-up pass too (owner, 2026-12-02), which went
				// at once, as the informers' initial lists had, and pinned
				// the manager's CPU for the 20 minutes 70,000 keys took
				// on talos. A loop with no fan-out queues them at the low
				// priority at once.
				if f := s.fanOut(); f != nil {
					f.Add(planTrigger(reason), keys)
					continue
				}
				tq := s.w.tag(q, planTrigger(reason))
				if pq, ok := tq.(priorityqueue.PriorityQueue[Key]); ok {
					pq.AddWithOpts(priorityqueue.AddOpts{Priority: new(handler.LowPriority)}, keys...)
					continue
				}
				for _, k := range keys {
					tq.Add(k)
				}
			}
			// The keys no pass was recorded for are counted apart: the
			// restart line holds the plan to 1% of the keys, and these are
			// a cut-short start's residue, not what changed.
			unrecorded := len(byReason[reasonUnrecorded])
			metrics.StartPlannedKeys.WithLabelValues().Set(float64(len(planned) - unrecorded))
			metrics.StartUnrecordedKeys.WithLabelValues().Set(float64(unrecorded))
			if s.done != nil {
				close(s.done)
			}
		}
	}()
	return nil
}

func (planSource) String() string { return "remediation start plan" }

// fallBack is a resumed start that could not plan (D5): every key of every
// watched kind is passed, under the reason fallback, and this start passes
// every key, as a full one does. reason is counted
// (clustarr_start_fallback_total).
func (w *wakeTable) fallBack(ctx context.Context, reason string, all func(ctx context.Context) ([]Key, error)) {
	metrics.StartFallbackTotal.WithLabelValues(reason).Inc()
	w.mu.Lock()
	w.passesAll = true
	w.mu.Unlock()
	keys, err := all(ctx)
	if err != nil {
		logging.FromContext(ctx).Error("remediation: a fallen-back start could not read its keys; the start-up pass is all it has", "reason", reason, "err", err)
	}
	logging.FromContext(ctx).Warn("remediation: the start falls back to passing every key; it does not count", "reason", reason, "keys", len(keys))
	planned := make(map[Key]string, len(keys))
	for _, k := range keys {
		planned[k] = reasonFallback
	}
	select {
	case w.planned <- planned:
	default:
	}
}

// itemKeyKinds are the item kinds that are custom resources, whose keys a
// whole pass lists from the cache (the library kinds' come from the store).
var itemKeyKinds = []KeyKind{KindMovie, KindSeries, KindComic, KindArtist, KindAuthor}

// ItemKeyKinds is every item kind the loop passes: the library kinds' and
// the custom resources'.
func ItemKeyKinds() []KeyKind {
	return []KeyKind{KindMovie, KindEpisode, KindAlbum, KindBook, KindAudiobook, KindIssue, KindSeries, KindComic, KindArtist, KindAuthor}
}

// keysOfKinds is every key of the library kinds through st, and of the
// custom resources through list: a whole pass's keys, keys only.
func keysOfKinds(ctx context.Context, st StartReader, kinds []string) ([]Key, error) {
	var out []Key
	for _, kind := range kinds {
		nns, err := st.AllKeys(ctx, kind)
		if err != nil {
			return out, err
		}
		for _, nn := range nns {
			out = append(out, Key{Kind: KeyKind(kind), Namespace: nn.Namespace, Name: nn.Name})
		}
	}
	return out, nil
}
