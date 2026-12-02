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
	"fmt"
	"math/rand/v2"
	"os"
	"sort"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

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
// differential suites) and to the native one, until each kind has
// diffAccepted writes both accepted. Each accepts or refuses alike; after
// each step the two agree on the written part, the metadata, whether the
// version moved, and the holders of every shared path; and each accepted
// write sent again sends nothing natively and moves no version. What the
// accepted writes exercised is counted and held to minimums, so a change to
// the generator cannot quietly stop testing it. CLUSTARR_DIFF_SEED picks the
// seed (printed on failure); DIFF_TRACE=1 logs each step's holders, every
// refusal and every disagreement on the version in full.
func TestTheNativeStoreMatchesTheJSONStore(t *testing.T) {
	seed := uint64(3)
	if v := os.Getenv("CLUSTARR_DIFF_SEED"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		require.NoError(t, err, "CLUSTARR_DIFF_SEED")
		seed = n
	}
	tab := ownership.Default()
	for _, sch := range mustSchemas(t) {
		kind := sch.GVK.Kind
		t.Run(kind, func(t *testing.T) {
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("reproduce with CLUSTARR_DIFF_SEED=%d", seed)
				}
			})
			native := nativeStore(t)
			jsonStore := librarytest.Start(t).Store(t, nil)
			ctx := t.Context()
			g := &writeGen{tab: tab, kind: kind, rng: rand.New(rand.NewPCG(seed, uint64(len(kind)))), root: sch.StructuralForTest()}
			seedObj := withMeta(sch, map[string]any{"spec": map[string]any{}})
			for _, k := range []string{"uid", "resourceVersion", "generation", "creationTimestamp", "labels", "annotations", "finalizers", "ownerReferences"} {
				unstructured.RemoveNestedField(seedObj.Object, "metadata", k)
			}
			seedObj.Object["spec"] = validSpecs[kind]
			sp := sch.StructuralForTest().Properties["spec"]
			g.pin(&sp, "spec", validSpecs[kind])
			// Each kind is made by its real creator: a MediaFile by
			// import's apply, which then owns its spec in server-side
			// apply as the table says it does; the rest by the default
			// owner, whose fields nothing applies over.
			var errJ, errN error
			if kind == "MediaFile" {
				_, errJ = jsonStore.Apply(ctx, seedObj.DeepCopy(), "import-worker", false, true)
				_, errN = native.Apply(ctx, seedObj.DeepCopy(), "import-worker", false, true)
			} else {
				_, errJ = jsonStore.Create(ctx, seedObj.DeepCopy(), "clustarr")
				_, errN = native.Create(ctx, seedObj.DeepCopy(), "clustarr")
			}
			require.NoError(t, errJ)
			require.NoError(t, errN)
			shares := g.shares()
			send := func(st *library.Store, sh ownership.Share, body map[string]any) error {
				status := sh.Subresource == "status"
				if patchShares[sh] {
					_, err := st.Patch(ctx, sch, "media", "x", []byte(mustJSON(body)), sh.Manager, status)
					return err
				}
				applied := &unstructured.Unstructured{Object: runtime.DeepCopyJSON(body)}
				applied.SetAPIVersion(sch.GVK.GroupVersion().String())
				applied.SetKind(kind)
				applied.SetName("x")
				applied.SetNamespace("media")
				_, err := st.Apply(ctx, applied, sh.Manager, status, true)
				return err
			}
			get := func(st *library.Store) *unstructured.Unstructured {
				t.Helper()
				u, err := st.Get(ctx, sch, "media", "x", true)
				require.NoError(t, err)
				return u
			}
			covered := map[string]int{}
			accepted, step := 0, 0
			for ; accepted < diffAccepted && step < 20*diffAccepted; step++ {
				sh := shares[g.rng.IntN(len(shares))]
				status := sh.Subresource == "status"
				body := g.body(sh, patchShares[sh])
				beforeJ, beforeN := get(jsonStore), get(native)
				heldBefore, err := native.HoldersNativeForTest(ctx, sch, "media", "x")
				require.NoError(t, err)
				errJ, errN := send(jsonStore, sh, body), send(native, sh, body)
				require.Equal(t, errJ == nil, errN == nil, "step %d %s/%s %s: json %v, native %v", step, sh.Manager, sh.Subresource, mustJSON(body), errJ, errN)
				if errJ != nil {
					if os.Getenv("DIFF_TRACE") != "" {
						fmt.Printf("REFUSED %s/%s: %v\n", sh.Manager, sh.Subresource, errJ)
					}
					continue
				}
				accepted++
				a, b := get(jsonStore), get(native)
				what := fmt.Sprintf("step %d: %s/%s %s", step, sh.Manager, sh.Subresource, mustJSON(body))
				if diff := parts(sch.StructuralForTest(), b.Object, a.Object, status); diff != "" {
					t.Fatalf("%s\n  differs at: %s", what, diff)
				}
				require.Equal(t, metaOf(a), metaOf(b), "%s: the metadata", what)
				movedJ := a.GetResourceVersion() != beforeJ.GetResourceVersion()
				movedN := b.GetResourceVersion() != beforeN.GetResourceVersion()
				if movedJ != movedN && os.Getenv("DIFF_TRACE") != "" {
					t.Logf("MOVED %s\n  json before %s\n  json after  %s\n  native before %s\n  native after  %s\n  json meta before %s\n  json meta after  %s", what, mustJSON(beforeJ.Object["status"]), mustJSON(a.Object["status"]), mustJSON(beforeN.Object["status"]), mustJSON(b.Object["status"]), mustJSON(beforeJ.Object["metadata"]), mustJSON(a.Object["metadata"]))
				}
				switch {
				case movedN && !movedJ:
					t.Fatalf("%s: the native version moved for nothing (a spurious wake)", what)
				case movedJ && !movedN:
					// The JSON storage moves for its own bookkeeping too --
					// its ownership records, or a null left where an apply
					// emptied the labels -- with nothing a reader sees.
					require.Equal(t, sameContent(beforeJ), sameContent(a), "%s: the JSON version moved for a change the native store missed", what)
					covered["json-only-move"]++
				}
				heldN, err := native.HoldersNativeForTest(ctx, sch, "media", "x")
				require.NoError(t, err)
				heldJ, err := ownership.HoldersFromManaged(tab, kind, a.GetManagedFields())
				require.NoError(t, err)
				if os.Getenv("DIFF_TRACE") != "" {
					t.Logf("TRACE %s\n  json %v\n  native %v\n  json spec %s\n  json managed %s", what, holdersOf(heldJ), holdersOf(heldN), mustJSON(a.Object["spec"]), mustJSON(a.GetManagedFields()))
				}
				require.Equal(t, holdersOf(heldJ), holdersOf(heldN), "%s: the holders", what)

				// The same write again changes nothing.
				sent := library.NativeStatementsForTest()
				require.NoError(t, send(native, sh, body), "%s: sent again", what)
				require.NoError(t, send(jsonStore, sh, body), "%s: sent again (json)", what)
				assert.Equal(t, int64(0), library.NativeStatementsForTest()-sent, "%s: sent again, the native store sent statements", what)
				require.Equal(t, b.GetResourceVersion(), get(native).GetResourceVersion(), "%s: sent again, the version moved", what)

				countCoverage(covered, sch, sh, patchShares[sh], body, beforeN, b, heldBefore, heldN)
			}
			t.Logf("seed %d: %d of %d random writes accepted by both; exercised %v", seed, accepted, step, covered)
			require.Equal(t, diffAccepted, accepted, "the generator reached too few accepted writes")
			for _, c := range diffMinimums[kind] {
				assert.GreaterOrEqual(t, covered[c], diffMinimum, "%s exercised %q too little", kind, c)
			}
		})
	}
}

