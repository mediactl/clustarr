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

package v1alpha1

// MetadataDispatch is an item's outstanding ask for its metadata document
// (ADR-0019 §7.1; the resumable-reconcile design §9, "the ask is on
// record"): when the item asked the metadata gateway, and with which
// inputs. A task in flight is a state kept on the resource, as a search's
// is (searchDispatch): the item asks once, and until metadata.RefreshRetry
// has passed since DispatchedAt it asks nothing more and its pass is owed
// again at the retry. Before the ask was recorded an item awaiting its
// document published its task on every pass.
//
// The block stands while the document is awaited and goes when it has
// landed. Seq is the admission sequence of the ask (the dispatch ledger's
// slot, rebuilt from here after a leader change); AnsweredSeq is not used:
// the answer is the document, and the block's absence.
type MetadataDispatch struct {
	Dispatch `json:",inline"`
	// Inputs is the hash of the inputs the document was asked with
	// (the task's Msg-Id suffix): an item whose inputs moved asks again at
	// once, whatever the retry.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	Inputs string `json:"inputs,omitempty"`
}
