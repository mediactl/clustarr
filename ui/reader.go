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

package ui

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1alpha1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	subtitlev1alpha1 "github.com/mediactl/clustarr/api/subtitle/v1alpha1"
	transcodev1alpha1 "github.com/mediactl/clustarr/api/transcode/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/cacheguard"
	"github.com/mediactl/clustarr/pkg/library/libview"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// readerSchemeFuncs is corev1 plus the six Clustarr API groups: catalog,
// index, download, transcode, subtitle and clustarr.io (Live TV). It is deliberately NOT
// pkg/k8s.AddToSchemeFuncs: that list also carries batchv1, appsv1,
// coordinationv1 and eventsv1 for the controllers that create Jobs,
// Deployments and Leases, none of which ui ever touches, and -- the
// load-bearing reason -- ui/ must never import pkg/k8s at all. Task D3-4
// adds an AST guard asserting exactly that (modelled on
// cmd/clustarr/bus_hooks_guard_test.go, per the design plan); a duplicated,
// narrower list here costs five lines and is what keeps that guard true
// rather than something D3-4 has to go change.
var readerSchemeFuncs = []func(*runtime.Scheme) error{
	corev1.AddToScheme,
	catalogv1alpha1.AddToScheme,
	indexv1alpha1.AddToScheme,
	downloadv1alpha1.AddToScheme,
	transcodev1alpha1.AddToScheme,
	subtitlev1alpha1.AddToScheme,
	clustarrv1alpha1.AddToScheme,
}

// NewReaderScheme returns the scheme [NewClusterReader]'s cache maps
// GroupVersionKinds through: corev1 plus the six Clustarr API groups. It
// takes no cluster and cannot fail from anything but a programming error in
// a generated AddToScheme.
func NewReaderScheme() (*runtime.Scheme, error) {
	s := runtime.NewScheme()
	for _, add := range readerSchemeFuncs {
		if err := add(s); err != nil {
			return nil, fmt.Errorf("ui: build reader scheme: %w", err)
		}
	}
	return s, nil
}

// MustNewReaderScheme is [NewReaderScheme] for package-level initialisation,
// mirroring pkg/k8s.MustNewScheme. The only way it fails is a programming
// error in a generated AddToScheme.
func MustNewReaderScheme() *runtime.Scheme {
	s, err := NewReaderScheme()
	utilruntime.Must(err)
	return s
}

// NewClusterReader builds ui's one seam onto the cluster: a standalone,
// informer-backed cache over scheme for the custom resources, started
// against cfg, and view for the library kinds, which are rows of the
// library store and in no cache (ADR-0024; the owner's ruling of
// 2026-12-02 that every library-kind informer goes): a read of one goes to
// the view, any other to the cache, which refuses every library kind. A nil
// view reads none of them.
//
// It returns a [client.Reader] rather than the cache itself on purpose --
// handing back the narrower type is what keeps a caller from ever reaching
// for Get/List's absent siblings Create, Update, Patch or Delete. See
// CLAUDE.md: "The UI never writes status and owns no CRD."
//
// The projection (ui/projection) finds the cache's informers behind the
// Reader and hangs a change handler on each custom resource kind it lists,
// and the view's change hook for the library kinds, so an unchanged
// library is not listed again; that writes nothing.
//
// ui deliberately runs no controller-runtime manager (design plan ruling
// R1, internal/cli/ui and config/manager/ui.yaml): a manager would
// reintroduce the metrics port, the health port and leader election that
// both of those files record ui as intentionally without, for a process
// that only ever reads. cache.New plus a goroutine gives informer-backed
// reads with none of that.
//
// The cache is started in a goroutine bound to ctx and NewClusterReader
// returns immediately -- it does not block on the first sync, so a caller on
// an unreachable or slow cluster is never stuck in construction. The second
// return value waits for the cache's sync and the view's first snapshot,
// which a readiness probe can poll per request. The view is run by its
// caller (internal/cli/ui).
//
// The error log on a Start failure reads through ctx's logger
// (pkg/obs/logging.FromContext, per CLAUDE.md -- no package-level logger).
func NewClusterReader(
	ctx context.Context, cfg *rest.Config, scheme *runtime.Scheme, view *libview.View,
) (client.Reader, func(context.Context) bool, error) {
	// managedFields are stripped from every cached object: the ui reads
	// none of them. The cache refuses every library kind (cacheguard.Guarded,
	// the architect's guard 2): the view holds those, and an informer of
	// one would hold the whole kind a second time.
	schemas, err := library.Embedded()
	if err != nil {
		return nil, nil, fmt.Errorf("ui: library schemas: %w", err)
	}
	c, err := cacheguard.Guarded(cache.New, schemas, scheme)(cfg, cache.Options{Scheme: scheme, DefaultTransform: cache.TransformStripManagedFields()})
	if err != nil {
		return nil, nil, fmt.Errorf("ui: build cluster cache: %w", err)
	}
	go func() {
		if err := c.Start(ctx); err != nil && ctx.Err() == nil {
			logging.FromContext(ctx).Error("ui cluster reader cache stopped", "err", err)
		}
	}()
	r := &clusterReader{cache: c, view: view}
	return r, r.waitForSync, nil
}

// clusterReader reads the library kinds from the view and every other kind
// from the cache.
type clusterReader struct {
	cache cache.Cache
	view  *libview.View
}

func (r *clusterReader) viewHolds(obj runtime.Object) bool { return r.view != nil && r.view.Holds(obj) }

