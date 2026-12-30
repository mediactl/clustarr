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

package ownership_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mediactl/clustarr/pkg/library/ownership"
)

var (
	catalogMain   = ownership.Share{Manager: "catalog"}
	catalogStatus = ownership.Share{Manager: "catalog", Subresource: "status"}
	grabStatus    = ownership.Share{Manager: "catalog-grab", Subresource: "status"}
	seriesMain    = ownership.Share{Manager: "catalog-series"}
	importWorker  = ownership.Share{Manager: "import-worker"}
	ui            = ownership.Share{Manager: "clustarr-ui"}
	owner         = ownership.Share{Manager: ownership.DefaultOwner}
)

func obj(kind string, content map[string]any) *unstructured.Unstructured {
	o := map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": kind,
		"metadata": map[string]any{"name": "x", "namespace": "media"},
	}
	for k, v := range content {
		if k == "metadata" {
			for mk, mv := range v.(map[string]any) {
				o["metadata"].(map[string]any)[mk] = mv
			}
			continue
		}
		o[k] = v
	}
	return &unstructured.Unstructured{Object: o}
}

func compose(t *testing.T, kind string, live *unstructured.Unstructured, h ownership.Holders, w ownership.Write) (*unstructured.Unstructured, ownership.Holders, []ownership.NotOwner) {
	t.Helper()
	out, next, refused, err := ownership.Compose(ownership.Default(), kind, live, h, w)
	require.NoError(t, err)
	return out, next, refused
}

func field(t *testing.T, u *unstructured.Unstructured, path ...string) (any, bool) {
	t.Helper()
	v, ok, err := unstructured.NestedFieldNoCopy(u.Object, path...)
	require.NoError(t, err)
	return v, ok
}

// An exclusive apply is a complete declaration of its share: what it leaves
// out of its share goes, and another share's fields stay.
func TestAnExclusiveApplyReleasesWhatItLeavesOut(t *testing.T) {
	live := obj("Episode", map[string]any{"status": map[string]any{
		"phase": "Wanted", "hasFile": false, "title": "Pilot", "lastSearchedAt": "2026-12-01T00:00:00Z",
	}})
	out, _, refused := compose(t, "Episode", live, nil, ownership.Write{
		Op: ownership.OpApply, Share: catalogStatus,
		Body: obj("Episode", map[string]any{"status": map[string]any{"phase": "Missing"}}).Object,
	})
	assert.Empty(t, refused)
	assert.Equal(t, map[string]any{"phase": "Missing", "title": "Pilot", "lastSearchedAt": "2026-12-01T00:00:00Z"}, out.Object["status"],
		"hasFile, catalog's and left out, goes; the series' title and grab's time stay")
}

// A nested rule inside another share's subtree: catalog's apply that omits
// status.metadata keeps the gateway's document and drops catalog's own
// selectedReleaseID.
func TestAnApplyReleasesOnlyItsOwnLeavesInsideAnothersSubtree(t *testing.T) {
	live := obj("Album", map[string]any{"status": map[string]any{
		"phase": "Wanted", "metadata": map[string]any{"title": "OK Computer", "selectedReleaseID": "r1"},
	}})
	out, _, refused := compose(t, "Album", live, nil, ownership.Write{
		Op: ownership.OpApply, Share: catalogStatus,
		Body: obj("Album", map[string]any{"status": map[string]any{"phase": "Wanted"}}).Object,
	})
	assert.Empty(t, refused)
	assert.Equal(t, map[string]any{"phase": "Wanted", "metadata": map[string]any{"title": "OK Computer"}}, out.Object["status"])
}

