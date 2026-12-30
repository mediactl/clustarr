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
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/actions"
)

const hubNS = "clustarr-system"

func builtin(id, title string, rec, home, friends bool) catalogv1.PlexHubStatus {
	return catalogv1.PlexHubStatus{
		Identifier: id, Title: title, Kind: catalogv1.PlexHubBuiltin,
		LibraryRecommended: rec, Home: home, FriendsHome: friends,
	}
}

// plexHubs is a movie library as Plex reports it: three built-in hubs, a
// collection a resource holds (pixar) and one none does (A24).
func plexHubs() []catalogv1.PlexHubStatus {
	return []catalogv1.PlexHubStatus{
		builtin("movie.recentlyreleased", "Recently Released Movies", true, true, false),
		builtin("movie.genre", "Top Movies in (Genre)", true, false, false),
		{Identifier: "custom.collection.1.77", Title: "Pixar", Kind: catalogv1.PlexHubCollection, Collection: "pixar", RatingKey: "77", LibraryRecommended: true},
		{Identifier: "custom.collection.1.78", Title: "A24", Kind: catalogv1.PlexHubCollection, RatingKey: "78", Home: true},
		builtin("movie.seasonal", "Seasonal Movies", false, false, true),
	}
}

func hubLayout(spec []catalogv1.PlexHubEntry, status []catalogv1.PlexHubStatus) *catalogv1.PlexHubLayout {
	return &catalogv1.PlexHubLayout{
		ObjectMeta: metav1.ObjectMeta{Namespace: hubNS, Name: "movies", Generation: 1},
		Spec:       catalogv1.PlexHubLayoutSpec{Library: "Movies", Hubs: spec},
		Status:     catalogv1.PlexHubLayoutStatus{Hubs: status},
	}
}

// msgOf is a layout as the data service answers it.
func msgOf(l *catalogv1.PlexHubLayout) *pb.PlexHubLayout { return mapping.PlexHubLayouts.Message(l) }

// plain is entries as the custom resource spells them, to compare.
func plain(entries []*pb.PlexHubEntry) []catalogv1.PlexHubEntry {
	out := make([]catalogv1.PlexHubEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, catalogv1.PlexHubEntry{
			Identifier: e.GetIdentifier(), Collection: e.GetCollection(), CollectionTitle: e.GetCollectionTitle(),
			Recommended:        e.GetRecommended(),
			LibraryRecommended: e.GetLibraryRecommended(), Home: e.GetHome(), FriendsHome: e.GetFriendsHome(),
		})
	}
	return out
}

func refs(entries []*pb.PlexHubEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, actions.HubRefOf(e).Key())
	}
	return out
}

func TestHubRowsAreTheSpecThenTheUnlistedPlexHubs(t *testing.T) {
	l := hubLayout([]catalogv1.PlexHubEntry{
		{CollectionTitle: "A24", Home: false, LibraryRecommended: true},
		{Identifier: "movie.genre"},
		{Collection: "ghibli", Home: true},
	}, plexHubs())
	rows := actions.HubRows(msgOf(l))
	var keys []string
	for _, r := range rows {
		keys = append(keys, r.Ref.Key())
	}
	assert.Equal(t, []string{"title:A24", "id:movie.genre", "col:ghibli", "id:movie.recentlyreleased", "col:pixar", "id:movie.seasonal"}, keys)

	assert.True(t, rows[0].Listed)
	assert.Equal(t, "A24", rows[0].Title)
	assert.Equal(t, pb.PlexHubKind_PLEX_HUB_KIND_COLLECTION, rows[0].Kind)
	assert.True(t, rows[0].LibraryRecommended, "a listed hub shows the spec's flags")
	assert.False(t, rows[0].Home)
	assert.True(t, rows[0].InPlex)

	assert.Equal(t, "Top Movies in (Genre)", rows[1].Title)
	assert.Equal(t, pb.PlexHubKind_PLEX_HUB_KIND_BUILTIN, rows[1].Kind)

	assert.Equal(t, "ghibli", rows[2].Title, "a collection Plex has no hub for yet is titled by its name")
	assert.False(t, rows[2].InPlex)
	assert.Equal(t, pb.PlexHubKind_PLEX_HUB_KIND_COLLECTION, rows[2].Kind)

	assert.False(t, rows[3].Listed)
	assert.True(t, rows[3].Home, "an unlisted hub shows Plex's flags")
}

