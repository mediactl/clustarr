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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

// indexes reads a table's typed indexes: name to definition.
func typedIndexDefs(t *testing.T, db *sql.DB, table string) map[string]string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(),
		`SELECT indexname, indexdef FROM pg_indexes WHERE schemaname = 'library' AND tablename = $1 AND indexname LIKE $2`,
		table, table+`\_t\_%`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var name, def string
		require.NoError(t, rows.Scan(&name, &def))
		out[name] = def
	}
	require.NoError(t, rows.Err())
	return out
}

func indexFilenode(t *testing.T, db *sql.DB, name string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT relfilenode::bigint FROM pg_class WHERE oid = ('library.' || $1)::regclass`, name).Scan(&n))
	return n
}

func kindSchema(t *testing.T, st *library.Store, kind string) *library.Schema {
	t.Helper()
	sch := st.Schemas().For(schema.GroupVersionKind{Group: catalogGroup, Version: "v1alpha1", Kind: kind})
	require.NotNil(t, sch, kind)
	return sch
}

// TestEveryTypedIndexIsMadeAndASecondMigrationKeepsThem: each index the
// registry names (a column's, a composite) exists with the definition it
// says, a second start leaves every one as it was (no rebuild), and the
// composites the data service's pages need are there.
func TestEveryTypedIndexIsMadeAndASecondMigrationKeepsThem(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	st := migrate(t, dsn, nil)
	issue := kindSchema(t, st, "Issue")
	defs := typedIndexDefs(t, st.DB(), "issue")
	assert.Contains(t, defs[issue.TypedIndexName("comic_number")], "(comic_ref, calculated_number_centis, namespace, name)")
	assert.NotContains(t, defs, issue.TypedIndexName("comic_ref"), "a composite led by the column makes its own btree a second copy to keep up")
	for _, kind := range []string{"Album", "Book", "Audiobook", "Issue", "Episode", "MediaFile"} {
		sch := kindSchema(t, st, kind)
		for _, c := range sch.TypedColumns() {
			if c.Index != library.IndexNone {
				assert.Contains(t, typedIndexDefs(t, st.DB(), sch.Table), sch.ColumnIndexName(c.Name), "%s.%s", kind, c.Name)
			}
		}
	}
	before := map[string]int64{}
	for name := range defs {
		before[name] = indexFilenode(t, st.DB(), name)
	}
	again := migrate(t, dsn, nil)
	for name, n := range before {
		assert.Equal(t, n, indexFilenode(t, again.DB(), name), "%s was rebuilt by a migration that changed nothing", name)
	}
}

// TestAChangedIndexDefinitionIsRebuiltAndAnUnnamedOneDropped: an index whose
// columns changed under the same name is dropped and made again (the
// fingerprint of type and expression never saw it), an index the registry no
// longer names is dropped, and an index that is not a typed one's is left.
func TestAChangedIndexDefinitionIsRebuiltAndAnUnnamedOneDropped(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	st := migrate(t, dsn, nil)
	issue := kindSchema(t, st, "Issue")
	name := issue.TypedIndexName("comic_number")
	_, err := st.DB().ExecContext(t.Context(), `CREATE INDEX issue_mine ON library.issue (name)`)
	require.NoError(t, err)
	_, err = st.DB().ExecContext(t.Context(), `CREATE INDEX issue_t_stray ON library.issue (name)`)
	require.NoError(t, err)
	oldNode := indexFilenode(t, st.DB(), name)
	oldDef := typedIndexDefs(t, st.DB(), "issue")[name]

	// The composite's columns change, its name does not.
	cols := issue.TypedColumns()
	alt, err := issue.WithTypedIndexesForTest(cols, []library.TypedIndex{{Name: "comic_number", Columns: []string{"comic_ref", "calculated_number_centis", "name"}}})
	require.NoError(t, err)
	migrate(t, dsn, schemasWith(t, alt))
	defs := typedIndexDefs(t, st.DB(), "issue")
	assert.NotEqual(t, oldDef, defs[name], "the index kept its old definition")
	assert.Contains(t, defs[name], "(comic_ref, calculated_number_centis, name)")
	assert.NotEqual(t, oldNode, indexFilenode(t, st.DB(), name))
	assert.NotContains(t, defs, "issue_t_stray", "an index named like a typed one that the registry does not name stays")
	var mine int
	require.NoError(t, st.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM pg_indexes WHERE indexname = 'issue_mine'`).Scan(&mine))
	assert.Equal(t, 1, mine, "an index that is not <table>_t_* is not the migration's")

	// Dropped from the registry.
	alt, err = issue.WithTypedIndexesForTest(cols, nil)
	require.NoError(t, err)
	migrate(t, dsn, schemasWith(t, alt))
	assert.NotContains(t, typedIndexDefs(t, st.DB(), "issue"), name)
	assert.Contains(t, typedIndexDefs(t, st.DB(), "issue"), issue.TypedIndexName("comic_ref"), "the column's own index returns when no composite is led by it")

	// A column's index kind changes: btree to partial.
	var episodeCols []library.TypedColumn
	episode := kindSchema(t, st, "Episode")
	for _, c := range episode.TypedColumns() {
		if c.Name == "series_ref" {
			c.Index = library.IndexBtree
		}
		if c.Name == "phase" {
			c.Index = library.IndexBtree
		}
		episodeCols = append(episodeCols, c)
	}
	ealt, err := episode.WithTypedForTest(episodeCols)
	require.NoError(t, err)
	phaseIdx := episode.TypedIndexName("phase")
	require.Contains(t, typedIndexDefs(t, st.DB(), "episode")[phaseIdx], "WHERE")
	migrate(t, dsn, schemasWith(t, ealt))
	assert.NotContains(t, typedIndexDefs(t, st.DB(), "episode")[phaseIdx], "WHERE", "a partial index became a plain one without being made again")
}

