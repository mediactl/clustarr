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

package guards

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mediactl/clustarr/test/installtest"
)

// TestEveryLibraryWorkloadHasOneStorage: every workload the chart gives
// the library's address is given the same storage (library.storage, json
// by default) -- a manager on native and a ui or agent on json would read
// tables the other does not write -- and the manager, the contract's role.
func TestEveryLibraryWorkloadHasOneStorage(t *testing.T) {
	for _, c := range []struct {
		storage string
		args    []string
	}{
		{"json", []string{"--set", "library.contract.role=cp_v1"}},
	} {
		t.Run(c.storage, func(t *testing.T) {
			workloads, manager := 0, false
			for _, o := range installtest.Objects(t, installtest.RenderChart(t, c.args...)) {
				if o.GetKind() != "Deployment" && o.GetKind() != "StatefulSet" {
					continue
				}
				containers, _, _ := unstructured.NestedSlice(o.Object, "spec", "template", "spec", "containers")
				for _, ct := range containers {
					env := map[string]any{}
					list, _ := ct.(map[string]any)["env"].([]any)
					for _, e := range list {
						em := e.(map[string]any)
						env[em["name"].(string)] = em["value"]
					}
					if _, ok := env["CLUSTARR_LIBRARY_DSN"]; !ok {
						continue
					}
					workloads++
					assert.Equal(t, c.storage, env["CLUSTARR_LIBRARY_STORAGE"], "%s %s", o.GetKind(), o.GetName())
					if o.GetName() == "clustarr-manager" {
						manager = true
						assert.Equal(t, "cp_v1", env["CLUSTARR_LIBRARY_CONTRACT_ROLE"])
					}
				}
			}
			require.Greater(t, workloads, 2, "the manager, the ui and the readers")
			assert.True(t, manager, "the manager's contract role was looked at")
		})
	}
}

// TestTheChartOffersOnlyTheJSONStorage: the native storage is in the code
// but the chart refuses to select it (the owner kept talos on json,
// 2026-12-01): a values drift or a typo must not pick a storage no library
// is in.
func TestTheChartOffersOnlyTheJSONStorage(t *testing.T) {
	out, err := exec.Command(installtest.FindTool(t, "helm"), "template", "clustarr", filepath.Join(installtest.RepoRoot(t), "charts/clustarr"),
		"--set", "library.storage=native").CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(out), "library/storage")
}
