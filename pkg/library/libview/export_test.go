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

package libview

import (
	"context"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// SnapshotForTest takes one snapshot of gvk's kind into v, as a start or a
// re-list does.
func SnapshotForTest(ctx context.Context, v *View, gvk schema.GroupVersionKind) error {
	_, err := v.snapshot(ctx, v.kinds[gvk])
	return err
}

// HeldForTest is the objects v holds of gvk's kind, by key.
func HeldForTest(v *View, gvk schema.GroupVersionKind) map[types.NamespacedName]client.Object {
	k := v.kinds[gvk]
	k.mu.RLock()
	defer k.mu.RUnlock()
	out := make(map[types.NamespacedName]client.Object, len(k.objs))
	for key, h := range k.objs {
		out[key] = h.obj
	}
	return out
}

// IndexedForTest is how many keys v's index field holds under value.
func IndexedForTest(v *View, gvk schema.GroupVersionKind, field, value string) int {
	k := v.kinds[gvk]
	k.mu.RLock()
	defer k.mu.RUnlock()
	return len(k.ix[field][value])
}
