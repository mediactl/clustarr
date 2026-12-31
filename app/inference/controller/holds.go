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

package controller

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/inference/hold"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// heldBySaid is how many holds a Model's Held condition names.
const heldBySaid = 8

// standing is one hold as the manager last heard of it.
type standing struct {
	schema.ModelHold
	// heard is when, by the manager's clock.
	heard time.Time
}

// board is the holds the watch has delivered, by their key.
type board struct {
	mu    sync.Mutex
	holds map[string]standing
}

// put notes a hold and reports whether it was not standing before.
func (b *board) put(key string, h schema.ModelHold, heard time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.holds == nil {
		b.holds = map[string]standing{}
	}
	_, had := b.holds[key]
	b.holds[key] = standing{ModelHold: h, heard: heard}
	return !had
}

// drop takes a hold off and returns the model it was on.
func (b *board) drop(key string) (model string, had bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	h, had := b.holds[key]
	delete(b.holds, key)
	return h.Model, had
}

// standing are the holds on model, by id. Those that lapsed are taken off
// the board, whichever model they are on.
func (b *board) standing(model string, now time.Time) []standing {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []standing
	for key, h := range b.holds {
		switch {
		case !now.Before(h.heard.Add(hold.Stands)):
			// Another model's lapse is its own reconcile's to see, which is
			// due then: it finds the hold gone either way.
			delete(b.holds, key)
		case h.Model == model:
			out = append(out, h)
		}
	}
	slices.SortFunc(out, func(a, b standing) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// holdsSource keeps the board and enqueues a Model when a hold on it is
// taken or let go; a rewrite only notes that the hold still stands. It
// returns once the holds the bucket had are on the board, so no Model is
// put to sleep at a start for a hold that was not read yet.
//
// A hold stands from when the manager hears of it, not from a stamp of
// another clock. Only one read back at a start is held against its stamp:
// the bucket keeps a dead caller's hold for ten minutes, and it must not
// wake a model.
func (r *Reconciler) holdsSource() source.Source {
	return source.Func(func(ctx context.Context, q workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
		ch, err := r.Holds.Watch(ctx, events.HoldPrefix+">", events.WatchMarkSynced())
		if err != nil {
			return fmt.Errorf("model: watch the holds: %w", err)
		}
		synced := false
		take := func(e events.Entry) {
			var model string
			var moved bool
			switch e.Operation {
			case events.KVSynced:
				synced = true
				return
			case events.KVDelete, events.KVPurge:
				model, moved = r.board.drop(e.Key)
			default:
				var h schema.ModelHold
				if err := json.Unmarshal(e.Value, &h); err != nil || h.Model == "" || h.ID == "" {
					logging.FromContext(ctx).WarnContext(ctx, "model: a hold that cannot be read is not counted", "key", e.Key, "err", err)
					return
				}
				now := r.now()
				if !synced && now.Sub(e.Created) >= hold.Stands {
					return
				}
				model, moved = h.Model, r.board.put(e.Key, h, now)
			}
			if moved {
				var req reconcile.Request
				req.Namespace, req.Name = r.Namespace, model
				q.Add(req)
			}
		}
		for !synced {
			e, ok := <-ch
			if !ok {
				return cmp.Or(ctx.Err(), errors.New("model: the watch of the holds ended before it had read them"))
			}
			take(e)
		}
		go func() {
			for e := range ch {
				take(e)
			}
			if ctx.Err() == nil {
				logging.FromContext(ctx).WarnContext(ctx, "model: the watch of the holds ended; a sleeping model is not woken until the manager restarts")
			}
		}()
		return nil
	})
}

// demand is whether a Model should be up, and by whose need.
type demand struct {
	holds []standing
	want  bool
	// newHolder is whether a hold stands that the last state did not name.
	newHolder bool
	// lastHeld is when the last hold ended, nil for never.
	lastHeld *metav1.Time
	// lapses is when the first of the holds would, unless rewritten; zero
	// with none.
	lapses time.Time
	// sleeps is when a model that nothing holds is put to sleep; zero for
	// one that is held, already asleep or not in mode Auto.
	sleeps time.Time
}

// demandOf is a Model's demand from the holds that stand on it, named being
// the holds its last state named.
func demandOf(m *clustarrv1.Model, holds []standing, named []string, now time.Time) demand {
	d := demand{holds: holds, lastHeld: m.Status.LastHeld}
	for _, h := range holds {
		if end := h.heard.Add(hold.Stands); d.lapses.IsZero() || end.Before(d.lapses) {
			d.lapses = end
		}
		d.newHolder = d.newHolder || !slices.Contains(named, h.ID)
	}
	if len(holds) == 0 && m.Status.Holds > 0 {
		d.lastHeld = &metav1.Time{Time: now}
	}
	switch m.Spec.Mode {
	case clustarrv1.ModelModeAwake:
		d.want = true
	case clustarrv1.ModelModeAsleep:
	default:
		up := m.Status.Phase != "" && m.Status.Phase != clustarrv1.ModelPhaseAsleep
		switch {
		case len(holds) > 0:
			d.want = true
		case up && d.lastHeld != nil:
			after := DefaultSleepAfter
			if m.Spec.SleepAfter != nil {
				after = m.Spec.SleepAfter.Duration
			}
			if due := d.lastHeld.Add(after); now.Before(due) {
				d.want, d.sleeps = true, due
			}
		}
	}
	return d
}

// heldBy says who holds a model and why, each pair once.
func heldBy(holds []standing) string {
	var said []string
	for _, h := range holds {
		if s := h.Who + " (" + h.Why + ")"; !slices.Contains(said, s) {
			said = append(said, s)
		}
	}
	if more := len(said) - heldBySaid; more > 0 {
		said = append(said[:heldBySaid], fmt.Sprintf("%d more", more))
	}
	return strings.Join(said, ", ")
}

// observeMetrics reports what a reconcile decided, against the status it
// began from.
func observeMetrics(m *clustarrv1.Model, d decision, dem demand, now time.Time) {
	for _, p := range []clustarrv1.ModelPhase{
		clustarrv1.ModelPhaseAsleep, clustarrv1.ModelPhaseWaking, clustarrv1.ModelPhaseReady, clustarrv1.ModelPhaseFailed,
	} {
		v := 0.0
		if p == d.phase {
			v = 1
		}
		metrics.ModelPhase.WithLabelValues(m.Name, string(p)).Set(v)
	}
	metrics.ModelHolds.WithLabelValues(m.Name).Set(float64(len(dem.holds)))
	switch prev := m.Status.Phase; {
	case d.phase == clustarrv1.ModelPhaseWaking && (prev == "" || prev == clustarrv1.ModelPhaseAsleep):
		reason := "mode"
		if m.Spec.Mode != clustarrv1.ModelModeAwake {
			reason = "foreseen"
			for _, h := range dem.holds {
				if !h.Ahead {
					reason = "hold"
				}
			}
		}
		metrics.ModelWakesTotal.WithLabelValues(m.Name, reason).Inc()
	case d.phase == clustarrv1.ModelPhaseReady && prev == clustarrv1.ModelPhaseWaking && m.Status.Since != nil:
		metrics.ModelWakeSeconds.WithLabelValues(m.Name).Observe(now.Sub(m.Status.Since.Time).Seconds())
	}
}

// forgetMetrics drops a deleted Model's series.
func forgetMetrics(model string) {
	l := map[string]string{"model": model}
	metrics.ModelPhase.DeletePartialMatch(l)
	metrics.ModelHolds.DeletePartialMatch(l)
	metrics.ModelWakesTotal.DeletePartialMatch(l)
	metrics.ModelWakeSeconds.DeletePartialMatch(l)
}
