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

package indexer

import (
	"context"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	idxclients "github.com/mediactl/clustarr/app/indexer/clients"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/redact"
)

// reconcileLibgen is the spec.libgen path (ADR-0031): Library Genesis has no
// account, no caps document and no feed, so the pass resolves the protocol
// (direct) and the privacy (public), paces every mirror, and probes the
// mirrors in turn on the caps probe's cadence. The caps are the adapter's
// own (idxclients.LibgenCaps), written once a mirror has answered, so Ready
// means what it means for any indexer: it was reached, and a search may ask
// it. The tail is the shared finish.
//
// The probe is also where the mirrors come from when the spec names none
// (owner, 2026-12-29): the page it reads is the site's home page, which
// lists the site's alternative domains, and what it lists is kept in
// status.mirrors -- for this pass's successors, and for the index agent,
// which builds its client and its manifests from the same Indexer. No
// mirror is named in this tree.
func (r *Reconciler) reconcileLibgen(
	ctx context.Context,
	idx *indexv1alpha1.Indexer,
	conditions []metav1.Condition,
	windows windowRetry,
	now time.Time,
) (ctrl.Result, error) {
	ctx, span := tracing.Start(ctx, "indexer.reconcileLibgen")
	defer span.End()
	log := logging.FromContext(ctx)

	idx.Status.Protocol = idxclients.ProtocolFor(idxclients.SourceLibgen, idx.Spec)
	idx.Status.Privacy = idxclients.PrivacyFor(idxclients.SourceLibgen, nil)
	idxclients.ApplyRateLimit(idx.Spec, idx.Status.Mirrors, nil, r.Limiters, 0)

	transport, err := idxclients.ResolveProxy(ctx, r.Client, idx)
	if err != nil {
		return r.proxyUnavailable(ctx, idx, conditions, err)
	}
	lc, err := idxclients.BuildLibgen(idx.Spec, idx.Status.Mirrors, r.Limiters, transport)
	if err != nil {
		// A base URL or a mirror that is no address: only an edit fixes it.
		tracing.RecordError(span, err)
		k8s.MarkReady(idx, &conditions, false, k8s.ReasonInvalidSpec, "%s", err.Error())
		if _, perr := r.patch(ctx, idx, conditions, ctrl.Result{}); perr != nil {
			return ctrl.Result{}, perr
		}
		return ctrl.Result{}, reconcile.TerminalError(err)
	}

	outcome := idxclients.ProbeOutcome{}
	probed := false
	if r.shouldProbe(idx.UID, idx.Generation, idx.Status.Caps != nil, now) {
		probed = true
		start := time.Now()
		mirror, alternatives, perr := lc.Probe(ctx)
		// "caps" is the label the generic probe uses: the same check, of
		// the same kind of thing. `indexer` is the object name.
		metrics.IndexerQueryDuration.WithLabelValues(idx.Name, "caps").Observe(time.Since(start).Seconds())
		outcome = idxclients.Classify(perr)
		metrics.IndexerQueriesTotal.WithLabelValues(idx.Name, idxclients.OutcomeLabel(outcome)).Inc()
		if perr == nil {
			caps := idxclients.LibgenCaps()
			idx.Status.Caps = &caps
			r.markProbed(idx.UID, idx.Generation, now)
			idx.Status.Mirrors = idxclients.LibgenFoundMirrors(idx.Spec, idx.Status.Mirrors, mirror, alternatives)
			log.DebugContext(ctx, "libgen: a mirror answered",
				"mirror", redact.Host(mirror), "listed", len(alternatives), "mirrors", len(idx.Status.Mirrors))
		} else {
			// A failed probe leaves the caps where they are, as the
			// generic path does: every mirror down for an hour is not the
			// indexer's capabilities reset to nothing.
			tracing.RecordError(span, perr)
			log.WarnContext(ctx, "libgen: no mirror answered", "reason", outcome.Reason, "err", perr)
		}
		// The probe was a network round trip. Re-read before deriving the
		// conditions from the worker's fields and applying.
		if gone, err := r.refreshWorkerFields(ctx, idx); err != nil || gone {
			return ctrl.Result{}, err
		}
	}
	return r.finish(ctx, idx, conditions, windows, probed, outcome, r.now())
}
