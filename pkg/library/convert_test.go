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
	"database/sql"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/test/librarytest"
)

// fillJSON fills a JSON library at dsn through today's writes: per kind,
// an object made by its creator and written by 60 random legal writes of
// its shares (real ownership records), its capped object as a stored row,
// an annotation no share declares, and for a MediaFile labels a release
// left null. It answers every object as the JSON store reads it.
func fillJSON(t *testing.T, dsn string) map[string]*unstructured.Unstructured {
	t.Helper()
	ctx := t.Context()
	st, err := library.Open(ctx, dsn, library.Options{Migrate: true})
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	tab := ownership.Default()
	for _, sch := range mustSchemas(t) {
		kind := sch.GVK.Kind
		g := &writeGen{tab: tab, kind: kind, rng: rand.New(rand.NewPCG(9, uint64(len(kind)))), root: sch.StructuralForTest()}
		seed := withMeta(sch, map[string]any{"spec": validSpecs[kind]})
		for _, k := range []string{"uid", "resourceVersion", "generation", "creationTimestamp", "labels", "annotations", "finalizers", "ownerReferences"} {
			unstructured.RemoveNestedField(seed.Object, "metadata", k)
		}
		sp := sch.StructuralForTest().Properties["spec"]
		g.pin(&sp, "spec", validSpecs[kind])
		if kind == "MediaFile" {
			_, err = st.Apply(ctx, seed.DeepCopy(), "import-worker", false, true)
		} else {
			_, err = st.Create(ctx, seed.DeepCopy(), "clustarr")
		}
		require.NoError(t, err, kind)
		shares := g.shares()
		for accepted, step := 0, 0; accepted < 60 && step < 600; step++ {
			sh := shares[g.rng.IntN(len(shares))]
			body := g.body(sh, patchShares[sh])
			status := sh.Subresource == "status"
			if patchShares[sh] {
				_, err = st.Patch(ctx, sch, "media", "x", []byte(mustJSON(body)), sh.Manager, status)
			} else {
				applied := &unstructured.Unstructured{Object: body}
				applied.SetAPIVersion(sch.GVK.GroupVersion().String())
				applied.SetKind(kind)
				applied.SetName("x")
				applied.SetNamespace("media")
				_, err = st.Apply(ctx, applied, sh.Manager, status, true)
			}
			if err == nil {
				accepted++
			}
		}
		_, err = st.Patch(ctx, sch, "media", "x", []byte(`{"metadata":{"annotations":{"kubectl.kubernetes.io/last-applied-configuration":"{}"}}}`), "kubectl-client-side-apply", false)
		require.NoError(t, err)
		// The capped object as an object of its Go type can be: what a
		// writer of today could have stored.
		c := capped(t, sch)
		goType, err := catalogScheme(t).New(sch.GVK)
		require.NoError(t, err)
		fitGo(reflect.TypeOf(goType), c.Object)
		body := c.DeepCopy()
		delete(body.Object, "status")
		body.SetName("capped")
		body.SetNamespace("media")
		unstructured.RemoveNestedField(body.Object, "metadata", "resourceVersion")
		unstructured.RemoveNestedField(body.Object, "metadata", "managedFields")
		_, err = st.DB().ExecContext(ctx, `INSERT INTO library.`+sch.Table+` (namespace, name, body, status) VALUES ('media', 'capped', $1::jsonb, $2::jsonb)`,
			mustJSON(body.Object), mustJSON(c.Object["status"]))
		require.NoError(t, err, kind)
	}
	// A MediaFile y whose labels a release leaves null: import makes it,
	// catalog applies a label and then applies without it.
	sch := librarySchema(t, "MediaFile")
	y := withMeta(sch, map[string]any{"spec": validSpecs["MediaFile"]})
	for _, k := range []string{"uid", "resourceVersion", "generation", "creationTimestamp", "labels", "annotations", "finalizers", "ownerReferences"} {
		unstructured.RemoveNestedField(y.Object, "metadata", k)
	}
	y.SetName("y")
	_, err = st.Apply(ctx, y, "import-worker", false, true)
	require.NoError(t, err)
	label := func(labels map[string]any) *unstructured.Unstructured {
		u := withMeta(sch, map[string]any{"spec": map[string]any{"sourceSizeBytes": int64(1)}})
		u.SetName("y")
		u.SetNamespace("media")
		for _, k := range []string{"uid", "resourceVersion", "generation", "creationTimestamp", "annotations", "finalizers", "ownerReferences"} {
			unstructured.RemoveNestedField(u.Object, "metadata", k)
		}
		u.Object["metadata"].(map[string]any)["labels"] = labels
		return u
	}
	_, err = st.Apply(ctx, label(map[string]any{"catalog.clustarr.io/tier": "a"}), "catalog", false, true)
	require.NoError(t, err)
	_, err = st.Apply(ctx, label(nil), "catalog", false, true)
	require.NoError(t, err)

	out := map[string]*unstructured.Unstructured{}
	for _, sch := range mustSchemas(t) {
		items, _, err := st.ListRaw(ctx, sch, "")
		require.NoError(t, err)
		for _, raw := range items {
			u := &unstructured.Unstructured{}
			require.NoError(t, u.UnmarshalJSON(raw.Body))
			u.SetResourceVersion(fmt.Sprint(raw.Version))
			out[sch.GVK.Kind+"/"+raw.Name] = u
		}
	}
	return out
}