func TestHubRowsOfNoLayout(t *testing.T) {
	assert.Empty(t, actions.HubRows(nil))
}

func TestHubRefKeysRoundTrip(t *testing.T) {
	for _, r := range []actions.HubRef{{Identifier: "movie.genre"}, {Collection: "pixar"}, {CollectionTitle: "A24: the films"}, {Recommended: true}} {
		got, err := actions.ParseHubRef(r.Key())
		require.NoError(t, err)
		assert.Equal(t, r, got)
	}
	for _, bad := range []string{"", "movie.genre", "id:", "nope:x", "group:", "group:other"} {
		_, err := actions.ParseHubRef(bad)
		assert.ErrorIs(t, err, actions.ErrInvalid, bad)
	}
}

func TestAFlagOnAnUnlistedHubMaterialisesTheOrderUpToIt(t *testing.T) {
	l := hubLayout(nil, plexHubs())
	got, err := actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubSetFlag, Ref: actions.HubRef{Collection: "pixar"}, Flag: actions.HubFlagHome, On: true})
	require.NoError(t, err)
	assert.Equal(t, []catalogv1.PlexHubEntry{
		{Identifier: "movie.recentlyreleased", LibraryRecommended: true, Home: true},
		{Identifier: "movie.genre", LibraryRecommended: true},
		{Collection: "pixar", LibraryRecommended: true, Home: true},
	}, plain(got), "the hubs before it keep their place and flags; those after stay Plex's")
}

func TestAFlagOnAListedHubChangesThatEntryAlone(t *testing.T) {
	l := hubLayout([]catalogv1.PlexHubEntry{{Identifier: "movie.genre", LibraryRecommended: true}, {CollectionTitle: "A24", Home: true}}, plexHubs())
	read := msgOf(l)
	got, err := actions.EditHubs(read, actions.HubEdit{Op: actions.HubSetFlag, Ref: actions.HubRef{Identifier: "movie.genre"}, Flag: actions.HubFlagLibraryRecommended, On: false})
	require.NoError(t, err)
	assert.Equal(t, []catalogv1.PlexHubEntry{{Identifier: "movie.genre"}, {CollectionTitle: "A24", Home: true}}, plain(got))
	assert.True(t, read.GetHubs()[0].GetLibraryRecommended(), "the layout read is not changed")
}

func TestAFlagOnACollectionWithNoHubAddsItLast(t *testing.T) {
	l := hubLayout(nil, plexHubs())
	got, err := actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubSetFlag, Ref: actions.HubRef{Collection: "ghibli"}, Flag: actions.HubFlagFriendsHome, On: true})
	require.NoError(t, err)
	require.Len(t, got, 6)
	assert.Equal(t, []string{"id:movie.recentlyreleased", "id:movie.genre", "col:pixar", "title:A24", "id:movie.seasonal", "col:ghibli"}, refs(got))
	assert.Equal(t, catalogv1.PlexHubEntry{Collection: "ghibli", FriendsHome: true}, plain(got)[5])

	_, err = actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubSetFlag, Ref: actions.HubRef{Identifier: "movie.unknown"}, Flag: actions.HubFlagHome, On: true})
	assert.ErrorIs(t, err, actions.ErrInvalid, "a built-in hub Plex does not report cannot be invented")
	_, err = actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubSetFlag, Ref: actions.HubRef{Collection: "pixar"}, Flag: "everywhere", On: true})
	assert.ErrorIs(t, err, actions.ErrInvalid)
}

