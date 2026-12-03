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

package projection

import (
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// Enum is a value of one of the data service's enums.
type Enum interface {
	Descriptor() protoreflect.EnumDescriptor
	Number() protoreflect.EnumNumber
}

// Word is an enum's value as the pages and the library's objects name it:
// its name without its type's prefix, in camel case
// (SEARCH_PHASE_COMPLETED is "Completed", EPISODE_PHASE_CUTOFF_UNMET
// "CutoffUnmet"), and "" for the unspecified value and for a number that
// is no value.
func Word(e Enum) string {
	values := e.Descriptor().Values()
	v := values.ByNumber(e.Number())
	if v == nil || v.Number() == 0 {
		return ""
	}
	prefix := strings.TrimSuffix(string(values.ByNumber(0).Name()), "UNSPECIFIED")
	var b strings.Builder
	for part := range strings.SplitSeq(strings.TrimPrefix(string(v.Name()), prefix), "_") {
		if part != "" {
			b.WriteString(part[:1] + strings.ToLower(part[1:]))
		}
	}
	return b.String()
}
