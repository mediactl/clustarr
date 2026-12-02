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
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mediactl/clustarr/pkg/library/ownership"
)

// The codec (the native-columns design, §2.2): an object as its layout's
// rows, and back, exactly -- presence, empty against absent, list order and
// every value -- but for a date-time, which comes back in the form
// metav1.Time marshals (RFC 3339, UTC, to the second; to the nanosecond
// when it has a fraction), and an int-or-string number, which comes back
// as its decimal string. Encode counts both rewrites.

// Row is one row: its columns' values by name. A value is nil (NULL), a
// string, an int64, a bool, a time.Time, or a []string, []int64, []bool
// or []time.Time.
type Row map[string]any

// Rows are one object's rows, by table name; a child table's rows are in
// key order.
type Rows map[string][]Row

// Canonical counts the values Encode rewrote into their canonical form.
type Canonical int

// Encode is u's rows, with h as its shared columns' holders. u must carry
// its uid.
func (l *Layout) Encode(u *unstructured.Unstructured, h ownership.Holders) (Rows, Canonical, error) {
	uid := string(u.GetUID())
	if uid == "" {
		return nil, 0, fmt.Errorf("library: encode %s %s/%s: no uid", l.Kind, u.GetNamespace(), u.GetName())
	}
	e := &encoder{rows: Rows{}, holders: h}
	row := Row{}
	for _, c := range l.Parent.Columns {
		v, err := e.column(c, u.Object, true)
		if err != nil {
			return nil, 0, fmt.Errorf("library: encode %s %s/%s: %w", l.Kind, u.GetNamespace(), u.GetName(), err)
		}
		row[c.Name] = v
	}
	row["uid"] = uid
	e.rows[l.Parent.Name] = []Row{row}
	if err := e.children(l.Parent, u.Object, Row{"uid": uid}); err != nil {
		return nil, 0, fmt.Errorf("library: encode %s %s/%s: %w", l.Kind, u.GetNamespace(), u.GetName(), err)
	}
	return e.rows, e.canonical, nil
}

type encoder struct {
	rows      Rows
	holders   ownership.Holders
	canonical Canonical
}

// column is c's value in item (the object's root for the parent).
func (e *encoder) column(c Column, item map[string]any, parent bool) (any, error) {
	switch c.Role {
	case RoleKey:
		return nil, nil // set by the caller
	case RoleMeta:
		return e.meta(c, item)
	case RoleHolders:
		var out []string
		for _, sh := range e.holders[c.Path] {
			out = append(out, shareText(sh))
		}
		sort.Strings(out)
		if out == nil {
			return nil, nil
		}
		return out, nil
	}
	v, ok := nested(item, c.Path)
	switch c.Role {
	case RolePresence:
		// true where the object is, NULL where it is not (decode reads
		// the two alike): a write leaves an absent object's columns out,
		// so a role names only the columns of what it writes.
		if _, isMap := v.(map[string]any); ok && isMap {
			return true, nil
		}
		return nil, nil
	case RoleLength:
		if !ok || v == nil {
			return nil, nil
		}
		switch t := v.(type) {
		case []any:
			return int64(len(t)), nil
		case map[string]any:
			return int64(len(t)), nil
		}
		return nil, fmt.Errorf("%s is not a list or a map", c.Path)
	}
	if !ok || v == nil {
		return nil, nil
	}
	return e.value(c, v)
}

func (e *encoder) meta(c Column, obj map[string]any) (any, error) {
	md, _ := obj["metadata"].(map[string]any)
	field := strings.TrimPrefix(c.Path, "metadata.")
	v, ok := md[field]
	if !ok || v == nil || c.Path == "" {
		return nil, nil
	}
	if field == "resourceVersion" {
		s, _ := v.(string)
		if s == "" {
			return nil, nil
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("resourceVersion %q is no number", s)
		}
		return n, nil
	}
	return e.value(c, v)
}

