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
	"hash/fnv"
	"sort"
	"strings"
	"unicode"

	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"

	"github.com/mediactl/clustarr/pkg/library/ownership"
)

// The native layout (the native-columns design, §2.1): a library kind's
// tables, derived from the structural schema NewSchema loads, so `make
// manifests` stays the one source of a kind's shape. A parent row per
// object keyed by uid; a column per scalar leaf reached through objects;
// a presence column per object, a length column per list or map; an array
// per list of scalars; a child table per list of objects, keyed (uid, ord
// [, ord2...]); a child table per map, keyed (uid, key); labels,
// annotations and owner references in child tables of their own; a
// holders column beside each column the ownership table shares.

// ColumnType is a column's Postgres type.
type ColumnType string

// The column types the layout uses.
const (
	TypeText        ColumnType = "text"
	TypeInteger     ColumnType = "integer"
	TypeBigint      ColumnType = "bigint"
	TypeBoolean     ColumnType = "boolean"
	TypeTimestamptz ColumnType = "timestamptz"
	TypeUUID        ColumnType = "uuid"
)

// ColumnRole is what a column holds.
type ColumnRole uint8

// The column roles.
const (
	// RoleLeaf is a scalar leaf's value, or a list of scalars (Array).
	RoleLeaf ColumnRole = iota
	// RolePresence is whether the object at Path is there.
	RolePresence
	// RoleLength is how many items or entries the list or map at Path
	// holds: NULL is absent, 0 empty.
	RoleLength
	// RoleHolders are the shares holding the shared column at Path.
	RoleHolders
	// RoleKey is a key column: uid, ord, ord2..., or a map's key.
	RoleKey
	// RoleMeta is an object's metadata.
	RoleMeta
)

// Column is one column of a table.
type Column struct {
	Name string
	// Path is the column's JSON path from the table's item: from the
	// object's root for the parent ("spec.mediaRef.kind"), from a list
	// item or a map value for a child ("codec"). A metadata column's is
	// its metadata path ("metadata.uid").
	Path  string
	Type  ColumnType
	Array bool
	// Default is the schema's default as a SQL literal ("" is none), and
	// DefaultValue the same as the object holds it: a read fills a NULL
	// with it where the field's objects are there -- a row written before
	// the column was added (N8) -- and no column carries a DEFAULT.
	Default      string
	DefaultValue any
	Role         ColumnRole
}

// SQLType is the column's type as DDL spells it.
func (c Column) SQLType() string {
	if c.Array {
		return string(c.Type) + "[]"
	}
	return string(c.Type)
}

// Table is one table of a layout.
type Table struct {
	// Name is unqualified: mediafile, mediafile__status_media_info_audio.
	Name string
	// Path is the JSON path of the list or map the table holds, from the
	// object's root; "" for the parent.
	Path string
	// Keys are its key columns, in order.
	Keys []string
	// Map is a map's table (its last key is "key").
	Map bool
	// Scalar is a map of scalars: its value is the column "value".
	Scalar   bool
	Columns  []Column
	Children []*Table
}

// Column is the table's column named name, nil when it has none.
func (t *Table) Column(name string) *Column {
	for i := range t.Columns {
		if t.Columns[i].Name == name {
			return &t.Columns[i]
		}
	}
	return nil
}

// Layout is a library kind's tables.
type Layout struct {
	Kind       string
	APIVersion string
	Parent     *Table
	// selectable are the columns of the kind's selectable fields, by path.
	selectable map[string]string
}

// Tables are the layout's tables, the parent first, each before its
// children.
func (l *Layout) Tables() []*Table {
	var out []*Table
	var walk func(*Table)
	walk = func(t *Table) {
		out = append(out, t)
		for _, c := range t.Children {
			walk(c)
		}
	}
	walk(l.Parent)
	return out
}

// SelectableColumn is the column of a selectable field's path.
func (l *Layout) SelectableColumn(path string) (string, bool) {
	c, ok := l.selectable[path]
	return c, ok
}

