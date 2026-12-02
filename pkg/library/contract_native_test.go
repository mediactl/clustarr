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
	"database/sql"
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ktypes "k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/test/librarytest"
)

// rolesStore opens a native store migrated with the three roles, made
// fresh, and answers a way to open the store as each.
func rolesStore(t *testing.T) (manager *library.Store, as func(role string) *library.Store, dsn string) {
	t.Helper()
	pg := librarytest.Start(t)
	dsn = pg.DSN(t)
	admin, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	defer func() { _ = admin.Close() }()
	for _, role := range []string{"lib_ui", "lib_ro", "lib_v1"} {
		for _, stmt := range []string{`DROP ROLE IF EXISTS ` + role, `CREATE ROLE ` + role + ` LOGIN PASSWORD 'pw'`} {
			_, err := admin.ExecContext(t.Context(), stmt)
			require.NoError(t, err, stmt)
		}
	}
	manager, err = library.Open(t.Context(), dsn, library.Options{Migrate: true, Storage: library.StorageNative,
		UIRole: "lib_ui", ReadRole: "lib_ro", ContractRole: "lib_v1"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	as = func(role string) *library.Store {
		st, err := library.Open(t.Context(), roleDSN(dsn, role), library.Options{Storage: library.StorageNative})
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	return manager, as, dsn
}

func roleDSN(dsn, role string) string {
	return strings.Replace(dsn, "postgres:postgres@", role+":pw@", 1)
}

// TestTheDatabaseHoldsEachRoleToItsShareNative: under the native storage
// the ui's role writes an object's row, its spec, its labels and its
// declared annotations, and deletes it; every status write is refused in Go
// (ErrNotOwner) and, past Go, by the database (no status column is
// granted). The read role reads and follows the feed and writes nothing.
func TestTheDatabaseHoldsEachRoleToItsShareNative(t *testing.T) {
	manager, as, dsn := rolesStore(t)
	ui, ro := as("lib_ui"), as("lib_ro")
	sch := issueSchema(t, manager)
	ctx := t.Context()
	withStatus := func(name, title string) *unstructured.Unstructured {
		u := newIssue(name)
		delete(u.Object, "spec")
		u.Object["status"] = map[string]any{"title": title}
		return u
	}

	t.Log("the ui's role: an object's row, its spec, its labels and declared annotations")
	_, err := ui.Create(ctx, newIssue("a"), "clustarr-ui")
	require.NoError(t, err)
	patched, err := ui.Patch(ctx, sch, "default", "a", []byte(`{"spec":{"monitored":false},"metadata":{"labels":{"tier":"gold"},"annotations":{"catalog.clustarr.io/search":"1"}}}`), "clustarr-ui", false)
	require.NoError(t, err)
	assert.EqualValues(t, 2, patched.GetGeneration())
	_, err = manager.Apply(ctx, withStatus("a", "Chapter One"), "catalog-fanout", true, true)
	require.NoError(t, err, "the manager's role writes status")

	t.Log("a status write as the ui is refused in Go")
	_, err = ui.Apply(ctx, withStatus("a", "Chapter 1"), "clustarr-ui", true, true)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "does not hold"), err.Error())

	t.Log("and by the database, past Go")
	uiDB, err := sql.Open("pgx", roleDSN(dsn, "lib_ui"))
	require.NoError(t, err)
	defer func() { _ = uiDB.Close() }()
	_, err = uiDB.ExecContext(ctx, `UPDATE library.issue SET status_title = 'Chapter 1' WHERE name = 'a'`)
	require.ErrorContains(t, err, "permission denied")
	_, err = uiDB.ExecContext(ctx, `INSERT INTO library.issue (uid, namespace, name, status_title) VALUES ('0b7f6a2e-8f4c-4d1e-9a57-2c1d3e4f5a6b', 'default', 'b', 'x')`)
	require.ErrorContains(t, err, "permission denied")
	live, err := manager.Get(ctx, sch, "default", "a", false)
	require.NoError(t, err)
	title, _, _ := unstructured.NestedString(live.Object, "status", "title")
	assert.Equal(t, "Chapter One", title, "the status is as the manager left it")

	t.Log("the read role: every read, no write")
	got, err := ro.Get(ctx, sch, "default", "a", false)
	require.NoError(t, err)
	assert.Equal(t, "gold", got.GetLabels()["tier"])
	changes, _, err := ro.Changes(ctx, sch, 0)
	require.NoError(t, err)
	require.Len(t, changes, 1)
	_, err = ro.Create(ctx, newIssue("b"), "clustarr-ui")
	require.ErrorContains(t, err, "permission denied")
	_, err = ro.Patch(ctx, sch, "default", "a", []byte(`{"spec":{"monitored":true}}`), "clustarr-ui", false)
	require.ErrorContains(t, err, "permission denied")
	require.Error(t, ro.Delete(ctx, sch, "default", "a", library.Preconditions{}))

	t.Log("the ui's role deletes")
	require.NoError(t, ui.Delete(ctx, sch, "default", "a", library.Preconditions{}))
	_, err = manager.Get(ctx, sch, "default", "a", false)
	require.Error(t, err)
}

// TestTheUIsGrantsAreItsShare: the database grants the ui's role exactly
// the columns UIGrantsOf derives from the ownership table, and that
// derivation holds the ui to its share: no status column of any kind, the
// whole spec of the kinds whose spec is the ui's, none of a MediaFile's.
func TestTheUIsGrantsAreItsShare(t *testing.T) {
	manager, _, _ := rolesStore(t)
	tab := ownership.Default()
	for _, sch := range manager.Schemas().Sorted() {
		l, err := sch.Layout()
		require.NoError(t, err)
		g := library.UIGrantsOf(tab, l)
		for _, c := range append(append([]string{}, g.Insert...), g.Update...) {
			assert.False(t, strings.HasPrefix(c, "status"), "%s: the ui is granted %s", sch.GVK.Kind, c)
		}
		for _, c := range g.Children {
			assert.NotContains(t, c, "__status", "%s: the ui is granted %s", sch.GVK.Kind, c)
		}
		spec := 0
		for _, c := range g.Update {
			if strings.HasPrefix(c, "spec") {
				spec++
			}
		}
		if sch.GVK.Kind == "MediaFile" {
			assert.Zero(t, spec, "a MediaFile's spec is import's")
		} else {
			assert.Positive(t, spec, "%s: its spec is the ui's", sch.GVK.Kind)
		}
		assert.Contains(t, g.Children, l.Parent.Name+"__labels")

		for priv, want := range map[string][]string{"INSERT": g.Insert, "UPDATE": g.Update} {
			rows, err := manager.DB().QueryContext(t.Context(), `SELECT column_name FROM information_schema.column_privileges
WHERE grantee = 'lib_ui' AND table_schema = 'library' AND table_name = $1 AND privilege_type = $2 ORDER BY column_name`, l.Parent.Name, priv)
			require.NoError(t, err)
			var got []string
			for rows.Next() {
				var c string
				require.NoError(t, rows.Scan(&c))
				got = append(got, c)
			}
			require.NoError(t, rows.Err())
			_ = rows.Close()
			w := append([]string{}, want...)
			sort.Strings(w)
			assert.Equal(t, w, got, "%s %s", sch.GVK.Kind, priv)
		}
	}
}

// TestTheContractRoleSeesOnlyTheViews: the contract's role reads
// library_v1's views and nothing in library, writes nothing, and holds the
// contract's limits.
func TestTheContractRoleSeesOnlyTheViews(t *testing.T) {
	manager, _, dsn := rolesStore(t)
	ctx := t.Context()
	_, err := manager.Create(ctx, newIssue("a"), "clustarr")
	require.NoError(t, err)
	v1, err := sql.Open("pgx", roleDSN(dsn, "lib_v1"))
	require.NoError(t, err)
	defer func() { _ = v1.Close() }()
	var n int
	require.NoError(t, v1.QueryRowContext(ctx, `SELECT count(*) FROM library_v1.mediafile`).Scan(&n))
	require.NoError(t, v1.QueryRowContext(ctx, `SELECT count(*) FROM library_v1.change`).Scan(&n))
	assert.Equal(t, 1, n)
	_, err = v1.ExecContext(ctx, `SELECT count(*) FROM library.mediafile`)
	require.ErrorContains(t, err, "permission denied")
	_, err = v1.ExecContext(ctx, `SELECT count(*) FROM library.change`)
	require.ErrorContains(t, err, "permission denied")
	for setting, want := range map[string]string{"statement_timeout": "1min", "idle_in_transaction_session_timeout": "2min", "default_transaction_read_only": "on"} {
		var got string
		require.NoError(t, v1.QueryRowContext(ctx, `SHOW `+setting).Scan(&got))
		assert.Equal(t, want, got, setting)
	}
	var limit int
	require.NoError(t, manager.DB().QueryRowContext(ctx, `SELECT rolconnlimit FROM pg_roles WHERE rolname = 'lib_v1'`).Scan(&limit))
	assert.Equal(t, 4, limit)
}

// contractColumns are library_v1's views' columns and types: the contract.
// A change here is a change a reader notices -- a library_v2.
var contractColumns = map[string]string{
	"mediafile":          "namespace text, name text, uid uuid, version bigint, created_at timestamp with time zone, path text, media_kind text, media_name text, size_bytes bigint, mod_time timestamp with time zone, edition text, probe_hash text, media_info boolean, container text, video_codec text, video_profile text, pixel_format text, video_bit_depth integer, width integer, height integer, fps_milli integer, video_bitrate_kbps integer, runtime_millis bigint, hdr text, markers boolean, markers_result text, markers_analysis_result text",
	"mediafile_gone":     "namespace text, name text, uid uuid, version bigint, created_at timestamp with time zone, path text, media_kind text, media_name text, size_bytes bigint, mod_time timestamp with time zone, edition text, probe_hash text, media_info boolean, container text, video_codec text, video_profile text, pixel_format text, video_bit_depth integer, width integer, height integer, fps_milli integer, video_bitrate_kbps integer, runtime_millis bigint, hdr text, markers boolean, markers_result text, markers_analysis_result text, deleted_seq bigint",
	"mediafile_key":      "uid uuid, ord integer, key text",
	"mediafile_audio":    "uid uuid, ord integer, index integer, codec text, profile text, language text, title text, channels integer, channel_layout text, bitrate_kbps integer, is_default boolean, commentary boolean",
	"mediafile_subtitle": "uid uuid, ord integer, index integer, codec text, language text, title text, forced boolean, hearing_impaired boolean, bitmap boolean",
	"mediafile_segment":  "uid uuid, ord integer, kind text, start_ms bigint, end_ms bigint, source text, confidence integer",
	"mediafile_sidecar":  "uid uuid, ord integer, name text, language text, forced boolean, hi boolean",
	"episode":            "namespace text, name text, uid uuid, version bigint, created_at timestamp with time zone, series_ref text, season_number integer, episode_number integer, plex_id text, title text, overview text, air_date timestamp with time zone",
	"episode_gone":       "namespace text, name text, uid uuid, version bigint, created_at timestamp with time zone, series_ref text, season_number integer, episode_number integer, plex_id text, title text, overview text, air_date timestamp with time zone, deleted_seq bigint",
	"head":               "kind text, seq bigint, floor bigint",
	"change":             "kind text, seq bigint, namespace text, name text, uid uuid, op \"char\"",
}

// TestTheViewsAreTheContractClusterPlexReads: library_v1 holds exactly the
// contract's views, each with exactly its columns, in order, of its types.
// cluster-plex's statements (N10) are copied in beside it.
func TestTheViewsAreTheContractClusterPlexReads(t *testing.T) {
	st := nativeStore(t)
	rows, err := st.DB().QueryContext(t.Context(), `SELECT table_name, string_agg(column_name || ' ' || CASE WHEN data_type = '"char"' THEN '"char"' ELSE data_type END, ', ' ORDER BY ordinal_position)
FROM information_schema.columns WHERE table_schema = 'library_v1' GROUP BY table_name`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	got := map[string]string{}
	for rows.Next() {
		var view, cols string
		require.NoError(t, rows.Scan(&view, &cols))
		got[view] = cols
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, contractColumns, got)

	// cluster-plex's statements (pkg/clustarrlib/contract.go, e054b3d),
	// copied: each runs against the views as cluster-plex sends it.
	const mediaCols = `namespace, name, uid::text, version, created_at, path, media_kind, media_name, size_bytes, mod_time, edition, probe_hash,
media_info, container, video_codec, video_profile, pixel_format, video_bit_depth, width, height, fps_milli, video_bitrate_kbps,
runtime_millis, hdr, markers, markers_result, markers_analysis_result`
	const episodeCols = `namespace, name, uid::text, version, created_at, series_ref, season_number, episode_number, plex_id, title, overview, air_date`
	uids := []string{"0b7f6a2e-8f4c-4d1e-9a57-2c1d3e4f5a6b"}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`SELECT seq FROM library_v1.head WHERE kind = $1`, []any{"MediaFile"}},
		{`SELECT seq, floor FROM library_v1.head WHERE kind = $1`, []any{"Episode"}},
		{`SELECT ` + mediaCols + ` FROM library_v1.mediafile WHERE namespace = $1 ORDER BY uid`, []any{"media"}},
		{`SELECT ` + mediaCols + `, deleted_seq FROM library_v1.mediafile_gone WHERE uid = ANY($1::uuid[])`, []any{uids}},
		{`SELECT ` + episodeCols + ` FROM library_v1.episode WHERE uid = ANY($1::uuid[])`, []any{uids}},
		{`SELECT ` + episodeCols + `, deleted_seq FROM library_v1.episode_gone WHERE uid = ANY($1::uuid[])`, []any{uids}},
		{`SELECT uid::text, ord, key FROM library_v1.mediafile_key WHERE uid IN (SELECT uid FROM library_v1.mediafile) ORDER BY uid, ord`, nil},
		{`SELECT uid::text, ord, "index", codec, profile, language, title, channels, channel_layout, bitrate_kbps, is_default, commentary FROM library_v1.mediafile_audio WHERE uid = ANY($1::uuid[]) ORDER BY uid, ord`, []any{uids}},
		{`SELECT uid::text, ord, "index", codec, language, title, forced, hearing_impaired, bitmap FROM library_v1.mediafile_subtitle WHERE uid = ANY($1::uuid[]) ORDER BY uid, ord`, []any{uids}},
		{`SELECT uid::text, ord, kind, start_ms, end_ms, source, confidence FROM library_v1.mediafile_segment WHERE uid = ANY($1::uuid[]) ORDER BY uid, ord`, []any{uids}},
		{`SELECT uid::text, ord, name, language, forced, hi FROM library_v1.mediafile_sidecar WHERE uid = ANY($1::uuid[]) ORDER BY uid, ord`, []any{uids}},
		{`SELECT seq, uid::text, op::text FROM (
	SELECT DISTINCT ON (uid) seq, uid, op FROM library_v1.change
	WHERE kind = $1 AND seq > $2 AND seq <= $2 + $3 AND ($4 = '' OR namespace = $4)
	ORDER BY uid, seq DESC
) w ORDER BY seq`, []any{"MediaFile", int64(0), int64(1000), ""}},
	} {
		rows, err := st.DB().QueryContext(t.Context(), q.sql, q.args...)
		require.NoError(t, err, q.sql)
		require.NoError(t, rows.Close())
	}
}

