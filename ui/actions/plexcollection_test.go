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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/actions"
)

// plexActions are the actions over the data service, serving c in the
// namespace the collections and layouts are in; c's status is a
// subresource, as cluster-plex writes it.
func plexActions(t *testing.T, objs ...client.Object) (*actions.Actions, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithStatusSubresource(&catalogv1.PlexCollection{}, &catalogv1.PlexHubLayout{}).Build()
	data := datatest.Serve(t, c, datatest.Options{Namespace: "clustarr-system", Origin: actions.OriginUI})
	return (*actions.Actions)(nil).WithData(actions.DataOf(data)), c
}

func upSpec() catalogv1.PlexCollectionSpec {
	return catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "UP", ItemType: catalogv1.PlexItemMovie,
		Filter: &catalogv1.PlexFilter{Match: catalogv1.PlexMatchAny, Rules: []catalogv1.PlexFilterRule{
			{Field: "title", Operator: catalogv1.PlexOpIs, Value: "Seven Up!"},
			{Match: catalogv1.PlexMatchAll, Rules: []catalogv1.PlexCondition{
				{Field: "genre", Operator: catalogv1.PlexOpIs, Value: "Documentary"},
				{Field: "title", Operator: catalogv1.PlexOpContains, Value: "Up"},
			}},
		}},
	}
}

// settingsOf is a spec as the editor holds it: the message of its
// settings.
func settingsOf(spec catalogv1.PlexCollectionSpec) *pb.PlexCollection {
	return mapping.PlexCollections.Message(&catalogv1.PlexCollection{Spec: spec})
}

func getCollection(t *testing.T, c client.Client, name string) catalogv1.PlexCollection {
	t.Helper()
	var pc catalogv1.PlexCollection
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: "clustarr-system", Name: name}, &pc))
	return pc
}

// A collection is made with its settings alone, under the name given; a
// second of the name is a conflict.
func TestCreatePlexCollectionWritesTheSettingsAlone(t *testing.T) {
	a, c := plexActions(t)
	pc, err := a.CreatePlexCollection(t.Context(), "up", settingsOf(upSpec()))
	require.NoError(t, err)
	assert.Equal(t, "up", pc.GetId())
	got := getCollection(t, c, "up")
	assert.Equal(t, upSpec(), got.Spec)
	assert.Equal(t, catalogv1.PlexCollectionStatus{}, got.Status)
	_, err = a.CreatePlexCollection(t.Context(), "up", settingsOf(upSpec()))
	require.ErrorIs(t, err, actions.ErrConflict)
	_, err = a.CreatePlexCollection(t.Context(), "Not A Name", settingsOf(upSpec()))
	require.ErrorIs(t, err, actions.ErrInvalid)
}

func TestUpdatePlexCollectionReplacesTheWholeSpec(t *testing.T) {
	spec := upSpec()
	spec.Poster = &catalogv1.PlexImage{URL: "https://image.tmdb.org/t/p/original/a.jpg"}
	spec.Summary = ptr.To("Every Up film.")
	a, c := plexActions(t, &catalogv1.PlexCollection{ObjectMeta: meta("up", "clustarr-system"), Spec: spec})
	bumpGeneration(t, c, "up") // the apiserver's 1 on create
	read := getCollection(t, c, "up")

	// The poster and summary cleared in the editor: a merge of the
	// settings would leave them standing.
	edited := upSpec()
	edited.Title = "Up Series"
	require.NoError(t, a.UpdatePlexCollection(t.Context(), "up", read.Generation, settingsOf(edited)))
	got := getCollection(t, c, "up")
	assert.Equal(t, edited, got.Spec)
	assert.Nil(t, got.Spec.Poster)
	assert.Nil(t, got.Spec.Summary)
	require.ErrorIs(t, a.UpdatePlexCollection(t.Context(), "up", 0, settingsOf(edited)), actions.ErrInvalid, "no generation read")
}

func TestUpdatePlexCollectionRefusesAStaleRead(t *testing.T) {
	a, c := plexActions(t, &catalogv1.PlexCollection{ObjectMeta: meta("up", "clustarr-system"), Spec: upSpec()})
	bumpGeneration(t, c, "up") // the apiserver's 1 on create
	read := getCollection(t, c, "up")

	// Someone else's edit lands first. The apiserver moves the generation
	// with every spec change; the fake client does not, so the test does.
	other := upSpec()
	other.Title = "UP (theirs)"
	require.NoError(t, a.UpdatePlexCollection(t.Context(), "up", read.Generation, settingsOf(other)))
	bumpGeneration(t, c, "up")

	mine := upSpec()
	mine.Title = "UP (mine)"
	require.ErrorIs(t, a.UpdatePlexCollection(t.Context(), "up", read.Generation, settingsOf(mine)), actions.ErrConflict)
	assert.Equal(t, "UP (theirs)", getCollection(t, c, "up").Spec.Title)
}

// bumpGeneration does what the apiserver does on a spec change.
func bumpGeneration(t *testing.T, c client.Client, name string) {
	t.Helper()
	pc := getCollection(t, c, name)
	pc.Generation++
	require.NoError(t, c.Update(t.Context(), &pc))
}