// Layout is the kind's native layout.
func (s *Schema) Layout() (*Layout, error) {
	b := &layoutBuilder{kind: s.GVK.Kind, table: s.Table, shared: map[string]bool{}}
	for _, r := range ownershipTable.Rules(s.GVK.Kind) {
		if r.Class == ownership.Shared {
			b.shared[r.Path] = true
		}
	}
	parent := &Table{Name: s.Table, Keys: []string{"uid"}}
	parent.Columns = metadataColumns()
	for _, top := range []string{"spec", "status"} {
		st, ok := s.structural.Properties[top]
		if !ok {
			continue
		}
		if err := b.walk(parent, &st, top, top, top, []string{"uid"}); err != nil {
			return nil, err
		}
	}
	parent.Children = append(parent.Children, metadataTables(s.Table)...)
	l := &Layout{Kind: s.GVK.Kind, APIVersion: s.GVK.GroupVersion().String(), Parent: parent, selectable: map[string]string{}}
	for _, t := range l.Tables() {
		dedupe(t)
	}
	for _, path := range s.SelectableFields {
		for _, c := range parent.Columns {
			if c.Path == path && c.Role == RoleLeaf {
				l.selectable[path] = c.Name
			}
		}
	}
	return l, nil
}

type layoutBuilder struct {
	kind, table string
	shared      map[string]bool
}

// walk lays out s, at path (from the object's root) and rel (from the
// table's item), into t; name is the column name rel takes.
func (b *layoutBuilder) walk(t *Table, s *structuralschema.Structural, path, rel, name string, keys []string) error {
	switch {
	case s.XEmbeddedResource:
		return fmt.Errorf("library: %s %s is an embedded resource, which has no columns", b.kind, path)
	case s.XPreserveUnknownFields:
		return fmt.Errorf("library: %s %s keeps unknown fields, which have no columns", b.kind, path)
	case s.Type == "number":
		return fmt.Errorf("library: %s %s is a number, which has no column (the API has no floats)", b.kind, path)
	case s.Nullable && s.Default.Object != nil:
		// A read fills a defaulted column's NULL with its default (a row
		// older than the column): a null the field takes would be read
		// as the default.
		return fmt.Errorf("library: %s %s is nullable and defaulted, which a column cannot tell apart", b.kind, path)
	case s.XIntOrString:
		t.Columns = append(t.Columns, b.leaf(s, path, rel, name, TypeText))
		return nil
	case s.Type == "object" && s.AdditionalProperties != nil && s.AdditionalProperties.Structural != nil:
		v := s.AdditionalProperties.Structural
		if v.Type == "array" || (v.Type == "object" && v.AdditionalProperties != nil) {
			return fmt.Errorf("library: %s %s is a map of lists or of maps, which has no columns", b.kind, path)
		}
		t.Columns = append(t.Columns, Column{Name: colName(name), Path: rel, Type: TypeInteger, Role: RoleLength})
		child := &Table{Name: tableName(b.table, path), Path: path, Keys: append(append([]string{}, keys...), "key"), Map: true}
		child.Columns = keyColumns(child.Keys)
		if v.Type == "object" {
			if err := b.properties(child, v, path+"[*]", "", child.Keys); err != nil {
				return err
			}
		} else {
			child.Scalar = true
			typ, err := b.scalarType(v, path+"[*]")
			if err != nil {
				return err
			}
			child.Columns = append(child.Columns, Column{Name: "value", Path: "", Type: typ, Role: RoleLeaf})
		}
		t.Children = append(t.Children, child)
		return nil
	case s.Type == "object":
		if rel != "" {
			t.Columns = append(t.Columns, Column{Name: colName(name), Path: rel, Type: TypeBoolean, Role: RolePresence})
		}
		return b.properties(t, s, path, rel, keys)
	case s.Type == "array":
		if s.Items == nil {
			return fmt.Errorf("library: %s %s is a list with no item schema", b.kind, path)
		}
		it := s.Items
		if it.Type == "object" || it.Type == "array" {
			if it.Type == "array" {
				return fmt.Errorf("library: %s %s is a list of lists, which has no columns", b.kind, path)
			}
			t.Columns = append(t.Columns, Column{Name: colName(name), Path: rel, Type: TypeInteger, Role: RoleLength})
			ord := "ord"
			if n := ords(keys); n > 0 {
				ord = fmt.Sprintf("ord%d", n+1)
			}
			child := &Table{Name: tableName(b.table, path), Path: path, Keys: append(append([]string{}, keys...), ord)}
			child.Columns = keyColumns(child.Keys)
			if err := b.properties(child, it, path+"[]", "", child.Keys); err != nil {
				return err
			}
			t.Children = append(t.Children, child)
			return nil
		}
		typ, err := b.scalarType(it, path+"[]")
		if err != nil {
			return err
		}
		c := Column{Name: colName(name), Path: rel, Type: typ, Array: true, Role: RoleLeaf}
		if s.Default.Object != nil {
			if l, ok := s.Default.Object.([]any); ok && len(l) == 0 {
				c.Default = "'{}'"
				c.DefaultValue = []any{}
			}
		}
		t.Columns = append(t.Columns, c)
		return nil
	}
	typ, err := b.scalarType(s, path)
	if err != nil {
		return err
	}
	t.Columns = append(t.Columns, b.leaf(s, path, rel, name, typ))
	if b.shared[path] {
		t.Columns = append(t.Columns, Column{Name: colName(name + "__holders"), Path: rel, Type: TypeText, Array: true, Role: RoleHolders})
	}
	return nil
}

