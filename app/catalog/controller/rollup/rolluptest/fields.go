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

// Package rolluptest is test support for what a child's view reads of its
// container: one copy of a value per field, with that field changed.
package rolluptest

import (
	"reflect"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EachFieldChanged is, for each exported field of the struct base, a deep
// copy of base with that field alone given another value: a string longer,
// a number one more, a bool flipped, a time an hour later, a nil pointer
// set and a set one's target changed, a slice one element longer, a nested
// struct's every field changed. A test walks it to hold a comparison to
// the fields something reads (the rollup's MovedCoverage against the
// Episode's views).
func EachFieldChanged[T any](base T, deepCopy func(T) T) map[string]T {
	out := map[string]T{}
	t := reflect.TypeOf(base)
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		c := deepCopy(base)
		v := reflect.ValueOf(&c).Elem().Field(i)
		change(v)
		out[f.Name] = c
	}
	return out
}

var timeType = reflect.TypeOf(metav1.Time{})

// change gives v another value.
func change(v reflect.Value) {
	if !v.CanSet() {
		return
	}
	if v.Type() == timeType {
		t := v.Interface().(metav1.Time)
		v.Set(reflect.ValueOf(metav1.NewTime(t.Add(time.Hour))))
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(v.String() + "-changed")
	case reflect.Bool:
		v.SetBool(!v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(v.Int() + 1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(v.Uint() + 1)
	case reflect.Pointer:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
			return
		}
		change(v.Elem())
	case reflect.Slice:
		v.Set(reflect.Append(v, reflect.Zero(v.Type().Elem())))
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		for _, k := range v.MapKeys() {
			m.SetMapIndex(k, v.MapIndex(k))
		}
		m.SetMapIndex(reflect.Zero(v.Type().Key()), reflect.Zero(v.Type().Elem()))
		v.Set(m)
	case reflect.Struct:
		for i := range v.NumField() {
			change(v.Field(i))
		}
	}
}