// value is a JSON value as c's column holds it.
func (e *encoder) value(c Column, v any) (any, error) {
	if c.Array {
		list, ok := v.([]any)
		if !ok {
			if ss, ok := v.([]string); ok {
				list = make([]any, len(ss))
				for i, s := range ss {
					list[i] = s
				}
			} else {
				return nil, fmt.Errorf("%s is not a list", c.Path)
			}
		}
		one := c
		one.Array = false
		switch c.Type {
		case TypeInteger, TypeBigint:
			out := make([]int64, len(list))
			for i, x := range list {
				n, err := e.value(one, x)
				if err != nil {
					return nil, err
				}
				out[i] = n.(int64)
			}
			return out, nil
		case TypeBoolean:
			out := make([]bool, len(list))
			for i, x := range list {
				b, ok := x.(bool)
				if !ok {
					return nil, fmt.Errorf("%s[%d] is not a boolean", c.Path, i)
				}
				out[i] = b
			}
			return out, nil
		case TypeTimestamptz:
			out := make([]time.Time, len(list))
			for i, x := range list {
				ts, err := e.value(one, x)
				if err != nil {
					return nil, err
				}
				out[i] = ts.(time.Time)
			}
			return out, nil
		}
		out := make([]string, len(list))
		for i, x := range list {
			s, err := e.value(one, x)
			if err != nil {
				return nil, err
			}
			out[i] = s.(string)
		}
		return out, nil
	}
	switch c.Type {
	case TypeText, TypeUUID:
		switch t := v.(type) {
		case string:
			return t, nil
		case int64, float64, json.Number:
			e.canonical++ // an int-or-string number comes back as its string
			return fmt.Sprint(toInt(t)), nil
		}
		return nil, fmt.Errorf("%s is not a string", c.Path)
	case TypeInteger, TypeBigint:
		switch v.(type) {
		case int64, int, int32, float64, json.Number:
			return toInt(v), nil
		}
		return nil, fmt.Errorf("%s is not an integer", c.Path)
	case TypeBoolean:
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("%s is not a boolean", c.Path)
		}
		return b, nil
	case TypeTimestamptz:
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%s is not a date-time", c.Path)
		}
		ts, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.Path, err)
		}
		ts = ts.UTC().Truncate(time.Microsecond)
		if timeText(ts) != s {
			e.canonical++
		}
		return ts, nil
	}
	return nil, fmt.Errorf("%s: no value of type %s", c.Path, c.Type)
}

func toInt(v any) int64 {
	switch t := v.(type) {
	case int64:
		return t
	case int:
		return int64(t)
	case int32:
		return int64(t)
	case float64:
		return int64(t)
	case json.Number:
		n, _ := t.Int64()
		return n
	}
	return 0
}

// children are t's child tables' rows for item, whose keys are keys.
func (e *encoder) children(t *Table, item map[string]any, keys Row) error {
	for _, ct := range t.Children {
		v, ok := nested(item, relPath(t, ct))
		if !ok || v == nil {
			continue
		}
		last := ct.Keys[len(ct.Keys)-1]
		each := func(k any, x any) error {
			row := Row{}
			for kk, kv := range keys {
				row[kk] = kv
			}
			row[last] = k
			childKeys := Row{}
			for _, kk := range ct.Keys {
				childKeys[kk] = row[kk]
			}
			if ct.Scalar {
				valueCol := *ct.Column("value")
				val, err := e.value(valueCol, x)
				if err != nil {
					return err
				}
				row["value"] = val
				e.rows[ct.Name] = append(e.rows[ct.Name], row)
				return nil
			}
			m, ok := x.(map[string]any)
			if !ok {
				return fmt.Errorf("%s holds a %T, not an object", ct.Path, x)
			}
			for _, c := range ct.Columns {
				if c.Role == RoleKey {
					continue
				}
				val, err := e.column(c, m, false)
				if err != nil {
					return err
				}
				row[c.Name] = val
			}
			e.rows[ct.Name] = append(e.rows[ct.Name], row)
			return e.children(ct, m, childKeys)
		}
		if ct.Map {
			m, ok := v.(map[string]any)
			if !ok {
				return fmt.Errorf("%s is not a map", ct.Path)
			}
			ks := make([]string, 0, len(m))
			for k := range m {
				ks = append(ks, k)
			}
			sort.Strings(ks)
			for _, k := range ks {
				if err := each(k, m[k]); err != nil {
					return err
				}
			}
			continue
		}
		list, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s is not a list", ct.Path)
		}
		for i, x := range list {
			if err := each(int64(i), x); err != nil {
				return err
			}
		}
	}
	return nil
}

// Decode is the object rows hold, and its shared columns' holders.
func (l *Layout) Decode(rows Rows) (*unstructured.Unstructured, ownership.Holders, error) {
	parents := rows[l.Parent.Name]
	if len(parents) != 1 {
		return nil, nil, fmt.Errorf("library: decode %s: %d parent rows", l.Kind, len(parents))
	}
	p := parents[0]
	obj := map[string]any{"apiVersion": l.APIVersion, "kind": l.Kind}
	md := map[string]any{}
	h := ownership.Holders{}
	for _, c := range l.Parent.Columns {
		v := p[c.Name]
		if v == nil {
			continue
		}
		switch c.Role {
		case RoleKey:
			md["uid"] = v
		case RoleMeta:
			if c.Path == "" {
				continue
			}
			field := strings.TrimPrefix(c.Path, "metadata.")
			if field == "resourceVersion" {
				md[field] = strconv.FormatInt(v.(int64), 10)
				continue
			}
			md[field] = jsonValue(v)
		case RoleHolders:
			for _, s := range v.([]string) {
				h[c.Path] = append(h[c.Path], shareOf(s))
			}
		}
	}
	obj["metadata"] = md
	if err := decodeItem(l.Parent, p, obj, rows, Row{"uid": p["uid"]}); err != nil {
		return nil, nil, fmt.Errorf("library: decode %s: %w", l.Kind, err)
	}
	return &unstructured.Unstructured{Object: obj}, h, nil
}