// convertRoles makes the library's roles on the database at dsn, as an
// install has them: the manager's (the owner, which creates the schema),
// the ui's, the read role and the contract role, each logging in with "pw".
func convertRoles(t *testing.T, dsn string) library.ConvertOptions {
	t.Helper()
	admin, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	defer func() { _ = admin.Close() }()
	for _, role := range []string{"lib_owner", "lib_ui", "lib_ro", "lib_v1"} {
		_, err := admin.ExecContext(t.Context(), `CREATE ROLE `+role+` LOGIN PASSWORD 'pw'`)
		require.NoError(t, err)
	}
	// The database's own access: PUBLIC may not connect, each role may --
	// what a fence must give back exactly.
	_, err = admin.ExecContext(t.Context(), `DO $$ BEGIN
		EXECUTE format('GRANT CREATE ON DATABASE %I TO lib_owner', current_database());
		EXECUTE format('REVOKE CONNECT ON DATABASE %I FROM PUBLIC', current_database());
		EXECUTE format('GRANT CONNECT ON DATABASE %I TO lib_owner, lib_ui, lib_ro, lib_v1', current_database());
	END $$`)
	require.NoError(t, err)
	return library.ConvertOptions{Owner: "lib_owner", UIRole: "lib_ui", ReadRole: "lib_ro", ContractRole: "lib_v1", Scheme: catalogScheme(t)}
}

// connectHolders are the roles that may connect to the database at dsn.
func connectHolders(t *testing.T, dsn string) []string {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(t.Context(), `SELECT CASE WHEN a.grantee = 0 THEN 'PUBLIC' ELSE pg_get_userbyid(a.grantee) END
		FROM pg_database d, aclexplode(coalesce(d.datacl, acldefault('d', d.datdba))) a
		WHERE d.datname = current_database() AND a.privilege_type = 'CONNECT' ORDER BY 1`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var r string
		require.NoError(t, rows.Scan(&r))
		out = append(out, r)
	}
	return out
}

