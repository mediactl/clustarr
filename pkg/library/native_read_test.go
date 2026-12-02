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
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	ktypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/test/librarytest"
)

func mediaFile(sch *library.Schema, i int, sidecars int, label string) *unstructured.Unstructured {
	var sc []any
	for j := range sidecars {
		sc = append(sc, map[string]any{"name": fmt.Sprintf("f%d.%d.srt", i, j), "language": "en"})
	}
	u := withMeta(sch, map[string]any{
		"spec": map[string]any{
			"path": fmt.Sprintf("/data/m/%d.mkv", i), "sizeBytes": int64(i), "modTime": "2026-12-01T00:00:00Z",
			"mediaRef": map[string]any{"kind": "movie", "name": fmt.Sprintf("movie-%d", i%3)},
		},
		"status": map[string]any{"probeHash": "p0", "sidecars": sc, "transcode": map[string]any{"phase": []string{"Queued", "Succeeded"}[i%2]}},
	})
	u.SetName(fmt.Sprintf("file-%04d", i))
	u.SetUID(ktypes.UID(fmt.Sprintf("00000000-0000-4000-8000-%012d", i)))
	u.SetLabels(map[string]string{"tier": label})
	return u
}

// TestANativeGetReadsTheObject: a capped object written as rows is read
// back whole by one Get, and a deleted or absent one is NotFound.
func TestANativeGetReadsTheObject(t *testing.T) {
	st := nativeStore(t)
	ctx := t.Context()
	tab := ownership.Default()
	for _, sch := range mustSchemas(t) {
		g := &writeGen{tab: tab, kind: sch.GVK.Kind, rng: rand.New(rand.NewPCG(5, 0)), root: sch.StructuralForTest()}
		for i := range 20 {
			body := map[string]any{}
			for _, sh := range g.shares() {
				for k, v := range g.body(sh, false) {
					if k != "metadata" {
						body[k] = v
					}
				}
			}
			u := withMeta(sch, body)
			u.SetName(fmt.Sprint("x", i))
			u.SetUID(ktypes.UID(fmt.Sprintf("00000000-0000-4000-8000-%012d", i)))
			u.SetResourceVersion("")
			require.NoError(t, st.InsertNativeForTest(ctx, sch, u), sch.GVK.Kind)
			got, err := st.GetNativeForTest(ctx, sch, "media", u.GetName())
			require.NoError(t, err, sch.GVK.Kind)
			assert.NotEmpty(t, got.GetResourceVersion(), "the version the trigger stamped")
			got.SetResourceVersion("")
			// The object as a write makes it: every write fills the
			// schema's defaults, and a read fills a defaulted column's NULL.
			var diff []string
			diffLeaves(jsonRound(sch.DefaultForTest(u).Object), jsonRound(got.Object), "", &diff)
			require.Empty(t, diff, "%s %d", sch.GVK.Kind, i)
		}
	}
	_, err := st.GetNativeForTest(ctx, mustSchemas(t)[0], "media", "absent")
	require.Error(t, err)
}

// TestANativeListStreams: a list of more objects and child rows than a
// cursor's page reads them all, each whole, in uid order, from one
// snapshot, holding no more than a page of any table.
func TestANativeListStreams(t *testing.T) {
	st := nativeStore(t)
	ctx := t.Context()
	sch := librarySchema(t, "MediaFile")
	const n = library.NativePage*2 + 37
	for i := range n {
		require.NoError(t, st.InsertNativeForTest(ctx, sch, mediaFile(sch, i, 2, "a")))
	}
	got, version, err := st.ListNativeForTest(ctx, sch, "media", fields.Everything(), labels.Everything())
	require.NoError(t, err)
	require.Len(t, got, n)
	assert.Equal(t, int64(n), version)
	for i, u := range got {
		assert.Equal(t, fmt.Sprintf("file-%04d", i), u.GetName(), "uid order")
		sc, _, _ := unstructured.NestedSlice(u.Object, "status", "sidecars")
		require.Len(t, sc, 2, u.GetName())
		assert.Equal(t, fmt.Sprintf("f%d.1.srt", i), sc[1].(map[string]any)["name"], "each object's own children")
	}
	assert.LessOrEqual(t, library.NativePeakForTest(), library.NativePage, "no cursor holds more than a page")
}