// diffAccepted is how many accepted writes each kind's run reaches, and
// diffMinimum how many of each kind of composition it must exercise.
const (
	diffAccepted = 300
	diffMinimum  = 3
)

// diffMinimums are the compositions each kind's writes can reach: a shared
// path joined by a same-value apply (MediaFile's spec, applied by import
// and catalog) or taken alone by a patch (an Episode's monitored), a
// release by an apply that leaves a field out, a label removed by a
// patch's null, a merge patch's null, a list replaced.
var diffMinimums = map[string][]string{
	"MediaFile": {"join", "release", "list"},
	"Episode":   {"take", "release", "keyed-removal", "null", "list"},
	"Album":     {"release", "keyed-removal", "null", "list"},
	"Book":      {"release", "keyed-removal", "null", "list"},
	"Audiobook": {"release", "keyed-removal", "null", "list"},
	"Issue":     {"release", "keyed-removal", "null", "list"},
}

// countCoverage counts what one accepted write exercised.
func countCoverage(covered map[string]int, sch *library.Schema, sh ownership.Share, merge bool, body map[string]any, before, after *unstructured.Unstructured, heldBefore, heldAfter ownership.Holders) {
	if os.Getenv("DIFF_TRACE") != "" {
		for path := range heldAfter {
			if fmt.Sprint(heldBefore[path]) != fmt.Sprint(heldAfter[path]) {
				fmt.Printf("HOLD %s %s: %v -> %v\n", sh.Manager, path, heldBefore[path], heldAfter[path])
			}
		}
		for path := range heldBefore {
			if _, ok := heldAfter[path]; !ok {
				fmt.Printf("HOLD %s %s: %v -> gone\n", sh.Manager, path, heldBefore[path])
			}
		}
	}
	for path, now := range heldAfter {
		was := heldBefore[path]
		switch {
		case len(now) > len(was) && len(was) > 0:
			covered["join"]++
		case len(now) == 1 && len(was) > 0 && (len(was) > 1 || was[0] != now[0]):
			covered["take"]++
		}
	}
	top := "spec"
	if sh.Subresource == "status" {
		top = "status"
	}
	b, a := flatLeaves(before.Object[top], top), flatLeaves(after.Object[top], top)
	for p, v := range b {
		if _, ok := a[p]; !ok && !merge {
			covered["release"]++
		}
		if _, isList := v.([]any); isList && mustJSON(v) != mustJSON(a[p]) {
			covered["list"]++
		}
	}
	for p, v := range a {
		if _, isList := v.([]any); isList && b[p] == nil {
			covered["list"]++
		}
	}
	for k := range before.GetLabels() {
		if _, ok := after.GetLabels()[k]; !ok {
			covered["keyed-removal"]++
		}
	}
	if merge && hasNull(body) {
		covered["null"]++
	}
}

