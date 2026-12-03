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

package mediakind_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

var every = []mediakind.Kind{
	mediakind.Movie, mediakind.Series, mediakind.Episode, mediakind.Artist, mediakind.Album,
	mediakind.Author, mediakind.Book, mediakind.Audiobook, mediakind.Comic, mediakind.Issue,
}

// The kinds the ui offers a delete and an exclusion for are the manager's:
// the library delete's and ExclusionKindFor's.
func TestTheUIsKindRulesAreTheManagers(t *testing.T) {
	for _, k := range every {
		assert.Equal(t, slices.Contains(catalogv1.DeletableKinds(), commonv1.MediaKind(k)), mediakind.Deletable(k), "delete of %s", k)
		_, excludable := catalogv1.ExclusionKindFor(commonv1.MediaKind(k))
		assert.Equal(t, excludable, mediakind.Excludable(k), "exclusion of %s", k)
	}
}