// properties lays out an object's properties, in name order.
func (b *layoutBuilder) properties(t *Table, s *structuralschema.Structural, path, rel string, keys []string) error {
	names := make([]string, 0, len(s.Properties))
	for n := range s.Properties {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		p := s.Properties[n]
		childRel := n
		if rel != "" {
			childRel = rel + "." + n
		}
		if err := b.walk(t, &p, path+"."+n, childRel, snakePath(childRel), keys); err != nil {
			return err
		}
	}
	return nil
}

// dedupe gives distinct names to columns whose snake-case names meet: an
// item's field named as a key column takes "item_" (a download entry's
// uid beside the table's), and two paths that snake to one name
// (status.graft.tag, status.graftTag) each take an FNV-1a suffix of their
// own path, so neither depends on the other's being there.
func dedupe(t *Table) {
	keys := map[string]bool{}
	for _, k := range t.Keys {
		keys[k] = true
	}
	for i := range t.Columns {
		if c := &t.Columns[i]; c.Role != RoleKey && keys[c.Name] {
			c.Name = colName("item_" + c.Name)
		}
	}
	paths := map[string]map[string]bool{}
	for _, c := range t.Columns {
		if paths[c.Name] == nil {
			paths[c.Name] = map[string]bool{}
		}
		paths[c.Name][c.Path+"/"+fmt.Sprint(c.Role)] = true
	}
	for i := range t.Columns {
		c := &t.Columns[i]
		if len(paths[c.Name]) > 1 {
			h := fnv.New32a()
			_, _ = h.Write([]byte(c.Path))
			c.Name = colName(fmt.Sprintf("%s_%08x", c.Name, h.Sum32()))
		}
	}
}

func (b *layoutBuilder) leaf(s *structuralschema.Structural, path, rel, name string, typ ColumnType) Column {
	c := Column{Name: colName(name), Path: rel, Type: typ, Role: RoleLeaf, Default: sqlDefault(s.Default.Object, typ)}
	if c.Default != "" {
		c.DefaultValue = s.Default.Object
	}
	return c
}

