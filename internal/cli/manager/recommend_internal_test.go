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
	"github.com/stretchr/testify/require"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

func TestRecommendCollectionsPromoteParses(t *testing.T) {
	v, err := parsePromote(" libraryRecommended, friendsHome ")
	require.NoError(t, err)
	assert.Equal(t, catalogv1.PlexVisibility{LibraryRecommended: true, FriendsHome: true}, v)

	v, err = parsePromote("")
	require.NoError(t, err)
	assert.Equal(t, catalogv1.PlexVisibility{}, v, "promoted nowhere")

	_, err = parsePromote("homepage")
	require.Error(t, err)
}