// TestAReadNeverTearsAcrossTables: a writer stamps one counter into a
// parent leaf and every child row of its list in each write, while
// readers Get and List: every read sees one stamp throughout -- a check
// on the list's length alone would miss a tear between two versions with
// equal counts.
func TestAReadNeverTearsAcrossTables(t *testing.T) {
	st := nativeStore(t)
	ctx := t.Context()
	sch := librarySchema(t, "MediaFile")
	u := mediaFile(sch, 1, 3, "a")
	require.NoError(t, st.InsertNativeForTest(ctx, sch, u))
	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for k := 1; !stop.Load(); k++ {
			tx, err := st.DB().BeginTx(context.Background(), nil)
			if err != nil {
				return
			}
			stamp := fmt.Sprint("p", k)
			_, err1 := tx.Exec(`UPDATE library.mediafile SET status_probe_hash = $1 WHERE uid = $2`, stamp, string(u.GetUID()))
			_, err2 := tx.Exec(`UPDATE library.mediafile__status_sidecars SET name = $1 WHERE uid = $2`, stamp, string(u.GetUID()))
			if err1 != nil || err2 != nil {
				_ = tx.Rollback()
				return
			}
			_ = tx.Commit()
		}
	}()
	check := func(got *unstructured.Unstructured) {
		ph, _, _ := unstructured.NestedString(got.Object, "status", "probeHash")
		sc, _, _ := unstructured.NestedSlice(got.Object, "status", "sidecars")
		for _, x := range sc {
			if ph != "p0" {
				assert.Equal(t, ph, x.(map[string]any)["name"], "a parent and its children at one version")
			}
		}
	}
	deadline := time.Now().Add(1500 * time.Millisecond)
	reads := 0
	for time.Now().Before(deadline) {
		got, err := st.GetNativeForTest(ctx, sch, "media", u.GetName())
		require.NoError(t, err)
		check(got)
		list, _, err := st.ListNativeForTest(ctx, sch, "media", fields.Everything(), labels.Everything())
		require.NoError(t, err)
		for _, x := range list {
			check(x)
		}
		reads += 2
	}
	stop.Store(true)
	wg.Wait()
	t.Logf("%d reads against a writer", reads)
}

// TestNativeSelectorsMatchTheJSONStorage: the same objects, selected by
// field and by label with every operator, give the same names from both
// storages.
func TestNativeSelectorsMatchTheJSONStorage(t *testing.T) {
	native := nativeStore(t)
	jsonStore := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	sch := librarySchema(t, "MediaFile")
	for i := range 12 {
		label := []string{"a", "b", ""}[i%3]
		u := mediaFile(sch, i, 1, label)
		if label == "" {
			u.SetLabels(nil)
		}
		require.NoError(t, native.InsertNativeForTest(ctx, sch, u))
		c := u.DeepCopy()
		c.SetUID("")
		c.SetResourceVersion("")
		c.SetGeneration(0)
		c.SetCreationTimestamp(c.GetCreationTimestamp())
		created, err := jsonStore.Create(ctx, c, "test")
		require.NoError(t, err)
		created.Object["status"] = u.Object["status"]
		_, err = jsonStore.Update(ctx, created, "test", true)
		require.NoError(t, err)
	}
	for _, sel := range []struct {
		f string
		l string
	}{
		{"spec.mediaRef.name=movie-1", ""},
		{"status.transcode.phase=Queued", ""},
		{"status.transcode.phase!=Queued", ""},
		{"", "tier=a"},
		{"", "tier!=a"},
		{"", "tier in (a,b)"},
		{"", "tier notin (a)"},
		{"", "tier"},
		{"", "!tier"},
		{"spec.mediaRef.name=movie-2", "tier=b"},
	} {
		fs, err := fields.ParseSelector(sel.f)
		require.NoError(t, err)
		ls, err := labels.Parse(sel.l)
		require.NoError(t, err)
		got, _, err := native.ListNativeForTest(ctx, sch, "media", fs, ls)
		require.NoError(t, err, "%v", sel)
		var want unstructured.UnstructuredList
		want.SetGroupVersionKind(sch.ListGVK())
		require.NoError(t, jsonStore.ListInto(ctx, sch, nil, &want, client.InNamespace("media"),
			client.MatchingFieldsSelector{Selector: fs}, client.MatchingLabelsSelector{Selector: ls}))
		assert.Equal(t, names(want.Items), namesOf(got), "%v", sel)
	}
}

// jsonRound is v as its JSON reads back: numbers, slices and maps in one
// form, so two decodings compare.
func jsonRound(v any) any {
	var out any
	if err := json.Unmarshal([]byte(mustJSON(v)), &out); err != nil {
		panic(err)
	}
	return out
}

func names(items []unstructured.Unstructured) []string {
	var out []string
	for _, u := range items {
		out = append(out, u.GetName())
	}
	sort.Strings(out)
	return out
}

func namesOf(items []*unstructured.Unstructured) []string {
	var out []string
	for _, u := range items {
		out = append(out, u.GetName())
	}
	sort.Strings(out)
	return out
}

func mustSchemas(t *testing.T) []*library.Schema {
	t.Helper()
	schemas, err := library.Embedded()
	require.NoError(t, err)
	return schemas.Sorted()
}

