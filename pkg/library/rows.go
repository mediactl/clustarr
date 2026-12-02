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
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// The data layer's byte face of a list (ADR-0028): the rows of a library
// kind a query picks, as their stored JSON, with the search, the order, the
// page and the cut of each object done by the database. Nothing is decoded
// here unless the query names a registered index, whose rows are checked
// again with the index's extractor as a typed list's are.

// GetBytes reads one library object as its stored JSON: on a queried client
// through the byte cache, filling it on a miss exactly as a typed Get does
// (getQueried, less the decode), and from the store otherwise. The body may
// be the cache's own: a reader decodes or copies it and never changes it.
func (c *ReadClient) GetBytes(ctx context.Context, sch *Schema, key client.ObjectKey) (Raw, error) {
	if c.query == nil {
		return c.store.ReadBody(ctx, sch, key.Namespace, key.Name)
	}
	read := func() (Raw, error) {
		if c.query.Managed {
			return c.store.GetRaw(ctx, sch, key.Namespace, key.Name)
		}
		return c.store.ReadBody(ctx, sch, key.Namespace, key.Name)
	}
	b, kind := c.query.Bytes, sch.GVK.Kind
	if b == nil {
		return read()
	}
	if body, managed, version, ok := b.GetWith(kind, key.Namespace, key.Name); ok {
		return Raw{Namespace: key.Namespace, Name: key.Name, Version: version, Body: body, Managed: managed}, nil
	}
	t := b.Begin(kind, key.Namespace, key.Name)
	raw, err := read()
	if err != nil {
		b.End(t, nil, 0)
		return Raw{}, err
	}
	b.EndWith(t, raw.Body, raw.Managed, raw.Version)
	return raw, nil
}

// RowOrder orders rows by the value at a path of the object.
type RowOrder struct {
	Path       string
	Descending bool
	// Numeric compares the values as numbers; otherwise as text.
	Numeric bool
}

// RowMatch picks the rows whose value at a path of the object, read as
// text, is one of Values; with OrAbsent, also the rows with nothing there
// (a false boolean and an empty string are left out of a stored object).
type RowMatch struct {
	Path     string
	Values   []string
	OrAbsent bool
}

// RowQuery picks, orders, pages and cuts the rows of a kind.
type RowQuery struct {
	// Namespace is the one namespace read; empty reads every namespace.
	Namespace string
	Labels    labels.Selector
	// Fields names metadata.name, metadata.namespace, the kind's selectable
	// fields, and (on a queried client) its registered indexes by equality.
	Fields fields.Selector
	// Search and SearchPaths pick the rows holding Search, in any letter
	// case, at one of SearchPaths.
	Search      string
	SearchPaths []string
	// Where picks the rows every match holds. A path that is no selectable
	// field has no index: the database reads each row the rest of the
	// query picks to apply it.
	Where []RowMatch
	// OrderBy orders the rows; namespace and name break ties.
	OrderBy []RowOrder
	// Limit is the most rows answered; 0 answers all. Continue is the token
	// a limited read answered, for the rows after it.
	Limit    int64
	Continue string
	// Mask is the paths of each object to keep; none keeps it whole. A
	// masked object always keeps its apiVersion, kind, name, namespace and
	// uid.
	Mask []string
}

// RowsMeta is what a read of rows answers beside them.
type RowsMeta struct {
	// Version is the kind's sequence at the read: the list's
	// resourceVersion.
	Version int64
	// Continue is the token for the rows after a limit; empty at the end.
	Continue string
}

// rowsPage is how many rows one statement of an ordered or limited read
// takes.
const rowsPage = 500

// maxRowLimit bounds a read's limit and its offset: a token is a number of
// rows, and none of clustarr's kinds holds this many.
const maxRowLimit = 10_000_000

// pathExpr is the SQL that reads the text at a dotted path of a row's
// object. The row keeps status in a column of its own (kindDDL).
func pathExpr(path string, asText bool) (string, error) {
	segs := strings.Split(path, ".")
	for _, seg := range segs {
		if !plainSegment.MatchString(seg) {
			return "", apierrors.NewBadRequest(fmt.Sprintf("library: %q is not a path of plain segments", path))
		}
	}
	column := "body"
	if segs[0] == "status" {
		column, segs = "status", segs[1:]
		if len(segs) == 0 {
			if asText {
				return "", apierrors.NewBadRequest("library: status is an object, not a value")
			}
			return "status", nil
		}
	}
	op := " #> "
	if asText {
		op = " #>> "
	}
	return column + op + `'{` + strings.Join(segs, ",") + `}'`, nil
}

