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

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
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
	return actions.New(actions.DataOf(dataOf(t, c, ns)))
}

// withData gives opts the actions and the data service over c, as cmd/ui
// wires them.
func withData(t *testing.T, opts ui.Options, c client.Client, ns string) ui.Options {
	t.Helper()
	opts.Data = dataOf(t, c, ns)
	opts.Actions = actions.New(actions.DataOf(opts.Data))
	return opts
}

// storeOpts are ui options whose data service serves objs as the manager
// does: a library kind (a MediaFile, an Episode) is a row of a real store,
// written with the status its controllers would have left, and every other
// kind is on the apiserver fake. A page that reads a library kind by its
// typed columns -- the Activity lists, by MediaFile's activity columns --
// needs the store. The store names a row's uid and creation time itself.
func storeOpts(t *testing.T, ns string, objs ...client.Object) ui.Options {
	t.Helper()
	scheme := libraryTestScheme(t)
	st := librarytest.Start(t).Store(t, nil)
	var kube, rows []client.Object
	for _, o := range objs {
		gvk, err := apiutil.GVKForObject(o, scheme)
		require.NoError(t, err)
		if st.Schemas().For(gvk) != nil {
			rows = append(rows, o)
		} else {
			kube = append(kube, o)
		}
	}
	c := readwrite.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(kube...).Build(), st, false, "clustarr")
	for _, o := range rows {
		created, ok := o.DeepCopyObject().(client.Object)
		require.True(t, ok)
		require.NoError(t, c.Create(t.Context(), created))
		o.SetResourceVersion(created.GetResourceVersion())
		o.SetUID(created.GetUID())
		require.NoError(t, c.Status().Update(t.Context(), o)) //nolint:forbidigo // seeds the status a controller would have written
	}
	opts := ui.Options{Namespace: ns}
	opts.Data = datatest.Serve(t, c, datatest.Options{Namespace: ns, Origin: "ui", Layer: func(o *data.Options) { o.Store = st }})
	opts.Actions = actions.New(actions.DataOf(opts.Data))
	return opts
}
