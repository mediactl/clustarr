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

package projection

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/pipeline"
)

// An artist's bar agrees with its albums' tiles (the designer's
// availability round, 2026-11-28: the grid read 21 Savage as nothing
// missing while its page showed four albums missing): its missing and
// in-flight albums are counted as each album's tile reads itself
// (LeafAvail), whatever the rollup says, an unreleased album never
// missing; and the artist is wanted while any album is monitored, though
// it follows no new releases itself.
func TestAnArtistsBarAgreesWithItsAlbumTiles(t *testing.T) {
	off, on := false, true
	artist := &catalogv1.Artist{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "savage", UID: "a"}}
	artist.Spec.Monitored = &off
	artist.Status.AlbumCount, artist.Status.AlbumFileCount = 4, 1
	album := func(name string, mon *bool, phase commonv1.LeafPhase, file bool) *catalogv1.Album {
		al := &catalogv1.Album{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: name, UID: types.UID(name)}}
		al.Spec.ArtistRef, al.Spec.Monitored, al.Status.Phase, al.Status.HasFile = "savage", mon, phase, file
		return al
	}
	albums := []*catalogv1.Album{
		album("on-disk", &on, commonv1.LeafPhaseImported, true),
		album("missing", &on, commonv1.LeafPhaseWanted, false),
		album("unwanted", &off, commonv1.LeafPhaseUnmonitored, false),
		album("unreleased", &on, commonv1.LeafPhaseUnavailable, false),
	}
	items := []client.Object{artist}
	entries := []pipeline.Entry{{Ref: types.NamespacedName{Namespace: "media", Name: "savage"}, Kind: commonv1.MediaKindArtist, Title: "Savage"}}
	var tiles Avail
	for _, al := range albums {
		items = append(items, al)
		entries = append(entries, pipeline.Entry{Ref: types.NamespacedName{Namespace: "media", Name: al.Name}, Kind: commonv1.MediaKindAlbum})
		a := LeafAvail(al.Status.HasFile, monitoredOrDefault(al.Spec.Monitored), string(al.Status.Phase))
		tiles.Have, tiles.Flight, tiles.Missing = tiles.Have+a.Have, tiles.Flight+a.Flight, tiles.Missing+a.Missing
	}

	var got *LibraryItem
	lib := buildLibraryItems(items, entries, nil, nil)
	for i := range lib {
		if lib[i].Kind == commonv1.MediaKindArtist {
			got = &lib[i]
		}
	}
	require.NotNil(t, got)
	a := Availability(*got)
	assert.Equal(t, tiles.Have, a.Have, "on disk: the albums' tiles")
	assert.Equal(t, tiles.Missing, a.Missing, "missing: the albums' tiles")
	assert.Equal(t, int32(1), a.Missing, "the monitored, released album without a file; never the unreleased one")
	assert.Equal(t, int32(4), a.Total)
	assert.True(t, a.Wanted, "an album is monitored")
	assert.Equal(t, "missing", a.Glyph())
}
