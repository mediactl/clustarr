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

package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"

	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// A kind's typed columns (design 2026-12-03-library-typed-columns-design.md):
// STORED generated columns that read a field of the row's JSON, so that it can
// be indexed, joined, watched and ordered by under a name. The JSON stays the
// object: a Get and a write read and write body, status and managed as they
// always did, and nobody writes a typed column -- Postgres computes it in the
// write's own statement. Every column is declared here, in Go, once per kind,
// and checked against the kind's CRD when the Schema is built.

// ColumnType is a typed column's SQL type.
type ColumnType string

const (
	// TypeText is a string field. Its column is NULL when the field is
	// absent (or not a string), except where the field is selectable: see
	// the comment on expression.
	TypeText ColumnType = "text"
	// TypeInteger is an integer field the CRD bounds to int32.
	TypeInteger ColumnType = "integer"
	// TypeBigint is an integer field of any size.
	TypeBigint ColumnType = "bigint"
	// TypeBoolean is a boolean field.
	TypeBoolean ColumnType = "boolean"
)

// IndexKind is the index a typed column carries.
type IndexKind int

const (
	// IndexNone is a column that is only read, or joined on through
	// another index.
	IndexNone IndexKind = iota
	// IndexBtree is a plain btree on the column.
	IndexBtree
	// IndexPartial is a btree on the column WHERE it IS NOT NULL: for a
	// column most rows leave empty, or whose absence is never asked for.
	IndexPartial
)

// TypedColumn is one typed column of a kind.
type TypedColumn struct {
	// Name is the column's name in the kind's table.
	Name string
	// Path is the dotted JSON path of the field in the object. A path under
	// status reads the status column, any other the body.
	Path  string
	Type  ColumnType
	Index IndexKind
	// Event, when set, makes the column evented: a write that moves its
	// value writes a row to the library.event outbox (see typed_events.go),
	// which the manager's leader relays to the bus as
	// clustarr.library.<kind>.<Event>. Lowercase kebab-case, unique within
	// the kind.
	Event string
}

