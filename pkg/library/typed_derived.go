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
	"slices"
	"strings"

	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
)

// Derived columns (design 2026-12-03-library-typed-columns-design.md, phase
// 3b): typed columns whose value is not one field of the JSON but a rule over
// several, written once as an IMMUTABLE generated expression so that a list
// the data service builds from the rule is a page of SQL (the dashboard's
// activity lists, pkg/data/activity). Each is the SQL twin of a Go rule, named
// in its comment, and held to it by a differential test over every branch.
//
// A derived column has no JSON path. Its Path is virtual ("derived.<name>"):
// the name a RowQuery's Where, OrderBy and Search give to read it.

// DerivedColumn is a typed column computed by Expr.
type DerivedColumn struct {
	Name string
	// Path is the virtual path a RowQuery names: derived.<camelCase>.
	Path  string
	Type  ColumnType
	Index IndexKind
	// Reads are the fields of the row Expr reads; each must exist in the
	// kind's CRD (a segment of an array's item is named through the array).
	Reads []string
	// Expr is the generation expression over body and status. It may call a
	// helper the registry owns (itemsExtreme).
	Expr string
}

// derivedPrefix is every derived column's virtual path's first segment.
const derivedPrefix = "derived."

// A video file's markers are listed when it is a movie or an episode and has
// been probed (pkg/data/activity.Markers).
const (
	sqlProbed      = `COALESCE(status #>> '{probeHash}', '') <> ''`
	sqlVideo       = `(body #>> '{spec,mediaRef,kind}') IN ('movie', 'episode')`
	sqlMarkersOK   = `(` + sqlVideo + ` AND ` + sqlProbed + `)`
	sqlNoMarkers   = `jsonb_typeof(status #> '{markers}') IS DISTINCT FROM 'object'`
	sqlResult      = `COALESCE(status #>> '{markers,result}', '')`
	sqlCreated     = `COALESCE(body #>> '{metadata,creationTimestamp}', '')`
	sqlSubtitlesOK = `jsonb_typeof(status #> '{subtitles}') = 'object'`
	sqlSubPhase    = `(status #>> '{subtitles,phase}')`
	sqlSubFailed   = `jsonb_path_exists(status, '$.subtitles.items[*] ? (@.state == "failed")')`
)

// sqlMarkersState is pkg/data/activity.Markers' list: pending (no markers
// block), found (segments), error (TheIntroDB's result, or the analysis' when
// TheIntroDB has none) or none; NULL for a file Markers lists in none.
const sqlMarkersState = `CASE WHEN ` + sqlMarkersOK + ` THEN CASE` +
	` WHEN ` + sqlNoMarkers + ` THEN 'pending'` +
	` WHEN CASE WHEN jsonb_typeof(status #> '{markers,segments}') = 'array' THEN jsonb_array_length(status #> '{markers,segments}') > 0 ELSE false END THEN 'found'` +
	` WHEN ` + sqlResult + ` = 'Error' OR (` + sqlResult + ` = '' AND (status #>> '{markers,analysis,result}') = 'Error') THEN 'error'` +
	` ELSE 'none' END END`

// sqlMarkersSince is Markers' Since: the creation time while pending, else the
// later of TheIntroDB's fetch and the analysis. ” is a listed file with no
// time (Go's zero, first in an ascending order), NULL a file in no list.
const sqlMarkersSince = `CASE WHEN ` + sqlMarkersOK + ` THEN CASE WHEN ` + sqlNoMarkers + ` THEN ` + sqlCreated +
	` ELSE COALESCE(GREATEST((status #>> '{markers,fetchedAt}') COLLATE "C", (status #>> '{markers,analysis,analyzedAt}') COLLATE "C"), '') END END`

// sqlSubtitlesList is the list pkg/data/activity.Subtitles puts a file in:
// searching, failed (Blocked, or Wanted with a failed language), wanted or
// satisfied; NULL for a file in none.
const sqlSubtitlesList = `CASE WHEN ` + sqlSubtitlesOK + ` THEN CASE` +
	` WHEN ` + sqlSubPhase + ` = 'Searching' THEN 'searching'` +
	` WHEN ` + sqlSubPhase + ` = 'Blocked' OR (` + sqlSubPhase + ` = 'Wanted' AND ` + sqlSubFailed + `) THEN 'failed'` +
	` WHEN ` + sqlSubPhase + ` = 'Wanted' THEN 'wanted'` +
	` WHEN ` + sqlSubPhase + ` = 'Satisfied' THEN 'satisfied'` +
	` END END`

