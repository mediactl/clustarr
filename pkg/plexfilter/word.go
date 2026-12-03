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

package plexfilter

import (
	"strings"
	"unicode"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// Enum is a value of one of the collection messages' enums.
type Enum interface {
	Descriptor() protoreflect.EnumDescriptor
	Number() protoreflect.EnumNumber
}

// Word is a value of a collection's enum as the custom resource and a form
// spell it: PLEX_OPERATOR_IS_NOT is "isNot", PLEX_ITEM_TYPE_MOVIE "movie",
// PLEX_COLLECTION_MODE_HIDE_COLLECTION "hideCollection"; "" for the unset
// value and for a number that is no value.
func Word(e Enum) string {
	values := e.Descriptor().Values()
	v := values.ByNumber(e.Number())
	if v == nil || v.Number() == 0 {
		return ""
	}
	prefix := strings.TrimSuffix(string(values.ByNumber(0).Name()), "UNSPECIFIED")
	var b strings.Builder
	for i, part := range strings.Split(strings.TrimPrefix(string(v.Name()), prefix), "_") {
		if part == "" {
			continue
		}
		lower := strings.ToLower(part)
		if i > 0 {
			lower = strings.ToUpper(lower[:1]) + lower[1:]
		}
		b.WriteString(lower)
	}
	return b.String()
}

// Parse is the value of an enum its word names (Word's inverse), false for
// a word that names none; "" is the unset value, and true.
func Parse[E ~int32](d protoreflect.EnumDescriptor, word string) (E, bool) {
	if word == "" {
		return 0, true
	}
	prefix := strings.TrimSuffix(string(d.Values().ByNumber(0).Name()), "UNSPECIFIED")
	var b strings.Builder
	for i, r := range word {
		if unicode.IsUpper(r) && i > 0 {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToUpper(r))
	}
	v := d.Values().ByName(protoreflect.Name(prefix + b.String()))
	if v == nil || v.Number() == 0 {
		return 0, false
	}
	return E(v.Number()), true
}