// typedColumns are the library kinds' typed columns, by kind. Column names
// follow the field, not its path. Timestamps stay text (RFC 3339 in UTC sorts
// as text, and ::timestamptz is not immutable, which a generated column
// must be).
var typedColumns = map[string][]TypedColumn{
	"MediaFile": {
		{"media_ref_kind", "spec.mediaRef.kind", TypeText, IndexBtree, ""},
		{"media_ref_name", "spec.mediaRef.name", TypeText, IndexBtree, ""},
		{"transcode_phase", "status.transcode.phase", TypeText, IndexBtree, "transcode-phase"},
		{"subtitles_phase", "status.subtitles.phase", TypeText, IndexBtree, "subtitles-phase"},
		{"graft_phase", "status.graft.phase", TypeText, IndexBtree, ""},
		// A boolean selectable field keeps its JSON expression index (the
		// selector reads that expression); the column is for events and joins.
		{"naming_current", "status.naming.current", TypeBoolean, IndexNone, ""},
		{"size_bytes", "spec.sizeBytes", TypeBigint, IndexNone, ""},
	},
	"Episode": {
		{"series_ref", "spec.seriesRef", TypeText, IndexBtree, ""},
		{"season_number", "spec.seasonNumber", TypeInteger, IndexNone, ""},
		{"episode_number", "spec.episodeNumber", TypeInteger, IndexNone, ""},
		{"has_file", "status.hasFile", TypeBoolean, IndexNone, "has-file"},
		{"phase", "status.phase", TypeText, IndexPartial, ""},
		{"download_phase", "status.downloadPhase", TypeText, IndexBtree, "download-phase"},
		{"air_date", "status.airDate", TypeText, IndexNone, ""},
	},
	"Album": {
		{"artist_ref", "spec.artistRef", TypeText, IndexBtree, ""},
		{"title", "status.metadata.title", TypeText, IndexNone, ""},
		{"phase", "status.phase", TypeText, IndexPartial, ""},
		{"release_date", "status.metadata.releaseDate", TypeText, IndexNone, ""},
		{"download_phase", "status.downloadPhase", TypeText, IndexBtree, "download-phase"},
	},
	"Book": {
		// The CRD names the author ref spec.authorRef (the plan said spec.author).
		{"author_ref", "spec.authorRef", TypeText, IndexBtree, ""},
		{"work_id", "spec.workID", TypeText, IndexBtree, ""},
		{"monitored", "spec.monitored", TypeBoolean, IndexNone, ""},
		{"phase", "status.phase", TypeText, IndexPartial, ""},
		{"has_file", "status.hasFile", TypeBoolean, IndexNone, "has-file"},
		{"quality_profile_ref", "spec.qualityProfileRef", TypeText, IndexNone, ""},
		{"title", "status.metadata.title", TypeText, IndexNone, ""},
		{"release_date", "status.metadata.releaseDate", TypeText, IndexNone, ""},
		{"download_phase", "status.downloadPhase", TypeText, IndexBtree, "download-phase"},
		{"created", "metadata.creationTimestamp", TypeText, IndexNone, ""},
	},
	"Audiobook": {
		{"asin", "spec.asin", TypeText, IndexBtree, ""},
		{"monitored", "spec.monitored", TypeBoolean, IndexNone, ""},
		{"phase", "status.phase", TypeText, IndexPartial, ""},
		{"has_file", "status.hasFile", TypeBoolean, IndexNone, "has-file"},
		{"quality_profile_ref", "spec.qualityProfileRef", TypeText, IndexNone, ""},
		{"title", "status.metadata.title", TypeText, IndexNone, ""},
		{"release_date", "status.metadata.releaseDate", TypeText, IndexNone, ""},
		{"runtime_minutes", "status.metadata.runtimeMinutes", TypeInteger, IndexNone, ""},
		{"download_phase", "status.downloadPhase", TypeText, IndexBtree, "download-phase"},
		{"created", "metadata.creationTimestamp", TypeText, IndexNone, ""},
	},
	// The five declared kinds (ADR-0030). A column is stored where a page
	// filters or orders by it, a join or an event reads it; a provider id a
	// selector finds rows by stays the CRD's selectable-field expression index
	// (tmdbID and tvdbID are integers, which a column does not replace).
	"Movie": {
		{"title", "status.metadata.title", TypeText, IndexNone, ""},
		{"sort_title", "status.metadata.sortTitle", TypeText, IndexNone, ""},
		{"year", "status.metadata.year", TypeInteger, IndexNone, ""},
		{"monitored", "spec.monitored", TypeBoolean, IndexNone, ""},
		{"phase", "status.phase", TypeText, IndexPartial, ""},
		{"has_file", "status.hasFile", TypeBoolean, IndexNone, "has-file"},
		{"download_phase", "status.downloadPhase", TypeText, IndexBtree, "download-phase"},
		{"quality_profile_ref", "spec.qualityProfileRef", TypeText, IndexBtree, ""},
		{"root_folder_ref", "spec.rootFolderRef", TypeText, IndexBtree, ""},
		{"created", "metadata.creationTimestamp", TypeText, IndexNone, ""},
	},
	"Series": {
		{"title", "status.metadata.title", TypeText, IndexNone, ""},
		{"sort_title", "status.metadata.sortTitle", TypeText, IndexNone, ""},
		{"year", "status.metadata.year", TypeInteger, IndexNone, ""},
		{"monitored", "spec.monitored", TypeBoolean, IndexNone, ""},
		{"series_type", "spec.seriesType", TypeText, IndexNone, ""},
		{"phase", "status.phase", TypeText, IndexPartial, ""},
		{"download_phase", "status.downloadPhase", TypeText, IndexBtree, "download-phase"},
		{"quality_profile_ref", "spec.qualityProfileRef", TypeText, IndexBtree, ""},
		{"root_folder_ref", "spec.rootFolderRef", TypeText, IndexBtree, ""},
		{"next_airing", "status.nextAiring", TypeText, IndexNone, ""},
		{"created", "metadata.creationTimestamp", TypeText, IndexNone, ""},
	},
	"Artist": {
		{"artist_name", "status.metadata.name", TypeText, IndexNone, ""},
		{"sort_name", "status.metadata.sortName", TypeText, IndexNone, ""},
		{"monitored", "spec.monitored", TypeBoolean, IndexNone, ""},
		{"quality_profile_ref", "spec.qualityProfileRef", TypeText, IndexBtree, ""},
		{"root_folder_ref", "spec.rootFolderRef", TypeText, IndexBtree, ""},
		{"musicbrainz_id", "spec.musicBrainzID", TypeText, IndexBtree, ""},
		{"created", "metadata.creationTimestamp", TypeText, IndexNone, ""},
	},
	"Author": {
		{"author_name", "status.metadata.name", TypeText, IndexNone, ""},
		{"sort_name", "status.metadata.sortName", TypeText, IndexNone, ""},
		{"monitored", "spec.monitored", TypeBoolean, IndexNone, ""},
		{"quality_profile_ref", "spec.qualityProfileRef", TypeText, IndexBtree, ""},
		{"root_folder_ref", "spec.rootFolderRef", TypeText, IndexBtree, ""},
		{"openlibrary_id", "spec.openLibraryID", TypeText, IndexBtree, ""},
		{"created", "metadata.creationTimestamp", TypeText, IndexNone, ""},
	},
	"Comic": {
		{"title", "status.metadata.title", TypeText, IndexNone, ""},
		{"sort_title", "status.metadata.sortTitle", TypeText, IndexNone, ""},
		{"year", "status.metadata.year", TypeInteger, IndexNone, ""},
		{"monitored", "spec.monitored", TypeBoolean, IndexNone, ""},
		{"download_phase", "status.downloadPhase", TypeText, IndexBtree, "download-phase"},
		{"quality_profile_ref", "spec.qualityProfileRef", TypeText, IndexBtree, ""},
		{"root_folder_ref", "spec.rootFolderRef", TypeText, IndexBtree, ""},
		{"source_id", "spec.sourceID", TypeText, IndexBtree, ""},
		{"created", "metadata.creationTimestamp", TypeText, IndexNone, ""},
	},
	"Issue": {
		{"comic_ref", "spec.comicRef", TypeText, IndexBtree, ""},
		{"calculated_number_centis", "spec.calculatedNumberCentis", TypeBigint, IndexNone, ""},
		{"download_phase", "status.downloadPhase", TypeText, IndexBtree, "download-phase"},
	},
}