// sqlSubtitlesSince is Subtitles' Since by the list: the earliest dispatch of
// a searching language; the latest attempt of any (else the file's creation
// time); the earliest next search; the latest download. The min and max over
// the items are itemsExtreme's: a generated column holds no subquery.
func sqlSubtitlesSince(extreme string) string {
	items := `status #> '{subtitles,items}'`
	return `CASE ` + sqlSubtitlesList + ` ` +
		`WHEN 'searching' THEN COALESCE(` + extreme + `(` + items + `, 'searching', '{dispatch,dispatchedAt}', false), '') ` +
		`WHEN 'failed' THEN COALESCE(` + extreme + `(` + items + `, '', '{attempts,latest}', true), ` + sqlCreated + `) ` +
		`WHEN 'wanted' THEN COALESCE(` + extreme + `(` + items + `, '', '{nextSearchAt}', false), '') ` +
		`WHEN 'satisfied' THEN COALESCE(` + extreme + `(` + items + `, '', '{downloadedAt}', true), '') END`
}

// sqlTranscodeSince is pkg/data/activity.Transcode's Since: the first time
// that is set of the phase's list (started then planned while running or
// swapping, planned while waiting, finished then planned once ended); NULL
// for a file whose transcode is in no list (Succeeded is counted, not listed).
const sqlTranscodeSince = `CASE WHEN jsonb_typeof(status #> '{transcode}') = 'object' THEN CASE` +
	` WHEN (status #>> '{transcode,phase}') IN ('Running', 'Swapping') THEN COALESCE(status #>> '{transcode,startedAt}', status #>> '{transcode,plannedAt}', '')` +
	` WHEN (status #>> '{transcode,phase}') IN ('Pending', 'Planned', 'Queued') THEN COALESCE(status #>> '{transcode,plannedAt}', '')` +
	` WHEN (status #>> '{transcode,phase}') IN ('Failed', 'Skipped') THEN COALESCE(status #>> '{transcode,finishedAt}', status #>> '{transcode,plannedAt}', '')` +
	` END END`

// derivedColumns are the kinds' derived columns.
var derivedColumns = map[string]func(extreme string) []DerivedColumn{
	"MediaFile": func(extreme string) []DerivedColumn {
		return []DerivedColumn{
			{
				Name: "probed", Path: "derived.probed", Type: TypeBoolean, Index: IndexNone,
				Reads: []string{"status.probeHash"}, Expr: sqlProbed,
			},
			{
				Name: "markers_state", Path: "derived.markersState", Type: TypeText, Index: IndexBtree,
				Reads: []string{"status.probeHash", "spec.mediaRef.kind", "status.markers", "status.markers.segments", "status.markers.result", "status.markers.analysis.result"},
				Expr:  sqlMarkersState,
			},
			{
				Name: "markers_since", Path: "derived.markersSince", Type: TypeText, Index: IndexNone,
				Reads: []string{"status.probeHash", "spec.mediaRef.kind", "status.markers", "status.markers.fetchedAt", "status.markers.analysis.analyzedAt", "metadata.creationTimestamp"},
				Expr:  sqlMarkersSince,
			},
			{
				Name: "subtitles_list", Path: "derived.subtitlesList", Type: TypeText, Index: IndexBtree,
				Reads: []string{"status.subtitles", "status.subtitles.phase", "status.subtitles.items.state"},
				Expr:  sqlSubtitlesList,
			},
			{
				Name: "subtitles_since", Path: "derived.subtitlesSince", Type: TypeText, Index: IndexNone,
				Reads: []string{
					"status.subtitles.phase", "status.subtitles.items.state", "status.subtitles.items.attempts.latest",
					"status.subtitles.items.nextSearchAt", "status.subtitles.items.downloadedAt", "status.subtitles.items.dispatch.dispatchedAt", "metadata.creationTimestamp",
				},
				Expr: sqlSubtitlesSince(extreme),
			},
			{
				Name: "transcode_since", Path: "derived.transcodeSince", Type: TypeText, Index: IndexNone,
				Reads: []string{"status.transcode", "status.transcode.phase", "status.transcode.startedAt", "status.transcode.plannedAt", "status.transcode.finishedAt"},
				Expr:  sqlTranscodeSince,
			},
		}
	},
}

// typedFunction is a helper a derived expression calls: a SQL function in the
// library schema, named by the hash of its body so that a changed body is a
// changed expression (the column is added again) and the old function can be
// dropped once nothing calls it.
type typedFunction struct {
	prefix string
	// signature and body complete CREATE FUNCTION library.<name><signature>.
	signature, body string
}

