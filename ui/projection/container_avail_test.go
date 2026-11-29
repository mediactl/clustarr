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

package projection_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/catalog/itemread"
	"github.com/mediactl/clustarr/ui/projection"
)

// The mark tracks monitored releases only, as the controllers want them
// (owner, 2026-11-28: "we should only track monitored releases"). An
// album is monitored only while its artist is (itemread.Monitored, D3), so
// an unmonitored artist's albums -- their own flags on, as the fan-out
// creates every one -- read Unmonitored: no tile is red, none is wanted,
// and only the album on disk is on its bar. Under a monitored artist the
// same albums read as wanted, the released one without a file missing and
// the unreleased one not counted. The phases are the controllers' own
// (itemread.Monitored, rollup.LeafPhase), never written by hand.
func TestAnAlbumIsWantedOnlyWhileItsArtistIs(t *testing.T) {
	type album struct {
		name     string
		hasFile  bool
		released bool
	}
	albums := []album{{"on-disk", true, true}, {"missing", false, true}, {"unreleased", false, false}}
	tiles := func(artistMonitored bool) map[string]projection.Avail {
		artist := &catalogv1.Artist{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "savage"}}
		artist.Spec.Monitored = ptr.To(artistMonitored)
		c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(artist).Build()
		out := map[string]projection.Avail{}
		for _, a := range albums {
			al := &catalogv1.Album{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: a.name}}
			al.Spec.ArtistRef, al.Spec.Monitored = "savage", ptr.To(true)
			monitored, err := itemread.Monitored(context.Background(), c, al)
			require.NoError(t, err)
			phase, _ := rollup.LeafPhase(rollup.LeafInputs{Monitored: monitored, MetadataReady: true, Released: a.released, HasFile: a.hasFile, CutoffEvaluated: a.hasFile, CutoffMet: a.hasFile})
			out[a.name] = projection.LeafAvail(a.hasFile, ptr.Deref(al.Spec.Monitored, true), string(phase))
		}
		return out
	}

	off := tiles(false)
	assert.Equal(t, projection.Avail{Have: 1, Total: 1}, off["on-disk"], "on disk, not wanted")
	assert.Equal(t, projection.Avail{}, off["missing"], "an unmonitored artist's album is never missing")
	assert.Equal(t, projection.Avail{}, off["unreleased"])
	for name, a := range off {
		assert.False(t, a.Wanted, name)
		assert.Empty(t, a.Glyph(), name)
	}

	on := tiles(true)
	assert.Equal(t, projection.Avail{Have: 1, Total: 1, Wanted: true}, on["on-disk"])
	assert.Equal(t, projection.Avail{Missing: 1, Total: 1, Wanted: true}, on["missing"])
	assert.Equal(t, projection.Avail{Wanted: true}, on["unreleased"], "monitored, not released: not on the bar")
	assert.Equal(t, "missing", on["missing"].Glyph())

	// The artist's own card reads the rollup the controllers keep, which
	// counts its albums by the same gate; its flag is its want.
	card := projection.LibraryItem{Kind: commonv1.MediaKindArtist, ChildFileCount: 1, HasFile: true}
	assert.Equal(t, projection.Avail{Have: 1, Total: 1}, projection.Availability(card))
}