// TypedIndex is a composite btree over typed columns, for a page the data
// service reads in order (a parent's rows, or the whole kind, by a sort
// column with namespace and name breaking ties, as RowQuery orders). Every
// column ascends, NULLS LAST, as the query's ORDER BY does; a descending
// page is not served by it (RowQuery's tie-breakers stay ascending).
type TypedIndex struct {
	// Name completes the index's name: <table>_t_<Name>. It must differ from
	// every column's name.
	Name    string
	Columns []string
}

// typedIndexes are the kinds' composite indexes, beside the single-column
// ones the columns' Index asks for.
var typedIndexes = map[string][]TypedIndex{
	"Movie": {
		{"sort_page", []string{"sort_title", "namespace", "name"}},
		{"year_page", []string{"year", "namespace", "name"}},
		{"added_page", []string{"created", "namespace", "name"}},
	},
	"Series": {
		{"sort_page", []string{"sort_title", "namespace", "name"}},
		{"year_page", []string{"year", "namespace", "name"}},
		{"added_page", []string{"created", "namespace", "name"}},
		{"airing_page", []string{"next_airing", "namespace", "name"}},
	},
	"Comic":     {{"sort_page", []string{"sort_title", "namespace", "name"}}},
	"Artist":    {{"sort_page", []string{"sort_name", "namespace", "name"}}},
	"Author":    {{"sort_page", []string{"sort_name", "namespace", "name"}}},
	"Album":     {{"artist_release", []string{"artist_ref", "release_date", "namespace", "name"}}},
	"Book":      {{"title_page", []string{"title", "namespace", "name"}}},
	"Audiobook": {{"title_page", []string{"title", "namespace", "name"}}},
	"Issue":     {{"comic_number", []string{"comic_ref", "calculated_number_centis", "namespace", "name"}}},
	"MediaFile": {
		{"markers_page", []string{"markers_state", "markers_since", "namespace", "name"}},
		{"subtitles_page", []string{"subtitles_list", "subtitles_since", "namespace", "name"}},
	},
	"Episode": {{"series_order", []string{"series_ref", "season_number", "episode_number", "namespace", "name"}}},
}