// flatLeaves is v's leaves by path, a list being one leaf.
func flatLeaves(v any, path string) map[string]any {
	out := map[string]any{}
	if m, ok := v.(map[string]any); ok {
		for k, x := range m {
			for p, y := range flatLeaves(x, path+"."+k) {
				out[p] = y
			}
		}
		return out
	}
	if v != nil {
		out[path] = v
	}
	return out
}

func hasNull(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case map[string]any:
		for _, y := range x {
			if hasNull(y) {
				return true
			}
		}
	}
	return false
}

// sameContent is u as a reader sees it: no ownership records or version,
// and empty labels or annotations absent.
func sameContent(u *unstructured.Unstructured) string {
	c := u.DeepCopy()
	unstructured.RemoveNestedField(c.Object, "metadata", "managedFields")
	unstructured.RemoveNestedField(c.Object, "metadata", "resourceVersion")
	for _, f := range []string{"labels", "annotations"} {
		if m, _, _ := unstructured.NestedMap(c.Object, "metadata", f); len(m) == 0 {
			unstructured.RemoveNestedField(c.Object, "metadata", f)
		}
	}
	return mustJSON(c.Object)
}

// metaOf is the metadata both storages must agree on.
func metaOf(u *unstructured.Unstructured) map[string]any {
	return map[string]any{
		"generation": u.GetGeneration(), "finalizers": u.GetFinalizers(), "deletionTimestamp": u.GetDeletionTimestamp(),
		"ownerReferences": u.GetOwnerReferences(), "labels": u.GetLabels(), "annotations": u.GetAnnotations(),
	}
}