// scalarType maps a scalar's schema to its column type.
func (b *layoutBuilder) scalarType(s *structuralschema.Structural, path string) (ColumnType, error) {
	format := ""
	if s.ValueValidation != nil {
		format = s.ValueValidation.Format
	}
	switch {
	case s.XIntOrString:
		return TypeText, nil
	case s.Type == "string" && format == "date-time":
		return TypeTimestamptz, nil
	case s.Type == "string":
		return TypeText, nil
	case s.Type == "integer" && format == "int32":
		return TypeInteger, nil
	case s.Type == "integer":
		return TypeBigint, nil
	case s.Type == "boolean":
		return TypeBoolean, nil
	case s.Type == "number":
		return "", fmt.Errorf("library: %s %s is a number, which has no column (the API has no floats)", b.kind, path)
	}
	return "", fmt.Errorf("library: %s %s is a %q, which has no column", b.kind, path, s.Type)
}

// sqlDefault is a scalar schema default as a SQL literal.
func sqlDefault(v any, typ ColumnType) string {
	switch d := v.(type) {
	case nil:
		return ""
	case string:
		return "'" + strings.ReplaceAll(d, "'", "''") + "'"
	case bool:
		if d {
			return "true"
		}
		return "false"
	case int64:
		return fmt.Sprint(d)
	case float64:
		return fmt.Sprint(int64(d))
	case json.Number:
		return d.String()
	}
	return ""
}

func metadataColumns() []Column {
	return []Column{
		{Name: "uid", Path: "metadata.uid", Type: TypeUUID, Role: RoleKey},
		{Name: "namespace", Path: "metadata.namespace", Type: TypeText, Role: RoleMeta},
		{Name: "name", Path: "metadata.name", Type: TypeText, Role: RoleMeta},
		{Name: "generate_name", Path: "metadata.generateName", Type: TypeText, Role: RoleMeta},
		{Name: "version", Path: "metadata.resourceVersion", Type: TypeBigint, Role: RoleMeta},
		{Name: "generation", Path: "metadata.generation", Type: TypeBigint, Role: RoleMeta},
		{Name: "creation_timestamp", Path: "metadata.creationTimestamp", Type: TypeTimestamptz, Role: RoleMeta},
		{Name: "deletion_timestamp", Path: "metadata.deletionTimestamp", Type: TypeTimestamptz, Role: RoleMeta},
		{Name: "deletion_grace_period_seconds", Path: "metadata.deletionGracePeriodSeconds", Type: TypeBigint, Role: RoleMeta},
		{Name: "finalizers", Path: "metadata.finalizers", Type: TypeText, Array: true, Role: RoleMeta},
		{Name: "deleted_seq", Path: "", Type: TypeBigint, Role: RoleMeta},
	}
}

func metadataTables(table string) []*Table {
	kv := func(suffix, path string) *Table {
		t := &Table{Name: table + "__" + suffix, Path: path, Keys: []string{"uid", "key"}, Map: true, Scalar: true}
		t.Columns = append(keyColumns(t.Keys), Column{Name: "value", Type: TypeText, Role: RoleLeaf})
		return t
	}
	refs := &Table{Name: table + "__owner_references", Path: "metadata.ownerReferences", Keys: []string{"uid", "ord"}}
	refs.Columns = append(keyColumns(refs.Keys),
		Column{Name: "api_version", Path: "apiVersion", Type: TypeText, Role: RoleLeaf},
		Column{Name: "kind", Path: "kind", Type: TypeText, Role: RoleLeaf},
		Column{Name: "name", Path: "name", Type: TypeText, Role: RoleLeaf},
		Column{Name: "owner_uid", Path: "uid", Type: TypeUUID, Role: RoleLeaf},
		Column{Name: "controller", Path: "controller", Type: TypeBoolean, Role: RoleLeaf},
		Column{Name: "block_owner_deletion", Path: "blockOwnerDeletion", Type: TypeBoolean, Role: RoleLeaf},
	)
	return []*Table{kv("labels", "metadata.labels"), kv("annotations", "metadata.annotations"), refs}
}

func keyColumns(keys []string) []Column {
	out := make([]Column, len(keys))
	for i, k := range keys {
		typ := TypeInteger
		switch k {
		case "uid":
			typ = TypeUUID
		case "key":
			typ = TypeText
		}
		out[i] = Column{Name: k, Type: typ, Role: RoleKey}
	}
	return out
}