// maskExpr is the SQL that builds an object holding only the paths of mask,
// with what identifies it.
func maskExpr(mask []string) (string, error) {
	type node struct {
		leaf     string // the expression of a path that ends here
		children map[string]*node
		order    []string
	}
	root := &node{children: map[string]*node{}}
	for _, path := range append([]string{"apiVersion", "kind", "metadata.name", "metadata.namespace", "metadata.uid"}, mask...) {
		expr, err := pathExpr(path, false)
		if err != nil {
			return "", err
		}
		at := root
		segs := strings.Split(path, ".")
		for i, seg := range segs {
			next, ok := at.children[seg]
			if !ok {
				next = &node{children: map[string]*node{}}
				at.children[seg] = next
				at.order = append(at.order, seg)
			}
			if i == len(segs)-1 {
				next.leaf = expr
			}
			at = next
		}
	}
	var build func(n *node) string
	build = func(n *node) string {
		if n.leaf != "" {
			return n.leaf // a path kept whole covers the paths under it
		}
		parts := make([]string, 0, 2*len(n.order))
		for _, seg := range n.order {
			parts = append(parts, `'`+seg+`'`, build(n.children[seg]))
		}
		return `jsonb_build_object(` + strings.Join(parts, ", ") + `)`
	}
	return `jsonb_strip_nulls(` + build(root) + `)`, nil
}

// likePattern is text as a LIKE pattern that matches it anywhere, with the
// pattern's own characters escaped.
func likePattern(text string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(strings.ToLower(text)) + "%"
}

// rowsPlan is a RowQuery as the statements read it.
type rowsPlan struct {
	sel   selection
	conds []string
	args  sqlArgs
	order string
	body  string // the expression of each row's object
	// recheck says each row is decoded and checked against sel (an index
	// requirement), and so read whole and cut after.
	recheck bool
}

