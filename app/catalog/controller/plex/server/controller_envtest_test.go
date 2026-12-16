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

package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/plex/server"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plexpush"
	"github.com/mediactl/clustarr/test/librarytest"
)

// receiver is cluster-plex's /api/v1/config as far as the manager sees it:
// it keeps each declaration put to it and answers each library applied.
type receiver struct {
	mu    sync.Mutex
	down  bool
	puts  []plexpush.Declaration
	dries []bool
}

func (f *receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method != http.MethodPut || r.URL.Path != plexpush.ConfigPath || r.Header.Get("X-Plex-Token") != "tok" {
		http.Error(w, "no", http.StatusNotFound)
		return
	}
	if f.down {
		http.Error(w, "no lease holder", http.StatusServiceUnavailable)
		return
	}
	var d plexpush.Declaration
	if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	dry := r.URL.Query().Get("dryRun") == "true"
	f.puts, f.dries = append(f.puts, d), append(f.dries, dry)
	res := plexpush.ConfigResult{DryRun: dry, Source: plexpush.SourceDeclared, Hash: d.Hash, Leader: "plex-1", Undeclared: []string{"Home Videos"}}
	if dry {
		res.Source = plexpush.SourceValues
		res.Plan = []string{"adopt library \"Movies\" (section 3)"}
	}
	for i, l := range d.Libraries {
		res.Libraries = append(res.Libraries, plexpush.LibraryResult{Name: l.Name, SectionKey: string(rune('3' + i)), Agent: l.Provider, Locations: []string{"/media/x"}})
	}
	for _, p := range d.Providers {
		res.Providers = append(res.Providers, plexpush.ProviderResult{URI: p.URI, State: plexpush.ProviderRegistered})
	}
	_ = json.NewEncoder(w).Encode(res)
}

func (f *receiver) last() (plexpush.Declaration, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.puts[len(f.puts)-1], f.dries[len(f.dries)-1]
}

func startEnv(t *testing.T) client.Client {
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	const base = "../../../../../config/crd/bases/"
	env := &envtest.Environment{CRDInstallOptions: envtest.CRDInstallOptions{Paths: []string{
		base + "catalog.clustarr.io_plexservers.yaml",
		base + "catalog.clustarr.io_plexlibraries.yaml",
		base + "catalog.clustarr.io_rootfolders.yaml",
	}}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	c, err := librarytest.NewClient(cfg, client.Options{Scheme: k8s.MustNewScheme()})
	require.NoError(t, err)
	return c
}

func condition(conds []metav1.Condition, typ string) metav1.Condition {
	if c := apimeta.FindStatusCondition(conds, typ); c != nil {
		return *c
	}
	return metav1.Condition{}
}

// TestTheRulesRefuseWhatProvisioningWould: the CRDs refuse at admission
// what cluster-plex's provisioner would refuse on the lease holder.
func TestTheRulesRefuseWhatProvisioningWould(t *testing.T) {
	c := startEnv(t)
	ctx := t.Context()
	require.NoError(t, c.Create(ctx, &corev1.Namespace{Name: "rules"}))
	srv := func(name string, spec catalogv1alpha1.PlexServerSpec) error {
		return c.Create(ctx, &catalogv1alpha1.PlexServer{Name: name, Namespace: "rules", Spec: spec})
	}
	assert.True(t, apierrors.IsInvalid(srv("other", catalogv1alpha1.PlexServerSpec{})), "there is one, named plex")
	assert.True(t, apierrors.IsInvalid(srv("plex", catalogv1alpha1.PlexServerSpec{LANNetworks: []string{"10.0.0.0"}})), "a network is a CIDR")
	assert.True(t, apierrors.IsInvalid(srv("plex", catalogv1alpha1.PlexServerSpec{MaintenanceWindow: &catalogv1alpha1.HourWindow{StartHour: 3, EndHour: 3}})))
	assert.True(t, apierrors.IsInvalid(srv("plex", catalogv1alpha1.PlexServerSpec{MaintenanceWindow: &catalogv1alpha1.HourWindow{StartHour: 3, EndHour: 24}})))
	require.NoError(t, srv("plex", catalogv1alpha1.PlexServerSpec{LANNetworks: []string{"10.0.0.0/8", "fd00::/8"}, MaintenanceWindow: &catalogv1alpha1.HourWindow{StartHour: 23, EndHour: 4}}))

	good := catalogv1alpha1.PlexLibrarySpec{Title: "Movies", Type: "Movie", Agent: "Clustarr", RootFolderRefs: []string{"movies"}}
	for name, mutate := range map[string]func(*catalogv1alpha1.PlexLibrarySpec){
		"projected-on-plex-agent": func(s *catalogv1alpha1.PlexLibrarySpec) { s.Agent = "PlexMovie" },
		"projected-music":         func(s *catalogv1alpha1.PlexLibrarySpec) { s.Type, s.Agent = "Music", "Clustarr" },
		"native-on-clustarr":      func(s *catalogv1alpha1.PlexLibrarySpec) { s.Mode = "Native" },
		"agent-of-another-type":   func(s *catalogv1alpha1.PlexLibrarySpec) { s.Mode, s.Agent = "Native", "PlexMusicNFO" },
		"former-title-is-title":   func(s *catalogv1alpha1.PlexLibrarySpec) { s.FormerTitles = []string{"Movies"} },
		"season-titles-on-movies": func(s *catalogv1alpha1.PlexLibrarySpec) {
			s.Settings = &catalogv1alpha1.PlexLibrarySettings{SeasonTitles: new(true)}
		},
		"no-folders": func(s *catalogv1alpha1.PlexLibrarySpec) { s.RootFolderRefs = nil },
	} {
		spec := good
		mutate(&spec)
		err := c.Create(ctx, &catalogv1alpha1.PlexLibrary{Name: name, Namespace: "rules", Spec: spec})
		assert.True(t, apierrors.IsInvalid(err), "%s: %v", name, err)
	}
	for name, spec := range map[string]catalogv1alpha1.PlexLibrarySpec{
		"movies": good,
		"audio":  {Title: "Audio Books", Type: "Music", Mode: "Native", Agent: "PlexMusicNFO", RootFolderRefs: []string{"audio"}},
		"tv": {
			Title: "TV Shows", FormerTitles: []string{"Clustarr TV"}, Type: "Show", Agent: "Clustarr", RootFolderRefs: []string{"tv"},
			Settings: &catalogv1alpha1.PlexLibrarySettings{SeasonTitles: new(true)},
		},
	} {
		require.NoError(t, c.Create(ctx, &catalogv1alpha1.PlexLibrary{Name: name, Namespace: "rules", Spec: spec}), name)
	}
	var got catalogv1alpha1.PlexLibrary
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "rules", Name: "movies"}, &got))
	assert.Equal(t, catalogv1alpha1.PlexLibraryProjected, got.Spec.Mode, "Projected by default")
	assert.Equal(t, "en-US", got.Spec.Language)
}

