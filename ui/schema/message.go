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

package schema

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// A spec is the settings as a form holds them: each setting under the
// name the form gives it, an enumerated one as its word, a time as
// RFC 3339 and a duration as Go writes one ("1h30m0s"). These carry a spec
// to the kind's message and back by the form's tree, each setting to the
// message field it names.

const (
	timestampName = "google.protobuf.Timestamp"
	durationName  = "google.protobuf.Duration"
)

// ToSpec is the spec of m by the tree under root: every setting m holds,
// none it leaves unset.
func ToSpec(root *Field, m protoreflect.Message) map[string]any {
	return objectOf(root, m)
}

func objectOf(f *Field, m protoreflect.Message) map[string]any {
	out := map[string]any{}
	fields := m.Descriptor().Fields()
	for _, c := range f.Fields {
		fd := fields.ByName(protoreflect.Name(c.Field))
		if fd == nil || !m.Has(fd) {
			continue
		}
		v := m.Get(fd)
		switch {
		case fd.IsList():
			l := v.List()
			items := make([]any, 0, l.Len())
			for i := range l.Len() {
				if x, ok := valueOf(c.Items, fd, l.Get(i)); ok {
					items = append(items, x)
				}
			}
			out[c.Name] = items
		case fd.IsMap():
			values := map[string]any{}
			v.Map().Range(func(k protoreflect.MapKey, x protoreflect.Value) bool {
				if y, ok := valueOf(c.Values, fd.MapValue(), x); ok {
					values[k.String()] = y
				}
				return true
			})
			out[c.Name] = values
		case c.Reference:
			out[c.Name] = map[string]any{"name": v.String()}
		default:
			if x, ok := valueOf(c, fd, v); ok {
				out[c.Name] = x
			}
		}
	}
	return out
}

// valueOf is one value of fd as the spec holds it.
func valueOf(f *Field, fd protoreflect.FieldDescriptor, v protoreflect.Value) (any, bool) {
	switch fd.Kind() {
	case protoreflect.EnumKind:
		ev := fd.Enum().Values().ByNumber(v.Enum())
		if ev == nil {
			return nil, false
		}
		for word, name := range f.EnumValues {
			if name == string(ev.Name()) {
				return word, true
			}
		}
		return nil, false
	case protoreflect.MessageKind, protoreflect.GroupKind:
		switch fd.Message().FullName() {
		case timestampName:
			ts, _ := v.Message().Interface().(*timestamppb.Timestamp)
			return ts.AsTime().UTC().Format(time.RFC3339), true
		case durationName:
			d, _ := v.Message().Interface().(*durationpb.Duration)
			return d.AsDuration().String(), true
		}
		if f == nil || f.Type != TypeObject {
			return nil, false
		}
		return objectOf(f, v.Message()), true
	case protoreflect.StringKind:
		return v.String(), true
	case protoreflect.BoolKind:
		return v.Bool(), true
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return v.Int(), true
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return int64(min(v.Uint(), math.MaxInt64)), true //nolint:gosec // bounded above
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return v.Float(), true
	}
	return nil, false
}

// FromSpec sets in m every setting spec holds, by the tree under root. A
// value the setting cannot take -- a word none of its enum's, a duration
// or a time that does not parse, a number past its field -- is an error
// naming the setting.
func FromSpec(root *Field, spec map[string]any, m protoreflect.Message) error {
	return setObject(root, spec, m)
}

func setObject(f *Field, spec map[string]any, m protoreflect.Message) error {
	fields := m.Descriptor().Fields()
	for _, c := range f.Fields {
		raw, ok := spec[c.Name]
		if !ok || raw == nil {
			continue
		}
		fd := fields.ByName(protoreflect.Name(c.Field))
		if fd == nil {
			continue
		}
		switch {
		case fd.IsList():
			items, ok := raw.([]any)
			if !ok {
				return fmt.Errorf("%s: a list, not %T", c.Path, raw)
			}
			list := m.Mutable(fd).List()
			for _, item := range items {
				v, err := elemOf(c.Items, fd, item, list.NewElement)
				if err != nil {
					return err
				}
				list.Append(v)
			}
		case fd.IsMap():
			entries, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("%s: a map, not %T", c.Path, raw)
			}
			mp := m.Mutable(fd).Map()
			for k, x := range entries {
				v, err := elemOf(c.Values, fd.MapValue(), x, mp.NewValue)
				if err != nil {
					return err
				}
				mp.Set(protoreflect.ValueOfString(k).MapKey(), v)
			}
		case c.Reference:
			ref, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("%s: an object, not %T", c.Path, raw)
			}
			if name, _ := ref["name"].(string); name != "" {
				m.Set(fd, protoreflect.ValueOfString(name))
			}
		default:
			v, err := elemOf(c, fd, raw, func() protoreflect.Value { return m.NewField(fd) })
			if err != nil {
				return err
			}
			m.Set(fd, v)
		}
	}
	return nil
}