// wantedIndex is an index the registry asks for: its name, the definition
// whose hash is its comment, and the statement that makes it.
type wantedIndex struct {
	name, def, create string
}

// typedColumn is a registry entry resolved against the kind: the expression
// the database computes it by and its fingerprint.
type typedColumn struct {
	TypedColumn
	expr        string // the GENERATED ALWAYS AS expression
	fingerprint string // what the column's comment holds
	// selector is true when a selectable field's equality reads the column.
	selector bool
	// derived marks a DerivedColumn: its Path is virtual (no JSON field is at
	// it), so only a RowQuery's path reaches it.
	derived bool
}

// typedPrefix starts the comment of a column the registry owns; a column with
// any other comment (or none) is not the migration's to drop.
const typedPrefix = "clustarr:typed:"

// TypedColumns are the kind's typed columns, in declaration order.
// The DerivedColumns are not among them (DerivedColumns).
func (s *Schema) TypedColumns() []TypedColumn {
	out := make([]TypedColumn, 0, len(s.typed))
	for _, c := range s.typed {
		if !c.derived {
			out = append(out, c.TypedColumn)
		}
	}
	return out
}

// DerivedColumns are the kind's derived columns, in declaration order, as
// the typed columns they are: Path is the virtual path a RowQuery names.
func (s *Schema) DerivedColumns() []TypedColumn {
	var out []TypedColumn
	for _, c := range s.typed {
		if c.derived {
			out = append(out, c.TypedColumn)
		}
	}
	return out
}

// eventName is what an event may be called: it is a subject's last token.
var eventName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// reservedColumns are the table's own columns.
var reservedColumns = []string{"namespace", "name", "version", "body", "status", "managed"}

// setTyped resolves cols against the kind's structural schema, refusing a
// column whose path the CRD lacks or whose type does not fit, and points the
// selectable fields they cover at them (fieldSQL).
func (s *Schema) setTyped(cols []TypedColumn, indexes []TypedIndex) error {
	seen, seenEvents := map[string]bool{}, map[string]bool{}
	typed := make([]typedColumn, 0, len(cols))
	for _, c := range cols {
		fail := func(format string, a ...any) error {
			return fmt.Errorf("%s: typed column %q (%s): %s", s.GVK.Kind, c.Name, c.Path, fmt.Sprintf(format, a...))
		}
		if !plainSegment.MatchString(c.Name) || slices.Contains(reservedColumns, c.Name) {
			return fail("not a usable column name")
		}
		if seen[c.Name] {
			return fail("declared twice")
		}
		seen[c.Name] = true
		if c.Event != "" {
			if !eventName.MatchString(c.Event) {
				return fail("event %q is not lowercase kebab-case", c.Event)
			}
			if seenEvents[c.Event] {
				return fail("event %q is named by another column of the kind", c.Event)
			}
			seenEvents[c.Event] = true
		}
		leaf, err := leafOf(s.structural, c.Path)
		if err != nil {
			return fail("%v", err)
		}
		switch c.Type {
		case TypeText:
			if leaf.Type != "string" {
				return fail("the CRD's field is %q, not a string", leaf.Type)
			}
		case TypeBoolean:
			if leaf.Type != "boolean" {
				return fail("the CRD's field is %q, not a boolean", leaf.Type)
			}
		case TypeBigint:
			if leaf.Type != "integer" {
				return fail("the CRD's field is %q, not an integer", leaf.Type)
			}
		case TypeInteger:
			if leaf.Type != "integer" || leaf.ValueValidation == nil || leaf.ValueValidation.Format != "int32" {
				return fail("an integer column needs a CRD field bounded to int32 (format int32); use bigint")
			}
		default:
			return fail("unknown type %q", c.Type)
		}
		selectable := slices.Contains(s.SelectableFields, c.Path) && c.Type == TypeText
		if selectable && c.Index != IndexBtree {
			return fail("a selectable field's column needs a plain btree: the selector reads it as it is")
		}
		expr := typedExpression(c, selectable)
		sum := sha256.Sum256([]byte(string(c.Type) + "|" + expr))
		typed = append(typed, typedColumn{TypedColumn: c, expr: expr, fingerprint: hex.EncodeToString(sum[:]), selector: selectable})
	}
	derived, err := s.resolveDerived(seen)
	if err != nil {
		return err
	}
	typed = append(typed, derived...)
	names := map[string]bool{"namespace": true, "name": true}
	for _, c := range typed {
		names[c.Name] = true
	}
	taken := map[string]bool{}
	for _, c := range typed {
		taken[c.Name] = true
	}
	for _, ix := range indexes {
		fail := func(format string, a ...any) error {
			return fmt.Errorf("%s: typed index %q: %s", s.GVK.Kind, ix.Name, fmt.Sprintf(format, a...))
		}
		if !plainSegment.MatchString(ix.Name) || taken[ix.Name] {
			return fail("not a usable name, or a column's")
		}
		taken[ix.Name] = true
		if len(ix.Columns) < 2 {
			return fail("a composite index names two columns or more")
		}
		for _, c := range ix.Columns {
			if !names[c] {
				return fail("column %q is not a typed column of the kind", c)
			}
		}
	}
	s.typed = typed
	s.indexes = indexes
	for _, c := range typed {
		if c.selector {
			s.fieldSQL[c.Path] = c.Name
		}
	}
	return nil
}