// TestTheDeclarationIsPutAndAnswered runs the reconciler against an
// apiserver holding the generated CRDs and a receiver on the real client:
// paused, a plan; unpaused, the apply, each object's status the
// manager's; deleted, the release, then the finalizer goes.
func TestTheDeclarationIsPutAndAnswered(t *testing.T) {
	c := startEnv(t)
	ctx := t.Context()
	const ns = "clustarr-system"
	require.NoError(t, c.Create(ctx, &corev1.Namespace{Name: ns}))

	f := &receiver{}
	hs := httptest.NewServer(f)
	t.Cleanup(hs.Close)
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	r := &server.Reconciler{
		Client:      c,
		Receiver:    &plexpush.Client{BaseURL: hs.URL, Token: func(context.Context) (string, error) { return "tok", nil }},
		ProviderURL: ui,
		Now:         func() time.Time { return now },
	}
	pass := func() reconcile.Result {
		t.Helper()
		res, err := r.Reconcile(ctx, reconcile.Request{Namespace: ns, Name: catalogv1alpha1.PlexServerName})
		require.NoError(t, err)
		return res
	}

	_, libs, roots := talos()
	for name, rf := range roots {
		rf.ObjectMeta = metav1.ObjectMeta{Name: name, Namespace: ns}
		rf.Spec.Kind = "movie"
		require.NoError(t, c.Create(ctx, &rf), name)
	}
	for i := range libs {
		l := libs[i]
		l.ObjectMeta = metav1.ObjectMeta{Name: l.Name, Namespace: ns}
		require.NoError(t, c.Create(ctx, &l), l.Name)
	}
	lib := func(name string) catalogv1alpha1.PlexLibrary {
		t.Helper()
		var l catalogv1alpha1.PlexLibrary
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &l))
		return l
	}

	// No PlexServer: nothing is put, and each library says why.
	pass()
	assert.Empty(t, f.puts)
	assert.Equal(t, server.ReasonNoServer, condition(lib("movies").Status.Conditions, catalogv1alpha1.PlexConditionApplied).Reason)

	// Paused: a dry run, its plan in status, nothing applied.
	srv := &catalogv1alpha1.PlexServer{
		Name: "plex", Namespace: ns,
		Spec: catalogv1alpha1.PlexServerSpec{Paused: true, FriendlyName: "Cluster Plex"},
	}
	require.NoError(t, c.Create(ctx, srv))
	assert.Equal(t, 10*time.Minute, pass().RequeueAfter)
	d, dry := f.last()
	assert.True(t, dry)
	assert.Len(t, d.Libraries, 4)
	assert.Equal(t, d.Sum(), d.Hash, "the hash travels with the declaration")
	var got catalogv1alpha1.PlexServer
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(srv), &got))
	assert.Contains(t, got.Finalizers, server.Finalizer)
	assert.Equal(t, []string{`adopt library "Movies" (section 3)`}, got.Status.Plan)
	assert.Equal(t, metav1.ConditionTrue, condition(got.Status.Conditions, catalogv1alpha1.PlexConditionPlanned).Status)
	assert.Equal(t, server.ReasonPaused, condition(got.Status.Conditions, catalogv1alpha1.PlexConditionApplied).Reason)
	assert.Equal(t, catalogv1alpha1.PlexSourceValues, got.Status.Source)
	assert.Empty(t, got.Status.DeclarationHash, "nothing applied yet")
	assert.Equal(t, server.ReasonPaused, condition(lib("movies").Status.Conditions, catalogv1alpha1.PlexConditionApplied).Reason)

	// Unpaused: applied, and every status is the manager's.
	got.Spec.Paused = false
	require.NoError(t, c.Update(ctx, &got))
	pass()
	d, dry = f.last()
	assert.False(t, dry)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(srv), &got))
	assert.Equal(t, catalogv1alpha1.PlexSourceDeclared, got.Status.Source)
	assert.Equal(t, d.Hash, got.Status.DeclarationHash)
	assert.Equal(t, "plex-1", got.Status.Leader)
	assert.Equal(t, []string{"Home Videos"}, got.Status.Undeclared)
	assert.Len(t, got.Status.Providers, 2)
	assert.Empty(t, got.Status.Plan)
	assert.Empty(t, condition(got.Status.Conditions, catalogv1alpha1.PlexConditionPlanned).Type, "no plan while not paused")
	assert.Equal(t, metav1.ConditionTrue, condition(got.Status.Conditions, catalogv1alpha1.PlexConditionApplied).Status)
	movies := lib("movies")
	assert.Equal(t, metav1.ConditionTrue, condition(movies.Status.Conditions, catalogv1alpha1.PlexConditionApplied).Status)
	assert.Equal(t, plexpush.MoviesIdentifier, movies.Status.Agent)
	assert.NotEmpty(t, movies.Status.SectionKey)
	assert.Equal(t, movies.Generation, movies.Status.ObservedGeneration)
	assert.True(t, slices.ContainsFunc(movies.ManagedFields, func(m metav1.ManagedFieldsEntry) bool {
		return m.Manager == k8s.ManagerCatalog.String() && m.Subresource == "status"
	}), "the status is the manager's")

	// A RootFolder gone: that library is left out, the rest still sent.
	require.NoError(t, c.Delete(ctx, &catalogv1alpha1.RootFolder{Name: "anime", Namespace: ns}))
	pass()
	d, _ = f.last()
	assert.Len(t, d.Libraries, 3)
	assert.Equal(t, server.ReasonRootFolderNotFound, condition(lib("anime").Status.Conditions, catalogv1alpha1.PlexConditionApplied).Reason)

	// cluster-plex down: retried sooner, said in status.
	f.mu.Lock()
	f.down = true
	f.mu.Unlock()
	assert.Equal(t, time.Minute, pass().RequeueAfter)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(srv), &got))
	assert.Equal(t, server.ReasonUnavailable, condition(got.Status.Conditions, catalogv1alpha1.PlexConditionApplied).Reason)
	assert.Equal(t, d.Hash, got.Status.DeclarationHash, "what was applied is still said")

	// Deleted: held while the release is not taken, then let go.
	require.NoError(t, c.Delete(ctx, &got))
	assert.Equal(t, time.Minute, pass().RequeueAfter)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(srv), &got))
	f.mu.Lock()
	f.down = false
	f.mu.Unlock()
	pass()
	d, _ = f.last()
	assert.True(t, d.Release)
	assert.Empty(t, d.Libraries)
	assert.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(srv), &got)))
}
