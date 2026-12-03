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

// Package schema turns a settings kind's form, as the data service
// answers it (clustarr.v1 SettingsFormService, ADR-0028), into the field
// tree the Settings forms render from, decodes a posted form back into a
// spec by that tree, computes what an edit changed (Diff), and carries a
// spec to the kind's message and back (ToSpec, FromSpec) (settings CRUD
// design, 2026-09-24). The form is the schema the apiserver enforces, in
// the message's terms, so a new API field reaches the forms without anyone
// hand-writing it; the per-kind overlay in ui/forms only arranges what
// this package finds.
package schema

import (
	"encoding/json"
	"strings"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// Type is a field's kind as a form sees it: the JSON type, plus map for a
// string-keyed object with additionalProperties and quantity for
// Kubernetes' int-or-string resource quantities.
type Type string

const (
	TypeString   Type = "string"
	TypeInteger  Type = "integer"
	TypeNumber   Type = "number"
	TypeBoolean  Type = "boolean"
	TypeObject   Type = "object"
	TypeArray    Type = "array"
	TypeMap      Type = "map"
	TypeQuantity Type = "quantity"
)

// Field is one node of the tree: a scalar, an object with Fields, an array
// with Items, or a map with Values.
type Field struct {
	// Path is the dotted path from spec, "" for spec itself; an array
	// item's children carry "[]" for the index ("usenet.providers[].host").
	// Form input names are the path with the index filled in
	// ("usenet.providers.0.host").
	Path string
	// Name is the last path segment: the name the form gives the setting.
	Name string
	// Field is the message field the setting is, by its name in the
	// proto; empty at the root and for an array's item or a map's value.
	Field string
	// Reference marks an object that names another by its name alone
	// ({"name": ...}), which the message field holds as that name.
	Reference   bool
	Type        Type
	Description string
	// Required is whether the parent object's required list names it.
	Required bool
	// Enum is an enumerated setting's words; EnumValues the message's
	// value for each.
	Enum       []string
	EnumValues map[string]string
	// Default is the schema default decoded as JSON does (numbers are
	// float64), nil when none.
	Default          any
	Minimum, Maximum *float64
	Pattern          string
	Format           string
	// Fields are an object's children, sorted by name.
	Fields []*Field
	// Items is an array's element.
	Items *Field
	// Values is a map's value.
	Values *Field
}

// FromForm builds the tree of a settings kind's form.
func FromForm(form *pb.SettingField) *Field {
	return fromForm("", form)
}

func fromForm(path string, s *pb.SettingField) *Field {
	f := &Field{
		Path: path, Name: s.GetName(), Field: s.GetField(), Type: Type(s.GetType()), Description: s.GetDescription(),
		Required: s.GetRequired(), Pattern: s.GetPattern(), Format: s.GetFormat(), Minimum: s.Minimum, Maximum: s.Maximum,
		Reference: s.GetReference(),
	}
	if f.Type == "" {
		f.Type = TypeString
	}
	if d := s.GetDefaultJson(); d != "" {
		_ = json.Unmarshal([]byte(d), &f.Default)
	}
	for _, e := range s.GetEnum() {
		if f.EnumValues == nil {
			f.EnumValues = map[string]string{}
		}
		f.Enum = append(f.Enum, e.GetWord())
		f.EnumValues[e.GetWord()] = e.GetValue()
	}
	switch f.Type {
	case TypeObject:
		for _, c := range s.GetFields() {
			f.Fields = append(f.Fields, fromForm(join(path, c.GetName()), c))
		}
	case TypeArray:
		if s.GetItems() != nil {
			f.Items = fromForm(path+"[]", s.GetItems())
		} else {
			f.Items = &Field{Path: path + "[]", Type: TypeString}
		}
	case TypeMap:
		if s.GetValues() != nil {
			f.Values = fromForm(path+"{}", s.GetValues())
		} else {
			f.Values = &Field{Path: path + "{}", Type: TypeString}
		}
	}
	return f
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// Lookup finds the field at a dotted path below f: object children by
// name, an array's item's children through "[]" or a bare index
// ("usenet.providers[].host" and "usenet.providers.0.host" both reach the
// same field). nil when there is none.
func (f *Field) Lookup(path string) *Field {
	if path == "" {
		return f
	}
	cur := f
	for _, seg := range strings.Split(path, ".") {
		next := cur.child(seg)
		if next == nil {
			return nil
		}
		cur = next
	}
	return cur
}

// child resolves one path segment: "name", "name[]" or, on an array, an
// index.
func (f *Field) child(seg string) *Field {
	if f.Type == TypeArray {
		if isIndex(seg) || seg == "[]" {
			return f.Items
		}
		return nil
	}
	if f.Type != TypeObject {
		return nil
	}
	name := strings.TrimSuffix(seg, "[]")
	for _, c := range f.Fields {
		if c.Name == name {
			if name != seg {
				// "providers[]" reaches the item itself.
				if c.Type != TypeArray {
					return nil
				}
				return c.Items
			}
			return c
		}
	}
	return nil
}

func isIndex(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