// TestATypedIndexRegistryThatNamesNoColumnDoesNotBuild.
func TestATypedIndexRegistryThatNamesNoColumnDoesNotBuild(t *testing.T) {
	all, err := library.Embedded()
	require.NoError(t, err)
	sch := all[schema.GroupKind{Group: catalogGroup, Kind: "Issue"}]
	cols := sch.TypedColumns()
	for name, ix := range map[string]library.TypedIndex{
		"unknown column":  {Name: "x", Columns: []string{"comic_ref", "nope"}},
		"one column":      {Name: "x", Columns: []string{"comic_ref"}},
		"a column's name": {Name: "comic_ref", Columns: []string{"comic_ref", "name"}},
	} {
		_, err := sch.WithTypedIndexesForTest(cols, []library.TypedIndex{ix})
		require.Error(t, err, name)
	}
}

// seedBulk writes n rows of a kind by SQL (the trigger and the generated
// columns run as for any write), and analyzes the table, so that a plan is
// the planner's choice on a table of a size where an index matters.
func seedBulk(t *testing.T, st *library.Store, table, kind string, n int, spec, status string) {
	t.Helper()
	_, err := st.DB().ExecContext(t.Context(), fmt.Sprintf(`
		INSERT INTO library.%s (namespace, name, body, status)
		SELECT 'default', 'r' || i,
		  jsonb_build_object('apiVersion', 'catalog.clustarr.io/v1alpha1', 'kind', '%s',
		    'metadata', jsonb_build_object('name', 'r' || i, 'namespace', 'default'), 'spec', %s),
		  %s
		FROM generate_series(1, %d) i`, table, kind, spec, status, n))
	require.NoError(t, err)
	_, err = st.DB().ExecContext(t.Context(), `ANALYZE library.`+table)
	require.NoError(t, err)
}

// explain is the plan of statement, with a sequential scan priced out.
func explain(t *testing.T, st *library.Store, stmt string, args ...any) string {
	t.Helper()
	tx, err := st.DB().BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(t.Context(), `SET LOCAL enable_seqscan = off`)
	require.NoError(t, err)
	rows, err := tx.QueryContext(t.Context(), `EXPLAIN `+stmt, args...)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan = append(plan, line)
	}
	require.NoError(t, rows.Err())
	return strings.Join(plan, "\n")
}

