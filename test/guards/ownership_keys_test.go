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

package guards

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/app/import/importtarget"
	"github.com/mediactl/clustarr/app/import/mediafilespec"
	"github.com/mediactl/clustarr/pkg/library/ownership"
)

// TestTheOwnershipTablesKeysAreTheApplications: the ownership table names
// the annotation keys app/ defines as literals (pkg/ may not import app/);
// each is the application's constant, or a renamed key would fall out of
// the table and every write of it be counted as a violation.
func TestTheOwnershipTablesKeysAreTheApplications(t *testing.T) {
	assert.Equal(t, history.AnnotationReplay, ownership.AnnotationReplay)
	assert.Equal(t, importtarget.AnnotationImportTarget, ownership.AnnotationImportTarget)
	assert.Equal(t, importtarget.AnnotationImportOverride, ownership.AnnotationImportOverride)
	assert.Equal(t, mediafilespec.AnnotationObservedFingerprint, ownership.AnnotationObservedFingerprint)
}
