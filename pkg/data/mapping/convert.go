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

package mapping

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"unicode"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// This file is the mapping by name: a settings kind's spec and status are
// copied to and from its message a field at a time, each Go field finding
// the message field of its JSON name (qualityProfileRef is quality_profile,
// writeNFO is write_nfo). The messages stay typed and written by hand; what
// is not written by hand is the copying, and what holds the two together is
// Check, which names every field one side has and the other has not.
//
// The rules, each of which Check holds a pair of types to:
//
//   - a string type that is an enum in the message is registered (enum,
//     enumTable); its empty value is the enum's unspecified one;
//   - a pointer to a scalar is a field with presence (optional), so nil and
//     the zero value stay apart; a pointer to a struct is a message, unset
//     for nil;
//   - metav1.Time is a Timestamp, metav1.Duration a Duration,
//     resource.Quantity a string, and a reference to an object of the
//     namespace (a Secret, a ConfigMap) the string that is its name, empty
//     for none;
//   - a list is a repeated field, a map with string keys a map; a list
//     that is a map's value, which a message cannot hold, is a message with
//     the one repeated field (StringList).
//
// Copying from a message is an overlay: a Go field with no message field is
// left as it is, so an update through a message keeps what the message does
// not expose.

var (
	timeType     = reflect.TypeFor[metav1.Time]()
	durationType = reflect.TypeFor[metav1.Duration]()
	quantityType = reflect.TypeFor[resource.Quantity]()
	localRefType = reflect.TypeFor[corev1.LocalObjectReference]()
)

// neverExposed are the JSON names of a controller's bookkeeping, which a
// message carries only where it has the field: a status's
// observedGeneration is none of a page's, a condition's is (the
// generation it reports on).
var neverExposed = map[string]bool{"observedGeneration": true}

// enumNames is one registered enum: the numbers of a Go string type's
// values, and back.
type enumNames struct {
	desc   protoreflect.EnumDescriptor
	number map[string]protoreflect.EnumNumber
	name   map[protoreflect.EnumNumber]string
}

var enums = map[reflect.Type]*enumNames{}

// fold is a name with only its letters and digits, in lower case: what a
// JSON name, a message field's name and an enum value's name are matched by.
func fold(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// enum registers G, a Go string type, as the enum E: each value given
// stands for the enum value of its name (NAMING_DIALECT_PLEX for "plex",
// COLON_REPLACEMENT_SPACE_DASH for "spaceDash"). Every value of E but its
// unspecified one must be given, and it panics otherwise: a value added to
// one side alone fails every test of the package.
func enum[G ~string, E interface {
	comparable
	protoreflect.Enum
}](values ...G) struct{} {
	var e E
	desc := e.Descriptor()
	zero := string(desc.Values().ByNumber(0).Name())
	prefix, ok := strings.CutSuffix(zero, "UNSPECIFIED")
	if !ok {
		panic(fmt.Sprintf("mapping: enum %s has no unspecified value at 0", desc.FullName()))
	}
	byName := map[string]protoreflect.EnumNumber{}
	for i := range desc.Values().Len() {
		if v := desc.Values().Get(i); v.Number() != 0 {
			byName[fold(strings.TrimPrefix(string(v.Name()), prefix))] = v.Number()
		}
	}
	t := &enumNames{desc: desc, number: map[string]protoreflect.EnumNumber{}, name: map[protoreflect.EnumNumber]string{}}
	for _, v := range values {
		n, ok := byName[fold(string(v))]
		if !ok {
			panic(fmt.Sprintf("mapping: %q is no value of enum %s", v, desc.FullName()))
		}
		if prev, dup := t.name[n]; dup {
			panic(fmt.Sprintf("mapping: %q and %q are one value of enum %s", prev, v, desc.FullName()))
		}
		t.number[string(v)], t.name[n] = n, string(v)
	}
	if len(t.name) != len(byName) {
		panic(fmt.Sprintf("mapping: enum %s has %d values and %d were given", desc.FullName(), len(byName), len(t.name)))
	}
	enums[reflect.TypeFor[G]()] = t
	return struct{}{}
}

// enumTable registers G as E by a table written out: the enums whose names
// do not follow from their values.
func enumTable[G ~string, E interface {
	comparable
	protoreflect.Enum
}](table map[G]E) struct{} {
	var e E
	t := &enumNames{desc: e.Descriptor(), number: map[string]protoreflect.EnumNumber{}, name: map[protoreflect.EnumNumber]string{}}
	for name, v := range table {
		t.number[string(name)], t.name[v.Number()] = v.Number(), string(name)
	}
	enums[reflect.TypeFor[G]()] = t
	return struct{}{}
}

// goField is one field of a Go struct that JSON carries.
type goField struct {
	index []int
	json  string
}

var goFieldCache sync.Map // reflect.Type -> []goField

// goFields are t's JSON fields, an inlined struct's among them.
func goFields(t reflect.Type) []goField {
	if got, ok := goFieldCache.Load(t); ok {
		return got.([]goField)
	}
	var out []goField
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" && (f.Anonymous || strings.Contains(opts, "inline")) && f.Type.Kind() == reflect.Struct {
			for _, in := range goFields(f.Type) {
				out = append(out, goField{index: append([]int{i}, in.index...), json: in.json})
			}
			continue
		}
		if name == "" {
			name = f.Name
		}
		out = append(out, goField{index: []int{i}, json: name})
	}
	goFieldCache.Store(t, out)
	return out
}