func TestMoveMaterialisesAsFarAsItReaches(t *testing.T) {
	// Spec lists A24 alone; the rows are A24, recentlyreleased, genre,
	// pixar, seasonal.
	l := hubLayout([]catalogv1.PlexHubEntry{{CollectionTitle: "A24", Home: true}}, plexHubs())

	down, err := actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubMove, Ref: actions.HubRef{CollectionTitle: "A24"}, To: 1})
	require.NoError(t, err)
	assert.Equal(t, []string{"id:movie.recentlyreleased", "title:A24"}, refs(down))

	up, err := actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubMove, Ref: actions.HubRef{Collection: "pixar"}, To: 0})
	require.NoError(t, err)
	assert.Equal(t, []string{"col:pixar", "title:A24", "id:movie.recentlyreleased", "id:movie.genre"}, refs(up))
	assert.True(t, up[0].GetLibraryRecommended(), "it keeps Plex's flags")

	last, err := actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubMove, Ref: actions.HubRef{CollectionTitle: "A24"}, To: 99})
	require.NoError(t, err)
	assert.Equal(t, []string{"id:movie.recentlyreleased", "id:movie.genre", "col:pixar", "id:movie.seasonal", "title:A24"}, refs(last), "a position past the end is the end")

	same, err := actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubMove, Ref: actions.HubRef{CollectionTitle: "A24"}, To: -3})
	require.NoError(t, err)
	assert.Equal(t, []string{"title:A24"}, refs(same))

	_, err = actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubMove, Ref: actions.HubRef{Identifier: "nope"}, To: 0})
	assert.ErrorIs(t, err, actions.ErrInvalid)
}

func TestAddACollectionHub(t *testing.T) {
	l := hubLayout([]catalogv1.PlexHubEntry{{Identifier: "movie.genre"}}, plexHubs())
	got, err := actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubAdd, Ref: actions.HubRef{Collection: "ghibli"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"id:movie.genre", "id:movie.recentlyreleased", "col:pixar", "title:A24", "id:movie.seasonal", "col:ghibli"}, refs(got),
		"the whole order is kept and the collection comes last")
	assert.Equal(t, catalogv1.PlexHubEntry{Collection: "ghibli", LibraryRecommended: true}, plain(got)[5], "a new hub starts on Library Recommended")

	// One Plex already shows as a hub is listed where it is, with its flags.
	got, err = actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubAdd, Ref: actions.HubRef{Collection: "pixar"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"id:movie.genre", "id:movie.recentlyreleased", "col:pixar"}, refs(got))

	_, err = actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubAdd, Ref: actions.HubRef{Identifier: "movie.genre"}})
	assert.ErrorIs(t, err, actions.ErrInvalid, "only a collection is added")
}

func TestRemoveDropsAListedEntry(t *testing.T) {
	l := hubLayout([]catalogv1.PlexHubEntry{{Identifier: "movie.genre"}, {Collection: "pixar"}}, plexHubs())
	got, err := actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubRemove, Ref: actions.HubRef{Identifier: "movie.genre"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"col:pixar"}, refs(got))

	_, err = actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubRemove, Ref: actions.HubRef{Identifier: "movie.seasonal"}})
	assert.ErrorIs(t, err, actions.ErrInvalid, "an unlisted hub is not removed")
}

func TestALayoutListsAtMostAHundredHubs(t *testing.T) {
	var status []catalogv1.PlexHubStatus
	for i := range 120 {
		status = append(status, builtin(fmt.Sprintf("movie.hub%d", i), "", false, false, false))
	}
	l := hubLayout(nil, status)
	_, err := actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubSetFlag, Ref: actions.HubRef{Identifier: "movie.hub110"}, Flag: actions.HubFlagHome, On: true})
	assert.ErrorIs(t, err, actions.ErrInvalid)
	got, err := actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubSetFlag, Ref: actions.HubRef{Identifier: "movie.hub99"}, Flag: actions.HubFlagHome, On: true})
	require.NoError(t, err)
	assert.Len(t, got, 100)
}

func TestPlexHubLayoutName(t *testing.T) {
	assert.Equal(t, "movies", actions.PlexHubLayoutName("Movies"))
	assert.Equal(t, "tv-shows", actions.PlexHubLayoutName("TV Shows"))
	assert.Regexp(t, `^hubs-[0-9a-f]{10}$`, actions.PlexHubLayoutName("映画"))
}

// hubActions are the actions over the data service serving objs, which
// asks the time of now.
func hubActions(t *testing.T, now time.Time, objs ...client.Object) (*actions.Actions, client.Client) {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(catalogScheme(t)).WithObjects(objs...).
		WithStatusSubresource(&catalogv1.PlexHubLayout{}).Build()
	data := datatest.Serve(t, c, datatest.Options{Namespace: hubNS, Origin: actions.OriginUI, Now: func() time.Time { return now }})
	return (*actions.Actions)(nil).WithData(actions.DataOf(data)), c
}

