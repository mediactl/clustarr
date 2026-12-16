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

package server_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/plex/server"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

const ui = "http://clustarr-ui.clustarr-system.svc.cluster.local:8080/"

func lib(name string, age int, spec catalogv1alpha1.PlexLibrarySpec) catalogv1alpha1.PlexLibrary {
	return catalogv1alpha1.PlexLibrary{
		Name: name, CreationTimestamp: metav1.NewTime(time.Date(2026, 12, 16, 0, age, 0, 0, time.UTC)),
		Spec: spec,
	}
}

// talos is today's chart values as resources: the cutover's (design §8).
func talos() (*catalogv1alpha1.PlexServer, []catalogv1alpha1.PlexLibrary, map[string]catalogv1alpha1.RootFolder) {
	srv := &catalogv1alpha1.PlexServer{Spec: catalogv1alpha1.PlexServerSpec{
		FriendlyName:      "Cluster Plex",
		DebugLogging:      new(false),
		MaintenanceWindow: &catalogv1alpha1.HourWindow{StartHour: 8, EndHour: 11},
		LANNetworks:       []string{"10.0.0.0/8"},
	}}
	libs := []catalogv1alpha1.PlexLibrary{
		lib("tv-shows", 2, catalogv1alpha1.PlexLibrarySpec{Title: "TV Shows", FormerTitles: []string{"Clustarr TV"}, Type: "Show", Mode: "Projected", Agent: "Clustarr", RootFolderRefs: []string{"tv"}}),
		lib("movies", 1, catalogv1alpha1.PlexLibrarySpec{Title: "Movies", FormerTitles: []string{"Clustarr Movies"}, Type: "Movie", Mode: "Projected", Agent: "Clustarr", Language: "en-US", RootFolderRefs: []string{"movies"}}),
		lib("anime", 3, catalogv1alpha1.PlexLibrarySpec{
			Title: "Anime", Type: "Show", Mode: "Projected", Agent: "Clustarr", RootFolderRefs: []string{"anime"},
			Settings: &catalogv1alpha1.PlexLibrarySettings{SeasonTitles: new(false)},
		}),
		lib("audio-books", 4, catalogv1alpha1.PlexLibrarySpec{Title: "Audio Books", Type: "Music", Mode: "Native", Agent: "PlexMusicNFO", RootFolderRefs: []string{"audio"}}),
	}
	roots := map[string]catalogv1alpha1.RootFolder{}
	for name, path := range map[string]string{"movies": "/data/media/movies", "tv": "/data/media/tv", "anime": "/data/media/anime", "audio": "/data/media/audio"} {
		roots[name] = catalogv1alpha1.RootFolder{Spec: catalogv1alpha1.RootFolderSpec{Path: path}}
	}
	return srv, libs, roots
}

func TestTodaysValuesDeclareAsTheyAre(t *testing.T) {
	srv, libs, roots := talos()
	d, left := server.Declare(srv, libs, roots, ui)
	assert.Empty(t, left)
	assert.Equal(t, []plexpush.Preference{
		{Name: "ButlerEndHour", Value: "11"},
		{Name: "ButlerStartHour", Value: "8"},
		{Name: "FriendlyName", Value: "Cluster Plex"},
		{Name: "LanNetworksBandwidth", Value: "10.0.0.0/8"},
		{Name: "logDebug", Value: "0"},
	}, d.Preferences)
	assert.Equal(t, []plexpush.Provider{
		{URI: "http://clustarr-ui.clustarr-system.svc.cluster.local:8080/plex/movies"},
		{URI: "http://clustarr-ui.clustarr-system.svc.cluster.local:8080/plex/tv"},
	}, d.Providers, "one provider a type, however many libraries use it; none for Plex's own agents")
	assert.Equal(t, []plexpush.Library{
		{
			Name: "Anime", Type: "show", Provider: plexpush.TVIdentifier, Language: "en-US", Locations: []string{"/data/media/anime"},
			Preferences: []plexpush.Preference{{Name: "useSeasonTitles", Value: "0"}},
		},
		{Name: "Audio Books", Type: "artist", Provider: "tv.plex.agents.nfo.music", Language: "en-US", Locations: []string{"/data/media/audio"}, Native: true},
		{Name: "Movies", FormerNames: []string{"Clustarr Movies"}, Type: "movie", Provider: plexpush.MoviesIdentifier, Language: "en-US", Locations: []string{"/data/media/movies"}},
		{Name: "TV Shows", FormerNames: []string{"Clustarr TV"}, Type: "show", Provider: plexpush.TVIdentifier, Language: "en-US", Locations: []string{"/data/media/tv"}},
	}, d.Libraries)
}

func TestAnUnsetFieldIsNotDeclared(t *testing.T) {
	d, _ := server.Declare(&catalogv1alpha1.PlexServer{}, nil, nil, ui)
	assert.Empty(t, d.Preferences, "Plex keeps its own default for what is not declared")
	assert.Empty(t, d.Providers)
	assert.Empty(t, d.Libraries)
}

func TestALibraryThatCannotBeSentIsLeftOut(t *testing.T) {
	srv, libs, roots := talos()
	delete(roots, "anime")
	libs = append(libs, lib("movies-again", 9, catalogv1alpha1.PlexLibrarySpec{Title: "Films", FormerTitles: []string{"Movies"}, Type: "Movie", Mode: "Projected", Agent: "Clustarr", RootFolderRefs: []string{"movies"}}))
	d, left := server.Declare(srv, libs, roots, ui)
	assert.Equal(t, map[string]server.Left{
		"anime":        {Reason: server.ReasonRootFolderNotFound, Message: "no RootFolder anime"},
		"movies-again": {Reason: server.ReasonTitleConflict, Message: `PlexLibrary movies already declares "Movies"`},
	}, left)
	var names []string
	for _, l := range d.Libraries {
		names = append(names, l.Name)
	}
	assert.Equal(t, []string{"Audio Books", "Movies", "TV Shows"}, names, "the older library keeps the title")
}

func TestNoProviderURLLeavesClustarrLibrariesOut(t *testing.T) {
	srv, libs, roots := talos()
	d, left := server.Declare(srv, libs, roots, "")
	assert.Len(t, left, 3)
	assert.Equal(t, server.ReasonNoProviderURL, left["movies"].Reason)
	assert.Empty(t, d.Providers)
	assert.Len(t, d.Libraries, 1, "a library on Plex's own agent needs no provider")
}

func TestTheHashIsTheDeclarations(t *testing.T) {
	srv, libs, roots := talos()
	a, _ := server.Declare(srv, libs, roots, ui)
	b, _ := server.Declare(srv, []catalogv1alpha1.PlexLibrary{libs[3], libs[1], libs[0], libs[2]}, roots, ui)
	assert.Equal(t, a.Sum(), b.Sum(), "the order the libraries are listed in is not a change")
	srv.Spec.FriendlyName = "Plex"
	c, _ := server.Declare(srv, libs, roots, ui)
	assert.NotEqual(t, a.Sum(), c.Sum())
}