// TestTwoSubresourcesOfOneManagerKeepEachOthersFields: catalog writes a
// MediaFile's labels and swap takeover as one share and its status as
// another; neither apply releases the other's fields.
func TestTwoSubresourcesOfOneManagerKeepEachOthersFields(t *testing.T) {
	live := obj("MediaFile", map[string]any{
		"metadata": map[string]any{"labels": map[string]any{"catalog.clustarr.io/hdr": "false"}},
		"spec":     map[string]any{"path": "/a.mkv", "sourceSizeBytes": int64(9)},
		"status":   map[string]any{"probeHash": "p1", "conditions": []any{}},
	})
	out, _, refused := compose(t, "MediaFile", live, ownership.Holders{"spec.path": {importWorker}}, ownership.Write{
		Op: ownership.OpApply, Share: catalogStatus,
		Body: obj("MediaFile", map[string]any{"status": map[string]any{"probeHash": "p2"}}).Object,
	})
	assert.Empty(t, refused)
	assert.Equal(t, map[string]any{"probeHash": "p2"}, out.Object["status"])
	v, ok := field(t, out, "spec", "sourceSizeBytes")
	assert.True(t, ok, "the status apply keeps the main share's source size")
	assert.Equal(t, int64(9), v)
	_, ok = field(t, out, "metadata", "labels", "catalog.clustarr.io/hdr")
	assert.True(t, ok, "and its labels")

	out, _, refused = compose(t, "MediaFile", out, ownership.Holders{"spec.path": {importWorker}}, ownership.Write{
		Op: ownership.OpApply, Share: catalogMain,
		Body: obj("MediaFile", map[string]any{"metadata": map[string]any{"labels": map[string]any{"catalog.clustarr.io/hdr": "true"}}}).Object,
	})
	assert.Empty(t, refused)
	assert.Equal(t, map[string]any{"probeHash": "p2"}, out.Object["status"], "the main apply keeps status")
	_, ok = field(t, out, "spec", "sourceSizeBytes")
	assert.False(t, ok, "and releases its own source size, which it left out (a re-point)")
	v, _ = field(t, out, "spec", "path")
	assert.Equal(t, "/a.mkv", v, "a shared field it never held stays")
}

// A shared field's holders: the same value joins, another value takes it
// alone, leaving it out leaves the set, and the last holder's omission
// clears it.
func TestASharedFieldFollowsItsHolders(t *testing.T) {
	live := obj("MediaFile", map[string]any{"spec": map[string]any{"path": "/a.mkv", "mediaRef": map[string]any{"kind": "Movie", "name": "heat"}}})
	h := ownership.Holders{"spec.path": {importWorker}}
	swap := func(path string) ownership.Write {
		return ownership.Write{Op: ownership.OpApply, Share: catalogMain, Body: obj("MediaFile", map[string]any{"spec": map[string]any{"path": path}}).Object}
	}

	out, h, refused := compose(t, "MediaFile", live, h, swap("/a.mkv"))
	assert.Empty(t, refused)
	assert.ElementsMatch(t, []ownership.Share{importWorker, catalogMain}, h["spec.path"], "the same value joins")

	out, h, _ = compose(t, "MediaFile", out, h, swap("/b.mp4"))
	assert.Equal(t, []ownership.Share{catalogMain}, h["spec.path"], "another value takes it alone")
	v, _ := field(t, out, "spec", "path")
	assert.Equal(t, "/b.mp4", v)

	rescan := ownership.Write{Op: ownership.OpApply, Share: importWorker, Body: obj("MediaFile", map[string]any{"spec": map[string]any{
		"path": "/b.mp4", "mediaRef": map[string]any{"kind": "Movie", "name": "heat"},
	}}).Object}
	out, h, _ = compose(t, "MediaFile", out, h, rescan)
	assert.ElementsMatch(t, []ownership.Share{importWorker, catalogMain}, h["spec.path"], "import observes the same value and joins")

	leave := ownership.Write{Op: ownership.OpApply, Share: catalogMain, Body: obj("MediaFile", map[string]any{}).Object}
	out, h, _ = compose(t, "MediaFile", out, h, leave)
	assert.Equal(t, []ownership.Share{importWorker}, h["spec.path"], "leaving it out leaves the set")
	v, _ = field(t, out, "spec", "path")
	assert.Equal(t, "/b.mp4", v, "and the field stays while a holder is left")

	gone := ownership.Write{Op: ownership.OpApply, Share: importWorker, Body: obj("MediaFile", map[string]any{"spec": map[string]any{
		"mediaRef": map[string]any{"kind": "Movie", "name": "heat"},
	}}).Object}
	out, h, _ = compose(t, "MediaFile", out, h, gone)
	_, ok := field(t, out, "spec", "path")
	assert.False(t, ok, "the last holder's omission clears it")
	assert.Empty(t, h["spec.path"])
}

