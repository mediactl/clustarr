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

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/binpath"
	"github.com/mediactl/clustarr/pkg/events/s3blobs"
	"github.com/mediactl/clustarr/test/installtest"
)

// Both installers' livetv args parse through this binary's own flags, and
// the tuner binds the port its container declares: envtest runs no pods, so
// nothing else would catch a flag the binary no longer takes.
func TestInstallersLiveTVArgsParse(t *testing.T) {
	for name, out := range map[string][]byte{
		"helm":            installtest.RenderChart(t),
		"helm, port 6000": installtest.RenderChart(t, "--set", "livetv.port=6000"),
		"kustomize":       installtest.BuildKustomize(t, "config/default"),
	} {
		t.Run(name, func(t *testing.T) {
			d, ok := installtest.Workloads(installtest.DecodeRendered(t, out))["livetv"]
			require.True(t, ok, "no livetv Deployment")
			c := d.Spec.Template.Spec.Containers[0]
			require.Equal(t, []string{binpath.LiveTV}, c.Command)
			f := newFlags()
			require.NoError(t, f.fs.Parse(c.Args))
			want := ":5004"
			if name == "helm, port 6000" {
				want = ":6000"
			}
			assert.Equal(t, want, *f.bind)
			assert.Equal(t, ":8080", *f.metricsAddr, "the probes and the scrape use the metrics port")
			var names []string
			for _, e := range c.Env {
				names = append(names, e.Name)
			}
			assert.Subset(t, names, []string{"NATS_URL", "POD_NAME", s3blobs.EnvEndpoint}, "what run requires of its environment")
		})
	}
}
