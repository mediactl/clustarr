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

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	"github.com/mediactl/clustarr/app/grab/lifecycle"
)

// directView is a direct download (ADR-0031) on the one engine of a client
// with the default stall timeout, its last byte received idle ago.
func directView(idle time.Duration, waitingTurn bool) lifecycle.View {
	e := entry(commonv1.DownloadPhaseDownloading)
	e.Release.Protocol = commonv1.ProtocolDirect
	e.Release.InfoHash = ""
	e.Client, e.Engine, e.Dispatch.Destination = "http", "http-0", "http-0"
	tr := record(e, seq0, commonv1.DownloadStageTransferring)
	last := now.Add(-idle)
	tr.Record.LastProgressAt = &last
	tr.Record.WaitingTurn = waitingTurn
	v := view([]catalogv1alpha1.DownloadEntry{e}, tr)
	v.Clients = append(v.Clients, lifecycle.Client{
		Name: "http", UID: "dc-uid-3", Protocol: commonv1.ProtocolDirect, Enabled: true,
		Replicas: 1, RemoveCompleted: true, StallTimeout: downloadv1alpha1.DefaultDirectStallTimeout,
	})
	v.Engines["http-0"] = engine("http", 0)
	steady(&v)
	return v
}

// A direct download no source has served a byte of within the client's
// stall timeout is failed as stalled and its release blocked, so the next
// one is searched for; a mirror that is merely slow is not, and neither is
// a download the engine holds for its turn.
func TestADirectDownloadIsStalledByItsClientsTimeout(t *testing.T) {
	p := lifecycle.Decide(directView(downloadv1alpha1.DefaultDirectStallTimeout+time.Minute, false))
	require.NotNil(t, only(p))
	assert.Equal(t, commonv1.DownloadPhaseBlocklisted, only(p).Phase)
	assert.Equal(t, commonv1.DownloadFailureStalled, only(p).FailureReason)

	p = lifecycle.Decide(directView(downloadv1alpha1.DefaultDirectStallTimeout-time.Minute, false))
	for _, e := range p.Entries {
		assert.NotEqual(t, commonv1.DownloadPhaseBlocklisted, e.Phase, "a byte within the timeout is progress")
	}
	assert.Empty(t, p.Blocks)

	p = lifecycle.Decide(directView(6*time.Hour, true))
	for _, e := range p.Entries {
		assert.NotEqual(t, commonv1.DownloadPhaseBlocklisted, e.Phase, "waiting for a slot is the engine's wait")
	}
	assert.Empty(t, p.Blocks)
}

// A direct download is never judged by a torrent's average rate: a mirror
// throttled to a trickle still finishes a book.
func TestADirectDownloadIsNeverTooSlow(t *testing.T) {
	v := directView(time.Minute, false)
	tr := v.Transfers[entryUID]
	started := now.Add(-12 * time.Hour)
	tr.Record.StartedAt = &started
	tr.Record.TotalBytes, tr.Record.RemainingBytes = 1<<30, 1<<30-1
	v.Transfers[entryUID] = tr
	steady(&v)
	p := lifecycle.Decide(v)
	for _, e := range p.Entries {
		assert.NotEqual(t, commonv1.DownloadPhaseBlocklisted, e.Phase)
	}
	assert.Empty(t, p.Blocks)
}