func ords(keys []string) int {
	n := 0
	for _, k := range keys {
		if strings.HasPrefix(k, "ord") {
			n++
		}
	}
	return n
}

// snakePath is a dotted path in snake case, its segments joined by "_".
func snakePath(path string) string {
	segs := strings.Split(strings.NewReplacer("[]", "", "[*]", "").Replace(path), ".")
	for i, s := range segs {
		segs[i] = snake(s)
	}
	return strings.Join(segs, "_")
}

// snake is a camel-case name in snake case: an underscore before each
// upper-case letter that follows a lower-case letter or a digit, so an
// initialism stays a word (externalIDs: external_ids, tvdbID: tvdb_id).
func snake(s string) string {
	var b strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		if unicode.IsUpper(r) && i > 0 && (unicode.IsLower(rs[i-1]) || unicode.IsDigit(rs[i-1])) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// colName fits a name in Postgres's 63 bytes: a longer one is cut and
// given an FNV-1a suffix of the whole, as the selectable indexes are.
func colName(name string) string {
	if len(name) <= 63 {
		return name
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return fmt.Sprintf("%s_%08x", name[:54], h.Sum32())
}

func tableName(table, path string) string {
	return colName(table + "__" + snakePath(path))
}

// Quote is a column's name as SQL names it: always quoted, since a field
// may be named for a reserved word (a series link's primary, an audio
// stream's default). The names are lower case, so quoting changes nothing
// else.
func Quote(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

func quoteAll(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = Quote(n)
	}
	return strings.Join(q, ", ")
}

// DDL is the statements that make the layout's tables and indexes, in
// order, each CREATE ... IF NOT EXISTS.
func (l *Layout) DDL() []string {
	var out []string
	for _, t := range l.Tables() {
		out = append(out, l.TableDDL(t))
	}
	return append(out, l.IndexDDL()...)
}

// TableDDL is the statement that makes t.
func (l *Layout) TableDDL(t *Table) string {
	var cols []string
	for _, c := range t.Columns {
		def := "  " + Quote(c.Name) + " " + c.SQLType()
		if c.Role == RoleKey || (c.Role == RoleMeta && (c.Name == "namespace" || c.Name == "name" || c.Name == "version")) {
			def += " NOT NULL"
		}
		// No DEFAULT: a column's default is for rows written before
		// it was added (the evolution's add, N8), never for an object
		// that left the field out -- and with none, an insert leaves
		// a NULL column out, so a role inserts only the columns it is
		// granted.
		cols = append(cols, def)
	}
	cols = append(cols, "  PRIMARY KEY ("+quoteAll(t.Keys)+")")
	if t != l.Parent {
		cols = append(cols, "  FOREIGN KEY (uid) REFERENCES library."+l.Parent.Name+" (uid) ON DELETE CASCADE")
	}
	return "CREATE TABLE IF NOT EXISTS library." + t.Name + " (\n" + strings.Join(cols, ",\n") + "\n)"
}

// IndexDDL is the statements that make the layout's indexes.
func (l *Layout) IndexDDL() []string {
	parent := l.Parent.Name
	out := []string{
		"CREATE UNIQUE INDEX IF NOT EXISTS " + colName(parent+"_live") + " ON library." + parent + " (namespace, name) WHERE deleted_seq IS NULL",
		"CREATE INDEX IF NOT EXISTS " + colName(parent+"_version") + " ON library." + parent + " (version)",
	}
	paths := make([]string, 0, len(l.selectable))
	for p := range l.selectable {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		c := l.selectable[p]
		out = append(out, "CREATE INDEX IF NOT EXISTS "+colName(parent+"_sel_"+c)+" ON library."+parent+" ("+Quote(c)+") WHERE deleted_seq IS NULL")
	}
	return append(out,
		"CREATE INDEX IF NOT EXISTS "+colName(parent+"__labels_kv")+" ON library."+parent+"__labels (key, value)",
		"CREATE INDEX IF NOT EXISTS "+colName(parent+"__owner_references_owner")+" ON library."+parent+"__owner_references (owner_uid)",
	)
}