// TestTheTypedReaderEqualsTheCodec: under the native storage a typed list
// (the informers' path) converts each decoded object straight into its Go
// type, with no JSON between, and the result equals json.Unmarshal of the
// codec's output, for random objects of every kind.
func TestTheTypedReaderEqualsTheCodec(t *testing.T) {
	st := nativeStore(t)
	ctx := t.Context()
	tab := ownership.Default()
	scheme := catalogScheme(t)
	for _, sch := range mustSchemas(t) {
		g := &writeGen{tab: tab, kind: sch.GVK.Kind, rng: rand.New(rand.NewPCG(7, 0)), root: sch.StructuralForTest()}
		for i, tries := 0, 0; i < 30; tries++ {
			require.Less(t, tries, 300, "%s: too few random objects its Go type can hold", sch.GVK.Kind)
			body := map[string]any{}
			for _, sh := range g.shares() {
				for k, v := range g.body(sh, false) {
					if k != "metadata" {
						body[k] = v
					}
				}
			}
			u := withMeta(sch, body)
			u.SetName(fmt.Sprint("x", i))
			u.SetUID(ktypes.UID(fmt.Sprintf("00000000-0000-4000-8000-%012d", i)))
			u.SetResourceVersion("")
			// Only an object its Go type can hold (a random string is no
			// duration): json.Unmarshal refuses the rest as the typed
			// reader does.
			probe, err := scheme.New(sch.GVK)
			require.NoError(t, err)
			if json.Unmarshal([]byte(mustJSON(u.Object)), probe) != nil {
				continue
			}
			require.NoError(t, st.InsertNativeForTest(ctx, sch, u), sch.GVK.Kind)
			i++
		}
		// And the object at its caps, which reaches every field: the
		// converter's failures sit in particular types (int-or-string,
		// times, int32 against int64) that random objects may miss.
		c := capped(t, sch)
		goType, err := scheme.New(sch.GVK)
		require.NoError(t, err)
		fitGo(reflect.TypeOf(goType), c.Object)
		c.SetName("capped")
		c.SetNamespace("media")
		c.SetUID("00000000-0000-4000-8000-999999999999")
		c.SetResourceVersion("")
		probe, err := scheme.New(sch.GVK)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal([]byte(mustJSON(c.Object)), probe), "%s: the capped object fits its Go type", sch.GVK.Kind)
		require.NoError(t, st.InsertNativeForTest(ctx, sch, c), sch.GVK.Kind)
		lw, err := st.ListerWatcher(sch, scheme, "media")
		require.NoError(t, err)
		list, err := lw.ListWithContext(ctx, metav1.ListOptions{})
		require.NoError(t, err)
		items, err := meta.ExtractList(list)
		require.NoError(t, err)
		require.Len(t, items, 31, sch.GVK.Kind)
		for _, it := range items {
			typed := it.(client.Object)
			u, err := st.GetNativeForTest(ctx, sch, "media", typed.GetName())
			require.NoError(t, err)
			want, err := scheme.New(sch.GVK)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal([]byte(mustJSON(u.Object)), want))
			want.GetObjectKind().SetGroupVersionKind(typed.GetObjectKind().GroupVersionKind())
			assert.Equal(t, want, typed, "%s %s", sch.GVK.Kind, typed.GetName())
		}
	}
}

// TestListsOfEveryKindShareAConnection: lists of different kinds on one
// pooled connection each read their own columns. The connection caches a
// statement's result shape by its text, so a cursor named alike for every
// kind ("FETCH ... FROM c0") was read with another kind's columns.
func TestListsOfEveryKindShareAConnection(t *testing.T) {
	st := librarytest.Start(t).StoreWith(t, library.Options{Storage: library.StorageNative, MaxConns: 1})
	ctx := t.Context()
	for round := range 2 {
		for _, sch := range mustSchemas(t) {
			_, _, err := st.ListNativeForTest(ctx, sch, "media", fields.Everything(), labels.Everything())
			require.NoError(t, err, "round %d %s", round, sch.GVK.Kind)
		}
	}
}

// fitGo makes v fit the Go type t where the schema allows what the type
// does not: an int32 field holds its range (a schema cap is int64's), and
// a duration field a duration (the schema calls it a string).
func fitGo(t reflect.Type, v any) any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == reflect.TypeOf(metav1.Duration{}) {
		if _, ok := v.(string); ok {
			return "1h0m0s"
		}
		return v
	}
	switch x := v.(type) {
	case map[string]any:
		switch t.Kind() {
		case reflect.Struct:
			fitStruct(t, x)
		case reflect.Map:
			for k, c := range x {
				x[k] = fitGo(t.Elem(), c)
			}
		}
	case []any:
		if t.Kind() == reflect.Slice {
			for i, c := range x {
				x[i] = fitGo(t.Elem(), c)
			}
		}
	case int64:
		if t.Kind() == reflect.Int32 && x > math.MaxInt32 {
			return int64(math.MaxInt32)
		}
		if t.Kind() == reflect.Int32 && x < math.MinInt32 {
			return int64(math.MinInt32)
		}
	}
	return v
}

func fitStruct(t reflect.Type, m map[string]any) {
	for i := range t.NumField() {
		f := t.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.Anonymous && (name == "" || strings.Contains(opts, "inline")) {
			ft := f.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				fitStruct(ft, m)
			}
			continue
		}
		if name == "" || name == "-" {
			continue
		}
		if c, ok := m[name]; ok {
			m[name] = fitGo(f.Type, c)
		}
	}
}