// planRows turns q into a plan, refusing what the database cannot apply in
// full: a page of a list is counted there, so nothing may be left to a
// filter after the read.
func (c *ReadClient) planRows(ctx context.Context, sch *Schema, q RowQuery) (*rowsPlan, error) {
	p := &rowsPlan{}
	rest := q.Fields
	var indexes []indexReq
	if c.query != nil {
		var err error
		if indexes, rest, err = c.indexed(sch, q.Fields); err != nil {
			return nil, err
		}
		if err := c.awaitIndexes(ctx, sch, indexes); err != nil {
			return nil, err
		}
	}
	if rest != nil {
		if err := sch.checkFieldSelector(rest); err != nil {
			return nil, err
		}
	}
	p.sel = selection{labels: q.Labels, fields: rest, indexes: indexes}
	if len(indexes) > 0 {
		p.recheck = true
		p.sel.typed = func(raw Raw) (client.Object, error) {
			o, err := c.Scheme().New(sch.GVK)
			if err != nil {
				return nil, fmt.Errorf("library: %w", err)
			}
			obj := o.(client.Object)
			return obj, decodeInto(raw, obj)
		}
	}
	// keysQuery refuses a selector the database cannot apply in full.
	if _, _, err := sch.keysQuery(q.Namespace, p.sel); err != nil {
		return nil, apierrors.NewBadRequest(err.Error())
	}
	if q.Namespace != "" {
		p.conds = append(p.conds, `namespace = `+p.args.add(q.Namespace))
	}
	p.conds = append(p.conds, sch.narrow(p.sel, &p.args)...)
	if q.Search != "" {
		if len(q.SearchPaths) == 0 {
			return nil, apierrors.NewBadRequest("library: a search names the paths it reads")
		}
		pattern := p.args.add(likePattern(q.Search))
		var any []string
		for _, path := range q.SearchPaths {
			expr, err := pathExpr(path, true)
			if err != nil {
				return nil, err
			}
			any = append(any, `lower(`+expr+`) LIKE `+pattern+` ESCAPE '\'`)
		}
		p.conds = append(p.conds, `(`+strings.Join(any, ` OR `)+`)`)
	}
	for _, m := range q.Where {
		expr, err := pathExpr(m.Path, true)
		if err != nil {
			return nil, err
		}
		var any []string
		if len(m.Values) > 0 {
			marks := make([]string, len(m.Values))
			for i, v := range m.Values {
				marks[i] = p.args.add(v)
			}
			any = append(any, `(`+expr+`) IN (`+strings.Join(marks, ", ")+`)`)
		}
		if m.OrAbsent {
			any = append(any, `(`+expr+`) IS NULL`)
		}
		if len(any) == 0 {
			return nil, apierrors.NewBadRequest(fmt.Sprintf("library: a match of %s names no value", m.Path))
		}
		p.conds = append(p.conds, `(`+strings.Join(any, ` OR `)+`)`)
	}
	var order []string
	for _, o := range q.OrderBy {
		expr, err := pathExpr(o.Path, true)
		if err != nil {
			return nil, err
		}
		if o.Numeric {
			// A value that is no number orders as none, last.
			expr = `(CASE WHEN (` + expr + `) ~ '^-?[0-9]+(\.[0-9]+)?$' THEN (` + expr + `)::numeric END)`
		}
		dir := ` ASC`
		if o.Descending {
			dir = ` DESC`
		}
		order = append(order, expr+dir+` NULLS LAST`)
	}
	p.order = strings.Join(append(order, `namespace`, `name`), `, `)
	p.body = objectSQL("")
	if len(q.Mask) > 0 && !p.recheck {
		var err error
		if p.body, err = maskExpr(q.Mask); err != nil {
			return nil, err
		}
	} else if len(q.Mask) > 0 {
		// Checked before a row is read, not after the first is decoded.
		if _, err := maskExpr(q.Mask); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (p *rowsPlan) where() string {
	if len(p.conds) == 0 {
		return ""
	}
	return ` WHERE ` + strings.Join(p.conds, ` AND `)
}

// offsetOf reads a continue token: the number of rows before the page.
func offsetOf(token string) (int64, error) {
	if token == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(token, "o"), 10, 64)
	if err != nil || n < 0 || n > maxRowLimit || !strings.HasPrefix(token, "o") {
		return 0, apierrors.NewBadRequest("library: the continue token is not one this list answered")
	}
	return n, nil
}

// ListBytes hands visit each row of sch's kind that q picks, as its stored
// JSON, and answers the kind's sequence at the read and the token for the
// rows after a limit. A read with neither order nor limit comes in no
// order, each row as the database reaches it; any other comes in its order,
// read in one snapshot.
func (c *ReadClient) ListBytes(ctx context.Context, sch *Schema, q RowQuery, visit func(Raw) error) (RowsMeta, error) {
	if q.Limit < 0 || q.Limit > maxRowLimit {
		return RowsMeta{}, apierrors.NewBadRequest("library: the limit is out of range")
	}
	offset, err := offsetOf(q.Continue)
	if err != nil {
		return RowsMeta{}, err
	}
	p, err := c.planRows(ctx, sch, q)
	if err != nil {
		return RowsMeta{}, err
	}
	keep := func(raw Raw) (Raw, bool, error) {
		if !p.recheck {
			return raw, true, nil
		}
		obj, err := p.sel.typed(raw)
		if err != nil {
			return raw, false, err
		}
		ok, err := p.sel.matches(sch, raw, obj)
		if err != nil || !ok {
			return raw, false, err
		}
		if len(q.Mask) > 0 {
			if raw.Body, err = MaskJSON(raw.Body, q.Mask); err != nil {
				return raw, false, err
			}
		}
		return raw, true, nil
	}
	tx, err := c.store.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return RowsMeta{}, fmt.Errorf("library: list %s: %w", sch.GVK.Kind, err)
	}
	defer func() { _ = tx.Rollback() }()
	var meta RowsMeta
	if err := tx.QueryRowContext(ctx, `SELECT seq FROM library.head WHERE kind = $1`, sch.GVK.Kind).Scan(&meta.Version); err != nil {
		return RowsMeta{}, fmt.Errorf("library: list %s: %w", sch.GVK.Kind, err)
	}
	read := func(query string, args []any) (int64, error) {
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return 0, fmt.Errorf("library: list %s: %w", sch.GVK.Kind, err)
		}
		defer func() { _ = rows.Close() }()
		var n int64
		defer func() { metrics.LibraryListRows.WithLabelValues(sch.GVK.Kind).Add(float64(n)) }()
		for rows.Next() {
			var raw Raw
			if err := rows.Scan(&raw.Namespace, &raw.Name, &raw.Version, &raw.Body); err != nil {
				return n, fmt.Errorf("library: list %s: %w", sch.GVK.Kind, err)
			}
			n++
			kept, ok, err := keep(raw)
			if err != nil {
				return n, err
			}
			if !ok {
				continue
			}
			if err := visit(kept); err != nil {
				return n, err
			}
		}
		if err := rows.Err(); err != nil {
			return n, fmt.Errorf("library: list %s: %w", sch.GVK.Kind, err)
		}
		return n, nil
	}
	table := `library.` + sch.Table
	if len(q.OrderBy) == 0 && q.Limit == 0 && offset == 0 {
		// Every row, in no order: one statement, each row handed on as it
		// arrives.
		_, err := read(`SELECT namespace, name, version, `+p.body+` FROM `+table+p.where(), p.args.args)
		return meta, err
	}
	// In order: the keys are ordered alone and the rows joined to them a
	// page at a time, so no statement sorts more than a page of objects
	// (ordering a kind's documents sorts them on disk: 159 MB for the
	// MediaFiles of talos, 2026-11-26).
	limit := "$" + strconv.Itoa(len(p.args.args)+1)
	off := "$" + strconv.Itoa(len(p.args.args)+2)
	query := `SELECT t.namespace, t.name, t.version, ` + p.body +
		` FROM (SELECT namespace, name, row_number() OVER (ORDER BY ` + p.order + `) AS rn FROM ` + table + p.where() +
		` ORDER BY ` + p.order + ` LIMIT ` + limit + ` OFFSET ` + off + `) k` +
		` JOIN ` + table + ` t ON t.namespace = k.namespace AND t.name = k.name ORDER BY k.rn`
	remaining := q.Limit
	for {
		page := int64(rowsPage)
		if q.Limit > 0 {
			page = min(page, remaining)
		}
		n, err := read(query, append(append([]any{}, p.args.args...), page, offset))
		if err != nil {
			return RowsMeta{}, err
		}
		offset += n
		remaining -= n
		if n < page {
			return meta, nil // the end
		}
		if q.Limit > 0 && remaining <= 0 {
			more, err := morePast(ctx, tx, table, p, offset)
			if err != nil {
				return RowsMeta{}, fmt.Errorf("library: list %s: %w", sch.GVK.Kind, err)
			}
			if more {
				meta.Continue = "o" + strconv.FormatInt(offset, 10)
			}
			return meta, nil
		}
	}
}