// leafOf walks path through the structural schema (metadata's own fields
// included) and answers the leaf: every segment must be plain and present.
func leafOf(structural *structuralschema.Structural, path string) (*structuralschema.Structural, error) {
	// metadata is ObjectMeta's, which a CRD does not spell out: its string
	// fields that a column may read.
	if strings.HasPrefix(path, "metadata.") {
		switch path {
		case "metadata.creationTimestamp", "metadata.name", "metadata.namespace", "metadata.uid":
			return &structuralschema.Structural{Generic: structuralschema.Generic{Type: "string"}}, nil
		}
		return nil, fmt.Errorf("%q is not a metadata field a column may read", path)
	}
	at := structural
	for _, seg := range strings.Split(path, ".") {
		if at == nil || !plainSegment.MatchString(seg) {
			return nil, fmt.Errorf("%q is not a plain path", path)
		}
		next, ok := at.Properties[seg]
		if !ok {
			return nil, fmt.Errorf("the CRD has no field %q", seg)
		}
		at = &next
	}
	return at, nil
}

// typedExpression is the SQL a column is generated by, as phase 0 proved it:
// a text read, or a cast guarded by jsonb_typeof, so that a value of another
// type is NULL and never an error.
//
// A text column behind a selectable field is COALESCEd to ” in the
// expression itself, not at the query: a field selector means text equality
// with an absent field equal to ” (fieldExpr), so with the column already
// that, the selector's condition is the bare column (fieldSQL), a plain btree
// on the column serves it and one index does both jobs. The cost is that for
// these columns absence is ” and not NULL; a later query for "none" reads
// col = ”. Every other text column is NULL when absent.
func typedExpression(c TypedColumn, selectable bool) string {
	column, segs := "body", strings.Split(c.Path, ".")
	if segs[0] == "status" {
		column, segs = "status", segs[1:]
	}
	path := `'{` + strings.Join(segs, ",") + `}'`
	switch c.Type {
	case TypeText:
		if selectable {
			return `COALESCE(` + column + ` #>> ` + path + `, '')`
		}
		return column + ` #>> ` + path
	default:
		x := `(` + column + ` #> ` + path + `)`
		jt := "'number'"
		if c.Type == TypeBoolean {
			jt = "'boolean'"
		}
		return `CASE WHEN jsonb_typeof` + x + ` = ` + jt + ` THEN ` + x + `::` + string(c.Type) + ` END`
	}
}

// typedIndexName names the index of column c: <table>_t_<column>, cut to 63
// bytes like a selectable field's.
func (s *Schema) typedIndexName(column string) string {
	return indexName(s.Table+"_t_"+column, column)
}

