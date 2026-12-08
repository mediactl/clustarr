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

package users_test

import (
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/plex/users"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestThePassOwnsStatusAndTheFinalizer runs the manager's pass against an
// apiserver holding the generated CRDs: a PlexUser gets the manager's
// finalizer and its whole status, a PlexSharing its catalog, both under
// the manager's field manager; a deleted PlexUser keeps the finalizer while
// Plex does not answer and loses it once its share is removed.
func TestThePassOwnsStatusAndTheFinalizer(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	const base = "../../../../../config/crd/bases/"
	env := &envtest.Environment{CRDInstallOptions: envtest.CRDInstallOptions{Paths: []string{
		base + "catalog.clustarr.io_plexusers.yaml",
		base + "catalog.clustarr.io_plexsharings.yaml",
	}}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	c, err := librarytest.NewClient(cfg, client.Options{Scheme: k8s.MustNewScheme()})
	require.NoError(t, err)
	ctx := t.Context()
	const ns = "plex"
	require.NoError(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))

	f := sharingtest.New(t)
	f.Users = []sharingtest.User{{ID: 5, Username: "alice", Email: "alice@example.com",
		Shares: []sharingtest.Share{{ID: 77, Machine: sharingtest.Machine}}}}
	f.Held[77] = []int{10}
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	r := &users.Reconciler{Client: c, Server: f.Server(), TV: f.TV(), Now: func() time.Time { return now }}
	pass := func() reconcile.Result {
		t.Helper()
		res, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "plex-sharing"}})
		require.NoError(t, err)
		return res
	}

	u := &catalogv1alpha1.PlexUser{
		ObjectMeta: metav1.ObjectMeta{Name: "alice", Namespace: ns},
		Spec:       catalogv1alpha1.PlexUserSpec{Account: "alice", Share: catalogv1alpha1.PlexShare{Libraries: []string{"Movies", "TV"}}},
	}
	require.NoError(t, c.Create(ctx, u))
	require.NoError(t, c.Create(ctx, &catalogv1alpha1.PlexSharing{ObjectMeta: metav1.ObjectMeta{Name: "plex", Namespace: ns}}))

	assert.Equal(t, 5*time.Minute, pass().RequeueAfter)
	assert.Equal(t, 1, f.Count(http.MethodPost, "/api/v2/shared_servers/77"), "the share brought to the spec in one update")

	var got catalogv1alpha1.PlexUser
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(u), &got))
	assert.Contains(t, got.Finalizers, catalogv1alpha1.PlexUserFinalizer)
	assert.Equal(t, catalogv1alpha1.PlexUserActive, got.Status.State)
	assert.Equal(t, got.Generation, got.Status.ObservedGeneration)
	require.Len(t, got.Status.Conditions, 1)
	assert.Equal(t, metav1.ConditionTrue, got.Status.Conditions[0].Status)
	assert.Equal(t, []string{"Movies", "TV"}, got.Status.Observed.Libraries)
	assert.True(t, slices.ContainsFunc(got.ManagedFields, func(m metav1.ManagedFieldsEntry) bool {
		return m.Manager == k8s.ManagerCatalog.String() && m.Subresource == "status"
	}), "the status is the manager's")

	var ps catalogv1alpha1.PlexSharing
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "plex"}, &ps))
	assert.Equal(t, sharingtest.Machine, ps.Status.Server.MachineIdentifier)
	assert.Len(t, ps.Status.Libraries, 3)
	assert.Empty(t, ps.Status.Unmanaged, "alice is the PlexUser's")

	// Deleted while Plex does not answer: the finalizer holds the delete.
	require.NoError(t, c.Delete(ctx, &got))
	f.Lock()
	f.PlexDown = true
	f.Unlock()
	assert.Equal(t, time.Minute, pass().RequeueAfter, "an unanswered pass is retried sooner")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(u), &got))
	assert.Contains(t, got.Finalizers, catalogv1alpha1.PlexUserFinalizer)
	assert.Zero(t, f.Count(http.MethodDelete, "/api/servers/"+sharingtest.Machine+"/shared_servers/77"))

	// Plex answers: the share is removed, then the finalizer.
	f.Lock()
	f.PlexDown = false
	f.Unlock()
	pass()
	assert.Equal(t, 1, f.Count(http.MethodDelete, "/api/servers/"+sharingtest.Machine+"/shared_servers/77"))
	assert.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(u), &got)), "the PlexUser is gone")
}
