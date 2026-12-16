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

package collection_test

import (
	"context"
	"testing"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/app/import/controller/importlist/collection"
	"github.com/mediactl/clustarr/app/import/importliststate"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/k8s"
	plexcollection "github.com/mediactl/clustarr/pkg/plex/collection"
)

const ns = "clustarr-system"

type sections map[string]string

func (s sections) Section(_ context.Context, guid string) (string, error) { return s[guid], nil }

func TestAListKeepsACollectionOfItsTitlesInEachSection(t *testing.T) {
	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	il := &catalogv1.ImportList{}
	il.Namespace, il.Name, il.UID = ns, "best-of", types.UID("u-list")
	il.Spec.Kinds = []string{"movie", "series"}
	il.Spec.Collection = &catalogv1.ListCollection{Title: "Best of", Visibility: &catalogv1.PlexVisibility{Home: true}}
	contact := &catalogv1.Movie{}
	contact.Namespace, contact.Name = ns, "contact-1997"
	contact.Status.Metadata = &catalogv1.MovieMetadata{ExternalIDs: map[string]string{"plex": "5d7768ba96b655001fdc0408"}}
	unplaced := &catalogv1.Movie{}
	unplaced.Namespace, unplaced.Name = ns, "not-in-plex-yet"
	dark := &catalogv1.Series{}
	dark.Namespace, dark.Name = ns, "dark"
	dark.Status.Metadata = &catalogv1.SeriesMetadata{ExternalIDs: map[string]string{"plex": "5d9c086c46115600200aa2fe"}}
	other := &catalogv1.PlexCollection{}
	other.Namespace, other.Name = ns, "another-lists"
	other.Labels = map[string]string{clustarrv1.LabelOrigin: clustarrv1.OriginImportList, collection.LabelList: "u-other"}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(il, contact, unplaced, dark, other).Build()

	bus := membus.New(clockwork.NewFakeClock())
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	kv := bus.KV(events.BucketImportList)
	require.NoError(t, importliststate.SaveItems(t.Context(), kv, ns, "best-of", "movie", 0, []importliststate.StoredItem{
		{ObjectKind: "movie", ObjectName: "contact-1997"},
		{ObjectKind: "movie", ObjectName: "never-added", ListedOnly: true},
		{ObjectKind: "movie", ObjectName: "not-in-plex-yet"},
	}))
	require.NoError(t, importliststate.SaveItems(t.Context(), kv, ns, "best-of", "series", 0, []importliststate.StoredItem{
		{ObjectKind: "series", ObjectName: "dark"},
	}))
	r := &collection.Reconciler{Client: c, Items: kv, Placer: &plexcollection.Placer{Plex: sections{
		"plex://movie/5d7768ba96b655001fdc0408": "Movies",
		"plex://show/5d9c086c46115600200aa2fe":  "TV Shows",
	}}}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(il)}

	_, err = r.Reconcile(t.Context(), req)
	require.NoError(t, err)
	mine := func() map[string]catalogv1.PlexCollection {
		var l catalogv1.PlexCollectionList
		require.NoError(t, c.List(t.Context(), &l, client.MatchingLabels{collection.LabelList: "u-list"}))
		out := map[string]catalogv1.PlexCollection{}
		for _, pc := range l.Items {
			out[pc.Spec.Library] = pc
		}
		return out
	}
	got := mine()
	require.Len(t, got, 2)
	movies := got["Movies"]
	assert.Equal(t, "Best of", movies.Spec.Title)
	assert.Equal(t, catalogv1.PlexItemMovie, movies.Spec.ItemType)
	assert.Equal(t, []catalogv1.PlexMember{{Kind: "Movie", Name: "contact-1997"}}, movies.Spec.Members.Items,
		"never a title the library lacks or Plex holds in no section")
	require.Len(t, movies.OwnerReferences, 1)
	assert.Equal(t, types.UID("u-list"), movies.OwnerReferences[0].UID, "it goes with its list")
	assert.True(t, movies.Spec.Visibility.Home)
	assert.Equal(t, []catalogv1.PlexMember{{Kind: "Series", Name: "dark"}}, got["TV Shows"].Spec.Members.Items)

	il.Spec.Collection = nil
	require.NoError(t, c.Update(t.Context(), il))
	_, err = r.Reconcile(t.Context(), req)
	require.NoError(t, err)
	assert.Empty(t, mine(), "a list without spec.collection keeps none")
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(other), &catalogv1.PlexCollection{}), "another list's is its own")
}