// messageFields are a message's fields by their folded names.
func messageFields(md protoreflect.MessageDescriptor) map[string]protoreflect.FieldDescriptor {
	out := make(map[string]protoreflect.FieldDescriptor, md.Fields().Len())
	for i := range md.Fields().Len() {
		fd := md.Fields().Get(i)
		out[fold(string(fd.Name()))] = fd
	}
	return out
}

// find is the message field of a JSON name: the field of that name, or of
// the name without the Ref a reference to another object ends in.
func find(fields map[string]protoreflect.FieldDescriptor, json string, reserved map[string]bool) protoreflect.FieldDescriptor {
	candidates := []string{fold(json)}
	if base, ok := strings.CutSuffix(json, "Refs"); ok && base != "" {
		candidates = append(candidates, fold(base)+"s")
	} else if base, ok := strings.CutSuffix(json, "Ref"); ok && base != "" {
		candidates = append(candidates, fold(base))
	}
	for _, c := range candidates {
		if fd, ok := fields[c]; ok && !reserved[string(fd.Name())] {
			return fd
		}
	}
	return nil
}

// listOf is the repeated field of a message that is only a list: the form
// a list takes where a message cannot hold one, as a map's value.
func listOf(md protoreflect.MessageDescriptor) protoreflect.FieldDescriptor {
	if md.Fields().Len() != 1 || !md.Fields().Get(0).IsList() {
		return nil
	}
	return md.Fields().Get(0)
}

// toMessage copies v, a struct, into m. reserved names the message fields
// that are not v's to set.
func toMessage(v reflect.Value, m protoreflect.Message, reserved map[string]bool) {
	fields := messageFields(m.Descriptor())
	for _, f := range goFields(v.Type()) {
		if fd := find(fields, f.json, reserved); fd != nil {
			setField(m, fd, v.FieldByIndex(f.index))
		}
	}
}

func setField(m protoreflect.Message, fd protoreflect.FieldDescriptor, v reflect.Value) {
	switch {
	case fd.IsMap():
		m.Clear(fd)
		if v.Kind() != reflect.Map || v.Len() == 0 {
			return
		}
		mp := m.Mutable(fd).Map()
		for it := v.MapRange(); it.Next(); {
			if val, ok := single(fd.MapValue(), it.Value(), mp.NewValue, true); ok {
				mp.Set(protoreflect.ValueOfString(it.Key().String()).MapKey(), val)
			}
		}
	case fd.IsList():
		m.Clear(fd)
		if v.Kind() != reflect.Slice || v.Len() == 0 {
			return
		}
		l := m.Mutable(fd).List()
		for i := range v.Len() {
			if val, ok := single(fd, v.Index(i), l.NewElement, true); ok {
				l.Append(val)
			}
		}
	default:
		if val, ok := single(fd, v, func() protoreflect.Value { return m.NewField(fd) }, false); ok {
			m.Set(fd, val)
		} else {
			m.Clear(fd)
		}
	}
}

