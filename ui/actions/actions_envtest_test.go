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

package actions_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/mediakind"
)

// creatorManager stands in for whichever controller or person created a
// catalog item -- the Series fan-out's r.Create, import, kubectl. It is a
// create, so an Update-operation entry, exactly like the fan-out's.
const creatorManager = "test-creator"

// monitoredOnly is the whole of what clustarr-ui may own on a catalog item
// after "monitor this": spec.monitored, one leaf, nothing else.
const monitoredOnly = `{"f:spec":{"f:monitored":{}}}`

// itemFixtures builds one valid object of every kind SetMonitored accepts,
// created with spec.monitored=true the way the Series fan-out sets it at
// creation. Required fields and patterns are from config/crd/bases.
var itemFixtures = map[mediakind.Kind]func(name, ns string) client.Object{
	mediakind.Movie: func(name, ns string) client.Object {
		return &catalogv1alpha1.Movie{ObjectMeta: meta(name, ns), Spec: catalogv1alpha1.MovieSpec{
			TmdbID: 603, QualityProfileRef: "hd-1080p", RootFolderRef: "movies", Monitored: new(true),
		}}
	},
	mediakind.Series: func(name, ns string) client.Object {
		return &catalogv1alpha1.Series{ObjectMeta: meta(name, ns), Spec: catalogv1alpha1.SeriesSpec{
			TvdbID: 81189, QualityProfileRef: "hd-1080p", RootFolderRef: "tv", Monitored: new(true),
		}}
	},
	mediakind.Episode: func(name, ns string) client.Object {
		return &catalogv1alpha1.Episode{ObjectMeta: meta(name, ns), Spec: catalogv1alpha1.EpisodeSpec{
			SeriesRef: "breaking-bad", SeasonNumber: 1, EpisodeNumber: 1, Monitored: new(true),
		}}
	},
	mediakind.Artist: func(name, ns string) client.Object {
		return &catalogv1alpha1.Artist{ObjectMeta: meta(name, ns), Spec: catalogv1alpha1.ArtistSpec{
			MusicBrainzID: "a74b1b7f-71a5-4011-9441-d0b5e4122711", QualityProfileRef: "lossless",
			RootFolderRef: "music", Monitored: new(true),
		}}
	},
	mediakind.Album: func(name, ns string) client.Object {
		return &catalogv1alpha1.Album{ObjectMeta: meta(name, ns), Spec: catalogv1alpha1.AlbumSpec{
			ArtistRef: "radiohead", ReleaseGroupID: "b1392450-e666-3926-a536-22c65f834433", Monitored: new(true),
		}}
	},
	mediakind.Author: func(name, ns string) client.Object {
		return &catalogv1alpha1.Author{ObjectMeta: meta(name, ns), Spec: catalogv1alpha1.AuthorSpec{
			OpenLibraryID: "OL23919A", QualityProfileRef: "ebook", RootFolderRef: "books", Monitored: new(true),
		}}
	},
	mediakind.Book: func(name, ns string) client.Object {
		// A standalone book names its profile and root (the 2026-11-10 CEL rule).
		return &catalogv1alpha1.Book{ObjectMeta: meta(name, ns), Spec: catalogv1alpha1.BookSpec{
			WorkID: "OL82563W", Monitored: new(true), QualityProfileRef: new("ebook"), RootFolderRef: new("books"),
		}}
	},
	mediakind.Audiobook: func(name, ns string) client.Object {
		return &catalogv1alpha1.Audiobook{ObjectMeta: meta(name, ns), Spec: catalogv1alpha1.AudiobookSpec{
			ASIN: "B017V4IM1G", QualityProfileRef: "audiobook", RootFolderRef: "audiobooks", Monitored: new(true),
		}}
	},
	mediakind.Comic: func(name, ns string) client.Object {
		return &catalogv1alpha1.Comic{ObjectMeta: meta(name, ns), Spec: catalogv1alpha1.ComicSpec{
			Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "4050-2127", QualityProfileRef: "comic",
			RootFolderRef: "comics", Monitored: new(true),
		}}
	},
	mediakind.Issue: func(name, ns string) client.Object {
		return &catalogv1alpha1.Issue{ObjectMeta: meta(name, ns), Spec: catalogv1alpha1.IssueSpec{
			ComicRef: "saga", Number: "1", CalculatedNumberCentis: 100, Monitored: new(true),
		}}
	},
}