// morePast says whether the plan picks a row past the first n.
func morePast(ctx context.Context, tx *sql.Tx, table string, p *rowsPlan, n int64) (bool, error) {
	args := append([]any{}, p.args.args...)
	args = append(args, n)
	var more bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+p.where()+` ORDER BY `+p.order+
		` OFFSET $`+strconv.Itoa(len(args))+` LIMIT 1)`, args...).Scan(&more)
	return more, err
}

// CountRows is how many rows of sch's kind q picks, its order, limit and
// mask aside. A requirement on a registered index is counted from the
// index table, which follows the rows by the feed.
func (c *ReadClient) CountRows(ctx context.Context, sch *Schema, q RowQuery) (int64, error) {
	p, err := c.planRows(ctx, sch, RowQuery{Namespace: q.Namespace, Labels: q.Labels, Fields: q.Fields, Search: q.Search, SearchPaths: q.SearchPaths, Where: q.Where})
	if err != nil {
		return 0, err
	}
	var n int64
	if err := c.store.db.QueryRowContext(ctx, `SELECT count(*) FROM library.`+sch.Table+p.where(), p.args.args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("library: count %s: %w", sch.GVK.Kind, err)
	}
	return n, nil
}

// MaskJSON cuts an object's JSON to the paths of mask, with what identifies
// it (its apiVersion, kind, name, namespace and uid): what the database's
// cut answers, for an object that did not come from it.
func MaskJSON(doc []byte, mask []string) ([]byte, error) {
	var in map[string]any
	if err := json.Unmarshal(doc, &in); err != nil {
		return nil, fmt.Errorf("library: cut an object: %w", err)
	}
	out := map[string]any{}
	for _, path := range append([]string{"apiVersion", "kind", "metadata.name", "metadata.namespace", "metadata.uid"}, mask...) {
		segs := strings.Split(path, ".")
		for _, seg := range segs {
			if !plainSegment.MatchString(seg) {
				return nil, apierrors.NewBadRequest(fmt.Sprintf("library: %q is not a path of plain segments", path))
			}
		}
		var v any = in
		for _, seg := range segs {
			m, ok := v.(map[string]any)
			if !ok {
				v = nil
				break
			}
			v = m[seg]
		}
		if v == nil {
			continue
		}
		at := out
		for _, seg := range segs[:len(segs)-1] {
			next, ok := at[seg].(map[string]any)
			if !ok {
				next = map[string]any{}
				at[seg] = next
			}
			at = next
		}
		at[segs[len(segs)-1]] = v
	}
	return json.Marshal(out)
}

// RowLabels is the labels of a row's object, read from its metadata alone.
func RowLabels(body []byte) (map[string]string, error) {
	var m metav1.PartialObjectMetadata
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("library: read an object's labels: %w", err)
	}
	return m.Labels, nil
}