// decodeItem fills item from row (its table t's row) and from t's child
// tables' rows under keys.
func decodeItem(t *Table, row Row, item map[string]any, rows Rows, keys Row) error {
	for _, c := range t.Columns {
		if c.Role != RolePresence {
			continue
		}
		if b, _ := row[c.Name].(bool); b {
			ensure(item, c.Path)
		}
	}
	for _, c := range t.Columns {
		v := row[c.Name]
		if v == nil {
			continue
		}
		switch c.Role {
		case RoleLeaf:
			set(item, c.Path, jsonValue(v))
		case RoleLength:
			if v.(int64) == 0 {
				ct := childAt(t, c.Path)
				if ct != nil && ct.Map {
					set(item, c.Path, map[string]any{})
				} else {
					set(item, c.Path, []any{})
				}
			}
		}
	}
	for _, ct := range t.Children {
		mine := rowsUnder(rows[ct.Name], keys)
		if len(mine) == 0 {
			continue
		}
		last := ct.Keys[len(ct.Keys)-1]
		rel := relPath(t, ct)
		if ct.Map {
			m := map[string]any{}
			for _, r := range mine {
				k := r[last].(string)
				if ct.Scalar {
					m[k] = jsonValue(r["value"])
					continue
				}
				child := map[string]any{}
				if err := decodeItem(ct, r, child, rows, keysOf(ct, r)); err != nil {
					return err
				}
				m[k] = child
			}
			set(item, rel, m)
			continue
		}
		sort.Slice(mine, func(i, j int) bool { return mine[i][last].(int64) < mine[j][last].(int64) })
		list := make([]any, 0, len(mine))
		for _, r := range mine {
			child := map[string]any{}
			if err := decodeItem(ct, r, child, rows, keysOf(ct, r)); err != nil {
				return err
			}
			list = append(list, child)
		}
		set(item, rel, list)
	}
	return nil
}

// rowsUnder are the rows whose leading keys are keys.
func rowsUnder(rows []Row, keys Row) []Row {
	var out []Row
	for _, r := range rows {
		match := true
		for k, v := range keys {
			if fmt.Sprint(r[k]) != fmt.Sprint(v) {
				match = false
				break
			}
		}
		if match {
			out = append(out, r)
		}
	}
	return out
}

func keysOf(t *Table, r Row) Row {
	out := Row{}
	for _, k := range t.Keys {
		out[k] = r[k]
	}
	return out
}

// childAt is t's child table at the item-relative path rel.
func childAt(t *Table, rel string) *Table {
	for _, ct := range t.Children {
		if relPath(t, ct) == rel {
			return ct
		}
	}
	return nil
}

// relPath is ct's path from an item of t (the object's root for the
// parent).
func relPath(t, ct *Table) string {
	if t.Path == "" {
		return ct.Path
	}
	for _, sep := range []string{"[].", "[*]."} {
		if rest, ok := strings.CutPrefix(ct.Path, t.Path+sep); ok {
			return rest
		}
	}
	return ct.Path
}

// jsonValue is a column's value as the object's JSON holds it.
func jsonValue(v any) any {
	switch t := v.(type) {
	case time.Time:
		return timeText(t)
	case []string:
		out := make([]any, len(t))
		for i, s := range t {
			out[i] = s
		}
		return out
	case []int64:
		out := make([]any, len(t))
		for i, n := range t {
			out[i] = n
		}
		return out
	case []bool:
		out := make([]any, len(t))
		for i, b := range t {
			out[i] = b
		}
		return out
	case []time.Time:
		out := make([]any, len(t))
		for i, ts := range t {
			out[i] = timeText(ts)
		}
		return out
	}
	return v
}

// timeText is a time as metav1.Time marshals it: RFC 3339 in UTC, to the
// second, or to its fraction when it has one.
func timeText(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond() == 0 {
		return t.Format(time.RFC3339)
	}
	return t.Format(time.RFC3339Nano)
}

func shareText(sh ownership.Share) string {
	sub := sh.Subresource
	if sub == "" {
		sub = "main"
	}
	return sh.Manager + "/" + sub
}

func shareOf(s string) ownership.Share {
	m, sub, _ := strings.Cut(s, "/")
	if sub == "main" {
		sub = ""
	}
	return ownership.Share{Manager: m, Subresource: sub}
}

// nested is the value at the dotted path in m.
func nested(m map[string]any, path string) (any, bool) {
	cur := any(m)
	for _, seg := range strings.Split(path, ".") {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = mm[seg]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// ensure makes the object at the dotted path, and its parents.
func ensure(m map[string]any, path string) map[string]any {
	cur := m
	for _, seg := range strings.Split(path, ".") {
		next, ok := cur[seg].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[seg] = next
		}
		cur = next
	}
	return cur
}

// set puts v at the dotted path in m, making its parents.
func set(m map[string]any, path string, v any) {
	segs := strings.Split(path, ".")
	parent := m
	if len(segs) > 1 {
		parent = ensure(m, strings.Join(segs[:len(segs)-1], "."))
	}
	parent[segs[len(segs)-1]] = v
}
