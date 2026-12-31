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

package rescan_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/import/worker/rescan"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// The manager publishes a scan's task as soon as it sees the scan, and the
// task can reach the agent before the agent's own watch has: its cache then
// says the scan is not there. The apiserver decides, as it does for an import
// list (importlist, lookup_test.go).
//
// Seen on the kind rig, 2026-12-31: a scan's task came 7 ms before the
// manager had logged the scan as started, was read "no longer exists" and
// dead-lettered, and the scan ended Failed with nothing walked.
func TestAScanTheCacheHasNotSeenIsReadFromTheAPIServer(t *testing.T) {
	ctx := context.Background()
	const ns, name, uid = "clustarr-system", "just-made", "0b1c2d3e"
	scheme := k8s.MustNewScheme()
	empty := func() client.Client { return fake.NewClientBuilder().WithScheme(scheme).Build() }
	// Settled, so a task that finds it ends there: the scenario is the read,
	// not a walk.
	holding := func() client.Client {
		return fake.NewClientBuilder().WithScheme(scheme).WithObjects(&catalogv1alpha1.LibraryScan{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: types.UID(uid)},
			Status:     catalogv1alpha1.LibraryScanStatus{Phase: catalogv1alpha1.ScanPhaseCompleted},
		}).Build()
	}
	handle := func(cache client.Client, api client.Reader, taskUID string) error {
		msg := newFakeMessage(t, schema.ScanTask{
			LibraryScanRef: schema.Ref{Namespace: ns, Name: name, UID: taskUID},
			RootFolderRef:  schema.Ref{Namespace: ns, Name: "movies"},
			Path:           t.TempDir(),
		})
		w := &rescan.Worker{Client: cache, APIReader: api, Bus: newBus(t, ctx)}
		return w.Handle(ctx, msg)
	}
	discarded := func(t *testing.T, err error) string {
		t.Helper()
		var d *events.DiscardError
		require.ErrorAs(t, err, &d, "the task was not discarded: %v", err)
		return d.Reason
	}

	t.Run("a scan only the apiserver holds is the task's scan", func(t *testing.T) {
		require.Equal(t, "library scan already settled", discarded(t, handle(empty(), holding(), uid)))
		require.Equal(t, "library scan was replaced", discarded(t, handle(empty(), holding(), "another-uid")))
	})

	t.Run("a scan neither holds is gone", func(t *testing.T) {
		require.Equal(t, "library scan no longer exists", discarded(t, handle(empty(), empty(), uid)))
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
		require.NotErrorAs(t, err, &d, "a read that failed is not a scan that is gone")
	})
}