// TestEveryViewValueIsTheObjects: every column of every library_v1 view is
// the object's value at its path -- absent NULL, an absent list no rows --
// for random objects of every shape the schema allows, capped and sparse;
// a deleted object reads in *_gone with its children, and one made again
// under its name reads beside it.
func TestEveryViewValueIsTheObjects(t *testing.T) {
	st := nativeStore(t)
	ctx := t.Context()
	tab := ownership.Default()
	type col struct{ view, column, path string }
	parent := map[string][]col{
		"MediaFile": {
			{"mediafile", "path", "spec.path"}, {"mediafile", "media_kind", "spec.mediaRef.kind"}, {"mediafile", "media_name", "spec.mediaRef.name"},
			{"mediafile", "size_bytes", "spec.sizeBytes"}, {"mediafile", "mod_time", "spec.modTime"}, {"mediafile", "edition", "spec.edition"},
			{"mediafile", "probe_hash", "status.probeHash"}, {"mediafile", "container", "status.mediaInfo.container"},
			{"mediafile", "video_codec", "status.mediaInfo.videoCodec"}, {"mediafile", "video_profile", "status.mediaInfo.videoProfile"},
			{"mediafile", "pixel_format", "status.mediaInfo.pixelFormat"}, {"mediafile", "video_bit_depth", "status.mediaInfo.videoBitDepth"},
			{"mediafile", "width", "status.mediaInfo.width"}, {"mediafile", "height", "status.mediaInfo.height"},
			{"mediafile", "fps_milli", "status.mediaInfo.fpsMilli"}, {"mediafile", "video_bitrate_kbps", "status.mediaInfo.videoBitrateKbps"},
			{"mediafile", "runtime_millis", "status.mediaInfo.runtimeMillis"}, {"mediafile", "hdr", "status.mediaInfo.hdr"},
			{"mediafile", "markers_result", "status.markers.result"}, {"mediafile", "markers_analysis_result", "status.markers.analysis.result"},
		},
		"Episode": {
			{"episode", "series_ref", "spec.seriesRef"}, {"episode", "season_number", "spec.seasonNumber"}, {"episode", "episode_number", "spec.episodeNumber"},
			{"episode", "plex_id", "status.plexID"}, {"episode", "title", "status.title"}, {"episode", "overview", "status.overview"}, {"episode", "air_date", "status.airDate"},
		},
	}
	type list struct {
		view, path string
		cols       map[string]string // view column -> item field
	}
	lists := []list{
		{"mediafile_audio", "status.mediaInfo.audio", map[string]string{"index": "index", "codec": "codec", "profile": "profile", "language": "language", "title": "title", "channels": "channels", "channel_layout": "channelLayout", "bitrate_kbps": "bitrateKbps", "is_default": "default", "commentary": "commentary"}},
		{"mediafile_subtitle", "status.mediaInfo.subtitles", map[string]string{"index": "index", "codec": "codec", "language": "language", "title": "title", "forced": "forced", "hearing_impaired": "hearingImpaired", "bitmap": "bitmap"}},
		{"mediafile_segment", "status.markers.segments", map[string]string{"kind": "kind", "start_ms": "startMs", "end_ms": "endMs", "source": "source", "confidence": "confidence"}},
		{"mediafile_sidecar", "status.sidecars", map[string]string{"name": "name", "language": "language", "forced": "forced", "hi": "hi"}},
	}
	jsonOf := func(v any) string {
		if v == nil {
			return "null"
		}
		return mustJSON(jsonRound(v))
	}
	// viewValue reads one column of one row as JSON, as Postgres renders it.
	viewValue := func(view, column, uid, extra string) string {
		tx, err := st.DB().BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		_, err = tx.ExecContext(ctx, `SET LOCAL TIME ZONE 'UTC'`)
		require.NoError(t, err)
		var s string
		require.NoError(t, tx.QueryRowContext(ctx, `SELECT coalesce(to_jsonb(v.`+column+`)::text, 'null') FROM library_v1.`+view+` v WHERE v.uid = $1`+extra, uid).Scan(&s))
		return s
	}
	norm := func(path string, v any) string {
		if s, ok := v.(string); ok && (strings.HasSuffix(path, "modTime") || strings.HasSuffix(path, "airDate")) {
			return jsonOf(strings.Replace(s, "Z", "+00:00", 1))
		}
		return jsonOf(v)
	}
	for _, kind := range []string{"MediaFile", "Episode"} {
		sch := librarySchema(t, kind)
		g := &writeGen{tab: tab, kind: kind, rng: rand.New(rand.NewPCG(11, 0)), root: sch.StructuralForTest()}
		for i := range 40 {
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
			require.NoError(t, st.InsertNativeForTest(ctx, sch, u), kind)
			uid := string(u.GetUID())
			for _, c := range parent[kind] {
				v, _, _ := unstructured.NestedFieldNoCopy(u.Object, strings.Split(c.path, ".")...)
				assert.JSONEq(t, norm(c.path, v), viewValue(c.view, c.column, uid, ""), "%s %d %s", kind, i, c.column)
			}
			if kind != "MediaFile" {
				continue
			}
			keys, _, _ := unstructured.NestedStringSlice(u.Object, "spec", "mediaRef", "keys")
			var gotKeys []string
			r, err := st.DB().QueryContext(ctx, `SELECT key FROM library_v1.mediafile_key WHERE uid = $1 ORDER BY ord`, uid)
			require.NoError(t, err)
			for r.Next() {
				var k string
				require.NoError(t, r.Scan(&k))
				gotKeys = append(gotKeys, k)
			}
			_ = r.Close()
			assert.Equal(t, len(keys), len(gotKeys), "keys: an empty or absent list has no rows")
			if len(keys) > 0 {
				assert.Equal(t, keys, gotKeys, "keys")
			}
			for _, l := range lists {
				items, _, _ := unstructured.NestedSlice(u.Object, strings.Split(l.path, ".")...)
				var n int
				require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT count(*) FROM library_v1.`+l.view+` WHERE uid = $1`, uid).Scan(&n))
				require.Equal(t, len(items), n, "%s %d: an absent or empty list has no rows", l.view, i)
				for ord, it := range items {
					m := it.(map[string]any)
					for column, field := range l.cols {
						assert.JSONEq(t, jsonOf(m[field]), viewValue(l.view, column, uid, fmt.Sprintf(" AND v.ord = %d", ord)), "%s %d[%d].%s", l.view, i, ord, column)
					}
				}
			}
		}
	}

	t.Log("a deleted file reads in mediafile_gone with its children; one made again reads beside it")
	sch := librarySchema(t, "MediaFile")
	first, err := st.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "MediaFile",
		"metadata": map[string]any{"name": "gone", "namespace": "media"}, "spec": validSpecs["MediaFile"],
	}}, "import-worker")
	require.NoError(t, err)
	_, err = st.Patch(ctx, sch, "media", "gone", []byte(`{"status":{"sidecars":[{"name":"a.srt","language":"en"}]}}`), "catalog", true)
	require.NoError(t, err)
	require.NoError(t, st.Delete(ctx, sch, "media", "gone", library.Preconditions{}))
	second, err := st.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "MediaFile",
		"metadata": map[string]any{"name": "gone", "namespace": "media"}, "spec": validSpecs["MediaFile"],
	}}, "import-worker")
	require.NoError(t, err)
	var goneUID, liveUID string
	var deleted int64
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT uid::text, deleted_seq FROM library_v1.mediafile_gone WHERE name = 'gone'`).Scan(&goneUID, &deleted))
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT uid::text FROM library_v1.mediafile WHERE name = 'gone'`).Scan(&liveUID))
	assert.Equal(t, string(first.GetUID()), goneUID)
	assert.Positive(t, deleted)
	assert.Equal(t, string(second.GetUID()), liveUID)
	var sidecar string
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT name FROM library_v1.mediafile_sidecar WHERE uid = $1`, goneUID).Scan(&sidecar))
	assert.Equal(t, "a.srt", sidecar, "a gone file's children read by its uid")
}

