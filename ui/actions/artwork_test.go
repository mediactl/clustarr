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

package actions_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/actions"
)

// An image set is asked of the data service as the set was pasted, and
// what the item keeps is the service's to work out; a kind with no Plex
// provider, no item and no set are refused before anything is asked, and
// a set the service cannot read is invalid.
func TestApplyImageSetIsAskedOfTheDataService(t *testing.T) {
	a, c := shelf(t)
	ctx := t.Context()
	require.NoError(t, a.ApplyImageSet(ctx, mediakind.Movie, "nerve", "384541:\n  url_poster: https://api.mediux.pro/assets/p\n"))
	assert.Equal(t, []catalogv1alpha1.ArtworkOverride{{Type: catalogv1alpha1.ImageTypePoster, URL: "https://api.mediux.pro/assets/p"}},
		get[catalogv1alpha1.Movie](t, c, "nerve").Spec.Artwork, "the set's only entry, keyed by another id")
	require.ErrorIs(t, a.ApplyImageSet(ctx, mediakind.Movie, "nerve", "- nope"), actions.ErrInvalid)
	require.ErrorIs(t, a.ApplyImageSet(ctx, mediakind.Movie, "gone", "1:\n  url_poster: https://a/p\n"), actions.ErrNotFound)

	var none *actions.Actions
	for name, err := range map[string]error{
		"an artist has no Plex provider": none.ApplyImageSet(ctx, mediakind.Artist, "x", "1:\n  url_poster: https://a/p\n"),
		"no item":                        none.ApplyImageSet(ctx, mediakind.Series, "", "1:\n  url_poster: https://a/p\n"),
		"no set":                         none.ApplyImageSet(ctx, mediakind.Series, "x", "  "),
	} {
		require.ErrorIs(t, err, actions.ErrInvalid, name)
	}
}

// The MediUX choice is one update of the item's imageSet and imageSetID:
// automatic is the setting unset, its default, and a pin unset unpins.
func TestSetImageSetPolicyUpdatesTheChoice(t *testing.T) {
	a, c := shelf(t)
	ctx := t.Context()
	require.NoError(t, a.SetImageSetPolicy(ctx, mediakind.Series, "monster", false, "22523"))
	sr := get[catalogv1alpha1.Series](t, c, "monster")
	assert.Equal(t, catalogv1alpha1.ImageSetNone, sr.Spec.ImageSet)
	assert.Equal(t, "22523", sr.Spec.ImageSetID)
	assert.Equal(t, "hd", sr.Spec.QualityProfileRef, "nothing else of it")

	require.NoError(t, a.SetImageSetPolicy(ctx, mediakind.Movie, "nerve", true, ""))
	m := get[catalogv1alpha1.Movie](t, c, "nerve")
	assert.Empty(t, m.Spec.ImageSet, "automatic is the default")
	assert.Empty(t, m.Spec.ImageSetID, "unpinned")

	var none *actions.Actions
	require.ErrorIs(t, none.SetImageSetPolicy(ctx, mediakind.Album, "x", true, ""), actions.ErrInvalid)
	require.ErrorIs(t, none.SetImageSetPolicy(ctx, mediakind.Movie, "x", true, "sharivari"), actions.ErrInvalid)
	require.ErrorIs(t, none.SetImageSetPolicy(ctx, mediakind.Movie, "", true, ""), actions.ErrInvalid)
}
