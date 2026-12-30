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

package manager

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
)

// TestTheLoopsInvariantsAreTheStores (C4): every reason the loop's closed
// list runs is one the store answers, by the same name.
func TestTheLoopsInvariantsAreTheStores(t *testing.T) {
	store := []string{
		readwrite.InvariantIndexOrphan, readwrite.InvariantProgressOrphan, readwrite.InvariantOwedOrphan,
		readwrite.InvariantMediaRefDangling, readwrite.InvariantDuplicatePath, readwrite.InvariantIndexStale, readwrite.InvariantProgressMissing,
	}
	assert.ElementsMatch(t, store, remediation.InvariantReasons())
}