// itemsExtreme is the min or the max of one text field over the items of a
// JSON array, optionally of the items in one state: what a generated column,
// which holds neither a subquery nor an aggregate, reads them by. Text compare
// under "C" is time order for the RFC 3339 UTC times the API writes.
var itemsExtreme = typedFunction{
	prefix: "items_extreme_",
	signature: `(items jsonb, state text, path text[], want_max boolean) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE`,
	body: `SELECT CASE WHEN jsonb_typeof(items) = 'array' THEN (
  SELECT CASE WHEN want_max THEN max(v) ELSE min(v) END
  FROM (SELECT (e #>> path) COLLATE "C" AS v FROM jsonb_array_elements(items) AS e
        WHERE state = '' OR (e ->> 'state') = state) AS t) END`,
}

// name is the function's name in the library schema.
func (f typedFunction) name() string {
	sum := sha256.Sum256([]byte(f.signature + "|" + f.body))
	return f.prefix + hex.EncodeToString(sum[:4])
}

func (f typedFunction) create() string {
	return `CREATE OR REPLACE FUNCTION library.` + f.name() + f.signature + ` AS $fn$` + f.body + `$fn$`
}

// typedFunctions are the helpers the registry owns.
var typedFunctions = []typedFunction{itemsExtreme}

// resolveDerived checks the kind's derived columns against its CRD and answers
// them as typed columns. taken holds the names the plain columns use.
func (s *Schema) resolveDerived(taken map[string]bool) ([]typedColumn, error) {
	mk, ok := derivedColumns[s.GVK.Kind]
	if !ok {
		return nil, nil
	}
	var out []typedColumn
	for _, d := range mk("library." + itemsExtreme.name()) {
		fail := func(format string, a ...any) error {
			return fmt.Errorf("%s: derived column %q: %s", s.GVK.Kind, d.Name, fmt.Sprintf(format, a...))
		}
		if !plainSegment.MatchString(d.Name) || slices.Contains(reservedColumns, d.Name) || taken[d.Name] {
			return nil, fail("not a usable column name, or a typed column's")
		}
		taken[d.Name] = true
		if !strings.HasPrefix(d.Path, derivedPrefix) || !plainSegment.MatchString(strings.TrimPrefix(d.Path, derivedPrefix)) {
			return nil, fail("its path %q is not derived.<name>", d.Path)
		}
		if d.Type != TypeText && d.Type != TypeBoolean {
			return nil, fail("a derived column is text or boolean")
		}
		for _, r := range d.Reads {
			if _, err := leafThrough(s.structural, r, true); err != nil {
				return nil, fail("reads %s: %v", r, err)
			}
		}
		sum := sha256.Sum256([]byte(string(d.Type) + "|" + d.Expr))
		out = append(out, typedColumn{
			TypedColumn: TypedColumn{Name: d.Name, Path: d.Path, Type: d.Type, Index: d.Index},
			expr:        d.Expr, fingerprint: hex.EncodeToString(sum[:]), derived: true,
		})
	}
	return out, nil
}

// leafThrough is leafOf, which with arrays also walks into an array's items.
func leafThrough(structural *structuralschema.Structural, path string, arrays bool) (*structuralschema.Structural, error) {
	if !arrays || strings.HasPrefix(path, "metadata.") {
		return leafOf(structural, path)
	}
	at := structural
	for _, seg := range strings.Split(path, ".") {
		if at != nil && at.Type == "array" && at.Items != nil {
			at = at.Items
		}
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

// ensureTypedFunctions makes the helpers the kind's columns call. A name is
// its body's hash, so replacing one that exists changes nothing.
func ensureTypedFunctions(ctx context.Context, tx *sql.Tx, sch *Schema) error {
	for _, f := range typedFunctions {
		used := false
		for _, c := range sch.typed {
			if strings.Contains(c.expr, "library."+f.name()) {
				used = true
			}
		}
		if !used {
			continue
		}
		if _, err := tx.ExecContext(ctx, f.create()); err != nil {
			return fmt.Errorf("make the function %s: %w", f.name(), err)
		}
	}
	return nil
}

// dropStaleTypedFunctions drops the registry's helpers of an older body, once
// no column calls them.
func dropStaleTypedFunctions(ctx context.Context, tx *sql.Tx) error {
	for _, f := range typedFunctions {
		rows, err := tx.QueryContext(ctx, `
			SELECT p.proname FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			WHERE n.nspname = 'library' AND p.proname LIKE $1 AND p.proname <> $2
			  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.refclassid = 'pg_proc'::regclass AND d.refobjid = p.oid AND d.deptype = 'n')`,
			f.prefix+`%`, f.name())
		if err != nil {
			return fmt.Errorf("read the old functions: %w", err)
		}
		var stale []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				_ = rows.Close()
				return err
			}
			stale = append(stale, name)
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return err
		}
		for _, name := range stale {
			if _, err := tx.ExecContext(ctx, `DROP FUNCTION library.`+pgIdent(name)+`(jsonb, text, text[], boolean)`); err != nil {
				return fmt.Errorf("drop the function %s: %w", name, err)
			}
		}
	}
	return nil
}