func getLayout(t *testing.T, c client.Client, name string) catalogv1.PlexHubLayout {
	t.Helper()
	var got catalogv1.PlexHubLayout
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: hubNS, Name: name}, &got))
	return got
}

func TestEditPlexHubLayoutCreatesTheLayoutOnFirstWrite(t *testing.T) {
	a, c := hubActions(t, time.Now())
	made, err := a.EditPlexHubLayout(t.Context(), "tv-shows", "TV Shows", actions.HubEdit{Op: actions.HubEnsure})
	require.NoError(t, err)
	assert.Equal(t, "TV Shows", made.GetLibrary())
	got := getLayout(t, c, "tv-shows")
	assert.Equal(t, catalogv1.PlexHubLayoutSpec{Library: "TV Shows"}, got.Spec)
	assert.Equal(t, catalogv1.PlexHubLayoutStatus{}, got.Status)

	// A collection's switch before cluster-plex reported anything.
	_, err = a.EditPlexHubLayout(t.Context(), "movies", "Movies",
		actions.HubEdit{Op: actions.HubSetFlag, Ref: actions.HubRef{Collection: "pixar"}, Flag: actions.HubFlagHome, On: true})
	require.NoError(t, err)
	assert.Equal(t, []catalogv1.PlexHubEntry{{Collection: "pixar", Home: true}}, getLayout(t, c, "movies").Spec.Hubs)

	_, err = a.EditPlexHubLayout(t.Context(), "music", "", actions.HubEdit{Op: actions.HubEnsure})
	assert.ErrorIs(t, err, actions.ErrInvalid, "a new layout needs its library")
}

func TestEditPlexHubLayoutWritesTheHubsAlone(t *testing.T) {
	l := hubLayout(nil, plexHubs())
	l.Annotations = map[string]string{"example.com/kept": "yes"}
	a, c := hubActions(t, time.Now(), l)
	left, err := a.EditPlexHubLayout(t.Context(), "movies", "Movies",
		actions.HubEdit{Op: actions.HubMove, Ref: actions.HubRef{Identifier: "movie.genre"}, To: 0})
	require.NoError(t, err)
	assert.Equal(t, []string{"id:movie.genre", "id:movie.recentlyreleased"}, refs(left.GetHubs()), "the layout as written comes back")
	assert.Len(t, left.GetState().GetHubs(), len(plexHubs()))
	got := getLayout(t, c, "movies")
	assert.Equal(t, []string{"id:movie.genre", "id:movie.recentlyreleased"}, refs(msgOf(&got).GetHubs()))
	assert.Equal(t, "Movies", got.Spec.Library)
	assert.Equal(t, plexHubs(), got.Status.Hubs, "status is cluster-plex's")
	assert.Equal(t, "yes", got.Annotations["example.com/kept"])

	// Ensuring a layout that exists writes nothing.
	_, err = a.EditPlexHubLayout(t.Context(), "movies", "Movies", actions.HubEdit{Op: actions.HubEnsure})
	require.NoError(t, err)
	assert.Equal(t, got.ResourceVersion, getLayout(t, c, "movies").ResourceVersion)
}

// An edit reads the layout as it now stands -- the data service's, not
// the page's read of it -- so two quick edits build on one another; the
// write is held to the generation that read found.
func TestEditPlexHubLayoutBuildsOnTheLayoutAsItStands(t *testing.T) {
	l := hubLayout([]catalogv1.PlexHubEntry{{Identifier: "movie.genre"}}, plexHubs())
	a, c := hubActions(t, time.Now(), l)
	other := getLayout(t, c, "movies")
	other.Spec.Hubs = []catalogv1.PlexHubEntry{{Collection: "pixar"}}
	other.Generation++
	require.NoError(t, c.Update(t.Context(), &other))
	_, err := a.EditPlexHubLayout(t.Context(), "movies", "Movies", actions.HubEdit{Op: actions.HubRemove, Ref: actions.HubRef{Collection: "pixar"}})
	require.NoError(t, err)
	assert.Empty(t, getLayout(t, c, "movies").Spec.Hubs)
}