// single is one Go value as the value of fd, false for none: a nil
// pointer, an empty struct that is not an element, a zero time.
func single(fd protoreflect.FieldDescriptor, v reflect.Value, fresh func() protoreflect.Value, element bool) (protoreflect.Value, bool) {
	pointed := false
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return protoreflect.Value{}, false
		}
		v, pointed = v.Elem(), true
	}
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		switch v.Type() {
		case timeType:
			t := v.Interface().(metav1.Time)
			if t.IsZero() || fd.Message().FullName() != "google.protobuf.Timestamp" {
				return protoreflect.Value{}, false
			}
			return protoreflect.ValueOfMessage(timestamppb.New(t.Time).ProtoReflect()), true
		case durationType:
			d := v.Interface().(metav1.Duration)
			if (d.Duration == 0 && !pointed) || fd.Message().FullName() != "google.protobuf.Duration" {
				return protoreflect.Value{}, false
			}
			return protoreflect.ValueOfMessage(durationpb.New(d.Duration).ProtoReflect()), true
		}
		if inner := listOf(fd.Message()); inner != nil && v.Kind() == reflect.Slice {
			out := fresh()
			setField(out.Message(), inner, v)
			return out, true
		}
		if v.Kind() != reflect.Struct || (!pointed && !element && v.IsZero()) {
			return protoreflect.Value{}, false
		}
		out := fresh()
		toMessage(v, out.Message(), nil)
		return out, true
	case protoreflect.EnumKind:
		t := enums[v.Type()]
		if t == nil || v.Kind() != reflect.String {
			return protoreflect.Value{}, false
		}
		return protoreflect.ValueOfEnum(t.number[v.String()]), true
	case protoreflect.StringKind:
		switch {
		case v.Kind() == reflect.String:
			return protoreflect.ValueOfString(v.String()), true
		case v.Type() == quantityType:
			q := v.Interface().(resource.Quantity)
			if q.IsZero() && !pointed {
				return protoreflect.Value{}, false
			}
			return protoreflect.ValueOfString(q.String()), true
		case v.Type() == localRefType:
			return protoreflect.ValueOfString(v.Interface().(corev1.LocalObjectReference).Name), true
		}
	case protoreflect.BoolKind:
		if v.Kind() == reflect.Bool {
			return protoreflect.ValueOfBool(v.Bool()), true
		}
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		if v.CanInt() {
			return protoreflect.ValueOfInt32(int32(v.Int())), true
		}
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		if v.CanInt() {
			return protoreflect.ValueOfInt64(v.Int()), true
		}
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		if v.CanUint() {
			return protoreflect.ValueOfUint32(uint32(v.Uint())), true
		}
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		if v.CanUint() {
			return protoreflect.ValueOfUint64(v.Uint()), true
		}
	case protoreflect.BytesKind:
		if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
			return protoreflect.ValueOfBytes(v.Bytes()), true
		}
	}
	return protoreflect.Value{}, false
}

// fromMessage sets in v, a struct, every field m has one for, clearing the
// ones m leaves unset; a field m has none for is left as it is.
func fromMessage(m protoreflect.Message, v reflect.Value, reserved map[string]bool) error {
	return fromMessageOnly(m, v, reserved, nil)
}

// fields is what a field mask names of one message: each field it names
// whole maps to nil, each it names a part of to the parts.
type fields map[string]fields