// A merge patch of a shared field takes it alone: the person's monitored
// flag after the Series' first fan-out.
func TestAMergePatchTakesASharedFieldAlone(t *testing.T) {
	live := obj("Episode", map[string]any{"spec": map[string]any{"seriesRef": "s", "seasonNumber": int64(1), "episodeNumber": int64(1), "monitored": true}})
	out, h, refused := compose(t, "Episode", live, ownership.Holders{"spec.monitored": {seriesMain}},
		ownership.Write{Op: ownership.OpMergePatch, Share: ui, Body: map[string]any{"spec": map[string]any{"monitored": false}}})
	assert.Empty(t, refused)
	assert.Equal(t, []ownership.Share{ui}, h["spec.monitored"])
	v, _ := field(t, out, "spec", "monitored")
	assert.Equal(t, false, v)
	v, _ = field(t, out, "spec", "seriesRef")
	assert.Equal(t, "s", v, "a merge patch writes only what it names")
}

// Keyed labels: an owner's apply replaces every key under its prefixes and
// leaves every other key.
func TestAKeyedApplyReplacesItsPrefixesKeys(t *testing.T) {
	live := obj("MediaFile", map[string]any{"metadata": map[string]any{"labels": map[string]any{
		"catalog.clustarr.io/hdr": "false", "catalog.clustarr.io/kind": "movie", "mine": "x",
	}}})
	out, _, refused := compose(t, "MediaFile", live, nil, ownership.Write{
		Op: ownership.OpApply, Share: catalogMain,
		Body: obj("MediaFile", map[string]any{"metadata": map[string]any{"labels": map[string]any{"catalog.clustarr.io/hdr": "true"}}}).Object,
	})
	assert.Empty(t, refused)
	assert.Equal(t, map[string]string{"catalog.clustarr.io/hdr": "true", "mine": "x"}, out.GetLabels())
}

// A merge patch names keys and null removes one; a consumer may remove a
// key it does not own and may not set one; an intent no handler consumes
// is the person's alone.
func TestAMergePatchOfAnnotationsNamesKeys(t *testing.T) {
	live := obj("Album", map[string]any{"metadata": map[string]any{"annotations": map[string]any{
		"clustarr.io/refresh-metadata": "n1", "other": "y",
	}}})
	out, _, refused := compose(t, "Album", live, nil, ownership.Write{
		Op: ownership.OpMergePatch, Share: owner,
		Body: map[string]any{"metadata": map[string]any{"annotations": map[string]any{"clustarr.io/refresh-metadata": nil}}},
	})
	assert.Empty(t, refused, "the default owner consumes the person's refresh")
	assert.Equal(t, map[string]string{"other": "y"}, out.GetAnnotations())

	_, _, refused = compose(t, "Album", live, nil, ownership.Write{
		Op: ownership.OpMergePatch, Share: owner,
		Body: map[string]any{"metadata": map[string]any{"annotations": map[string]any{"clustarr.io/refresh-metadata": "n2"}}},
	})
	require.Len(t, refused, 1, "a consumer may not set the key")
	assert.Equal(t, "metadata.annotations[clustarr.io/refresh-metadata]", refused[0].Path)

	mf := obj("MediaFile", map[string]any{"metadata": map[string]any{"annotations": map[string]any{"transcode.clustarr.io/retry": "n1"}}})
	_, _, refused = compose(t, "MediaFile", mf, nil, ownership.Write{
		Op: ownership.OpMergePatch, Share: owner,
		Body: map[string]any{"metadata": map[string]any{"annotations": map[string]any{"transcode.clustarr.io/retry": nil}}},
	})
	require.Len(t, refused, 1, "a transcode intent has no consumer: its handled nonce is recorded in status")

	_, _, refused = compose(t, "MediaFile", mf, nil, ownership.Write{
		Op: ownership.OpMergePatch, Share: ui,
		Body: map[string]any{"metadata": map[string]any{"annotations": map[string]any{"someone.example/new": "x"}}},
	})
	require.Len(t, refused, 1, "a key no rule names is refused, the ui's write included")
}

// Finalizers are judged per element: the default owner removes its own.
func TestFinalizersAreJudgedPerElement(t *testing.T) {
	live := obj("Episode", map[string]any{"metadata": map[string]any{"finalizers": []any{"catalog.clustarr.io/episode", "download.clustarr.io/transfers"}}})
	next := live.DeepCopy()
	next.SetFinalizers([]string{"download.clustarr.io/transfers"})
	out, _, refused := compose(t, "Episode", live, nil, ownership.Write{Op: ownership.OpUpdate, Share: owner, Body: next.Object})
	assert.Empty(t, refused)
	assert.Equal(t, []string{"download.clustarr.io/transfers"}, out.GetFinalizers())

	_, _, refused = compose(t, "Episode", live, nil, ownership.Write{Op: ownership.OpUpdate, Share: catalogMain, Body: next.Object})
	require.Len(t, refused, 1, "catalog owns no finalizer")
	assert.Equal(t, "metadata.finalizers[catalog.clustarr.io/episode]", refused[0].Path)
}

