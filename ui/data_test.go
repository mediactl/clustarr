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

package ui_test

import (
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/actions"
)

// dataOf is the manager's data service (ADR-0028) served over c, the
// objects a test holds, in namespace ns: what a page reads and an action
// asks. What a test then finds in c is what the service wrote: what the
// manager's controllers would act on.
func dataOf(t *testing.T, c client.Client, ns string) *dataclient.Client {
	t.Helper()
	return datatest.Serve(t, c, datatest.Options{Namespace: ns, Origin: "ui"})
}

// acts are the actions as cmd/ui builds them over c: the cluster writer,
// and the data service.
func acts(t *testing.T, c client.Client, ns string) *actions.Actions {
	t.Helper()
	return actions.New(c).WithData(actions.DataOf(dataOf(t, c, ns)))
}

// withData gives opts the actions and the data service over c, as cmd/ui
// wires them.
func withData(t *testing.T, opts ui.Options, c client.Client, ns string) ui.Options {
	t.Helper()
	opts.Data = dataOf(t, c, ns)
	opts.Actions = actions.New(c).WithData(actions.DataOf(opts.Data))
	return opts
}