// fromMessageOnly is fromMessage of the message fields only names, every
// one for nil: a field only names whole is set from the message whole, one
// it names parts of has those parts set and the rest of it kept.
func fromMessageOnly(m protoreflect.Message, v reflect.Value, reserved map[string]bool, only fields) error {
	byName := messageFields(m.Descriptor())
	for _, f := range goFields(v.Type()) {
		fd := find(byName, f.json, reserved)
		if fd == nil {
			continue
		}
		parts, named := only[string(fd.Name())]
		switch {
		case only != nil && !named:
			continue
		case parts != nil:
			target := v.FieldByIndex(f.index)
			if target.Kind() == reflect.Pointer {
				if target.IsNil() {
					target.Set(reflect.New(target.Type().Elem()))
				}
				target = target.Elem()
			}
			if target.Kind() != reflect.Struct {
				return fmt.Errorf("mapping: %s is no message of parts", fd.Name())
			}
			if err := fromMessageOnly(m.Get(fd).Message(), target, nil, parts); err != nil {
				return err
			}
			continue
		}
		if err := getField(m, fd, v.FieldByIndex(f.index)); err != nil {
			return err
		}
	}
	return nil
}

func getField(m protoreflect.Message, fd protoreflect.FieldDescriptor, v reflect.Value) error {
	switch {
	case fd.IsMap():
		if v.Kind() != reflect.Map {
			return nil
		}
		mp := m.Get(fd).Map()
		if mp.Len() == 0 {
			v.SetZero()
			return nil
		}
		out := reflect.MakeMapWithSize(v.Type(), mp.Len())
		var err error
		mp.Range(func(k protoreflect.MapKey, val protoreflect.Value) bool {
			el := reflect.New(v.Type().Elem()).Elem()
			if err = assign(fd.MapValue(), val, el, true); err != nil {
				return false
			}
			out.SetMapIndex(reflect.ValueOf(k.String()).Convert(v.Type().Key()), el)
			return true
		})
		if err != nil {
			return err
		}
		v.Set(out)
		return nil
	case fd.IsList():
		if v.Kind() != reflect.Slice {
			return nil
		}
		l := m.Get(fd).List()
		if l.Len() == 0 {
			v.SetZero()
			return nil
		}
		out := reflect.MakeSlice(v.Type(), l.Len(), l.Len())
		for i := range l.Len() {
			if err := assign(fd, l.Get(i), out.Index(i), true); err != nil {
				return err
			}
		}
		v.Set(out)
		return nil
	}
	return assign(fd, m.Get(fd), v, m.Has(fd))
}

// assign sets v from val, the value of fd, which the message has when has.
func assign(fd protoreflect.FieldDescriptor, val protoreflect.Value, v reflect.Value, has bool) error {
	if v.Kind() == reflect.Pointer {
		if !has {
			v.SetZero()
			return nil
		}
		fresh := reflect.New(v.Type().Elem())
		if err := assign(fd, val, fresh.Elem(), true); err != nil {
			return err
		}
		v.Set(fresh)
		return nil
	}
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		switch v.Type() {
		case timeType:
			ts, ok := val.Message().Interface().(*timestamppb.Timestamp)
			if !has || !ok {
				v.SetZero()
				return nil
			}
			v.Set(reflect.ValueOf(metav1.NewTime(ts.AsTime())))
			return nil
		case durationType:
			d, ok := val.Message().Interface().(*durationpb.Duration)
			if !has || !ok {
				v.SetZero()
				return nil
			}
			v.Set(reflect.ValueOf(metav1.Duration{Duration: d.AsDuration()}))
			return nil
		}
		if inner := listOf(fd.Message()); inner != nil && v.Kind() == reflect.Slice {
			return getField(val.Message(), inner, v)
		}
		if v.Kind() != reflect.Struct {
			return nil
		}
		return fromMessage(val.Message(), v, nil)
	case protoreflect.EnumKind:
		t := enums[v.Type()]
		if t == nil || v.Kind() != reflect.String {
			return nil
		}
		n := val.Enum()
		if n == 0 {
			v.SetString("")
			return nil
		}
		name, ok := t.name[n]
		if !ok {
			return apierrors.NewBadRequest(fmt.Sprintf("%s %d is no value of %s", fd.Name(), n, fd.Enum().Name()))
		}
		v.SetString(name)
	case protoreflect.StringKind:
		switch {
		case v.Kind() == reflect.String:
			v.SetString(val.String())
		case v.Type() == quantityType:
			if val.String() == "" {
				v.SetZero()
				return nil
			}
			q, err := resource.ParseQuantity(val.String())
			if err != nil {
				return apierrors.NewBadRequest(fmt.Sprintf("%s %q is no quantity: %v", fd.Name(), val.String(), err))
			}
			v.Set(reflect.ValueOf(q))
		case v.Type() == localRefType:
			v.Set(reflect.ValueOf(corev1.LocalObjectReference{Name: val.String()}))
		}
	case protoreflect.BoolKind:
		if v.Kind() == reflect.Bool {
			v.SetBool(val.Bool())
		}
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		if v.CanInt() {
			v.SetInt(val.Int())
		}
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		if v.CanUint() {
			v.SetUint(val.Uint())
		}
	case protoreflect.BytesKind:
		if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
			if len(val.Bytes()) == 0 {
				v.SetZero()
			} else {
				v.SetBytes(append([]byte(nil), val.Bytes()...))
			}
		}
	}
	return nil
}

