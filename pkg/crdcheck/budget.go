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

package crdcheck

import (
	"encoding/json"
	"math"
	"sort"
	"strings"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

// MediaFile size budgets (loop spec §2.11.3), held by
// TestMediaFileAtEveryCapFitsTheBudget against a MediaFile with every list
// at its MaxItems, every string at its MaxLength and 256 KiB of
// annotations.
const (
	// MediaFileStatusBudgetBytes bounds status: its sidecars carry a name
	// alone, the path being dir(spec.path) (§2.7, §2.15).
	MediaFileStatusBudgetBytes = 256 << 10
	// MediaFileObjectBudgetBytes bounds the stored object, managedFields
	// included: the atomic sidecars list adds no per-entry keys to catalog's
	// managedFields entry. etcd's request limit is 1.5 MiB.
	MediaFileObjectBudgetBytes = 768 << 10
)

// FillToCaps builds a JSON value of schema s at its largest: every array at
// its maxItems, every string at its maxLength (unboundedString where it has
// none), an enum at its longest value, every property present and a map
// with one entry. It names each array with no maxItems in uncapped (a path
// from s) and fills it with one item.
func FillToCaps(s *apiextensionsv1.JSONSchemaProps, unboundedString int) (v any, uncapped []string) {
	v = fill(s, unboundedString, "", &uncapped)
	sort.Strings(uncapped)
	return v, uncapped
}

func fill(s *apiextensionsv1.JSONSchemaProps, unbounded int, path string, uncapped *[]string) any {
	if s == nil {
		return nil
	}
	if len(s.Enum) > 0 {
		var longest any
		n := -1
		for _, e := range s.Enum {
			if len(e.Raw) > n {
				n = len(e.Raw)
				_ = json.Unmarshal(e.Raw, &longest)
			}
		}
		return longest
	}
	switch {
	case s.XIntOrString:
		return strings.Repeat("9", stringLen(s, unbounded))
	case s.Type == "object":
		out := map[string]any{}
		for name := range s.Properties {
			p := s.Properties[name]
			out[name] = fill(&p, unbounded, path+"."+name, uncapped)
		}
		if ap := s.AdditionalProperties; ap != nil && ap.Schema != nil {
			out[strings.Repeat("k", 63)] = fill(ap.Schema, unbounded, path+"[*]", uncapped)
		}
		return out
	case s.Type == "array":
		n := 1
		if s.MaxItems != nil {
			n = int(*s.MaxItems)
		} else {
			*uncapped = append(*uncapped, path)
		}
		var item *apiextensionsv1.JSONSchemaProps
		if s.Items != nil {
			item = s.Items.Schema
		}
		out := make([]any, n)
		for i := range out {
			out[i] = fill(item, unbounded, path+"[]", uncapped)
		}
		return out
	case s.Type == "string":
		if s.Format == "date-time" {
			return "2026-12-01T00:00:00Z"
		}
		return strings.Repeat("x", stringLen(s, unbounded))
	case s.Type == "integer":
		if s.Maximum != nil {
			return int64(*s.Maximum)
		}
		return int64(math.MaxInt64)
	case s.Type == "boolean":
		return true
	}
	return nil
}

func stringLen(s *apiextensionsv1.JSONSchemaProps, unbounded int) int {
	if s.MaxLength != nil {
		return int(*s.MaxLength)
	}
	return unbounded
}