func TestResetPlexHubLayoutSetsTheNonceAndClearsTheHubs(t *testing.T) {
	at := time.Date(2026, 11, 16, 20, 30, 0, 0, time.UTC)
	a, c := hubActions(t, at, hubLayout([]catalogv1.PlexHubEntry{{Identifier: "movie.genre"}}, plexHubs()))
	before := getLayout(t, c, "movies")
	require.NoError(t, a.ResetPlexHubLayout(t.Context(), "movies", "Movies"))
	got := getLayout(t, c, "movies")
	assert.Equal(t, "2026-11-16T20:30:00Z", got.Annotations[catalogv1.AnnotationPlexHubsReset])
	assert.Empty(t, got.Spec.Hubs)
	assert.Equal(t, "Movies", got.Spec.Library)
	assert.NotEqual(t, before.ResourceVersion, got.ResourceVersion)
	assert.Equal(t, "2026-11-16T20:30:00Z", msgOf(&got).GetState().GetResetRequested(), "the message says the reset was asked")

	// A library with no layout yet gets one carrying the request.
	require.NoError(t, a.ResetPlexHubLayout(t.Context(), "tv-shows", "TV Shows"))
	tv := getLayout(t, c, "tv-shows")
	assert.Equal(t, "2026-11-16T20:30:00Z", tv.Annotations[catalogv1.AnnotationPlexHubsReset])
	assert.Equal(t, "TV Shows", tv.Spec.Library)
}

func catalogScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	return scheme
}

// The sample decodes strictly into the API, names each hub one way and
// once (the CRD's CEL rules, which no unit test compiles), and edits as
// any layout does.
func TestThePlexHubLayoutSampleDecodes(t *testing.T) {
	raw, err := os.ReadFile("../../config/samples/catalog_v1alpha1_plexhublayout_movies.yaml")
	require.NoError(t, err)
	var l catalogv1.PlexHubLayout
	require.NoError(t, yaml.UnmarshalStrict(raw, &l))
	assert.Equal(t, "PlexHubLayout", l.Kind)
	assert.Equal(t, actions.PlexHubLayoutName(l.Spec.Library), l.Name, "named as the ui names a library's layout")
	require.NotEmpty(t, l.Spec.Hubs)
	seen := map[string]bool{}
	for _, h := range l.Spec.Hubs {
		set := 0
		for _, v := range []string{h.Identifier, h.Collection, h.CollectionTitle} {
			if v != "" {
				set++
			}
		}
		if h.Recommended {
			set++
			assert.False(t, h.LibraryRecommended || h.Home || h.FriendsHome, "the recommended entry gives a place only: %+v", h)
		}
		assert.Equal(t, 1, set, "%+v", h)
		key := actions.HubRefOf(&pb.PlexHubEntry{Identifier: h.Identifier, Collection: h.Collection, CollectionTitle: h.CollectionTitle, Recommended: h.Recommended}).Key()
		assert.False(t, seen[key], key)
		seen[key] = true
	}
	assert.True(t, seen[actions.HubRef{Recommended: true}.Key()], "the sample shows the recommended entry")
	msg := msgOf(&l)
	_, err = actions.EditHubs(msg, actions.HubEdit{Op: actions.HubMove, Ref: actions.HubRefOf(msg.GetHubs()[0]), To: 1})
	assert.NoError(t, err)
}

// editedBetween is a client on which someone else's edit of every layout
// lands between the action's read of it and its write: each Get after the
// first sees the generation moved on.
type editedBetween struct {
	client.Client
	reads int
}

func (c *editedBetween) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := c.Client.Get(ctx, key, obj, opts...); err != nil {
		return err
	}
	if l, ok := obj.(*catalogv1.PlexHubLayout); ok {
		c.reads++
		if c.reads > 1 {
			l.Generation++
		}
	}
	return nil
}

