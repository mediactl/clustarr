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
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/actions"
)

// The editor's save names what its form shows, and only that: a smart
// declaration's switch, unwatched and sort are written, its everyone, rows,
// labels and the members the manager wrote are left as they stand.
func TestSavingARecommendedDeclarationWritesItsSmartAndLeavesTheManagers(t *testing.T) {
	stored := catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "Recommended Movies for {name}", ItemType: catalogv1.PlexItemMovie,
		Recommended: &catalogv1.PlexRecommended{Everyone: true, Rows: 3, Limit: 20},
		Labels:      []string{"kids"},
		Members:     &catalogv1.PlexMembers{Items: []catalogv1.PlexMember{{Kind: "Movie", Name: "up-2009"}}},
	}
	a, c := plexActions(t, &catalogv1.PlexCollection{ObjectMeta: meta("rec", "clustarr-system"), Spec: stored})
	bumpGeneration(t, c, "rec")

	// The form's reading of the same declaration, made smart, one title.
	edited := catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "Recommended Movies", ItemType: catalogv1.PlexItemMovie,
		Recommended: &catalogv1.PlexRecommended{Limit: 20, Smart: &catalogv1.PlexSmart{Unwatched: true}},
		Sort:        &catalogv1.PlexSort{Field: "random", Descending: true},
	}
	require.NoError(t, a.UpdatePlexCollection(t.Context(), "rec", 1, settingsOf(edited)))

	got := getCollection(t, c, "rec").Spec
	assert.Equal(t, &catalogv1.PlexSmart{Unwatched: true}, got.Recommended.Smart, "smart and unwatched are the form's")
	assert.Equal(t, &catalogv1.PlexSort{Field: "random", Descending: true}, got.Sort)
	assert.Equal(t, "Recommended Movies", got.Title)
	assert.True(t, got.Recommended.Everyone, "everyone is not on the form")
	assert.EqualValues(t, 3, got.Recommended.Rows, "rows are not on the form")
	assert.Equal(t, []string{"kids"}, got.Labels)
	assert.Equal(t, stored.Members, got.Members, "the members are the manager's")
}

// A normal collection's smart switch is on the form, shown with its
// members: a save that carries it keeps it, and one that turns it off
// clears it, with the members and their sort; its topics are the form's too.
func TestSavingANormalCollectionRoundTripsItsSmartAndTopics(t *testing.T) {
	stored := catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "Ghibli", ItemType: catalogv1.PlexItemMovie,
		Members: &catalogv1.PlexMembers{Items: []catalogv1.PlexMember{{Kind: "Movie", Name: "spirited-away-2001"}}, Smart: &catalogv1.PlexSmart{}},
		Sort:    &catalogv1.PlexSort{Field: "random"},
		Topics:  []string{"animation"},
	}
	a, c := plexActions(t, &catalogv1.PlexCollection{ObjectMeta: meta("ghibli", "clustarr-system"), Spec: stored})
	bumpGeneration(t, c, "ghibli")

	kept := stored
	kept.Members = &catalogv1.PlexMembers{Items: stored.Members.Items, Smart: &catalogv1.PlexSmart{Unwatched: true}}
	kept.Topics = []string{"animation", "family"}
	require.NoError(t, a.UpdatePlexCollection(t.Context(), "ghibli", 1, settingsOf(kept)))
	got := getCollection(t, c, "ghibli")
	assert.Equal(t, kept, got.Spec, "smart, unwatched and both topics are written")

	off := stored
	off.Members = &catalogv1.PlexMembers{Items: stored.Members.Items}
	off.Sort, off.Topics = nil, nil
	require.NoError(t, a.UpdatePlexCollection(t.Context(), "ghibli", got.Generation, settingsOf(off)))
	assert.Equal(t, off, getCollection(t, c, "ghibli").Spec, "turned off, smart, its sort and the topics are cleared")
}

// The owner's profile is the PlexSharing's ownerProfile and nothing else of
// it: the defaults, adopt and the app password's generation stand.
func TestUpdatePlexOwnerProfileWritesTheProfileAlone(t *testing.T) {
	a, c := plexActions(t, &catalogv1.PlexSharing{ObjectMeta: meta("plex", "clustarr-system"), Spec: catalogv1.PlexSharingSpec{
		Adopt: true, OPDSGeneration: 2, Defaults: catalogv1.PlexShare{AllowDownloads: true},
	}})
	key := client.ObjectKey{Namespace: "clustarr-system", Name: "plex"}
	var ps catalogv1.PlexSharing
	require.NoError(t, c.Get(t.Context(), key, &ps))
	ps.Generation = 1
	require.NoError(t, c.Update(t.Context(), &ps))

	profile := &pb.PlexPersonProfile{BirthYear: 1980, Sex: "m", Region: "Wales", Politics: "centre", Likes: []string{"westerns"}, Avoids: []string{"horror"}, Notes: "no subtitles"}
	require.NoError(t, a.UpdatePlexOwnerProfile(t.Context(), "plex", 1, profile))
	require.NoError(t, c.Get(t.Context(), key, &ps))
	assert.Equal(t, &catalogv1.PlexPersonProfile{
		BirthYear: 1980, Sex: "m", Region: "Wales", Politics: "centre", Likes: []string{"westerns"}, Avoids: []string{"horror"}, Notes: "no subtitles",
	}, ps.Spec.OwnerProfile)
	assert.True(t, ps.Spec.Adopt)
	assert.EqualValues(t, 2, ps.Spec.OPDSGeneration)
	assert.True(t, ps.Spec.Defaults.AllowDownloads, "the defaults are not the profile's")

	require.NoError(t, a.UpdatePlexOwnerProfile(t.Context(), "plex", 1, nil))
	require.NoError(t, c.Get(t.Context(), key, &ps))
	assert.Nil(t, ps.Spec.OwnerProfile, "an empty profile clears it")
	assert.True(t, ps.Spec.Defaults.AllowDownloads)

	require.ErrorIs(t, a.UpdatePlexOwnerProfile(t.Context(), "plex", 0, profile), actions.ErrInvalid, "no generation read")
}
