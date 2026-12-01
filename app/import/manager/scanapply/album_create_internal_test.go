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

package scanapply

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// TestAnAlbumFoundOnDiskTwiceIsCreatedOnce: applyAlbum creates the album a
// scan found; a second find of the same album sends it nothing, so a
// person who monitored it since keeps it monitored. The album's apply
// used to send monitored: false again, which under static ownership is a
// write to the ui's field (the native-columns design, §3.2: an apply that
// finds a live row is judged by the table; this one only ever meant to
// create).
func TestAnAlbumFoundOnDiskTwiceIsCreatedOnce(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).Build()
	a := &Applier{Client: c}
	artist := &catalogv1alpha1.Artist{ObjectMeta: metav1.ObjectMeta{Name: "radiohead", Namespace: "music", UID: "uid-artist"}}
	item := &schema.ItemCreate{ReleaseGroupID: "b1392450-e666-3926-a536-22c65f834433"}

	require.NoError(t, a.applyAlbum(ctx, "music", "ok-computer", item, artist))
	var al catalogv1alpha1.Album
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "music", Name: "ok-computer"}, &al))
	require.NotNil(t, al.Spec.Monitored)
	assert.False(t, *al.Spec.Monitored, "found on disk: unmonitored")
	assert.Equal(t, "radiohead", al.Spec.ArtistRef)
	require.Len(t, al.OwnerReferences, 1)

	al.Spec.Monitored = new(true)
	require.NoError(t, c.Update(ctx, &al), "a person monitors it")

	require.NoError(t, a.applyAlbum(ctx, "music", "ok-computer", item, artist), "found again: no error")
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "music", Name: "ok-computer"}, &al))
	assert.True(t, *al.Spec.Monitored, "the second find sends it nothing")
}
