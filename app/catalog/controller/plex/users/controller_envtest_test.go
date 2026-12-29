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
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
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
	f.Users = []sharingtest.User{{
		ID: 5, Username: "alice", Email: "alice@example.com",
		Shares: []sharingtest.Share{{ID: 77, Machine: sharingtest.Machine}},
	}}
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

// TestThePassListsAHomeMemberWithNoShareAndGivesADeclaredOneAShare runs the
// pass against an apiserver holding the generated CRDs and a plex.tv whose
// list of users has no row of a member of the owner's Plex Home with no
// share (owner's talos, 2026-12-29): the PlexSharing lists the member as
// Unshared, which the CRD's schema must take; a PlexUser with spec.home
// that names it has the share made, by the member's id; and deleting that
// PlexUser leaves the share, as any Home member's.
func TestThePassListsAHomeMemberWithNoShareAndGivesADeclaredOneAShare(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	const base = "../../../../../config/crd/bases/"
	env := &envtest.Environment{CRDInstallOptions: envtest.CRDInstallOptions{Paths: []string{
		base + "catalog.clustarr.io_plexusers.yaml",
		base + "catalog.clustarr.io_plexsharings.yaml",
		base + "catalog.clustarr.io_plexcollections.yaml",
	}}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	c, err := librarytest.NewClient(cfg, client.Options{Scheme: k8s.MustNewScheme()})
	require.NoError(t, err)
	ctx := t.Context()

	const ns = "plex"
	require.NoError(t, c.Create(ctx, &corev1.Namespace{Name: ns}))
	f := sharingtest.New(t)
	f.Users = []sharingtest.User{{ID: 21, Title: "Fred", Home: true}}
	now := time.Date(2026, 12, 29, 22, 0, 0, 0, time.UTC)
	r := &users.Reconciler{Client: c, Server: f.Server(), TV: f.TV(), Now: func() time.Time { return now }}
	pass := func() {
		t.Helper()
		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "plex-sharing"}})
		require.NoError(t, err)
	}
	const made = "/api/v2/shared_servers"

	// Adopting is on, as on talos: it declares the shares plex.tv holds and
	// gives nobody a library.
	require.NoError(t, c.Create(ctx, &catalogv1alpha1.PlexSharing{
		Name: "plex", Namespace: ns,
		Spec: catalogv1alpha1.PlexSharingSpec{Adopt: true},
	}))
	pass()
	var ps catalogv1alpha1.PlexSharing
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "plex"}, &ps))
	require.Len(t, ps.Status.Unmanaged, 1, "the member is listed: %+v", ps.Status.Conditions)
	assert.Equal(t, catalogv1alpha1.PlexUserUnshared, ps.Status.Unmanaged[0].State)
	assert.Equal(t, "Fred", ps.Status.Unmanaged[0].Title)
	assert.True(t, ps.Status.Unmanaged[0].Home)
	require.Len(t, ps.Status.Conditions, 1)
	assert.Contains(t, ps.Status.Conditions[0].Message, "1 of the owner's Plex Home hold no share of it")
	assert.Empty(t, f.Writes(), "nothing is sent to plex.tv for a member nobody declared")
	var declared catalogv1alpha1.PlexUserList
	require.NoError(t, c.List(ctx, &declared, client.InNamespace(ns)))
	assert.Empty(t, declared.Items, "adopting declares no member that holds no share")

	// Give Access: the ui creates this PlexUser.
	u := &catalogv1alpha1.PlexUser{
		Name: "fred", Namespace: ns,
		Spec: catalogv1alpha1.PlexUserSpec{Account: "Fred", Home: true, Share: catalogv1alpha1.PlexShare{AllowDownloads: true}},
	}
	require.NoError(t, c.Create(ctx, u))
	pass()
	assert.Equal(t, 1, f.Count(http.MethodPost, made), "the share is made once")
	var got catalogv1alpha1.PlexUser
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(u), &got))
	assert.Equal(t, catalogv1alpha1.PlexUserActive, got.Status.State)
	assert.EqualValues(t, 21, got.Status.ID)
	assert.True(t, got.Status.Home)
	require.NotNil(t, got.Status.Observed)
	assert.Equal(t, []string{"Movies", "TV", "Music"}, got.Status.Observed.Libraries)
	assert.True(t, got.Status.Observed.AllowDownloads)
	assert.Equal(t, got.Generation, got.Status.InvitedGeneration)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "plex"}, &ps))
	assert.Empty(t, ps.Status.Unmanaged, "Fred is the PlexUser's")
	assert.NotContains(t, ps.Status.Conditions[0].Message, "hold no share")

	// A second pass reads the share plex.tv lists now and sends nothing.
	f.Reset()
	pass()
	assert.Empty(t, f.Writes())
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(u), &got))
	assert.Equal(t, catalogv1alpha1.PlexUserActive, got.Status.State)

	// Deleted: the PlexUser goes, the member's share stays.
	require.NoError(t, c.Delete(ctx, &got))
	pass()
	assert.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(u), &got)), "the PlexUser is gone")
	assert.Empty(t, f.Writes(), "a Home member's share is never removed")
	f.Lock()
	held := len(f.Users[0].Shares)
	f.Unlock()
	assert.Equal(t, 1, held)
}

