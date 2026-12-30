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
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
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

// TestAProfileImageSetIsInTheStatusesWithoutWaitingATurn runs the
// reconciler under a manager, as cmd/manager does, with a turn an hour
// long: a profile image set through it (the data service's SetPlexAvatar)
// has its new address in the PlexSharing's status.ownerThumb and the
// managed member's status.thumb at once, which only a pass asked for out
// of turn can have written. It also holds the generated CRD to the
// owner's name and image.
func TestAProfileImageSetIsInTheStatusesWithoutWaitingATurn(t *testing.T) {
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
	ctx := t.Context()
	mgr, err := librarytest.NewManager(cfg, ctrl.Options{
		Scheme:                 k8s.MustNewScheme(),
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		Controller:             config.Controller{SkipNameValidation: new(true)},
	})
	require.NoError(t, err)

	f := sharingtest.New(t)
	f.OwnerTitle = "The Owner"
	f.Users = []sharingtest.User{{
		ID: 31, Title: "Kid", Home: true,
		Shares: []sharingtest.Share{{ID: 77, Machine: sharingtest.Machine, All: true}},
	}}
	r := &users.Reconciler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Server: f.Server(), TV: f.TV(),
		Now: time.Now, Every: time.Hour, Retry: time.Hour,
	}
	require.NoError(t, r.SetupWithManager(mgr))
	mgrCtx, stopMgr := context.WithCancel(ctx)
	stopped := make(chan error, 1)
	go func() { stopped <- mgr.Start(mgrCtx) }()
	t.Cleanup(func() {
		stopMgr()
		require.NoError(t, <-stopped)
	})
	require.True(t, mgr.GetCache().WaitForCacheSync(ctx), "the cache never synced")
	c := mgr.GetAPIReader()

	const ns = "plex-avatar"
	require.NoError(t, mgr.GetClient().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
	kid := &catalogv1alpha1.PlexUser{
		ObjectMeta: metav1.ObjectMeta{Name: "kid", Namespace: ns},
		Spec:       catalogv1alpha1.PlexUserSpec{Account: "Kid", Home: true},
	}
	require.NoError(t, mgr.GetClient().Create(ctx, kid))
	require.NoError(t, mgr.GetClient().Create(ctx, &catalogv1alpha1.PlexSharing{ObjectMeta: metav1.ObjectMeta{Name: "plex", Namespace: ns}}))

	read := func() (catalogv1alpha1.PlexSharingStatus, catalogv1alpha1.PlexUserStatus) {
		var ps catalogv1alpha1.PlexSharing
		var u catalogv1alpha1.PlexUser
		if c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "plex"}, &ps) != nil || c.Get(ctx, client.ObjectKeyFromObject(kid), &u) != nil {
			return catalogv1alpha1.PlexSharingStatus{}, catalogv1alpha1.PlexUserStatus{}
		}
		return ps.Status, u.Status
	}
	// The pass their creation asks for: the owner as plex.tv names it, and
	// the member with the image it had.
	require.Eventually(t, func() bool {
		ps, u := read()
		return ps.OwnerID == sharingtest.OwnerID && u.ID == 31
	}, 30*time.Second, 100*time.Millisecond)
	ps, u := read()
	assert.Equal(t, "The Owner", ps.OwnerTitle)
	assert.Empty(t, ps.OwnerThumb, "the owner has set none")
	assert.Equal(t, sharingtest.DefaultThumb, u.Thumb)

	var img bytes.Buffer
	require.NoError(t, png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 4, 4))))
	require.NoError(t, r.SetAvatar(ctx, ns, 0, img.Bytes()))
	require.NoError(t, r.SetAvatar(ctx, ns, 31, img.Bytes()))
	f.Lock()
	ownerThumb, kidThumb := f.OwnerThumb, f.Users[0].Thumb
	f.Unlock()
	require.NotEmpty(t, ownerThumb)
	require.NotEqual(t, sharingtest.DefaultThumb, kidThumb)

	// An hour's turn is far off: only the pass SetAvatar asked for writes
	// these.
	assert.Eventually(t, func() bool {
		ps, u := read()
		return ps.OwnerThumb == ownerThumb && u.Thumb == kidThumb
	}, 20*time.Second, 100*time.Millisecond, "the image's new address is read at once")
}