func meta(name, ns string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: ns} }

// The real-apiserver proof that a write of the ui's never lands on status
// (ruling R2) is each remaining action's own envtest in this package --
// config, settings, add -- with the helpers below. The actions that were
// here (monitor, search, grab, rescan, rename) are asked of the manager's
// data service (ADR-0028), whose writes are no longer the ui's: the same
// proof for the service's field manager belongs with pkg/data/dataserver.

// recordingWriter is an actions.Writer over a real client that records the
// object and verb of every call, so the test can map them to the RBAC
// resource the apiserver routed them to.
type recordingWriter struct {
	c   client.Client
	mu  sync.Mutex
	log []writeCall
}

type writeCall struct {
	obj  client.Object
	verb string
}

func (r *recordingWriter) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	r.record(obj, "create")
	return r.c.Create(ctx, obj, opts...)
}

func (r *recordingWriter) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	r.record(obj, "patch")
	return r.c.Patch(ctx, obj, patch, opts...)
}

func (r *recordingWriter) record(obj client.Object, verb string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.log = append(r.log, writeCall{obj: obj, verb: verb})
}

func (r *recordingWriter) calls() []writeCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]writeCall(nil), r.log...)
}

func mustGVK(t *testing.T, obj runtime.Object, scheme *runtime.Scheme) schema.GroupVersionKind {
	t.Helper()
	gvk, err := apiutil.GVKForObject(obj, scheme)
	require.NoError(t, err)
	return gvk
}

func getUnstructured(
	ctx context.Context, t *testing.T, c client.Client, gvk schema.GroupVersionKind, name, ns string,
) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, u))
	return u
}

// requireNeverOnStatus is the guard itself: no clustarr-ui managedFields
// entry is on the status subresource, and none mentions f:status.
func requireNeverOnStatus(t *testing.T, obj metav1.Object) {
	t.Helper()
	for _, e := range obj.GetManagedFields() {
		if e.Manager != actions.FieldManager {
			continue
		}
		require.NotEqual(t, "status", e.Subresource,
			"%s/%s: field manager %s has a managedFields entry on the status subresource -- the UI never "+
				"writes status (amendment §A3.2, ruling R2)", obj.GetNamespace(), obj.GetName(), e.Manager)
		require.NotContains(t, fieldsOf(t, e), "f:status",
			"%s/%s: field manager %s owns a status field", obj.GetNamespace(), obj.GetName(), e.Manager)
	}
}

// requireOneUIEntry returns obj's single clustarr-ui entry, which must be on
// the main resource and be an Update (a create or a merge patch, never an
// apply).
func requireOneUIEntry(t *testing.T, obj metav1.Object) metav1.ManagedFieldsEntry {
	t.Helper()
	var found []metav1.ManagedFieldsEntry
	for _, e := range obj.GetManagedFields() {
		if e.Manager == actions.FieldManager {
			found = append(found, e)
		}
	}
	require.Len(t, found, 1, "%s/%s: want exactly one %s entry, got %+v",
		obj.GetNamespace(), obj.GetName(), actions.FieldManager, found)
	require.Empty(t, found[0].Subresource)
	require.Equal(t, metav1.ManagedFieldsOperationUpdate, found[0].Operation)
	return found[0]
}

func requireFieldsContain(t *testing.T, e metav1.ManagedFieldsEntry, path ...string) {
	t.Helper()
	_, found := lookup(fieldsOf(t, e), path...)
	require.True(t, found, "%s does not own %v: %s", e.Manager, path, e.FieldsV1.GetRawString())
}

func fieldsOf(t *testing.T, e metav1.ManagedFieldsEntry) map[string]any {
	t.Helper()
	if e.FieldsV1 == nil {
		return map[string]any{}
	}
	var m map[string]any
	require.NoError(t, json.Unmarshal(e.FieldsV1.GetRawBytes(), &m))
	return m
}

func lookup(m map[string]any, path ...string) (any, bool) {
	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = mm[p]; !ok {
			return nil, false
		}
	}
	return cur, true
}