// TestSharingWithTheHomeGivesAMemberThatHoldsNoShareOne is the same member
// under a PlexSharing with spec.shareHome, which the CRD's schema must
// take: one pass declares the member's PlexUser on the sharing's defaults,
// the next makes its share; a share taken away in Plex Web afterwards is
// not made again while that PlexUser stands; and with that PlexUser
// deleted the member is declared, and shared with, again.
func TestSharingWithTheHomeGivesAMemberThatHoldsNoShareOne(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	const base = "../../../../../config/crd/bases/"
	env := &envtest.Environment{CRDInstallOptions: envtest.CRDInstallOptions{Paths: []string{
		base + "catalog.clustarr.io_plexusers.yaml",
		base + "catalog.clustarr.io_plexsharings.yaml",
		base + "catalog.clustarr.io_plexcollections.yaml",
	}}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	c, err := librarytest.NewClient(cfg, client.Options{Scheme: k8s.MustNewScheme()})
	require.NoError(t, err)
	ctx := t.Context()

	const ns = "plex"
	require.NoError(t, c.Create(ctx, &corev1.Namespace{Name: ns}))
	f := sharingtest.New(t)
	f.Users = []sharingtest.User{{ID: 21, Title: "Fred", Home: true}}
	now := time.Date(2026, 12, 29, 23, 0, 0, 0, time.UTC)
	r := &users.Reconciler{Client: c, Server: f.Server(), TV: f.TV(), Now: func() time.Time { return now }}
	pass := func() {
		t.Helper()
		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "plex-sharing"}})
		require.NoError(t, err)
	}
	const made = "/api/v2/shared_servers"
	fred := client.ObjectKey{Namespace: ns, Name: "fred"}
	message := func() string {
		t.Helper()
		var ps catalogv1alpha1.PlexSharing
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "plex"}, &ps))
		require.Len(t, ps.Status.Conditions, 1)
		assert.Empty(t, ps.Status.Unmanaged, "a member the pass declared is listed as nobody's no longer")
		return ps.Status.Conditions[0].Message
	}

	require.NoError(t, c.Create(ctx, &catalogv1alpha1.PlexSharing{
		Name: "plex", Namespace: ns,
		Spec: catalogv1alpha1.PlexSharingSpec{
			Adopt: true, ShareHome: true,
			Defaults: catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}, AllowDownloads: true},
		},
	}))

	// The first pass declares the member; nothing is sent to plex.tv yet.
	pass()
	var got catalogv1alpha1.PlexUser
	require.NoError(t, c.Get(ctx, fred, &got))
	assert.Equal(t, catalogv1alpha1.PlexUserSpec{
		Account: "Fred", Home: true,
		Share: catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}, AllowDownloads: true},
	}, got.Spec)
	assert.Equal(t, users.OriginHome, got.Labels[clustarrv1.LabelOrigin])
	assert.Contains(t, message(), "declared 1 of the owner's Plex Home that held no share (fred)")
	assert.Empty(t, f.Writes())

	// The next makes its share: Movies alone, by the member's id.
	pass()
	require.Equal(t, 1, f.Count(http.MethodPost, made))
	require.NoError(t, c.Get(ctx, fred, &got))
	assert.Equal(t, catalogv1alpha1.PlexUserActive, got.Status.State)
	assert.EqualValues(t, 21, got.Status.ID)
	require.NotNil(t, got.Status.Observed)
	assert.Equal(t, []string{"Movies"}, got.Status.Observed.Libraries)
	assert.True(t, got.Status.Observed.AllowDownloads)
	assert.NotContains(t, message(), "declared")

	// And a third sends nothing and declares nobody.
	f.Reset()
	pass()
	assert.Empty(t, f.Writes())
	var all catalogv1alpha1.PlexUserList
	require.NoError(t, c.List(ctx, &all, client.InNamespace(ns)))
	assert.Len(t, all.Items, 1)

	// The owner takes the member's libraries away in Plex Web: the PlexUser
	// says so, and stands between the member and a second share.
	f.Lock()
	f.Users[0].Shares = nil
	f.Unlock()
	pass()
	pass()
	require.NoError(t, c.Get(ctx, fred, &got))
	assert.Equal(t, catalogv1alpha1.PlexUserRemoved, got.Status.State)
	assert.Empty(t, f.Writes(), "what a person took away is not given back")
	require.NoError(t, c.List(ctx, &all, client.InNamespace(ns)))
	assert.Len(t, all.Items, 1)

	// With that PlexUser deleted the member is nobody's again, and the
	// sharing gives it a share as it gives any new member one.
	require.NoError(t, c.Delete(ctx, &got))
	pass()
	pass()
	pass()
	require.NoError(t, c.Get(ctx, fred, &got))
	assert.Equal(t, catalogv1alpha1.PlexUserActive, got.Status.State)
	assert.Equal(t, 1, f.Count(http.MethodPost, made))
}