// cluster-plex writes the status within seconds of every save and every
// 10 minutes; that moves the resourceVersion, never the generation, and
// must not refuse an edit.
func TestUpdatePlexCollectionIgnoresAStatusWrite(t *testing.T) {
	a, c := plexActions(t, &catalogv1.PlexCollection{ObjectMeta: meta("up", "clustarr-system"), Spec: upSpec()})
	bumpGeneration(t, c, "up") // the apiserver's 1 on create
	read := getCollection(t, c, "up")

	synced := read.DeepCopy()
	synced.Status.RatingKey = "26252"
	require.NoError(t, c.Status().Update(t.Context(), synced))
	now := getCollection(t, c, "up")
	require.NotEqual(t, read.ResourceVersion, now.ResourceVersion)

	edited := upSpec()
	edited.Title = "Up Series"
	require.NoError(t, a.UpdatePlexCollection(t.Context(), "up", read.Generation, settingsOf(edited)))
	assert.Equal(t, "Up Series", getCollection(t, c, "up").Spec.Title)
}

func TestDeletePlexCollection(t *testing.T) {
	a, c := plexActions(t, &catalogv1.PlexCollection{ObjectMeta: meta("up", "clustarr-system"), Spec: upSpec()})
	require.NoError(t, a.DeletePlexCollection(t.Context(), "up"))
	err := c.Get(t.Context(), client.ObjectKey{Namespace: "clustarr-system", Name: "up"}, &catalogv1.PlexCollection{})
	assert.True(t, apierrors.IsNotFound(err), "got %v", err)
	require.ErrorIs(t, a.DeletePlexCollection(t.Context(), "up"), actions.ErrNotFound)
}

func TestPlexCollectionName(t *testing.T) {
	for title, want := range map[string]string{
		"Anime Dubbed":                  "anime-dubbed",
		"UP":                            "up",
		"  Studio Ghibli: Essentials! ": "studio-ghibli-essentials",
		"Pokémon":                       "pokemon",
		"80s -- Action":                 "80s-action",
	} {
		assert.Equal(t, want, actions.PlexCollectionName(title), title)
	}
	long := actions.PlexCollectionName("A Very Long Collection Title That Keeps Going Well Past What A Name May Hold")
	assert.LessOrEqual(t, len(long), 63)
	assert.NotEqual(t, '-', rune(long[len(long)-1]))
	// A title with no Latin letter or digit is named by its hash.
	for _, title := range []string{"!!!", "ポケモン", "東京"} {
		name := actions.PlexCollectionName(title)
		assert.Regexp(t, `^collection-[0-9a-f]{10}$`, name, title)
		assert.Equal(t, name, actions.PlexCollectionName(title), "the same title, the same name")
	}
	assert.NotEqual(t, actions.PlexCollectionName("ポケモン"), actions.PlexCollectionName("東京"))
}

// A recommended collection's declaration for each person is not on the
// editor's form: an edit of the collection keeps it.
func TestUpdatePlexCollectionKeepsWhatTheFormDoesNotShow(t *testing.T) {
	spec := catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "For you", ItemType: catalogv1.PlexItemMovie,
		Recommended: &catalogv1.PlexRecommended{Everyone: true, Rows: 3, Prompt: "old"},
	}
	a, c := plexActions(t, &catalogv1.PlexCollection{ObjectMeta: meta("foryou", "clustarr-system"), Spec: spec})
	bumpGeneration(t, c, "foryou")
	read := getCollection(t, c, "foryou")

	// The form posts what it shows: no rows, no everyone.
	edited := spec
	edited.Title = "For you, edited"
	edited.Recommended = &catalogv1.PlexRecommended{Prompt: "new"}
	require.NoError(t, a.UpdatePlexCollection(t.Context(), "foryou", read.Generation, settingsOf(edited)))
	got := getCollection(t, c, "foryou")
	assert.Equal(t, "For you, edited", got.Spec.Title)
	assert.Equal(t, &catalogv1.PlexRecommended{Everyone: true, Rows: 3, Prompt: "new"}, got.Spec.Recommended)
}

// The Users page's save names the defaults alone: a sharing that adopts
// the server's shares, or shares with the owner's Plex Home, still does
// after it, and after an app password reset.
func TestUpdatePlexSharingKeepsAdopt(t *testing.T) {
	a, c := plexActions(t, &catalogv1.PlexSharing{ObjectMeta: meta("plex", "clustarr-system"), Spec: catalogv1.PlexSharingSpec{Adopt: true, ShareHome: true, OPDSGeneration: 2}})
	key := client.ObjectKey{Namespace: "clustarr-system", Name: "plex"}
	var ps catalogv1.PlexSharing
	require.NoError(t, c.Get(t.Context(), key, &ps))
	ps.Generation = 1 // the apiserver's 1 on create
	require.NoError(t, c.Update(t.Context(), &ps))

	require.NoError(t, a.UpdatePlexSharing(t.Context(), "plex", 1, &pb.PlexShare{AllowDownloads: true}))
	require.NoError(t, c.Get(t.Context(), key, &ps))
	assert.True(t, ps.Spec.Adopt, "adopt survives a defaults save")
	assert.True(t, ps.Spec.ShareHome, "shareHome survives a defaults save")
	assert.True(t, ps.Spec.Defaults.AllowDownloads)
	assert.EqualValues(t, 2, ps.Spec.OPDSGeneration)

	require.NoError(t, a.ResetAppPassword(t.Context(), ""))
	require.NoError(t, c.Get(t.Context(), key, &ps))
	assert.True(t, ps.Spec.Adopt, "adopt survives an app password reset")
	assert.True(t, ps.Spec.ShareHome, "shareHome survives an app password reset")
	assert.EqualValues(t, 3, ps.Spec.OPDSGeneration)
}
