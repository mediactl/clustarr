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

package admission_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/transcode/admission"
)

// TestAPlannedFileIsWokenAfterARestartWithNoPassOfItsOwn is the in-flight
// proof the resumable start rests on for a file waiting for admission (the
// resumable-reconcile design §9, "work in flight recovers through what
// already exists"; the architect's ruling, 2026-11-29): a new leader's
// admission ledger, rebuilt from the apiserver, wakes every waiting file
// through its loop source (S22) on its first pass, with no pass of any file
// run. A start that passes only what changed then still passes them, and a
// start-up pass's rewording of their transcode block is a write that wake
// makes too (the start comparison's live-wake rule, remediation's
// livewake.go, cites this test).
func TestAPlannedFileIsWokenAfterARestartWithNoPassOfItsOwn(t *testing.T) {
	const ns = "restart-planned"
	c := requireEnvtest(t, ns)
	var waiting []string
	for i := range 3 {
		name := fmt.Sprintf("planned-%d", i)
		seed(t, c, ns, name, block(catalogv1alpha1.TranscodePhasePlanned, 0, ""))
		waiting = append(waiting, name)
	}
	// The one cpu slot is taken: the Planned files wait.
	seed(t, c, ns, "running", block(catalogv1alpha1.TranscodePhaseRunning, 1, "cpu"))

	l := admission.NewLedger(admission.Options{Slots: map[string]int32{"cpu": 1}, Window: 64})
	var (
		mu    sync.Mutex
		woken = map[types.NamespacedName]int{}
	)
	l.SetWaker(func(k types.NamespacedName, _ int) {
		mu.Lock()
		defer mu.Unlock()
		woken[k]++
	})
	require.NoError(t, l.Rebuild(context.Background(), admission.RebuildInputs{
		APIReader: c, Cache: emptyReader{}, Namespaces: []string{ns},
	}))
	require.True(t, l.Rebuilt())
	l.Pass(admission.PassInputs{Profiles: map[string]admission.ProfileView{"hevc": {Name: "hevc"}}})

	mu.Lock()
	defer mu.Unlock()
	for _, name := range waiting {
		assert.Positive(t, woken[types.NamespacedName{Namespace: ns, Name: name}],
			"%s waits for admission and was not woken by the rebuilt ledger: with no pass of its own after a restart, nothing would pass it", name)
	}
	t.Logf("woken: %v", woken)
}