// An edit is held to the generation of the layout it read: one edited
// between the read and the write is a conflict, and nothing is written.
func TestEditPlexHubLayoutRefusesALayoutEditedBetweenItsReadAndItsWrite(t *testing.T) {
	c := &editedBetween{Client: fake.NewClientBuilder().WithScheme(catalogScheme(t)).
		WithObjects(hubLayout([]catalogv1.PlexHubEntry{{Identifier: "movie.genre"}}, plexHubs())).
		WithStatusSubresource(&catalogv1.PlexHubLayout{}).Build()}
	data := datatest.Serve(t, c, datatest.Options{Namespace: hubNS, Origin: actions.OriginUI})
	a := (*actions.Actions)(nil).WithData(actions.DataOf(data))
	_, err := a.EditPlexHubLayout(t.Context(), "movies", "Movies", actions.HubEdit{Op: actions.HubRemove, Ref: actions.HubRef{Identifier: "movie.genre"}})
	require.ErrorIs(t, err, actions.ErrConflict)
	assert.Equal(t, []catalogv1.PlexHubEntry{{Identifier: "movie.genre"}}, getLayout(t, c.Client, "movies").Spec.Hubs)
}

// layoutIn is a layout of library whose Ready condition cluster-plex wrote
// as status for reason.
func layoutIn(name, library string, status metav1.ConditionStatus, reason string) *catalogv1.PlexHubLayout {
	return &catalogv1.PlexHubLayout{
		Namespace: hubNS, Name: name, Generation: 1,
		Spec: catalogv1.PlexHubLayoutSpec{Library: library},
		Status: catalogv1.PlexHubLayoutStatus{ObservedGeneration: 1, Conditions: []metav1.Condition{{
			Type: catalogv1.PlexHubLayoutConditionReady, Status: status, Reason: reason, Message: reason, LastTransitionTime: metav1.Now(),
		}}},
	}
}

// TestOnlyALayoutThatChangesNothingInPlexIsDeleted: a layout cluster-plex
// holds in conflict with an older one of its library, or for a library
// Plex does not hold by its title, is deleted; one Plex holds, or one an
// edit can mend, is refused and stays. Falsify by deleting whatever the
// reason.
func TestOnlyALayoutThatChangesNothingInPlexIsDeleted(t *testing.T) {
	a, c := hubActions(t, time.Now(),
		layoutIn("movies", "Movies", metav1.ConditionTrue, "Synced"),
		layoutIn("clustarr-movies", "Clustarr Movies", metav1.ConditionFalse, actions.HubLayoutConflict),
		layoutIn("music", "Music", metav1.ConditionFalse, actions.HubLayoutLibraryNotFound),
		layoutIn("tv-shows", "TV Shows", metav1.ConditionFalse, "CollectionNotReady"),
	)
	for _, name := range []string{"movies", "tv-shows"} {
		require.ErrorIs(t, a.DeletePlexHubLayout(t.Context(), name), actions.ErrInvalid, name)
		getLayout(t, c, name)
	}
	for _, name := range []string{"clustarr-movies", "music"} {
		require.NoError(t, a.DeletePlexHubLayout(t.Context(), name), name)
		err := c.Get(t.Context(), client.ObjectKey{Namespace: hubNS, Name: name}, &catalogv1.PlexHubLayout{})
		assert.True(t, apierrors.IsNotFound(err), "%s is gone: %v", name, err)
	}
	assert.ErrorIs(t, a.DeletePlexHubLayout(t.Context(), "nope"), actions.ErrNotFound)
}

// TestAFormerLibraryTitleIsNeverLaidOut: with the chart's former titles,
// a library's old title reads as the one it became, without case, and an
// edit or a reset naming it is refused before any layout is made: a
// layout under it is a second one of a library already laid out
// (2026-12-03, PlexHubLayout clustarr-movies). Falsify by not refusing.
func TestAFormerLibraryTitleIsNeverLaidOut(t *testing.T) {
	a, c := hubActions(t, time.Now())
	a.WithFormerLibraries(map[string]string{"Clustarr Movies": "Movies"})
	now, former := a.LibraryTitle("clustarr movies")
	assert.Equal(t, "Movies", now)
	assert.True(t, former)
	now, former = a.LibraryTitle("Movies")
	assert.Equal(t, "Movies", now)
	assert.False(t, former)

	_, err := a.EditPlexHubLayout(t.Context(), "clustarr-movies", "Clustarr Movies",
		actions.HubEdit{Op: actions.HubSetFlag, Ref: actions.HubRef{Collection: "the-up-series"}, Flag: actions.HubFlagHome, On: true})
	require.ErrorIs(t, err, actions.ErrInvalid)
	require.ErrorContains(t, err, `lay out the hubs of "Movies"`)
	require.ErrorIs(t, a.ResetPlexHubLayout(t.Context(), "clustarr-movies", "Clustarr Movies"), actions.ErrInvalid)
	var made catalogv1.PlexHubLayoutList
	require.NoError(t, c.List(t.Context(), &made))
	assert.Empty(t, made.Items, "no layout was made")

	_, err = a.EditPlexHubLayout(t.Context(), "movies", "Movies", actions.HubEdit{Op: actions.HubEnsure})
	require.NoError(t, err, "the library's own title is laid out")
}

