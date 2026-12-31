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

// Package dataservice runs the data service in the manager (ADR-0028): the
// data layer over the manager's own client (pkg/data) and its gRPC face
// (pkg/data/dataserver), on every replica. A replica that is not the leader
// serves too: it reads the same store and the same apiserver, a library Get
// from the store since only the leader's feeds keep the byte cache.
package dataservice

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/data/lookup"
	"github.com/mediactl/clustarr/pkg/iptv/tables"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libindex"
)

// What the data service writes, it writes as the manager (ADR-0019: the
// manager is the only writer of every custom resource), for a caller that
// holds no client of the cluster: the items a person adds and edits, the
// requests a person makes (a search, a scan), and every settings kind,
// made, changed and removed. These are the writes the ui's own role
// granted it while it wrote them itself.
//
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=searches;libraryscans;rootfolders;qualityprofiles;delayprofiles;overlayprofiles;metadataproviders;importlists;importexclusions;backlogsearches;plexcollections;plexhublayouts;plexusers;plexinvites;plexsharings,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=plexservers;plexlibraries,verbs=get;list;watch
// +kubebuilder:rbac:groups=index.clustarr.io,resources=indexers;indexerdefinitions;indexerproxies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=download.clustarr.io,resources=downloadclients,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=transcode.clustarr.io,resources=transcodeprofiles,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=subtitle.clustarr.io,resources=subtitleprofiles;subtitleproviders,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=clustarr.io,resources=iptvproviders;iptvchannels;models,verbs=get;list;watch;create;update;patch;delete

// EnvToken names the environment variable holding the bearer token the
// service asks every caller for. It is a secret, so it is read from the
// environment and is no flag.
const EnvToken = "CLUSTARR_DATA_TOKEN"

// DefaultBindAddress is --data-bind-address' default.
const DefaultBindAddress = ":9090"

// groupSuffix is what every clustarr API group ends with: the kinds the
// service serves beside the library's.
const groupSuffix = "clustarr.io"

// Options configure the service.
type Options struct {
	// BindAddress is where the gRPC service listens; k8s.DisabledBindAddress
	// serves none.
	BindAddress string
	// Token is the bearer token every call must carry; empty asks for none.
	Token string
	// Namespace is the namespace the install's objects live in: an id on
	// the wire names an object in it.
	Namespace string
	// Recommend is the recommender's buckets for RecommendService.Why. The
	// bus is connected after the service is registered, so the caller fills
	// it before the manager starts; empty, Why answers Unavailable.
	Recommend *dataserver.Recommend
	// PlexAccounts is plex.tv on the owner's token for
	// PlexSharingService.SetPlexAvatar: the Plex users reconciler, which is
	// registered after the service, so the caller fills it before the
	// manager starts; empty, the call is refused.
	PlexAccounts *dataserver.PlexAccounts
	// Artwork is the artwork store the images a person uploads are kept in,
	// filled as Recommend is once the bus is connected.
	Artwork *dataserver.Artwork
}

// RegisterIndexes registers the indexes the Plex provider's lookups read
// by (pkg/data/lookup) with fi, the manager's: a custom resource's on its
// cache, a library kind's in the store's index tables (libindex).
func RegisterIndexes(ctx context.Context, fi client.FieldIndexer) error {
	for _, i := range lookup.Indexes() {
		if err := fi.IndexField(ctx, i.Object, i.Name, i.Extract); err != nil {
			return fmt.Errorf("data service: the lookup index %s of %s: %w", i.Name, i.Kind(), err)
		}
	}
	return nil
}

// Register adds the data layer and its gRPC service to mgr, over mgr's own
// client and cache and the library store.
func Register(mgr ctrl.Manager, store *library.Store, o Options) error {
	if o.BindAddress == k8s.DisabledBindAddress {
		return nil
	}
	var groups []string
	seen := map[string]bool{}
	for gvk := range mgr.GetScheme().AllKnownTypes() {
		if strings.HasSuffix(gvk.Group, groupSuffix) && !seen[gvk.Group] {
			seen[gvk.Group] = true
			groups = append(groups, gvk.Group)
		}
	}
	if err := RegisterIndexes(context.Background(), mgr.GetFieldIndexer()); err != nil {
		return err
	}
	layer, err := data.New(data.Options{
		Client: mgr.GetClient(), Store: store, Informers: mgr.GetCache(), Groups: groups,
		// The manager's cache strips an IndexerDefinition's spec.yaml
		// (internal/cli/manager's cache options): read whole, so the yaml is
		// served and an update made from the read never writes it away.
		Whole:     []schema.GroupVersionKind{indexv1alpha1.GroupVersion.WithKind("IndexerDefinition")},
		APIReader: mgr.GetAPIReader(),
		Indexes: func(gvk schema.GroupVersionKind) []string {
			var names []string
			for name := range libindex.Registered(gvk) {
				names = append(names, name)
			}
			return names
		},
	})
	if err != nil {
		return fmt.Errorf("data service: %w", err)
	}
	if store != nil && !layer.ReadsRowsByBytes() {
		// The manager's client is pkg/library/readwrite's; anything else
		// here would decode every library object it serves.
		return errors.New("data service: the manager's client has no byte face of the library store")
	}
	if err := mgr.Add(k8s.EveryReplica(layer.Start)); err != nil {
		return fmt.Errorf("data service: %w", err)
	}
	if err := mgr.Add(k8s.EveryReplica(func(ctx context.Context) error {
		lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", o.BindAddress)
		if err != nil {
			return fmt.Errorf("data service: listen on %s: %w", o.BindAddress, err)
		}
		so := dataserver.Options{Token: o.Token, Namespace: o.Namespace, Secrets: mgr.GetClient(), Recommend: o.Recommend, PlexAccounts: o.PlexAccounts, Artwork: o.Artwork}
		if store != nil {
			// Live TV's playlists and guides, as the executor writes them
			// (the Live TV rows design, 2026-12-03).
			so.Guides = tables.NewReader(store.DB())
		}
		return dataserver.Serve(ctx, lis, layer, so)
	})); err != nil {
		return fmt.Errorf("data service: %w", err)
	}
	return nil
}
