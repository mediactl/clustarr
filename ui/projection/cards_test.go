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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui/projection"
)

// cardsOf runs a projection over objs in namespace media until it has n
// cards, and answers them by name.
func cardsOf(t *testing.T, n int, objs ...client.Object) map[string]projection.LibraryItem {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(objs...).Build()
	proj := projectionOver(t, c, "media", time.Hour)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() { _ = proj.Run(ctx) }()
	var items []projection.LibraryItem
	require.Eventually(t, func() bool { items = proj.Library(ctx); return len(items) == n }, 5*time.Second, 5*time.Millisecond)
	out := map[string]projection.LibraryItem{}
	for _, it := range items {
		out[it.Ref.Name] = it
	}
	return out
}

// A removal asked of an item says whether it takes the files. (A movie's
// file facts are its status', which the movie controller keeps from the
// file it names: pkg/data/cards and the controller's envtest.)
func TestAMovieCardReadsItsRemoval(t *testing.T) {
	heat := &catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: "media", UID: "heat-uid"}}
	ronin := &catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{
		Name: "ronin", Namespace: "media", UID: "ronin-uid",
		Annotations: map[string]string{catalogv1.AnnotationDelete: catalogv1.DeleteFiles},
	}}
	thief := &catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{
		Name: "thief", Namespace: "media", UID: "thief-uid",
		Annotations: map[string]string{catalogv1.AnnotationDelete: catalogv1.DeleteRecords},
	}}
	cards := cardsOf(t, 3, heat, ronin, thief)
	assert.Equal(t, "files", cards["ronin"].DeleteMode)
	assert.Equal(t, "records", cards["thief"].DeleteMode)
	assert.Empty(t, cards["heat"].DeleteMode)
}