// An apply that finds no live object is a create: any field, no refusal,
// and every shared field it sets is held by it.
func TestAnApplyWithNoLiveObjectIsACreate(t *testing.T) {
	body := obj("Album", map[string]any{"spec": map[string]any{"artistRef": "radiohead", "releaseGroupID": "rg", "monitored": false}})
	out, h, refused := compose(t, "Album", nil, nil, ownership.Write{Op: ownership.OpApply, Share: importWorker, Body: body.Object})
	assert.Empty(t, refused)
	assert.Equal(t, body.Object["spec"], out.Object["spec"])
	assert.Empty(t, h, "an Album has no shared field")

	mf := obj("MediaFile", map[string]any{"spec": map[string]any{"path": "/a.mkv"}})
	_, h, _ = compose(t, "MediaFile", nil, nil, ownership.Write{Op: ownership.OpCreate, Share: importWorker, Body: mf.Object})
	assert.Equal(t, []ownership.Share{importWorker}, h["spec.path"])
}

// An update is judged on the paths it changes: a whole object sent back
// with one field changed is refused only on that field.
func TestAnUpdateIsJudgedOnWhatItChanges(t *testing.T) {
	live := obj("Episode", map[string]any{
		"spec":   map[string]any{"seriesRef": "s", "monitored": true},
		"status": map[string]any{"phase": "Wanted"},
	})
	next := live.DeepCopy()
	require.NoError(t, unstructured.SetNestedField(next.Object, "Missing", "status", "phase"))
	_, _, refused := compose(t, "Episode", live, ownership.Holders{"spec.monitored": {ui}},
		ownership.Write{Op: ownership.OpUpdate, Share: catalogStatus, Body: next.Object})
	assert.Empty(t, refused, "the unchanged spec it carries is not judged")
}

// A write outside its share is refused path by path, and the rest of it
// composes.
func TestAWriteOutsideItsShareIsRefusedAndTheRestComposes(t *testing.T) {
	live := obj("Episode", map[string]any{"status": map[string]any{"phase": "Wanted", "lastSearchedAt": "a"}})
	out, _, refused := compose(t, "Episode", live, nil, ownership.Write{
		Op: ownership.OpApply, Share: grabStatus,
		Body: obj("Episode", map[string]any{"status": map[string]any{"phase": "Missing", "lastSearchedAt": "b"}}).Object,
	})
	require.Len(t, refused, 1)
	assert.Equal(t, ownership.NotOwner{Kind: "Episode", Share: grabStatus, Path: "status.phase"}, refused[0])
	assert.Equal(t, map[string]any{"phase": "Wanted", "lastSearchedAt": "b"}, out.Object["status"])
}

// A swap writes spec.original false, and nothing here defaults it back.
func TestComposeNeverDefaults(t *testing.T) {
	live := obj("MediaFile", map[string]any{"spec": map[string]any{"path": "/a.mkv", "original": true}})
	out, _, _ := compose(t, "MediaFile", live, ownership.Holders{"spec.path": {importWorker}, "spec.original": {importWorker}},
		ownership.Write{Op: ownership.OpApply, Share: catalogMain, Body: obj("MediaFile", map[string]any{"spec": map[string]any{"path": "/a.mp4", "original": false}}).Object})
	v, _ := field(t, out, "spec", "original")
	assert.Equal(t, false, v)
}

// A status apply ignores the spec and metadata it carries, as the status
// subresource does.
func TestAStatusWriteIgnoresTheRestOfTheObject(t *testing.T) {
	live := obj("Episode", map[string]any{"spec": map[string]any{"monitored": true}, "status": map[string]any{"phase": "Wanted"}})
	out, _, refused := compose(t, "Episode", live, nil, ownership.Write{
		Op: ownership.OpApply, Share: catalogStatus,
		Body: obj("Episode", map[string]any{"spec": map[string]any{"monitored": false}, "status": map[string]any{"phase": "Missing"}}).Object,
	})
	assert.Empty(t, refused)
	v, _ := field(t, out, "spec", "monitored")
	assert.Equal(t, true, v)
}
