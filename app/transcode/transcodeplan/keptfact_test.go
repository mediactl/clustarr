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

package transcodeplan

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

// A withdrawn dispatch's block is kept while its fact may still land, and
// the planner names the fact window's end as its due time: the block clears
// then, where it waited for whatever woke the file next (the stranded-due
// audit, 2026-12-01; graftplan named it already). Read at every moment up to
// the window's end, then past it.
func TestAKeptFactNamesTheWindowsEnd(t *testing.T) {
	in := queuedIn(t)
	b := in.Prev.DeepCopy()
	b.Phase, b.Reason = catalogv1alpha1.TranscodePhasePlanned, ReasonWaitingForSlot
	b.Dispatch.AnsweredSeq, b.Dispatch.Withdrawn, b.Dispatch.DispatchedAt = b.Dispatch.Seq, true, metav1.NewTime(t0)
	in.Prev, in.Record, in.Ledger = b, nil, Ledger{}
	in.Eligibility = Eligibility{Why: "no profile matches"}
	end := t0.Add(FactWindow(in.deadlineOf(b)))
	plan := func(at time.Time) (bool, time.Time) {
		in := in
		in.Now = metav1.NewTime(at)
		d := pass(in)
		return !equality.Semantic.DeepEqual(d.Block, b), d.Due
	}
	from := t0.Add(time.Hour)
	_, due := plan(from)
	assert.Equal(t, end, due, "the fact window's end")
	// remediationtest.HoldsAcross's reading, by hand (it imports this
	// package): spread from from, and the window's edges.
	moments := []time.Time{end.Add(-time.Second), end.Add(-time.Minute), from.Add(time.Second)}
	for at := from; at.Before(end); at = at.Add(30 * time.Minute) {
		moments = append(moments, at)
	}
	for _, at := range moments {
		changed, d := plan(at)
		require.False(t, changed, "%s on, the block changed before its due time", at.Sub(from))
		require.Equal(t, end, d, "%s on, another due time", at.Sub(from))
	}
	in.Now = metav1.NewTime(end)
	assert.Nil(t, pass(in).Block, "past the window the block clears")
}
