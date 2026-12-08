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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"

	"github.com/mediactl/clustarr/test/installtest"
)

// TestTheUIRunsATagOfItsOwn: image.ui.tag deploys the ui ahead of the
// manager through the values. Until chart 0.6.33 the chart had one tag for
// both, so a ui-only deploy was a kubectl set image that every Helm run --
// any edit of the release's values -- put back (owner, 2026-12-08: "just
// set the helm chart proxy values to the desired image versions"). Unset,
// the ui runs the manager's image; set, the ui alone moves, and moving the
// manager's tag leaves its pod template alone.
func TestTheUIRunsATagOfItsOwn(t *testing.T) {
	render := func(args ...string) (ui, manager *appsv1.Deployment) {
		t.Helper()
		r := installtest.DecodeRendered(t, installtest.RenderChart(t, append([]string{"--set", "image.livetv.tag=sha-livetv"}, args...)...))
		for i := range r.Deployments {
			d := &r.Deployments[i]
			if !ours(d.Spec.Template.Labels) {
				continue
			}
			switch d.Spec.Template.Labels["app.kubernetes.io/component"] {
			case "ui":
				ui = d
			case "manager":
				manager = d
			}
		}
		require.NotNil(t, ui, "the ui Deployment is rendered")
		require.NotNil(t, manager, "the manager Deployment is rendered")
		return ui, manager
	}
	image := func(d *appsv1.Deployment) string {
		t.Helper()
		require.NotEmpty(t, d.Spec.Template.Spec.Containers)
		return d.Spec.Template.Spec.Containers[0].Image
	}

	ui, _ := render("--set", "image.clustarr.tag=sha-manager")
	assert.True(t, strings.HasSuffix(image(ui), "/mediactl/clustarr:sha-manager"), "with no tag of its own the ui runs the manager's image: %s", image(ui))
	assert.Equal(t, "sha-manager", ui.Spec.Template.Labels["app.kubernetes.io/version"])

	ahead, manager := render("--set", "image.clustarr.tag=sha-manager", "--set", "image.ui.tag=sha-ui")
	assert.True(t, strings.HasSuffix(image(ahead), "/mediactl/clustarr:sha-ui"), "the ui runs image.ui's tag: %s", image(ahead))
	assert.Equal(t, "sha-ui", ahead.Spec.Template.Labels["app.kubernetes.io/version"], "the ui's version label is the build it runs")
	assert.True(t, strings.HasSuffix(image(manager), ":sha-manager"), "image.ui moved the manager: %s", image(manager))
	assert.Equal(t, "sha-manager", manager.Spec.Template.Labels["app.kubernetes.io/version"])

	moved, _ := render("--set", "image.clustarr.tag=sha-manager-2", "--set", "image.ui.tag=sha-ui")
	assert.Equal(t, ahead.Spec.Template, moved.Spec.Template, "the manager's tag moved the pod template of a ui on a tag of its own")
}
