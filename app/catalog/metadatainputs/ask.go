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

package metadatainputs

import (
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
)

// The ask for a document, on record (the resumable-reconcile design §9,
// "the ask is on record"; the architect's P2b, 2026-11-28). An item
// awaiting its document published its MetadataTask on every pass: the
// task's Msg-Id is absorbed inside the work stream's duplicate window, so
// nothing came of the repeats, but each was a publish, a pass that passes
// such an item is never one that writes nothing, and a start's comparison
// could not tell a repeat from a first ask. A task in flight is a state
// kept on the resource (ADR-0019), as a search's is: the item asks once,
// records when and with which inputs (status.metadataDispatch), and asks
// nothing more until pkg/metadata.RefreshRetry has passed since.

// Ask is what an item awaiting its document does in one pass.
type Ask struct {
	// Publish is whether it asks the gateway now: it has not asked, its
	// inputs have moved since it did, or the retry has come.
	Publish bool
	// Dispatch is the block the ask leaves once it is published: the new
	// one when Publish, else the one on record. A kind whose publish was
	// not made (refused admission, a full queue) keeps the block it had.
	Dispatch *catalogv1alpha1.MetadataDispatch
	// In is how long until the pass is owed again for the document's
	// sake: the retry.
	In time.Duration
}

// PlanAsk decides it from the block on record, the hash of the inputs the
// document is asked with (Hash) and the pass's moment. It is a function of
// those alone: read again at a later moment short of the retry, the same
// block plans no publish and the same retry, as a moment.
func PlanAsk(recorded *catalogv1alpha1.MetadataDispatch, inputs string, now time.Time) Ask {
	if recorded != nil && recorded.Inputs == inputs {
		if retry := recorded.DispatchedAt.Add(pkgmetadata.RefreshRetry); now.Before(retry) {
			return Ask{Dispatch: recorded, In: retry.Sub(now)}
		}
	}
	at := metav1.NewTime(now.UTC().Truncate(time.Second))
	return Ask{
		Publish: true,
		Dispatch: &catalogv1alpha1.MetadataDispatch{
			Dispatch: catalogv1alpha1.Dispatch{Seq: Seq(now), DispatchedAt: at, Destination: Durable},
			Inputs:   inputs,
		},
		In: at.Add(pkgmetadata.RefreshRetry).Sub(now),
	}
}

// DispatchAC is d as an apply configuration: what a kind's status apply
// carries while the ask stands. A kind that stops sending it releases the
// block, which is how it goes once the document has landed.
func DispatchAC(d *catalogv1alpha1.MetadataDispatch) *catalogac.MetadataDispatchApplyConfiguration {
	if d == nil {
		return nil
	}
	ac := catalogac.MetadataDispatch().WithSeq(d.Seq).WithDispatchedAt(d.DispatchedAt)
	if d.Destination != "" {
		ac = ac.WithDestination(d.Destination)
	}
	if d.Inputs != "" {
		ac = ac.WithInputs(d.Inputs)
	}
	return ac
}