// TestTheDataServicesPagesUseTheirTypedIndexes: the statements ListBytes and
// CountRows send for the pages the data service reads (ordered pages of a
// parent's rows or of a kind, the Books tab's rows with no author, the
// activity's transcode phases and its count) are planned on a typed index,
// the composite one where one is made for the order.
func TestTheDataServicesPagesUseTheirTypedIndexes(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	rc := library.NewReadClient(nil, st, false)
	seedBulk(t, st, "album", "Album", 6000, `jsonb_build_object('artistRef', 'artist' || (i % 100))`,
		`jsonb_build_object('metadata', jsonb_build_object('title', 't' || i, 'releaseDate', '20' || lpad((i % 90)::text, 2, '0')))`)
	seedBulk(t, st, "book", "Book", 6000, `jsonb_build_object('workID', 'w' || i) || CASE WHEN i % 3 = 0 THEN '{}'::jsonb ELSE jsonb_build_object('authorRef', 'author' || (i % 50)) END`,
		`jsonb_build_object('metadata', jsonb_build_object('title', 't' || lpad(i::text, 5, '0')))`)
	seedBulk(t, st, "audiobook", "Audiobook", 6000, `jsonb_build_object('asin', 'a' || i)`,
		`jsonb_build_object('metadata', jsonb_build_object('title', 't' || lpad(i::text, 5, '0')))`)
	seedBulk(t, st, "issue", "Issue", 6000, `jsonb_build_object('comicRef', 'comic' || (i % 100), 'calculatedNumberCentis', i * 100)`, `NULL`)
	seedBulk(t, st, "episode", "Episode", 6000, `jsonb_build_object('seriesRef', 'series' || (i % 100), 'seasonNumber', i % 10, 'episodeNumber', i)`, `NULL`)
	seedBulk(t, st, "mediafile", "MediaFile", 6000, `jsonb_build_object('path', '/f' || i)`,
		`jsonb_build_object('transcode', jsonb_build_object('phase', CASE WHEN i % 50 = 0 THEN 'Running' ELSE 'Succeeded' END))`)

	type page struct {
		kind, index string
		q           library.RowQuery
	}
	parent := func(path, v string) fields.Selector { return fields.OneTermEqualSelector(path, v) }
	pages := map[string]page{
		"album of an artist": {"Album", "album_t_artist_release", library.RowQuery{
			Fields: parent("spec.artistRef", "artist7"), OrderBy: []library.RowOrder{{Path: "status.metadata.releaseDate"}}, Limit: 50,
		}},
		"books by title": {"Book", "book_t_title_page", library.RowQuery{
			OrderBy: []library.RowOrder{{Path: "status.metadata.title"}}, Limit: 50,
		}},
		"audiobooks by title": {"Audiobook", "audiobook_t_title_page", library.RowQuery{
			OrderBy: []library.RowOrder{{Path: "status.metadata.title"}}, Limit: 50,
		}},
		"issues of a comic": {"Issue", "issue_t_comic_number", library.RowQuery{
			Fields: parent("spec.comicRef", "comic7"), OrderBy: []library.RowOrder{{Path: "spec.calculatedNumberCentis", Numeric: true}}, Limit: 50,
		}},
		"episodes of a series": {"Episode", "episode_t_series_order", library.RowQuery{
			Fields:  parent("spec.seriesRef", "series7"),
			OrderBy: []library.RowOrder{{Path: "spec.seasonNumber", Numeric: true}, {Path: "spec.episodeNumber", Numeric: true}}, Limit: 50,
		}},
		"books with no author": {"Book", "book_t_author_ref", library.RowQuery{
			Where: []library.RowMatch{{Path: "spec.authorRef", OrAbsent: true}},
		}},
		"books tab, ordered": {"Book", "book_t_", library.RowQuery{
			Where:   []library.RowMatch{{Path: "spec.authorRef", OrAbsent: true}},
			OrderBy: []library.RowOrder{{Path: "status.metadata.title"}}, Limit: 50,
		}},
		"activity transcodes": {"MediaFile", "mediafile_t_transcode_phase", library.RowQuery{
			Where: []library.RowMatch{{Path: "status.transcode.phase", Values: []string{"Running", "Failed", "Queued"}}},
		}},
		"activity succeeded count": {"MediaFile", "mediafile_t_transcode_phase", library.RowQuery{
			Where: []library.RowMatch{{Path: "status.transcode.phase", Values: []string{"Succeeded"}}},
		}},
	}
	for name, p := range pages {
		t.Run(name, func(t *testing.T) {
			sch := kindSchema(t, st, p.kind)
			pageSQL, args, countSQL, countArgs, err := rc.RowsPageSQLForTest(t.Context(), sch, p.q, 50, 0)
			require.NoError(t, err)
			if strings.HasSuffix(name, "count") || p.q.Limit == 0 {
				assert.Contains(t, explain(t, st, countSQL, countArgs...), p.index, "count: %s", countSQL)
			}
			if p.q.Limit > 0 {
				assert.Contains(t, explain(t, st, pageSQL, args...), p.index, "page: %s", pageSQL)
			}
		})
	}
}