// TestAJSONLibraryConvertsAndComesBack: a JSON library the manager's role
// filled through today's writes converts in place -- every object reads
// back natively as it read, at its version, with its counts, lengths and
// head, each normalisation class counted -- and everything it made is the
// manager's: the manager migrates over it as itself and writes, the ui
// writes its share, the read role reads, the contract role reads library_v1.
// A native write after it is kept by the reverse, which gives back every
// object at its version with empty ownership records, again the manager's.
func TestAJSONLibraryConvertsAndComesBack(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	ctx := t.Context()
	o := convertRoles(t, dsn)
	originals := fillJSON(t, roleDSN(dsn, "lib_owner"))
	access := connectHolders(t, dsn)
	assert.NotContains(t, access, "PUBLIC")

	report, err := library.Convert(ctx, dsn, o)
	require.NoError(t, err)
	classes := map[string]int{}
	for _, k := range report.Kinds {
		assert.Empty(t, k.Problems, k.Kind)
		want := 2
		if k.Kind == "MediaFile" {
			want = 3
		}
		assert.Equal(t, want, k.Objects, "%s: x and capped (and the MediaFile y)", k.Kind)
		classes["orphan"] += len(k.OrphanKeys)
		classes["null"] += k.NullMetadata
		classes["holders"] += k.HoldersSeeded
		classes["defaults"] += k.DefaultsFilled
		classes["dates"] += k.CanonicalDates
		t.Logf("%s: %d objects, head %d, holders %d, orphans %v, null %d, defaults %d, dates %d",
			k.Kind, k.Objects, k.Head, k.HoldersSeeded, k.OrphanKeys, k.NullMetadata, k.DefaultsFilled, k.CanonicalDates)
	}
	assert.Equal(t, 6, classes["orphan"], "the undeclared annotation of each kind's x")
	for _, k := range report.Kinds {
		assert.Equal(t, map[string]int{"metadata.annotations[kubectl.kubernetes.io/last-applied-configuration]": 1}, k.OrphanCounts, "%s: each orphan key counted", k.Kind)
	}
	assert.Equal(t, 1, classes["null"], "the MediaFile's labels a release left null")
	assert.Positive(t, classes["holders"], "shared paths seeded from ownership records")
	_, err = library.Open(ctx, roleDSN(dsn, "lib_owner"), library.Options{Storage: library.StorageNative})
	require.Error(t, err, "the fence is up until the runbook lowers it")
	require.NoError(t, library.Unfence(ctx, dsn, o))
	assert.Equal(t, access, connectHolders(t, dsn), "the fence gives back exactly the access it found")

	t.Log("the manager migrates as itself over what the conversion made, and writes")
	native, err := library.Open(ctx, roleDSN(dsn, "lib_owner"), library.Options{Migrate: true, Storage: library.StorageNative,
		UIRole: o.UIRole, ReadRole: o.ReadRole, ContractRole: o.ContractRole})
	require.NoError(t, err)
	sch := librarySchema(t, "Episode")
	before, err := native.Get(ctx, sch, "media", "x", false)
	require.NoError(t, err)
	assert.Equal(t, originals["Episode/x"].GetResourceVersion(), before.GetResourceVersion(), "the version is kept")
	assert.NotContains(t, before.GetAnnotations(), "kubectl.kubernetes.io/last-applied-configuration", "an orphan key is removed")
	written, err := native.Apply(ctx, episodeStatus("x", map[string]any{"title": "after the conversion"}), "catalog-series", true, true)
	require.NoError(t, err)

	t.Log("the ui writes its share, the read role reads, the contract role reads library_v1")
	ui, err := library.Open(ctx, roleDSN(dsn, "lib_ui"), library.Options{Storage: library.StorageNative})
	require.NoError(t, err)
	_, err = ui.Patch(ctx, sch, "media", "x", []byte(`{"spec":{"monitored":false}}`), "clustarr-ui", false)
	require.NoError(t, err)
	_ = ui.Close()
	ro, err := library.Open(ctx, roleDSN(dsn, "lib_ro"), library.Options{Storage: library.StorageNative})
	require.NoError(t, err)
	_, err = ro.Get(ctx, librarySchema(t, "MediaFile"), "media", "y", false)
	require.NoError(t, err)
	_ = ro.Close()
	v1, err := sql.Open("pgx", roleDSN(dsn, "lib_v1"))
	require.NoError(t, err)
	var files int
	require.NoError(t, v1.QueryRowContext(ctx, `SELECT count(*) FROM library_v1.mediafile`).Scan(&files))
	assert.Equal(t, 3, files)
	_ = v1.Close()

	nativeObjects := map[string]*unstructured.Unstructured{}
	for _, s := range mustSchemas(t) {
		list, _, err := native.ListNativeForTest(ctx, s, "", nil, nil)
		require.NoError(t, err)
		for _, u := range list {
			nativeObjects[s.GVK.Kind+"/"+u.GetName()] = u
		}
	}
	require.NoError(t, native.Close())

	back, err := library.Reverse(ctx, dsn, filepath.Join(t.TempDir(), "dump"), o)
	require.NoError(t, err)
	for _, k := range back.Kinds {
		assert.Equal(t, map[bool]int{true: 3, false: 2}[k.Kind == "MediaFile"], k.Objects, k.Kind)
	}
	require.NoError(t, library.Unfence(ctx, dsn, o))
	assert.Equal(t, access, connectHolders(t, dsn), "and again after the reverse")
	js, err := library.Open(ctx, roleDSN(dsn, "lib_owner"), library.Options{Migrate: true, UIRole: o.UIRole, ReadRole: o.ReadRole})
	require.NoError(t, err, "the JSON manager migrates as itself over what the reverse made")
	defer func() { _ = js.Close() }()
	for key, want := range nativeObjects {
		s := librarySchema(t, want.GetKind())
		got, err := js.Get(ctx, s, want.GetNamespace(), want.GetName(), true)
		require.NoError(t, err, key)
		assert.Equal(t, want.GetResourceVersion(), got.GetResourceVersion(), key)
		assert.Empty(t, got.GetManagedFields(), "%s: no ownership records", key)
		got.SetManagedFields(nil)
		assert.Equal(t, jsonRound(want.Object), jsonRound(got.Object), key)
	}
	got, err := js.Get(ctx, sch, "media", "x", false)
	require.NoError(t, err)
	title, _, _ := unstructured.NestedString(got.Object, "status", "title")
	assert.Equal(t, "after the conversion", title, "a write after the conversion is kept")
	assert.NotEqual(t, written.GetResourceVersion(), "")
	var seq, floor int64
	require.NoError(t, js.DB().QueryRowContext(context.Background(), `SELECT seq, floor FROM library.head WHERE kind = 'Episode'`).Scan(&seq, &floor))
	assert.Equal(t, seq, floor, "every reader lists again")
}