// TestATopicAddedToACollectionReachesASharesExcludedLabels runs the
// reconciler under a manager with a turn an hour long: a person whose
// profile avoids "horror" has the topic's label on their share at plex.tv
// once a PlexCollection declares it, and not before, though no PlexUser
// changed. Only the collection watch (a topic made or changed) can have
// asked for the pass.
func TestATopicAddedToACollectionReachesASharesExcludedLabels(t *testing.T) {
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
	ctx := t.Context()
	mgr, err := librarytest.NewManager(cfg, ctrl.Options{
		Scheme:                 k8s.MustNewScheme(),
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		Controller:             config.Controller{SkipNameValidation: new(true)},
	})
	require.NoError(t, err)

	f := sharingtest.New(t)
	f.Users = []sharingtest.User{{
		ID: 5, Username: "alice", Email: "alice@example.com", Title: "Alice",
		Shares: []sharingtest.Share{{ID: 77, Machine: sharingtest.Machine, All: true}},
	}}
	r := &users.Reconciler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Server: f.Server(), TV: f.TV(),
		Now: time.Now, Every: time.Hour, Retry: time.Hour,
	}
	require.NoError(t, r.SetupWithManager(mgr))
	mgrCtx, stopMgr := context.WithCancel(ctx)
	stopped := make(chan error, 1)
	go func() { stopped <- mgr.Start(mgrCtx) }()
	t.Cleanup(func() {
		stopMgr()
		require.NoError(t, <-stopped)
	})
	require.True(t, mgr.GetCache().WaitForCacheSync(ctx), "the cache never synced")
	c := mgr.GetAPIReader()

	const ns = "plex-topics"
	const label = "Clustarr-topic-horror"
	require.NoError(t, mgr.GetClient().Create(ctx, &corev1.Namespace{Name: ns}))
	require.NoError(t, mgr.GetClient().Create(ctx, &catalogv1alpha1.PlexSharing{Name: "plex", Namespace: ns}))
	alice := &catalogv1alpha1.PlexUser{
		Name: "alice", Namespace: ns,
		Spec: catalogv1alpha1.PlexUserSpec{
			Account: "alice",
			Profile: &catalogv1alpha1.PlexPersonProfile{Avoids: []string{"Horror"}},
		},
	}
	require.NoError(t, mgr.GetClient().Create(ctx, alice))
	sentLabel := func() bool {
		for _, w := range f.Writes() {
			if strings.Contains(w.Body, label) {
				return true
			}
		}
		return false
	}
	state := func() catalogv1alpha1.PlexUserStatus {
		var u catalogv1alpha1.PlexUser
		if c.Get(ctx, client.ObjectKeyFromObject(alice), &u) != nil {
			return catalogv1alpha1.PlexUserStatus{}
		}
		return u.Status
	}
	require.Eventually(t, func() bool { return state().State == catalogv1alpha1.PlexUserActive }, 30*time.Second, 100*time.Millisecond)
	assert.NotEmpty(t, state().ShareHash)
	assert.False(t, sentLabel(), "no collection declares the topic yet")
	assert.NotContains(t, state().ExcludedLabels, label)

	col := &catalogv1alpha1.PlexCollection{
		Name: "scary", Namespace: ns,
		Spec: catalogv1alpha1.PlexCollectionSpec{
			Library: "Movies", Title: "Scary", ItemType: catalogv1alpha1.PlexItemMovie,
			Topics:  []string{"horror"},
			Members: &catalogv1alpha1.PlexMembers{Items: []catalogv1alpha1.PlexMember{{Kind: "Movie", Name: "scream"}}},
		},
	}
	require.NoError(t, mgr.GetClient().Create(ctx, col))
	require.Eventually(t, sentLabel, 30*time.Second, 100*time.Millisecond, "the label reaches plex.tv's share")
	assert.Eventually(t, func() bool { return slices.Contains(state().ExcludedLabels, label) }, 20*time.Second, 100*time.Millisecond)
}
