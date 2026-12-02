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

package library_test

import (
	"errors"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/test/librarytest"
)

func newEpisode(name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Episode",
		"metadata": map[string]any{"name": name, "namespace": "media"},
		"spec":     map[string]any{"seriesRef": "s", "seasonNumber": int64(1), "episodeNumber": int64(1)},
	}}
}

func episodeStatus(name string, status map[string]any) *unstructured.Unstructured {
	u := newEpisode(name)
	delete(u.Object, "spec")
	u.Object["status"] = status
	return u
}

// TestAWriteOutsideItsShareIsRefusedWhole: catalog-grab sends the phase,
// which is catalog's: the write is refused with ErrNotOwner, as Forbidden,
// and nothing of it is made -- not even its own share's field.
func TestAWriteOutsideItsShareIsRefusedWhole(t *testing.T) {
	st := nativeStore(t)
	ctx := t.Context()
	sch := librarySchema(t, "Episode")
	_, err := st.Create(ctx, newEpisode("pilot"), "catalog-series")
	require.NoError(t, err)
	before, err := st.Apply(ctx, episodeStatus("pilot", map[string]any{"phase": "Wanted"}), "catalog", true, true)
	require.NoError(t, err)
	_, err = st.Apply(ctx, episodeStatus("pilot", map[string]any{"phase": "Downloading", "lastSearchedAt": "2026-12-01T00:00:00Z"}), "catalog-grab", true, true)
	var refused *library.ErrNotOwner
	require.True(t, errors.As(err, &refused), "an ErrNotOwner: %v", err)
	assert.True(t, apierrors.IsForbidden(err), "answered as Forbidden")
	assert.Equal(t, "status.phase", refused.Refused[0].Path)
	after, err := st.Get(ctx, sch, "media", "pilot", false)
	require.NoError(t, err)
	assert.Equal(t, before.GetResourceVersion(), after.GetResourceVersion(), "nothing was written")
	_, has, _ := unstructured.NestedString(after.Object, "status", "lastSearchedAt")
	assert.False(t, has, "not even the field the share holds")
}

// TestAWriteSendsOnlyWhatChanged: an apply that changes one status leaf
// sends one statement; one that changes a list touches the parent and
// replaces only that list's table; one that changes nothing sends nothing.
func TestAWriteSendsOnlyWhatChanged(t *testing.T) {
	st := nativeStore(t)
	ctx := t.Context()
	_, err := st.Create(ctx, newEpisode("pilot"), "catalog-series")
	require.NoError(t, err)
	_, err = st.Apply(ctx, episodeStatus("pilot", map[string]any{"phase": "Wanted", "conditions": []any{
		map[string]any{"type": "Ready", "status": "False", "reason": "Wanted", "lastTransitionTime": "2026-12-01T00:00:00Z", "message": ""},
	}}), "catalog", true, true)
	require.NoError(t, err)
	sent := func(status map[string]any) int64 {
		t.Helper()
		before := library.NativeStatementsForTest()
		_, err := st.Apply(ctx, episodeStatus("pilot", status), "catalog", true, true)
		require.NoError(t, err)
		return library.NativeStatementsForTest() - before
	}
	ready := func(reason string) []any {
		return []any{map[string]any{"type": "Ready", "status": "False", "reason": reason, "lastTransitionTime": "2026-12-01T00:00:00Z", "message": ""}}
	}
	assert.Equal(t, int64(1), sent(map[string]any{"phase": "Downloading", "conditions": ready("Wanted")}), "one leaf: one UPDATE")
	assert.Equal(t, int64(3), sent(map[string]any{"phase": "Downloading", "conditions": ready("Grabbed")}), "a list: the parent touched, its table's row deleted and inserted")
	assert.Equal(t, int64(0), sent(map[string]any{"phase": "Downloading", "conditions": ready("Grabbed")}), "nothing changed: nothing sent")
}