// TestAConversionNamesAnObjectThatDoesNotReadBack: an object the
// conversion writes otherwise than it read is named by the checks, and the
// conversion fails before anything starts.
func TestAConversionNamesAnObjectThatDoesNotReadBack(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	o := convertRoles(t, dsn)
	fillJSON(t, roleDSN(dsn, "lib_owner"))
	_, err := library.Convert(t.Context(), dsn, library.WithMutateForTest(o, corruptIssue))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Issue: media/capped reads back otherwise")
}

func corruptIssue(u *unstructured.Unstructured) {
	if u.GetKind() == "Issue" && u.GetName() == "capped" {
		_ = unstructured.SetNestedField(u.Object, "corrupt", "spec", "comicRef")
	}
}

// TestAnAbortPutsTheJSONLibraryBack: before the manager's first start, a
// conversion -- completed, or failed by its checks -- is undone with no
// native row read: the JSON library is library again with every object as
// it was and the manager's memory (a progress row, its refs) kept, and the
// JSON manager migrates over it as itself.
func TestAnAbortPutsTheJSONLibraryBack(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprintf("failed=%v", failed), func(t *testing.T) {
			dsn := librarytest.Start(t).DSN(t)
			ctx := t.Context()
			o := convertRoles(t, dsn)
			originals := fillJSON(t, roleDSN(dsn, "lib_owner"))
			owner, err := sql.Open("pgx", roleDSN(dsn, "lib_owner"))
			require.NoError(t, err)
			_, err = owner.ExecContext(ctx, `INSERT INTO library.progress (kind, namespace, name, refs) VALUES ('Episode', 'media', 'x', '["MediaFile/media/y"]')`)
			require.NoError(t, err)
			_ = owner.Close()
			co := o
			if failed {
				co = library.WithMutateForTest(o, corruptIssue)
			}
			_, err = library.Convert(ctx, dsn, co)
			require.Equal(t, failed, err != nil, "%v", err)
			require.NoError(t, library.Abort(ctx, dsn, o))
			require.NoError(t, library.Unfence(ctx, dsn, o))
			js, err := library.Open(ctx, roleDSN(dsn, "lib_owner"), library.Options{Migrate: true, UIRole: o.UIRole, ReadRole: o.ReadRole})
			require.NoError(t, err)
			defer func() { _ = js.Close() }()
			for key, want := range originals {
				got, err := js.Get(ctx, librarySchema(t, want.GetKind()), want.GetNamespace(), want.GetName(), false)
				require.NoError(t, err, key)
				assert.Equal(t, jsonRound(want.Object), jsonRound(got.Object), key)
			}
			var refs string
			require.NoError(t, js.DB().QueryRowContext(ctx, `SELECT refs::text FROM library.progress WHERE name = 'x'`).Scan(&refs))
			assert.JSONEq(t, `["MediaFile/media/y"]`, refs, "the manager's memory is kept")
		})
	}
}