// checker walks a Go type and a message together.
type checker struct {
	// unexposed are the JSON paths of the Go fields the message has no
	// field for; problems everything else that does not fit.
	unexposed, problems []string
	seen                map[reflect.Type]bool
	// skip are the JSON paths not compared here (a status field that is
	// one of the message's own); computed the message's fields, by path,
	// that code sets and no field of the kind is.
	skip, computed map[string]bool
}

// check compares t, a struct, with md: each of t's JSON fields against the
// message field of its name, and md's fields against t.
func (c *checker) check(t reflect.Type, md protoreflect.MessageDescriptor, path, in string, reserved map[string]bool) {
	if c.seen[t] {
		return
	}
	c.seen[t] = true
	defer delete(c.seen, t)
	fields := messageFields(md)
	claimed := map[protoreflect.Name]bool{}
	for _, f := range goFields(t) {
		at := path + f.json
		fd := find(fields, f.json, reserved)
		if (neverExposed[f.json] && fd == nil) || c.skip[at] {
			continue
		}
		if fd == nil {
			c.unexposed = append(c.unexposed, at)
			continue
		}
		if claimed[fd.Name()] {
			c.problems = append(c.problems, fmt.Sprintf("%s: %s.%s is another field's too", at, md.Name(), fd.Name()))
		}
		claimed[fd.Name()] = true
		c.field(t.FieldByIndex(f.index).Type, fd, at, in+string(fd.Name())+".")
	}
	for i := range md.Fields().Len() {
		if fd := md.Fields().Get(i); !claimed[fd.Name()] && !reserved[string(fd.Name())] && !c.computed[in+string(fd.Name())] {
			c.problems = append(c.problems, fmt.Sprintf("%s.%s: no field of %s is it", md.Name(), fd.Name(), t.Name()))
		}
	}
}

func (c *checker) field(t reflect.Type, fd protoreflect.FieldDescriptor, at, in string) {
	bad := func(format string, a ...any) {
		c.problems = append(c.problems, at+": "+fmt.Sprintf(format, a...))
	}
	switch {
	case fd.IsMap():
		if t.Kind() != reflect.Map || t.Key().Kind() != reflect.String {
			bad("a map in the message, %s in the kind", t)
			return
		}
		c.value(t.Elem(), fd.MapValue(), at, in, true)
	case fd.IsList():
		if t.Kind() != reflect.Slice {
			bad("a list in the message, %s in the kind", t)
			return
		}
		c.value(t.Elem(), fd, at, in, true)
	default:
		if t.Kind() == reflect.Map || (t.Kind() == reflect.Slice && t.Elem().Kind() != reflect.Uint8) {
			bad("%s in the kind, one value in the message", t)
			return
		}
		c.value(t, fd, at, in, false)
	}
}

