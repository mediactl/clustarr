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

package manager

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/k8s"
)

// TestManagerCacheOptions is §5.6's one merged cache: the lease
// manager.clustarr.io, the pinned default field owner, Secret and ConfigMap
// never cached, only the transcode Jobs (pools and grafts, both labelled
// managed-by) selected, and nothing stripping MediaFile status.mediaInfo.
func TestManagerCacheOptions(t *testing.T) {
	o := DefaultOptions()
	o.Namespace = "clustarr-system"
	opts := managerOptions(o)

	assert.True(t, opts.LeaderElection)
	assert.Equal(t, LeaderElectionID, opts.LeaderElectionID)
	assert.Equal(t, "clustarr-system", opts.LeaderElectionNamespace)
	assert.Equal(t, string(k8s.DefaultFieldOwner), opts.Client.FieldOwner)
	assert.Equal(t, "clustarr", opts.Client.FieldOwner)
	require.NotNil(t, opts.Client.Cache)
	var disabled []string
	for _, obj := range opts.Client.Cache.DisableFor {
		disabled = append(disabled, fmt.Sprintf("%T", obj))
	}
	assert.ElementsMatch(t, []string{"*v1.Secret", "*v1.ConfigMap", "*v1alpha1.Album", "*v1alpha1.Audiobook", "*v1alpha1.Book",
		"*v1alpha1.Episode", "*v1alpha1.Issue", "*v1alpha1.MediaFile"}, disabled,
		"the library kinds are never read from the cache (the ADR-0025 batch, E5)")

	// The transcode Jobs by their label, and the livetv Service's
	// EndpointSlices, which say whether the Live TV executor is reachable
	// (ADR-0025 part 8); no apps/v1 or MediaFile entry, and never the
	// cluster's every slice.
	require.Len(t, opts.Cache.ByObject, 2)
	selected := map[string]string{}
	for obj, by := range opts.Cache.ByObject {
		require.NotNil(t, by.Label)
		assert.Contains(t, by.Namespaces, "clustarr-system")
		assert.Len(t, by.Namespaces, 1)
		assert.Nil(t, by.Transform, "the manager reads status.mediaInfo; nothing strips it (§5.6)")
		selected[fmt.Sprintf("%T", obj)] = by.Label.String()
	}
	assert.Equal(t, map[string]string{
		"*v1.Job":           "app.kubernetes.io/managed-by=transcode",
		"*v1.EndpointSlice": "kubernetes.io/service-name=livetv",
	}, selected)

	assert.NotNil(t, opts.Cache.DefaultTransform, "managedFields stay stripped")
	assert.Nil(t, opts.NewCache, "Movie and Series are plain informers; no kind is held as compressed rows")
	assert.Equal(t, k8s.CacheSyncTimeout, opts.Controller.CacheSyncTimeout)
	assert.Nil(t, opts.Controller.SkipNameValidation, "production validates controller names")

	o.LeaderElect = false
	assert.False(t, managerOptions(o).LeaderElection, "--leader-elect=false runs without the lease")
	o.SkipNameValidation = true
	require.NotNil(t, managerOptions(o).Controller.SkipNameValidation)
	assert.True(t, *managerOptions(o).Controller.SkipNameValidation)
}

// The intel-work Lease is written through the leader-election Role, which
// grants Leases in the manager's own namespace alone.
func TestTheIntelWorkLeaseMustBeInTheManagersNamespace(t *testing.T) {
	// The leader-election Role grants Lease writes in the leader-election
	// namespace (--leader-election-namespace, else --namespace), so a Lease
	// anywhere else would be refused at the first pass; and a Lease the
	// cache never holds (outside --watch-namespace) could never be read.
	ref := types.NamespacedName{Namespace: "clustarr-system", Name: "clustarr-intel-work"}
	check := func(mutate func(o *Options)) error {
		o := valid()
		o.Namespace, o.IntelWorkLease = "clustarr-system", ref
		mutate(&o)
		return o.Validate()
	}
	assert.NoError(t, check(func(*Options) {}))
	assert.NoError(t, check(func(o *Options) { o.IntelWorkLease = types.NamespacedName{} }), "none configured")
	assert.NoError(t, check(func(o *Options) { o.Namespace, o.LeaderElectionNamespace = "other", "clustarr-system" }), "the leader-election namespace is the one that counts")
	err := check(func(o *Options) { o.Namespace = "other" })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--intel-work-lease")
	assert.Contains(t, err.Error(), "leader-election namespace other")
	err = check(func(o *Options) { o.LeaderElectionNamespace = "other" })
	require.ErrorContains(t, err, "leader-election namespace other")
	err = check(func(o *Options) { o.WatchNamespaces = []string{"media"} })
	require.ErrorContains(t, err, "--watch-namespace")
	assert.NoError(t, check(func(o *Options) { o.WatchNamespaces = []string{"media", "clustarr-system"} }))
}
