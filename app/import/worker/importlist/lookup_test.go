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

package importlist_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	worker "github.com/mediactl/clustarr/app/import/worker/importlist"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// The manager publishes a new list's first task as soon as it sees the
// list, and the task can reach the agent before the agent's own watch has:
// its cache then says the list is not there. The apiserver decides. A list
// it holds is the one the task is run for; only a list it does not hold
// either is discarded as gone; and an apiserver that cannot answer leaves
// the task to be delivered again, never dead-lettered.
//
// Seen on the kind rig, 2026-12-30: a list created 1 ms before its task was
// read "no longer exists", its task dead-lettered, and the list was left
// without a sync until its next interval.
func TestAListTheCacheHasNotSeenIsReadFromTheAPIServer(t *testing.T) {
	ctx := context.Background()
	const ns, name, uid = "clustarr-system", "just-made", "0b1c2d3e"
	// Disabled, so a task that finds it ends there: the scenario is the
	// read, not a sync.
	made := func() *catalogv1alpha1.ImportList {
		return &catalogv1alpha1.ImportList{
			Namespace: ns, Name: name, UID: types.UID(uid),
			Spec: catalogv1alpha1.ImportListSpec{Kinds: []string{"movie"}, Enabled: new(false)},
		}
	}
	scheme := k8s.MustNewScheme()
	empty := func() client.Client { return fake.NewClientBuilder().WithScheme(scheme).Build() }
	holding := func() client.Client { return fake.NewClientBuilder().WithScheme(scheme).WithObjects(made()).Build() }
	handle := func(cache, api client.Reader, taskUID string) error {
		w := worker.NewWorker(cache, newBus(t, ctx))
		w.APIReader = api
		return w.Handle(ctx, newTaskMessage(t, ns, name, taskUID))
	}
	discarded := func(t *testing.T, err error) string {
		t.Helper()
		var d *events.DiscardError
		require.ErrorAs(t, err, &d, "the task was not discarded: %v", err)
		return d.Reason
	}

	t.Run("a list only the apiserver holds is the task's list", func(t *testing.T) {
		require.NoError(t, handle(empty(), holding(), uid))
		// And it is that list the task is checked against, not an empty one.
		require.Equal(t, "importlist: list was replaced", discarded(t, handle(empty(), holding(), "another-uid")))
	})

	t.Run("a list neither holds is gone", func(t *testing.T) {
		require.Equal(t, "importlist: list no longer exists", discarded(t, handle(empty(), empty(), uid)))
	})

	t.Run("a list the cache holds is not asked for again", func(t *testing.T) {
		asked := 0
		api := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				asked++
				return c.Get(ctx, key, obj, opts...)
			},
		}).Build()
		require.NoError(t, handle(holding(), api, uid))
		require.Zero(t, asked)
	})

	t.Run("an apiserver that cannot answer leaves the task to be delivered again", func(t *testing.T) {
		down := errors.New("the apiserver is not answering")
		api := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return down
			},
		}).Build()
		err := handle(empty(), api, uid)
		require.ErrorIs(t, err, down)
		var d *events.DiscardError
		require.NotErrorAs(t, err, &d, "a read that failed is not a list that is gone")
	})
}