// elemOf is the value of fd raw is, a new message made by fresh.
func elemOf(f *Field, fd protoreflect.FieldDescriptor, raw any, fresh func() protoreflect.Value) (protoreflect.Value, error) {
	path := ""
	if f != nil {
		path = f.Path
	}
	switch fd.Kind() {
	case protoreflect.EnumKind:
		word := fmt.Sprint(raw)
		name := word
		if f != nil {
			if v, ok := f.EnumValues[word]; ok {
				name = v
			}
		}
		ev := fd.Enum().Values().ByName(protoreflect.Name(name))
		if ev == nil {
			return protoreflect.Value{}, fmt.Errorf("%s: %q is not one of its values", path, word)
		}
		return protoreflect.ValueOfEnum(ev.Number()), nil
	case protoreflect.MessageKind, protoreflect.GroupKind:
		switch fd.Message().FullName() {
		case timestampName:
			t, err := time.Parse(time.RFC3339, fmt.Sprint(raw))
			if err != nil {
				return protoreflect.Value{}, fmt.Errorf("%s: %q is not a time", path, raw)
			}
			return protoreflect.ValueOfMessage(timestamppb.New(t).ProtoReflect()), nil
		case durationName:
			d, err := time.ParseDuration(fmt.Sprint(raw))
			if err != nil {
				return protoreflect.Value{}, fmt.Errorf("%s: %q is not a duration", path, raw)
			}
			return protoreflect.ValueOfMessage(durationpb.New(d).ProtoReflect()), nil
		}
		obj, ok := raw.(map[string]any)
		if !ok || f == nil {
			return protoreflect.Value{}, fmt.Errorf("%s: an object, not %T", path, raw)
		}
		v := fresh()
		if err := setObject(f, obj, v.Message()); err != nil {
			return protoreflect.Value{}, err
		}
		return v, nil
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(fmt.Sprint(raw)), nil
	case protoreflect.BoolKind:
		b, ok := raw.(bool)
		if !ok {
			return protoreflect.Value{}, fmt.Errorf("%s: a switch, not %v", path, raw)
		}
		return protoreflect.ValueOfBool(b), nil
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		n, err := number(raw)
		if err != nil {
			return protoreflect.Value{}, fmt.Errorf("%s: %w", path, err)
		}
		if fd.Kind() == protoreflect.FloatKind {
			return protoreflect.ValueOfFloat32(float32(n)), nil
		}
		return protoreflect.ValueOfFloat64(n), nil
	}
	n, err := number(raw)
	if err != nil || n != math.Trunc(n) {
		return protoreflect.Value{}, fmt.Errorf("%s: %v is not a whole number", path, raw)
	}
	switch fd.Kind() {
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		if n < math.MinInt32 || n > math.MaxInt32 {
			return protoreflect.Value{}, fmt.Errorf("%s: %v is out of range", path, raw)
		}
		return protoreflect.ValueOfInt32(int32(n)), nil
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		if n < 0 || n > math.MaxUint32 {
			return protoreflect.Value{}, fmt.Errorf("%s: %v is out of range", path, raw)
		}
		return protoreflect.ValueOfUint32(uint32(n)), nil
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		if n < 0 {
			return protoreflect.Value{}, fmt.Errorf("%s: %v is out of range", path, raw)
		}
		return protoreflect.ValueOfUint64(uint64(n)), nil
	}
	return protoreflect.ValueOfInt64(int64(n)), nil
}

// number is raw as a number: a decoded one, or a string of one.
func number(raw any) (float64, error) {
	switch v := raw.(type) {
	case int64:
		return float64(v), nil
	case int:
		return float64(v), nil
	case int32:
		return float64(v), nil
	case float64:
		return v, nil
	case string:
		return strconv.ParseFloat(v, 64)
	}
	return 0, fmt.Errorf("%v is not a number", raw)
}

// Mask is the update mask of an edit's patch (Diff): each setting it
// changes by the message field path that is it, a part of an object by a
// dotted path, a list, a map or a reference whole.
func Mask(root *Field, patch map[string]any) []string {
	var out []string
	var walk func(f *Field, patch map[string]any, prefix string)
	walk = func(f *Field, patch map[string]any, prefix string) {
		for name, v := range patch {
			c := f.child(name)
			if c == nil || c.Field == "" {
				continue
			}
			p := prefix + c.Field
			if sub, ok := v.(map[string]any); ok && c.Type == TypeObject && !c.Reference {
				walk(c, sub, p+".")
				continue
			}
			out = append(out, p)
		}
	}
	walk(root, patch, "")
	sort.Strings(out)
	return out
}