// indexName keeps an identifier within Postgres's 63 bytes, with the hash of
// key making a cut name unique.
func indexName(name, key string) string {
	if len(name) <= 63 {
		return name
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return name[:54] + "_" + strconv.FormatUint(uint64(h.Sum32()), 16)
}

// alterHook, when set (tests), sees every typed-column ALTER a migration sends.
var alterHook func(table, stmt string)

// migrateTyped brings the kind's typed columns to the registry's: a column
// the registry no longer has, or has with another expression or type, is
// dropped, and a new or changed one added, all in ONE ALTER TABLE (each ALTER
// rewrites the whole table, so a kind pays it once). With nothing to change it
// sends none. Then the columns' indexes, and the drop of the selectable
// field indexes the columns replace.
func (s *Store) migrateTyped(ctx context.Context, tx *sql.Tx, sch *Schema) error {
	if err := ensureTypedFunctions(ctx, tx, sch); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT a.attname, d.description
		FROM pg_attribute a
		JOIN pg_description d ON d.objoid = a.attrelid AND d.objsubid = a.attnum
		WHERE a.attrelid = $1::regclass AND a.attnum > 0 AND NOT a.attisdropped
		  AND a.attgenerated <> '' AND d.description LIKE $2`, "library."+sch.Table, typedPrefix+"%")
	if err != nil {
		return fmt.Errorf("read the typed columns: %w", err)
	}
	have := map[string]string{}
	for rows.Next() {
		var name, comment string
		if err := rows.Scan(&name, &comment); err != nil {
			_ = rows.Close()
			return err
		}
		have[name] = strings.TrimPrefix(comment, typedPrefix)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	want := map[string]typedColumn{}
	for _, c := range sch.typed {
		want[c.Name] = c
	}
	var clauses, comments []string
	for _, name := range sortedKeys(have) {
		if c, ok := want[name]; !ok || c.fingerprint != have[name] {
			clauses = append(clauses, `DROP COLUMN `+pgx.Identifier{name}.Sanitize())
		}
	}
	for _, c := range sch.typed {
		if have[c.Name] == c.fingerprint {
			continue
		}
		clauses = append(clauses, `ADD COLUMN `+pgx.Identifier{c.Name}.Sanitize()+` `+string(c.Type)+
			` GENERATED ALWAYS AS (`+c.expr+`) STORED`)
		comments = append(comments, `COMMENT ON COLUMN library.`+sch.Table+`.`+pgx.Identifier{c.Name}.Sanitize()+
			` IS '`+typedPrefix+c.fingerprint+`'`)
	}
	if len(clauses) > 0 {
		stmt := `ALTER TABLE library.` + sch.Table + ` ` + strings.Join(clauses, `, `)
		if alterHook != nil && !s.scripting {
			alterHook(sch.Table, stmt)
		}
		start := time.Now()
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("alter the typed columns: %w", err)
		}
		for _, c := range comments {
			if _, err := tx.ExecContext(ctx, c); err != nil {
				return fmt.Errorf("comment the typed columns: %w", err)
			}
		}
		logging.FromContext(ctx).Info("the typed columns of a library table are altered", "table", sch.Table,
			"dropped", len(clauses)-len(comments), "added", len(comments), "seconds", time.Since(start).Seconds())
	}
	if err := dropStaleTypedFunctions(ctx, tx); err != nil {
		return err
	}
	if err := s.migrateTypedIndexes(ctx, tx, sch); err != nil {
		return err
	}
	// A selectable field a typed column covers has the column's index now;
	// its expression index is a second copy to keep up on every write.
	for _, c := range sch.typed {
		if c.selector {
			if _, err := tx.ExecContext(ctx, `DROP INDEX IF EXISTS library.`+pgx.Identifier{selectableIndexName(sch.Table, c.Path)}.Sanitize()); err != nil {
				return fmt.Errorf("drop the index %s: %w", selectableIndexName(sch.Table, c.Path), err)
			}
		}
	}
	return nil
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// ledBy is the name of the composite index whose first column is column
// (when the column's own btree would be a prefix of it, and so is not made),
// or "".
func (s *Schema) ledBy(column string) string {
	c := s.typedByName(column)
	if c == nil || c.Index != IndexBtree {
		return ""
	}
	for _, ix := range s.indexes {
		if ix.Columns[0] == column {
			return s.typedIndexName(ix.Name)
		}
	}
	return ""
}

func (s *Schema) typedByName(name string) *typedColumn {
	for i := range s.typed {
		if s.typed[i].Name == name {
			return &s.typed[i]
		}
	}
	return nil
}

// ColumnIndexName is the index that serves an equality on a typed column:
// the column's own, or the composite index it leads.
func (s *Schema) ColumnIndexName(column string) string {
	if led := s.ledBy(column); led != "" {
		return led
	}
	return s.typedIndexName(column)
}

// wantedIndexes are the indexes the registry asks for: each column's own,
// then the composite ones.
func (s *Schema) wantedIndexes() []wantedIndex {
	on := `library.` + s.Table
	var out []wantedIndex
	add := func(name, def, create string) {
		out = append(out, wantedIndex{name: name, def: def, create: create})
	}
	for _, c := range s.typed {
		if s.ledBy(c.Name) != "" {
			continue // a composite index led by the column serves what its own would
		}
		name := pgIdent(s.typedIndexName(c.Name))
		switch c.Index {
		case IndexBtree:
			add(s.typedIndexName(c.Name), "btree("+c.Name+")",
				`CREATE INDEX `+name+` ON `+on+` (`+pgIdent(c.Name)+`)`)
		case IndexPartial:
			add(s.typedIndexName(c.Name), "btree("+c.Name+") where not null",
				`CREATE INDEX `+name+` ON `+on+` (`+pgIdent(c.Name)+`) WHERE `+pgIdent(c.Name)+` IS NOT NULL`)
		}
	}
	for _, ix := range s.indexes {
		cols := make([]string, len(ix.Columns))
		for i, c := range ix.Columns {
			cols[i] = pgIdent(c)
		}
		name := s.typedIndexName(ix.Name)
		add(name, "btree("+strings.Join(ix.Columns, ",")+")",
			`CREATE INDEX `+pgIdent(name)+` ON `+on+` (`+strings.Join(cols, `, `)+`)`)
	}
	return out
}

// migrateTypedIndexes brings the table's typed indexes (every index named
// <table>_t_*) to the registry's: one the registry no longer names is
// dropped, one whose definition changed is dropped and made again, a missing
// one is made. An index's comment holds the hash of its definition, as a
// column's holds its expression's; an index without one (made before the
// comment) is made again once.
func (s *Store) migrateTypedIndexes(ctx context.Context, tx *sql.Tx, sch *Schema) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT c.relname, COALESCE(d.description, '')
		FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		LEFT JOIN pg_description d ON d.objoid = c.oid AND d.objsubid = 0
		WHERE i.indrelid = $1::regclass AND c.relname LIKE $2`, "library."+sch.Table, sch.Table+`\_t\_%`)
	if err != nil {
		return fmt.Errorf("read the typed indexes: %w", err)
	}
	have := map[string]string{}
	for rows.Next() {
		var name, comment string
		if err := rows.Scan(&name, &comment); err != nil {
			_ = rows.Close()
			return err
		}
		have[name] = comment
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	want := sch.wantedIndexes()
	wanted := map[string]bool{}
	for _, w := range want {
		wanted[w.name] = true
	}
	for _, name := range sortedKeys(have) {
		if !wanted[name] {
			if _, err := tx.ExecContext(ctx, `DROP INDEX library.`+pgIdent(name)); err != nil {
				return fmt.Errorf("drop the index %s: %w", name, err)
			}
		}
	}
	for _, w := range want {
		sum := sha256.Sum256([]byte(w.def))
		stamp := typedPrefix + hex.EncodeToString(sum[:])
		if comment, ok := have[w.name]; ok {
			if comment == stamp {
				continue
			}
			if _, err := tx.ExecContext(ctx, `DROP INDEX library.`+pgIdent(w.name)); err != nil {
				return fmt.Errorf("drop the index %s: %w", w.name, err)
			}
		}
		if _, err := tx.ExecContext(ctx, w.create); err != nil {
			return fmt.Errorf("index %s: %w", w.name, err)
		}
		if _, err := tx.ExecContext(ctx, `COMMENT ON INDEX library.`+pgIdent(w.name)+` IS '`+stamp+`'`); err != nil {
			return fmt.Errorf("comment the index %s: %w", w.name, err)
		}
	}
	return nil
}