// recommendedHubs is plexHubs with the recommender's hubs after them, as
// Plex has them until a layout places them: one person's own and its row,
// each on the owner's Home, and another person's, on shared Homes.
func recommendedHubs() []catalogv1.PlexHubStatus {
	rec := func(rk, name, title string, lib, home, friends bool) catalogv1.PlexHubStatus {
		return catalogv1.PlexHubStatus{
			Identifier: "custom.collection.1." + rk, Title: title, Kind: catalogv1.PlexHubCollection,
			Collection: name, RatingKey: rk, Recommended: true,
			LibraryRecommended: lib, Home: home, FriendsHome: friends,
		}
	}
	return append(plexHubs(),
		rec("90", "recommended-movies-1", "Recommended Movies for A", true, true, false),
		rec("91", "recommended-movies-1-next", "Up next (A)", true, true, false),
		rec("92", "recommended-movies-2", "Recommended Movies for B", false, false, true),
	)
}

func rowKeys(rows []actions.HubRow) []string {
	keys := make([]string, 0, len(rows))
	for _, r := range rows {
		keys = append(keys, r.Ref.Key())
	}
	return keys
}

func TestTheRecommendersHubsAreOneRow(t *testing.T) {
	// Unlisted: one row where Plex has the first of them.
	rows := actions.HubRows(msgOf(hubLayout(nil, recommendedHubs())))
	assert.Equal(t, []string{"id:movie.recentlyreleased", "id:movie.genre", "col:pixar", "title:A24", "id:movie.seasonal", "group:recommended"}, rowKeys(rows))
	group := rows[5]
	assert.False(t, group.Listed)
	assert.True(t, group.InPlex)
	assert.Equal(t, [3]bool{}, [3]bool{group.LibraryRecommended, group.Home, group.FriendsHome}, "it has a place and no flag")
	assert.Equal(t, []actions.HubMember{
		{Collection: "recommended-movies-1", Title: "Recommended Movies for A", LibraryRecommended: true, Home: true},
		{Collection: "recommended-movies-1-next", Title: "Up next (A)", LibraryRecommended: true, Home: true},
		{Collection: "recommended-movies-2", Title: "Recommended Movies for B", FriendsHome: true},
	}, group.Members, "each of its hubs as Plex shows it")

	// Listed: where its entry is. One an entry of its own names, before
	// or after, is that entry's row.
	rows = actions.HubRows(msgOf(hubLayout([]catalogv1.PlexHubEntry{
		{Identifier: "movie.genre"},
		{Recommended: true},
		{Collection: "recommended-movies-2", LibraryRecommended: true},
	}, recommendedHubs())))
	assert.Equal(t, []string{
		"id:movie.genre", "group:recommended", "col:recommended-movies-2",
		"id:movie.recentlyreleased", "col:pixar", "title:A24", "id:movie.seasonal",
	}, rowKeys(rows))
	assert.True(t, rows[1].Listed)
	require.Len(t, rows[1].Members, 2)
	assert.Equal(t, "Up next (A)", rows[1].Members[1].Title)
	assert.Equal(t, "Recommended Movies for B", rows[2].Title)
	assert.True(t, rows[2].LibraryRecommended, "its own entry's flags")

	// Listed before any of them is in Plex.
	rows = actions.HubRows(msgOf(hubLayout([]catalogv1.PlexHubEntry{{Recommended: true}}, plexHubs())))
	assert.Equal(t, "group:recommended", rows[0].Ref.Key())
	assert.False(t, rows[0].InPlex)
	assert.Empty(t, rows[0].Members)
}