// TestARecreateDuringTheWindowKeepsBothRows: a deleted object's row stays
// beside the one made again under its name, each with its own uid; a Get
// reads the new one; the feed has the old one's D and the new one's A.
func TestARecreateDuringTheWindowKeepsBothRows(t *testing.T) {
	st := nativeStore(t)
	ctx := t.Context()
	sch := librarySchema(t, "Episode")
	first, err := st.Create(ctx, newEpisode("pilot"), "catalog-series")
	require.NoError(t, err)
	require.NoError(t, st.Delete(ctx, sch, "media", "pilot", library.Preconditions{}))
	_, err = st.Get(ctx, sch, "media", "pilot", false)
	require.True(t, apierrors.IsNotFound(err), "a deleted object is gone to a read")
	second, err := st.Create(ctx, newEpisode("pilot"), "catalog-series")
	require.NoError(t, err)
	assert.NotEqual(t, first.GetUID(), second.GetUID())
	got, err := st.Get(ctx, sch, "media", "pilot", false)
	require.NoError(t, err)
	assert.Equal(t, second.GetUID(), got.GetUID())
	var rows int
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT count(*) FROM library.episode WHERE name = 'pilot'`).Scan(&rows))
	assert.Equal(t, 2, rows, "the deleted row stays until the trim")
	var ops []string
	r, err := st.DB().QueryContext(ctx, `SELECT op::text || ':' || uid::text FROM library.change WHERE kind = 'Episode' ORDER BY seq`)
	require.NoError(t, err)
	for r.Next() {
		var s string
		require.NoError(t, r.Scan(&s))
		ops = append(ops, s)
	}
	require.NoError(t, r.Err())
	assert.Equal(t, []string{"A:" + string(first.GetUID()), "D:" + string(first.GetUID()), "A:" + string(second.GetUID())}, ops)
}

// TestTheNativeStoreMatchesTheJSONStore: seeded random legal writes per
// kind -- each share by its real operation, values from a small domain --
// go to today's store (server-side apply, held to a real apiserver by the
// differential suites) and to the native one: each accepts or refuses
// alike, and after each step the two objects are equal. Static ownership
// on the real write path is proved equal to server-side apply here.
func TestTheNativeStoreMatchesTheJSONStore(t *testing.T) {
	tab := ownership.Default()
	for _, sch := range mustSchemas(t) {
		kind := sch.GVK.Kind
		t.Run(kind, func(t *testing.T) {
			native := nativeStore(t)
			jsonStore := librarytest.Start(t).Store(t, nil)
			ctx := t.Context()
			g := &writeGen{tab: tab, kind: kind, rng: rand.New(rand.NewPCG(3, uint64(len(kind)))), root: sch.StructuralForTest()}
			seed := withMeta(sch, map[string]any{"spec": map[string]any{}})
			for _, k := range []string{"uid", "resourceVersion", "generation", "creationTimestamp", "labels", "annotations", "finalizers", "ownerReferences"} {
				unstructured.RemoveNestedField(seed.Object, "metadata", k)
			}
			seed.Object["spec"] = validSpecs[kind]
			// Each kind is made by its real creator: a MediaFile by
			// import's apply, which then owns its spec in server-side
			// apply as the table says it does; the rest by the default
			// owner, whose fields nothing applies over.
			creator := map[string]string{"MediaFile": "import-worker"}[kind]
			if creator == "" {
				creator = "clustarr"
			}
			var errJ, errN error
			if creator == "import-worker" {
				_, errJ = jsonStore.Apply(ctx, seed.DeepCopy(), creator, false, true)
				_, errN = native.Apply(ctx, seed.DeepCopy(), creator, false, true)
			} else {
				_, errJ = jsonStore.Create(ctx, seed.DeepCopy(), creator)
				_, errN = native.Create(ctx, seed.DeepCopy(), creator)
			}
			if errJ != nil {
				t.Skipf("no valid seed object of %s from the generator: %v", kind, errJ)
			}
			require.NoError(t, errN)
			shares := g.shares()
			accepted := 0
			for step := 0; step < 300; step++ {
				sh := shares[g.rng.IntN(len(shares))]
				status := sh.Subresource == "status"
				body := g.body(sh, patchShares[sh])
				var errJ, errN error
				if patchShares[sh] {
					raw := []byte(mustJSON(body))
					_, errJ = jsonStore.Patch(ctx, sch, "media", "x", raw, sh.Manager, status)
					_, errN = native.Patch(ctx, sch, "media", "x", raw, sh.Manager, status)
				} else {
					applied := &unstructured.Unstructured{Object: body}
					applied.SetAPIVersion(sch.GVK.GroupVersion().String())
					applied.SetKind(kind)
					applied.SetName("x")
					applied.SetNamespace("media")
					_, errJ = jsonStore.Apply(ctx, applied.DeepCopy(), sh.Manager, status, true)
					_, errN = native.Apply(ctx, applied.DeepCopy(), sh.Manager, status, true)
				}
				require.Equal(t, errJ == nil, errN == nil, "step %d %s/%s %s: json %v, native %v", step, sh.Manager, sh.Subresource, mustJSON(body), errJ, errN)
				if errJ != nil {
					continue
				}
				accepted++
				a, err := jsonStore.Get(ctx, sch, "media", "x", false)
				require.NoError(t, err)
				b, err := native.Get(ctx, sch, "media", "x", false)
				require.NoError(t, err)
				if diff := parts(sch.StructuralForTest(), b.Object, a.Object, status); diff != "" {
					t.Fatalf("step %d: %s/%s %s\n  differs at: %s", step, sh.Manager, sh.Subresource, mustJSON(body), diff)
				}
			}
			t.Logf("%d of 300 random writes accepted by both", accepted)
			require.Positive(t, accepted)
		})
	}
}

// validSpecs are a valid spec of each kind, the seed of a random sequence.
var validSpecs = map[string]map[string]any{
	"MediaFile": {"path": "/data/m/x.mkv", "sizeBytes": int64(1), "modTime": "2026-12-01T00:00:00Z", "mediaRef": map[string]any{"kind": "movie", "name": "heat"}},
	"Episode":   {"seriesRef": "s", "seasonNumber": int64(1), "episodeNumber": int64(1)},
	"Album":     {"artistRef": "a", "releaseGroupID": "b1392450-e666-3926-a536-22c65f834433"},
	"Book":      {"workID": "OL1W", "qualityProfileRef": "hd", "rootFolderRef": "books"},
	"Audiobook": {"asin": "B000000001", "qualityProfileRef": "hd", "rootFolderRef": "audiobooks"},
	"Issue":     {"comicRef": "saga", "number": "1", "calculatedNumberCentis": int64(100)},
}

// TestAnAppliedNullIsRefusedLikeTheJSONStore: server-side apply judges an
// applied object with its nulls, so a null where the schema takes a string
// is Invalid. The native apply refuses it alike rather than pruning it
// away first.
func TestAnAppliedNullIsRefusedLikeTheJSONStore(t *testing.T) {
	native := nativeStore(t)
	jsonStore := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	for name, st := range map[string]*library.Store{"json": jsonStore, "native": native} {
		_, err := st.Create(ctx, newEpisode("pilot"), "catalog-series")
		require.NoError(t, err, name)
		_, err = st.Apply(ctx, episodeStatus("pilot", map[string]any{"lastSearchedAt": nil}), "catalog-grab", true, true)
		assert.True(t, apierrors.IsInvalid(err), "%s: an applied null is Invalid: %v", name, err)
	}
}

// TestAReleaseThatEmptiesARootIsRefusedLikeTheJSONStore: server-side apply
// rebuilds a map it removes from, and one left with no field is null. So
// an apply that releases every field under status -- leaves, a whole
// container, or a container's only leaf -- leaves status null, which the
// schema refuses; a release that leaves another holder's field stands. The
// native store answers each alike.
func TestAReleaseThatEmptiesARootIsRefusedLikeTheJSONStore(t *testing.T) {
	ctx := t.Context()
	album := func(status map[string]any) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Album",
			"metadata": map[string]any{"name": "x", "namespace": "media"}}}
		if status != nil {
			u.Object["status"] = status
		}
		return u
	}
	type step struct {
		manager string
		status  map[string]any
	}
	for _, c := range []struct {
		name    string
		steps   []step
		last    map[string]any // the first step's manager applies it last
		refused bool
	}{
		{"a whole container", []step{{"catalog-nfo", map[string]any{"nfo": map[string]any{"hash": "h"}}}}, nil, true},
		{"a container's leaf", []step{{"catalog-metadata", map[string]any{"metadata": map[string]any{"title": "t"}}}}, nil, true},
		{"two leaves", []step{{"catalog", map[string]any{"phase": "Wanted", "cutoffMet": true}}}, nil, true},
		{"an applied empty object is no field", []step{{"catalog-nfo", map[string]any{"nfo": map[string]any{"hash": "h"}}}}, map[string]any{"nfo": map[string]any{}}, true},
		{"an empty map-list holds nothing up", []step{{"catalog-metadata", map[string]any{"metadata": map[string]any{"title": "t"}}}}, map[string]any{"artwork": []any{}}, true},
		{"an empty atomic list holds it up", []step{{"catalog-metadata", map[string]any{"metadata": map[string]any{"title": "t"}}}}, map[string]any{"metadata": map[string]any{"genres": []any{}}}, false},
		{"another holder's field stays", []step{{"catalog-nfo", map[string]any{"nfo": map[string]any{"hash": "h"}}}, {"catalog", map[string]any{"phase": "Wanted"}}}, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			for name, st := range map[string]*library.Store{"json": librarytest.Start(t).Store(t, nil), "native": nativeStore(t)} {
				u := album(nil)
				u.Object["spec"] = validSpecs["Album"]
				_, err := st.Create(ctx, u, "clustarr")
				require.NoError(t, err, name)
				for _, s := range c.steps {
					_, err = st.Apply(ctx, album(s.status), s.manager, true, true)
					require.NoError(t, err, name)
				}
				_, err = st.Apply(ctx, album(c.last), c.steps[0].manager, true, true)
				assert.Equal(t, c.refused, apierrors.IsInvalid(err), "%s: %v", name, err)
				if !c.refused {
					require.NoError(t, err, name)
				}
			}
		})
	}
}