// TestNoSQLReaderReadsADefaultedLeaf: a read fills a defaulted column's
// NULL with its default (a row older than the column), but SQL that reads
// the column -- a field selector, its index, a library_v1 view -- reads the
// NULL. None may read a leaf with a schema default; one that must reads
// coalesce(column, default) where the parent is there, and its index is on
// that expression.
func TestNoSQLReaderReadsADefaultedLeaf(t *testing.T) {
	defaulted := map[string]bool{}
	for _, sch := range mustSchemas(t) {
		l, err := sch.Layout()
		require.NoError(t, err)
		for _, c := range l.Parent.Columns {
			if c.DefaultValue != nil {
				defaulted[l.Parent.Name+"."+c.Name] = true
			}
		}
		for _, path := range sch.SelectableFields {
			for _, c := range l.Parent.Columns {
				if c.Path == path {
					assert.Nil(t, c.DefaultValue, "%s: the selectable field %s (and its index) reads a defaulted leaf", sch.GVK.Kind, path)
				}
			}
		}
	}
	v1, err := os.ReadFile("contract/v1.sql")
	require.NoError(t, err)
	// Each view's columns, read against the table it selects from.
	for _, view := range regexp.MustCompile(`(?s)CREATE OR REPLACE VIEW .*?;`).FindAllString(string(v1), -1) {
		from := regexp.MustCompile(`FROM library\.([a-z_]+)`).FindStringSubmatch(view)
		if from == nil {
			continue
		}
		table := from[1]
		for _, col := range regexp.MustCompile(`\b((?:spec|status)_[a-z0-9_]+)\b`).FindAllString(view, -1) {
			assert.False(t, defaulted[table+"."+col], "library_v1 reads %s.%s, a defaulted leaf", table, col)
		}
	}
	assert.NotEmpty(t, defaulted, "the kinds have defaulted leaves to guard")
}