func TestMovingTheRecommendedHubListsOneEntryAndNoCollection(t *testing.T) {
	l := hubLayout(nil, recommendedHubs())
	got, err := actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubMove, Ref: actions.HubRef{Recommended: true}, To: 1})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"id:movie.recentlyreleased", "group:recommended", "id:movie.genre", "col:pixar", "title:A24", "id:movie.seasonal",
	}, refs(got), "every row up to it is listed, and its three hubs are one entry")
	assert.Equal(t, catalogv1.PlexHubEntry{Recommended: true}, plain(got)[1], "which says where nothing shows: each collection says its own")

	// A hub moved past it lists it the same way.
	got, err = actions.EditHubs(msgOf(hubLayout([]catalogv1.PlexHubEntry{{Recommended: true}}, recommendedHubs())),
		actions.HubEdit{Op: actions.HubMove, Ref: actions.HubRef{Collection: "pixar"}, To: 0})
	require.NoError(t, err)
	assert.Equal(t, []string{"col:pixar", "group:recommended", "id:movie.recentlyreleased", "id:movie.genre"}, refs(got))
}

func TestTheRecommendedHubHasNoSwitch(t *testing.T) {
	l := hubLayout([]catalogv1.PlexHubEntry{{Recommended: true}}, recommendedHubs())
	_, err := actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubSetFlag, Ref: actions.HubRef{Recommended: true}, Flag: actions.HubFlagHome, On: true})
	assert.ErrorIs(t, err, actions.ErrInvalid)
}

func TestASwitchOnOneOfTheRecommendedHubsCollectionsGivesItAnEntryOfItsOwn(t *testing.T) {
	l := hubLayout([]catalogv1.PlexHubEntry{{Recommended: true}}, recommendedHubs())
	got, err := actions.EditHubs(msgOf(l), actions.HubEdit{
		Op: actions.HubSetFlag, Ref: actions.HubRef{Collection: "recommended-movies-2"}, Flag: actions.HubFlagLibraryRecommended, On: true,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"group:recommended", "id:movie.recentlyreleased", "id:movie.genre", "col:pixar", "title:A24", "id:movie.seasonal",
		"col:recommended-movies-2",
	}, refs(got))
	assert.Equal(t, catalogv1.PlexHubEntry{Collection: "recommended-movies-2", LibraryRecommended: true, FriendsHome: true}, plain(got)[6],
		"it keeps where Plex shows it, and the switch changes that flag alone")

	// And is no longer one of the hub's.
	l.Spec.Hubs = plain(got)
	rows := actions.HubRows(msgOf(l))
	require.Len(t, rows[0].Members, 2)
	assert.Equal(t, "col:recommended-movies-2", rows[6].Ref.Key())
}

func TestAddAndRemoveTheRecommendedHub(t *testing.T) {
	// With none of its hubs in Plex yet it is listed last.
	l := hubLayout([]catalogv1.PlexHubEntry{{Identifier: "movie.genre"}}, plexHubs())
	got, err := actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubAdd, Ref: actions.HubRef{Recommended: true}})
	require.NoError(t, err)
	assert.Equal(t, []string{"id:movie.genre", "id:movie.recentlyreleased", "col:pixar", "title:A24", "id:movie.seasonal", "group:recommended"}, refs(got))
	assert.Equal(t, catalogv1.PlexHubEntry{Recommended: true}, plain(got)[5])

	// Where Plex shows them already, it is listed there.
	l = hubLayout([]catalogv1.PlexHubEntry{{Identifier: "movie.seasonal", FriendsHome: true}}, recommendedHubs())
	got, err = actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubAdd, Ref: actions.HubRef{Recommended: true}})
	require.NoError(t, err)
	assert.Equal(t, "group:recommended", refs(got)[len(got)-1])
	assert.Len(t, got, 6)

	l.Spec.Hubs = plain(got)
	got, err = actions.EditHubs(msgOf(l), actions.HubEdit{Op: actions.HubRemove, Ref: actions.HubRef{Recommended: true}})
	require.NoError(t, err)
	assert.NotContains(t, refs(got), "group:recommended")
	assert.Len(t, got, 5)
}
