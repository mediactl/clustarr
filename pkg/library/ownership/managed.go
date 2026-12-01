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

package ownership

import (
	"bytes"
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"
)

// HoldersFromManaged reads the holders of kind's shared paths out of an
// object's server-side apply ownership records: every entry whose field set
// holds a shared path's leaf holds it, as its (manager, subresource). It is
// how observe mode, and the conversion, learn the holder sets today's store
// keeps only in those records.
func HoldersFromManaged(t *Table, kind string, managed []metav1.ManagedFieldsEntry) (Holders, error) {
	h := Holders{}
	var paths []Rule
	for _, r := range t.kinds[kind] {
		if r.Class == Shared {
			paths = append(paths, r)
		}
	}
	if len(paths) == 0 {
		return h, nil
	}
	for _, e := range managed {
		if e.FieldsV1 == nil || len(e.FieldsV1.Raw) == 0 {
			continue
		}
		set := &fieldpath.Set{}
		if err := set.FromJSON(bytes.NewReader(e.FieldsV1.Raw)); err != nil {
			return nil, fmt.Errorf("ownership: read %s's ownership record of %s: %w", e.Manager, kind, err)
		}
		sh := Share{Manager: e.Manager, Subresource: e.Subresource}
		for _, r := range paths {
			segs := strings.Split(r.Path, ".")
			elems := make([]any, len(segs))
			for i, s := range segs {
				elems[i] = s
			}
			p, err := fieldpath.MakePath(elems...)
			if err != nil {
				return nil, fmt.Errorf("ownership: path %s: %w", r.Path, err)
			}
			if set.Has(p) {
				h[r.Path] = append(h[r.Path], sh)
			}
		}
	}
	return h, nil
}
