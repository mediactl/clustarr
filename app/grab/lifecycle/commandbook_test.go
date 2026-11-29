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

package lifecycle_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/grab/lifecycle"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
)

// After a manager's start the command book is read from status -- the
// entry's dispatch seq and the hash of what was commanded at it -- not from
// memory, which is empty (the architect's ruling on set 16b's start, whose
// start-up pass reissued live downloads at new seqs): nothing changed is
// reissued nothing; a command the stream lost is republished at the same
// seq; a desired state changed while no manager ran is reissued once; a
// dead letter is held, and past the window takes the retry path.
func TestTheCommandBookIsReadFromStatusAfterAStart(t *testing.T) {
	e := entry(commonv1.DownloadPhaseDownloading)
	e.Dispatch.Seq = seq0 + 500
	e.Dispatch.DispatchedAt = metav1.NewTime(now.Add(-time.Minute))
	v := view([]catalogv1alpha1.DownloadEntry{e}, record(e, seq0, commonv1.DownloadStageTransferring))
	v.Issued = map[types.UID]lifecycle.IssuedCommand{entryUID: {Seq: seq0 + 500, Hash: "an earlier desired state"}}
	p := lifecycle.Decide(v)
	require.Len(t, p.Commands, 1, "setup: a changed desired state is issued")
	issued := *only(p)
	require.NotEmpty(t, issued.CommandHash, "an issue records what it commanded")
	require.Greater(t, issued.Dispatch.Seq, seq0+500)

	start := func(e catalogv1alpha1.DownloadEntry, rec lifecycle.Transfer, held map[types.UID]bool) lifecycle.View {
		v := view([]catalogv1alpha1.DownloadEntry{e}, rec)
		v.Issued, v.CommandHeld = map[types.UID]lifecycle.IssuedCommand{}, held
		v.Now = now.Add(2 * time.Minute)
		return v
	}
	for name, rec := range map[string]lifecycle.Transfer{
		"answered":   record(issued, issued.Dispatch.Seq, commonv1.DownloadStageTransferring),
		"unanswered": record(issued, seq0, commonv1.DownloadStageTransferring),
	} {
		p := lifecycle.Decide(start(issued, rec, map[types.UID]bool{entryUID: true}))
		assert.Empty(t, p.Commands, "%s: nothing changed, nothing reissued", name)
		assert.Equal(t, issued.Dispatch.Seq, only(p).Dispatch.Seq, name)
	}

	p = lifecycle.Decide(start(issued, record(issued, seq0, commonv1.DownloadStageTransferring), map[types.UID]bool{entryUID: false}))
	require.Len(t, p.Commands, 1, "lost while no manager ran")
	assert.Equal(t, issued.Dispatch.Seq, p.Commands[0].Cmd.Seq, "republished at the same seq")
	assert.False(t, p.Commands[0].Retry)

	changed := issued
	changed.CommandHash = "an older desired state"
	cv := start(changed, record(changed, changed.Dispatch.Seq, commonv1.DownloadStageTransferring), nil)
	p = lifecycle.Decide(cv)
	require.Len(t, p.Commands, 1, "changed while no manager ran: reissued")
	assert.Greater(t, p.Commands[0].Cmd.Seq, issued.Dispatch.Seq)
	assert.Empty(t, lifecycle.Decide(next(cv, p)).Commands, "once")

	dead := start(issued, record(issued, seq0, commonv1.DownloadStageTransferring), map[types.UID]bool{entryUID: true})
	dead.Now = issued.Dispatch.DispatchedAt.Add(lifecycle.RepublishWindow + time.Minute)
	p = lifecycle.Decide(dead)
	require.Len(t, p.Commands, 1, "a dead letter past the window: the retry path")
	assert.True(t, p.Commands[0].Retry)
	assert.Contains(t, reasons(p), lifecycle.ReasonCommandRetrying)
}

// The downloads command's time test: a command owed and held by the
// stream plans the same, sending nothing, at every moment up to the tick it
// named.
func TestAnOwedCommandPlansTheSameUntilItsTick(t *testing.T) {
	e := entry(commonv1.DownloadPhaseDownloading)
	e.Dispatch.Seq = seq0 + 500
	e.Dispatch.DispatchedAt = metav1.NewTime(now)
	plan := func(at time.Time) (bool, time.Time) {
		v := view([]catalogv1alpha1.DownloadEntry{e}, record(e, seq0, commonv1.DownloadStageTransferring))
		v.Now, v.CommandHeld = at, map[types.UID]bool{entryUID: true}
		p := lifecycle.Decide(v)
		return len(p.Commands) > 0, p.Due
	}
	n, err := remediationtest.HoldsAcross(now, []time.Time{now}, []time.Duration{lifecycle.RepublishEvery, lifecycle.RepublishWindow}, plan)
	require.NoError(t, err)
	t.Logf("read %d times", n)
}

// A command issued before its hash was recorded (set 17), which the engine
// has answered, is taken as issued with the current desired state: nothing
// is sent or written, and the plan names the entry as adopted, so the stage
// counts it (TRANSITIONAL).
func TestAnAnsweredEntryWithNoHashIsAdoptedAndCounted(t *testing.T) {
	e := entry(commonv1.DownloadPhaseDownloading)
	e.Dispatch.Seq = seq0 + 500
	e.Dispatch.DispatchedAt = metav1.NewTime(now.Add(-time.Hour))
	v := view([]catalogv1alpha1.DownloadEntry{e}, record(e, seq0+500, commonv1.DownloadStageTransferring))
	v.Issued = map[types.UID]lifecycle.IssuedCommand{}
	p := lifecycle.Decide(v)
	assert.Empty(t, p.Commands, "adopted, not reissued")
	assert.Equal(t, []types.UID{entryUID}, p.Adopted)
	assert.Empty(t, only(p).CommandHash, "no write for the adoption")

	unanswered := view([]catalogv1alpha1.DownloadEntry{e}, record(e, seq0, commonv1.DownloadStageTransferring))
	unanswered.Issued = map[types.UID]lifecycle.IssuedCommand{}
	p = lifecycle.Decide(unanswered)
	assert.Empty(t, p.Adopted, "an unanswered seq is not adopted")
	require.Len(t, p.Commands, 1, "an unknown command with no answer is issued (with its hash)")
	assert.NotEmpty(t, only(p).CommandHash)
}