// Get implements client.Reader.
func (r *clusterReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if r.viewHolds(obj) {
		return r.view.Get(ctx, key, obj, opts...)
	}
	return r.cache.Get(ctx, key, obj, opts...)
}

// List implements client.Reader.
func (r *clusterReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if r.viewHolds(list) {
		return r.view.List(ctx, list, opts...)
	}
	return r.cache.List(ctx, list, opts...)
}

// GetInformer is the cache's informer of a custom resource kind, where the
// projection hangs its change handler.
func (r *clusterReader) GetInformer(ctx context.Context, obj client.Object, opts ...cache.InformerGetOption) (cache.Informer, error) {
	return r.cache.GetInformer(ctx, obj, opts...)
}

// Holds says a read of obj's kind goes to the view.
func (r *clusterReader) Holds(obj runtime.Object) bool { return r.viewHolds(obj) }

// OnChange runs fn after each change the view applies.
func (r *clusterReader) OnChange(fn func()) {
	if r.view != nil {
		r.view.OnChange(fn)
	}
}

func (r *clusterReader) waitForSync(ctx context.Context) bool {
	if !r.cache.WaitForCacheSync(ctx) {
		return false
	}
	return r.view == nil || r.view.WaitForSync(ctx)
}

// ReaderIndexes are the parent-to-children indexes every page lists a
// parent's children through (2026-11-10 design §9): a Series' Episodes, an
// Artist's Albums, an Author's Books and Audiobooks, a Comic's Issues --
// never a namespace List filtered in memory, which the first author page
// did and which is O(watched x listed) on a real library. They are all
// library kinds: the view (internal/cli/ui's libview) keeps them.
func ReaderIndexes() []libview.Index {
	return []libview.Index{
		{Object: &catalogv1alpha1.Episode{}, Field: EpisodeSeriesRefField, Extract: IndexEpisodeBySeriesRef},
		{Object: &catalogv1alpha1.Album{}, Field: AlbumArtistRefField, Extract: IndexAlbumByArtistRef},
		{Object: &catalogv1alpha1.Book{}, Field: BookAuthorRefField, Extract: IndexBookByAuthorRef},
		{Object: &catalogv1alpha1.Issue{}, Field: IssueComicRefField, Extract: IndexIssueByComicRef},
		{Object: &catalogv1alpha1.Audiobook{}, Field: AudiobookAuthorRefField, Extract: IndexAudiobookByAuthorRef},
	}
}

// EpisodeSeriesRefField selects a Series' Episodes: the field index the
// ui's view keeps ([ReaderIndexes]), spelled as the apiserver
// spells Episode's selectable field (+kubebuilder:selectablefield on
// .spec.seriesRef, no leading dot), so one client.MatchingFields reads the
// index in the ui's view and the fieldSelector on a raw client.
const EpisodeSeriesRefField = "spec.seriesRef"

// IndexEpisodeBySeriesRef is [EpisodeSeriesRefField]'s extractor.
func IndexEpisodeBySeriesRef(o client.Object) []string {
	ep, ok := o.(*catalogv1alpha1.Episode)
	if !ok || ep.Spec.SeriesRef == "" {
		return nil
	}
	return []string{ep.Spec.SeriesRef}
}

// The children indexes of the non-video containers (2026-11-10 design §9),
// each spelled as its spec field: a page lists an Artist's Albums with
// client.MatchingFields{AlbumArtistRefField: artist}, and so on. Album's
// artistRef and Issue's comicRef are selectable fields on the apiserver
// too, so a raw client reads them as a fieldSelector; Book's and
// Audiobook's authorRef are not, and read only through the ui's view.
const (
	AlbumArtistRefField     = "spec.artistRef"
	BookAuthorRefField      = "spec.authorRef"
	IssueComicRefField      = "spec.comicRef"
	AudiobookAuthorRefField = "spec.authorRef"
)

// IndexAlbumByArtistRef is [AlbumArtistRefField]'s extractor.
func IndexAlbumByArtistRef(o client.Object) []string {
	a, ok := o.(*catalogv1alpha1.Album)
	if !ok || a.Spec.ArtistRef == "" {
		return nil
	}
	return []string{a.Spec.ArtistRef}
}

// IndexBookByAuthorRef is [BookAuthorRefField]'s extractor; a standalone
// Book (no authorRef) is under no author.
func IndexBookByAuthorRef(o client.Object) []string {
	b, ok := o.(*catalogv1alpha1.Book)
	if !ok || b.Spec.AuthorRef == nil || *b.Spec.AuthorRef == "" {
		return nil
	}
	return []string{*b.Spec.AuthorRef}
}

// IndexIssueByComicRef is [IssueComicRefField]'s extractor.
func IndexIssueByComicRef(o client.Object) []string {
	is, ok := o.(*catalogv1alpha1.Issue)
	if !ok || is.Spec.ComicRef == "" {
		return nil
	}
	return []string{is.Spec.ComicRef}
}

// IndexAudiobookByAuthorRef is [AudiobookAuthorRefField]'s extractor; an
// Audiobook linked to no Author is under none.
func IndexAudiobookByAuthorRef(o client.Object) []string {
	a, ok := o.(*catalogv1alpha1.Audiobook)
	if !ok || a.Spec.AuthorRef == nil || *a.Spec.AuthorRef == "" {
		return nil
	}
	return []string{*a.Spec.AuthorRef}
}
