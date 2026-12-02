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

package mediafilespec

import (
	"slices"

	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// The MediaFile indexes a reader outside the remediation loop lists by:
// the loop's own (app/remediation/mfindex names them), defined here so the
// import agent, which never links the loop, declares the same names and
// extractors. A MediaFile is a row of the library store, never in a cache:
// a list by one reads the MediaFile index table, whose rows the manager's
// indexer keeps (the ADR-0025 batch, E4).
const (
	// ItemIndex indexes a MediaFile by the catalog item it backs (loop spec
	// §3.16): ItemKey of spec.mediaRef's item and of each spec.mediaRef.keys
	// entry.
	ItemIndex = "remediation.mediafile.item"
	// PathIndex indexes a MediaFile by its spec.path: one file on disk, one
	// MediaFile.
	PathIndex = "remediation.mediafile.path"
)

// ItemKey is ItemIndex's value for one item: "<kind>/<name>", kind in the
// MediaRef vocabulary ("movie", "episode", ...), so an Episode never
// collides with a Movie of the same name.
func ItemKey(kind commonv1.MediaKind, name string) string { return string(kind) + "/" + name }

// ItemValues is ItemIndex's extractor: the ItemKey of spec.mediaRef's item
// and of every spec.mediaRef.keys entry, each once, so every episode of a
// multi-episode file (and every issue of a pack) finds it. mediaRef.track
// narrows an Album reference and adds no value. A file attributed to
// nothing has none.
func ItemValues(o client.Object) []string {
	mf, ok := o.(*catalogv1alpha1.MediaFile)
	if !ok || mf.Spec.MediaRef.Kind == "" || mf.Spec.MediaRef.Name == "" {
		return nil
	}
	ref := mf.Spec.MediaRef
	out := []string{ItemKey(ref.Kind, ref.Name)}
	for _, name := range ref.Keys {
		if key := ItemKey(ref.Kind, name); name != "" && !slices.Contains(out, key) {
			out = append(out, key)
		}
	}
	return out
}

// PathValues is PathIndex's extractor: spec.path, and nothing for a
// MediaFile with no path.
func PathValues(o client.Object) []string {
	mf, ok := o.(*catalogv1alpha1.MediaFile)
	if !ok || mf.Spec.Path == "" {
		return nil
	}
	return []string{mf.Spec.Path}
}
