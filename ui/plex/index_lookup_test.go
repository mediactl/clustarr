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

package plex_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui/plex"
)

// Without the music switch the music lookups answer nothing, whatever the
// library holds: a provider whose roots are on over an index built without
// music (the flag's two halves disagreeing) answers "not found" for every
// music route, and with it the same request is answered.
func TestTheIndexAnswersNoMusicWithoutItsSwitch(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(musicObjects()...).Build()
	for music, want := range map[bool]int{false: http.StatusNotFound, true: http.StatusOK} {
		h := plex.Handler(plex.Options{
			ExternalURL:   externalURLFixture,
			MusicProvider: true,
			Index:         indexOver(t, c, indexOptions{Music: music}),
		})
		rec := getJSON(t, h, "/plex/music/library/metadata/"+artistUID)
		assert.Equal(t, want, rec.Code, "music %v: %s", music, rec.Body.String())
	}
}

// A Plex id two collections claim names neither: the provider never
// guesses, so the collection is not found by it.
func TestAPlexIDTwoCollectionsClaimNamesNone(t *testing.T) {
	const shared = "5d776b59ad5437001f79c6f8"
	movie := func(name, uid string, tmdb int64) client.Object {
		return &catalogv1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID(uid)},
			Status: catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{
				Title: name, Year: 2000,
				Collection: &catalogv1.CollectionRef{TmdbID: tmdb, Name: name + " Collection", PlexID: shared},
			}},
		}
	}
	h := collectionHandler(t, true,
		movie("one", "c0000000-0000-0000-0000-000000000001", 1),
		movie("two", "c0000000-0000-0000-0000-000000000002", 2))
	require.Equal(t, http.StatusNotFound, getJSON(t, h, "/plex/movies/library/collections/"+shared).Code)
	require.Equal(t, http.StatusOK, getJSON(t, h, "/plex/movies/library/collections/tmdb-collection-1").Code,
		"each is still found by its TMDB id")
}
