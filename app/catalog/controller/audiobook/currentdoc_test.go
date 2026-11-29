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

package audiobook_test

import (
	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/metadata"
)

// currentDocument is a metadata document as the gateway writes one today:
// at the kind's current schema version. A fixture without it is an
// outdated document, which the Audiobook asks to have refreshed once and is
// owed again for at that ask's retry -- not what a test of anything else
// means.
func currentDocument() *catalogac.AudiobookMetadataApplyConfiguration {
	return catalogac.AudiobookMetadata().WithSchemaVersion(metadata.SchemaVersion(commonv1.MediaKindAudiobook))
}