func (c *checker) value(t reflect.Type, fd protoreflect.FieldDescriptor, at, in string, element bool) {
	bad := func(format string, a ...any) {
		c.problems = append(c.problems, at+": "+fmt.Sprintf(format, a...))
	}
	pointed := t.Kind() == reflect.Pointer
	if pointed {
		t = t.Elem()
	}
	isMessage := fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind
	if pointed && !isMessage && !element && !fd.HasPresence() && t != localRefType {
		bad("a pointer in the kind needs an optional field: nil and the zero value are not one")
	}
	switch {
	case t == timeType:
		if !isMessage || fd.Message().FullName() != "google.protobuf.Timestamp" {
			bad("a time is a google.protobuf.Timestamp")
		}
	case t == durationType:
		if !isMessage || fd.Message().FullName() != "google.protobuf.Duration" {
			bad("a duration is a google.protobuf.Duration")
		}
	case t == quantityType:
		if fd.Kind() != protoreflect.StringKind {
			bad("a quantity is a string")
		}
	case t == localRefType:
		if fd.Kind() != protoreflect.StringKind {
			bad("a reference to an object is the string that is its name")
		}
	case isMessage:
		if inner := listOf(fd.Message()); inner != nil && t.Kind() == reflect.Slice {
			c.value(t.Elem(), inner, at, in, true)
			return
		}
		if t.Kind() != reflect.Struct {
			bad("a message in the message, %s in the kind", t)
			return
		}
		c.check(t, fd.Message(), at+".", in, nil)
	case fd.Kind() == protoreflect.EnumKind:
		reg := enums[t]
		switch {
		case t.Kind() != reflect.String:
			bad("an enum in the message, %s in the kind", t)
		case reg == nil:
			bad("%s is not registered as enum %s", t, fd.Enum().Name())
		case reg.desc.FullName() != fd.Enum().FullName():
			bad("%s is registered as enum %s, and the field is %s", t, reg.desc.Name(), fd.Enum().Name())
		}
	case fd.Kind() == protoreflect.StringKind:
		if t.Kind() != reflect.String {
			bad("a string in the message, %s in the kind", t)
		} else if enums[t] != nil {
			bad("%s is an enum, and the field is a string", t)
		}
	case fd.Kind() == protoreflect.BoolKind:
		if t.Kind() != reflect.Bool {
			bad("a bool in the message, %s in the kind", t)
		}
	case fd.Kind() == protoreflect.BytesKind:
		if t.Kind() != reflect.Slice || t.Elem().Kind() != reflect.Uint8 {
			bad("bytes in the message, %s in the kind", t)
		}
	default:
		wide := fd.Kind() == protoreflect.Int64Kind || fd.Kind() == protoreflect.Sint64Kind || fd.Kind() == protoreflect.Uint64Kind
		switch t.Kind() {
		case reflect.Int32, reflect.Int16, reflect.Int8, reflect.Uint32, reflect.Uint16, reflect.Uint8:
		case reflect.Int64, reflect.Int, reflect.Uint64, reflect.Uint:
			if !wide {
				bad("%s in the kind does not fit a %s", t, fd.Kind())
			}
		default:
			bad("a %s in the message, %s in the kind", fd.Kind(), t)
		}
	}
}

// Check compares a Go struct type with a message: unexposed are the JSON
// paths the message has no field for, problems every other way the two do
// not fit. What a test holds a mapped pair to.
func Check(t reflect.Type, md protoreflect.MessageDescriptor, prefix string, reserved map[string]bool) (unexposed, problems []string) {
	c := &checker{seen: map[reflect.Type]bool{}}
	c.check(t, md, prefix, "", reserved)
	sort.Strings(c.unexposed)
	return c.unexposed, c.problems
}

// EnumName is the value of the registered Go string type G that an enum
// value stands for, "" for the unspecified one and for a number that is no
// value: what a list filters by.
func EnumName[G ~string](v protoreflect.Enum) string {
	t := enums[reflect.TypeFor[G]()]
	if t == nil {
		return ""
	}
	return t.name[v.Number()]
}
