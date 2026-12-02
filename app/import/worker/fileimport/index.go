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

package fileimport

import (
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/import/mediafilespec"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// MediaFileByTargetIndexKey is the index a MediaFile's target is looked up
// by: "is there already a MediaFile for this catalog item?", a list by
// index rather than every MediaFile in the namespace. Its value is
// "<kind>/<name>" (mediafilespec.ItemKey), so an Episode never collides with a
// Movie of the same name, and a multi-episode file is every episode's.
//
// It is the remediation loop's item index (mediafilespec.ItemIndex): a MediaFile is a
// row of the library store, never in an agent's cache, and an agent lists
// by an index whose rows the manager's indexer keeps (the ADR-0025 batch,
// E4) -- its own ".spec.mediaRef.target" was one no manager registered.
const MediaFileByTargetIndexKey = mediafilespec.ItemIndex

// FieldIndexes declares the one index the file-import worker reads:
// [MediaFileByTargetIndexKey] on MediaFile. The import domain declares it
// and the process registers it once (spec §3.5.2 step 9, §5.7).
func FieldIndexes() []k8s.FieldIndex {
	return []k8s.FieldIndex{{Object: &catalogv1alpha1.MediaFile{}, Name: MediaFileByTargetIndexKey, Extract: mediafilespec.ItemValues}}
}
