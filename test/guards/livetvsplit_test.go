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
	"slices"
	"testing"

	"github.com/mediactl/clustarr/test/guards/depguard"
)

// TestTheExecutorLinksNoManagerCode (ADR-0025 part 8): the Live TV executor
// is the tuner and what feeds it, and nothing of the manager -- no
// reconciler, no remediation loop, no library store, no controller-runtime
// manager or cache, no media runtime. What it shares with the manager is
// data: the tuner's Config and the two record types. Linking a controller
// here would be the executor deciding what the manager decides.
func TestTheExecutorLinksNoManagerCode(t *testing.T) {
	g := depsGraph(t, mod+"cmd/livetv", linuxStatic...)
	g.Deny(t, slices.Concat(depsStorage, depsEngines,
		depsRules("ADR-0025 part 8: the executor runs no controller",
			mod+"app/livetv/controller", mod+"app/livetv/manager", mod+"app/livetv/statussource", mod+"app/livetv/index",
			mod+"app/remediation", mod+"app/catalog", mod+"app/import", mod+"app/indexer", mod+"app/grab", mod+"app/transcode",
			mod+"app/caption", mod+"app/dispatch", mod+"app/intake", mod+"app/autoscale", mod+"app/maintenance",
			mod+"pkg/library",
			"sigs.k8s.io/controller-runtime/pkg/builder", "sigs.k8s.io/controller-runtime/pkg/leaderelection",
			"sigs.k8s.io/controller-runtime/pkg/cache", "sigs.k8s.io/controller-runtime/pkg/client",
			"sigs.k8s.io/controller-runtime/pkg/webhook", "sigs.k8s.io/controller-runtime/pkg/cluster",
			"github.com/nats-io/nats-server", "github.com/fergusstrange/embedded-postgres", "k8s.io/apiserver"),
		[]depguard.Rule{
			{Path: "sigs.k8s.io/controller-runtime", Exact: true, Why: "the root re-exports the manager"},
			{Path: "sigs.k8s.io/controller-runtime/pkg/manager", Exact: true, Why: "the executor runs no manager and holds no lease"},
		}))
	g.Require(t, mod+"app/livetv/tuner", "anchor")
	g.Require(t, mod+"app/livetv/relay", "anchor")
	g.Require(t, mod+"app/livetv/executor", "anchor")
}

// TestTheManagerLinksNoTuner (ADR-0025 part 8): the manager's quota is the
// reconcilers' alone. The tuner, the relay it streams through and the
// executor's core are the Live TV executor's; a manager that links one of
// them is a manager that could be handed a render or a stream again.
func TestTheManagerLinksNoTuner(t *testing.T) {
	g := depsGraph(t, mod+"cmd/manager", linuxStatic...)
	g.Deny(t, depsRules("ADR-0025 part 8: the tuner runs in cmd/livetv",
		mod+"app/livetv/tuner", mod+"app/livetv/relay", mod+"app/livetv/executor"))
	g.Require(t, mod+"app/livetv/controller/iptvprovider", "anchor")
	g.Require(t, mod+"app/livetv/statussource", "anchor")
	g.Require(t, mod+"app/livetv/tunerconfig", "anchor")
}
