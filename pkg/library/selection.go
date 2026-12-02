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
	"slices"
	"strconv"

	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// decodeInto fills obj from an object's stored JSON, and its version.
func decodeInto(raw Raw, obj client.Object) error {
	if err := json.Unmarshal(raw.Body, obj); err != nil {
		return fmt.Errorf("library: decode %s/%s: %w", raw.Namespace, raw.Name, err)
	}
	obj.SetResourceVersion(strconv.FormatInt(raw.Version, 10))
	return nil
}

// selection is the selectors of a list or a watch.
type selection struct {
	labels labels.Selector
	fields fields.Selector
	// indexes are requirements a library index table serves (the ADR-0025
	// batch, E4): a list only.
	indexes []indexReq
	// typed decodes a row as the kind's type, for an index's extractor when
	// the list is not typed.
	typed func(Raw) (client.Object, error)
}

// indexReq is a MatchingFields requirement on a registered index: the rows
// whose index ix holds value, read through the kind's index table and each
// checked again with the index's extractor, since the table follows the
// row by the feed and can still hold a value the row no longer has.
type indexReq struct {
	ix, value string
	fn        func(client.Object) []string
}

func (sel selection) matches(sch *Schema, raw Raw, obj client.Object) (bool, error) {
	if sel.labels != nil && !sel.labels.Matches(labels.Set(obj.GetLabels())) {
		return false, nil
	}
	if len(sel.indexes) > 0 {
		typed := obj
		if sel.typed != nil {
			var err error
			if typed, err = sel.typed(raw); err != nil {
				return false, err
			}
		}
		for _, r := range sel.indexes {
			if !slices.Contains(r.fn(typed), r.value) {
				return false, nil
			}
		}
	}
	if sel.fields == nil || sel.fields.Empty() {
		return true, nil
	}
	set, err := sch.fieldSet(raw)
	if err != nil {
		return false, err
	}
	return sel.fields.Matches(set), nil
}