// holdersOf is h with each path's shares in order and empty sets dropped.
func holdersOf(h ownership.Holders) map[string][]string {
	out := map[string][]string{}
	for p, shs := range h {
		var names []string
		for _, sh := range shs {
			names = append(names, sh.Manager+"/"+sh.Subresource)
		}
		if len(names) == 0 {
			continue
		}
		sort.Strings(names)
		out[p] = names
	}
	return out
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

// TestAnApplyThatLosesTheCreateAppliesToTheWinner: appliers racing to make
// one object through an apply all succeed -- the ones that lose the create
// apply to the object the winner made, as the JSON storage's retry does --
// and both storages end with the same object.
func TestAnApplyThatLosesTheCreateAppliesToTheWinner(t *testing.T) {
	ctx := t.Context()
	sch := librarySchema(t, "MediaFile")
	got := map[string]*unstructured.Unstructured{}
	for name, st := range map[string]*library.Store{"json": librarytest.Start(t).Store(t, nil), "native": nativeStore(t)} {
		for round := range 5 {
			obj := fmt.Sprintf("race-%d", round)
			start := make(chan struct{})
			errs := make(chan error, 4)
			for range 4 {
				go func() {
					<-start
					u := withMeta(sch, map[string]any{"spec": validSpecs["MediaFile"]})
					for _, k := range []string{"uid", "resourceVersion", "generation", "creationTimestamp", "labels", "annotations", "finalizers", "ownerReferences"} {
						unstructured.RemoveNestedField(u.Object, "metadata", k)
					}
					u.SetName(obj)
					_, err := st.Apply(ctx, u, "import-worker", false, true)
					errs <- err
				}()
			}
			close(start)
			for range 4 {
				require.NoError(t, <-errs, "%s round %d: every applier succeeds", name, round)
			}
		}
		u, err := st.Get(ctx, sch, "media", "race-4", false)
		require.NoError(t, err)
		got[name] = u
	}
	if diff := parts(sch.StructuralForTest(), got["native"].Object, got["json"].Object, false); diff != "" {
		t.Fatalf("the storages differ at: %s", diff)
	}
}

// TestAnApplyThatCreatesOwnsNoDefaults: an apply that makes an object owns
// what it sent, not the schema's defaults. import's apply makes a
// MediaFile without spec.original (defaulted true); catalog then applies
// original true: server-side apply holds it as catalog's alone -- the
// native store too, rather than joining catalog beside import.
func TestAnApplyThatCreatesOwnsNoDefaults(t *testing.T) {
	ctx := t.Context()
	sch := librarySchema(t, "MediaFile")
	tab := ownership.Default()
	file := func(spec map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "MediaFile",
			"metadata": map[string]any{"name": "x", "namespace": "media"}, "spec": spec,
		}}
	}
	jsonStore, native := librarytest.Start(t).Store(t, nil), nativeStore(t)
	for _, st := range []*library.Store{jsonStore, native} {
		_, err := st.Apply(ctx, file(validSpecs["MediaFile"]), "import-worker", false, true)
		require.NoError(t, err)
		_, err = st.Apply(ctx, file(map[string]any{"original": true}), "catalog", false, true)
		require.NoError(t, err)
	}
	a, err := jsonStore.Get(ctx, sch, "media", "x", true)
	require.NoError(t, err)
	want, err := ownership.HoldersFromManaged(tab, "MediaFile", a.GetManagedFields())
	require.NoError(t, err)
	got, err := native.HoldersNativeForTest(ctx, sch, "media", "x")
	require.NoError(t, err)
	assert.Equal(t, []string{"catalog/"}, holdersOf(want)["spec.original"], "server-side apply's holders")
	assert.Equal(t, holdersOf(want), holdersOf(got))
}

// TestCrossShareWritesAreRefusedWhole: the realistic mistakes the
// differential suites' sequences no longer make -- a manager writing a
// field of another's share, a hand repair as a manager that owns nothing
// -- are refused natively with ErrNotOwner, nothing written, the version
// unchanged.
func TestCrossShareWritesAreRefusedWhole(t *testing.T) {
	st := nativeStore(t)
	ctx := t.Context()
	sch := librarySchema(t, "Issue")
	issue := func(status map[string]any) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Issue",
			"metadata": map[string]any{"name": "saga-1", "namespace": "media"},
		}}
		if status != nil {
			u.Object["status"] = status
		} else {
			u.Object["spec"] = validSpecs["Issue"]
		}
		return u
	}
	_, err := st.Create(ctx, issue(nil), "clustarr")
	require.NoError(t, err)
	_, err = st.Apply(ctx, issue(map[string]any{"title": "Chapter One"}), "catalog-fanout", true, true)
	require.NoError(t, err)
	before, err := st.Get(ctx, sch, "media", "saga-1", false)
	require.NoError(t, err)
	cond := map[string]any{"type": "SearchFailed", "status": "True", "reason": "NoResults", "message": "", "lastTransitionTime": "2026-11-26T00:00:00Z"}
	for name, write := range map[string]func() error{
		"catalog-grab sends conditions": func() error {
			_, err := st.Apply(ctx, issue(map[string]any{"lastSearchedAt": "2026-11-26T01:00:00Z", "conditions": []any{cond}}), "catalog-grab", true, true)
			return err
		},
		"catalog takes the fan-out's title": func() error {
			_, err := st.Apply(ctx, issue(map[string]any{"phase": "Wanted", "title": "Chapter 1"}), "catalog", true, true)
			return err
		},
		"a hand repair as kubectl-edit": func() error {
			_, err := st.Patch(ctx, sch, "media", "saga-1", []byte(`{"status":{"overview":"x"}}`), "kubectl-edit", true)
			return err
		},
	} {
		err := write()
		var refused *library.ErrNotOwner
		require.True(t, errors.As(err, &refused), "%s: an ErrNotOwner: %v", name, err)
		after, err := st.Get(ctx, sch, "media", "saga-1", false)
		require.NoError(t, err)
		assert.Equal(t, before.GetResourceVersion(), after.GetResourceVersion(), "%s: nothing written", name)
	}
}
