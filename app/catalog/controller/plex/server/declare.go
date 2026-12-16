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

package server

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

// The reasons a PlexLibrary is left out of the declaration, which keeps
// its section in Plex as it is (ADR-0032 decision 6).
const (
	ReasonRootFolderNotFound = "RootFolderNotFound"
	ReasonTitleConflict      = "TitleConflict"
	ReasonNoProviderURL      = "NoProviderURL"
)

// The paths of clustarr's providers under the ui's Plex root (ui/plex).
var providerPaths = map[catalogv1alpha1.PlexLibraryType]string{
	catalogv1alpha1.PlexLibraryMovie: "/plex/movies",
	catalogv1alpha1.PlexLibraryShow:  "/plex/tv",
}

// clustarrIdentifiers are the identifiers clustarr's providers register
// under, by library type.
var clustarrIdentifiers = map[catalogv1alpha1.PlexLibraryType]string{
	catalogv1alpha1.PlexLibraryMovie: plexpush.MoviesIdentifier,
	catalogv1alpha1.PlexLibraryShow:  plexpush.TVIdentifier,
}

// plexAgents are Plex's own agents' identifiers.
var plexAgents = map[catalogv1alpha1.PlexAgent]string{
	catalogv1alpha1.PlexAgentPlexMovie:    "tv.plex.agents.movie",
	catalogv1alpha1.PlexAgentPlexTVSeries: "tv.plex.agents.series",
	catalogv1alpha1.PlexAgentPlexMusic:    "tv.plex.agents.music",
	catalogv1alpha1.PlexAgentPlexMusicNFO: "tv.plex.agents.nfo.music",
}

var libraryTypes = map[catalogv1alpha1.PlexLibraryType]string{
	catalogv1alpha1.PlexLibraryMovie: plexpush.LibraryMovie,
	catalogv1alpha1.PlexLibraryShow:  plexpush.LibraryShow,
	catalogv1alpha1.PlexLibraryMusic: plexpush.LibraryArtist,
}

// Left is a PlexLibrary left out of the declaration, and why.
type Left struct {
	Reason, Message string
}

// Declare is the declaration of a PlexServer and its PlexLibraries: the
// server's settings as Plex's preferences, every library whose folders
// and title are good, and the providers those libraries use, at
// providerURL (the ui's address, which serves ui/plex). A library that
// cannot be sent is in left, by name. roots are the namespace's
// RootFolders by name.
func Declare(srv *catalogv1alpha1.PlexServer, libs []catalogv1alpha1.PlexLibrary, roots map[string]catalogv1alpha1.RootFolder, providerURL string) (plexpush.Declaration, map[string]Left) {
	d := plexpush.Declaration{Preferences: serverPreferences(srv.Spec)}
	left := map[string]Left{}

	// The oldest library keeps a title another also claims.
	libs = slices.Clone(libs)
	slices.SortFunc(libs, func(a, b catalogv1alpha1.PlexLibrary) int {
		if c := a.CreationTimestamp.Compare(b.CreationTimestamp.Time); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	claimed := map[string]string{} // title -> the library holding it
	providers := map[string]bool{}
	base := strings.TrimRight(providerURL, "/")
	for _, l := range libs {
		if !l.DeletionTimestamp.IsZero() {
			continue
		}
		titles := append([]string{l.Spec.Title}, l.Spec.FormerTitles...)
		if i := slices.IndexFunc(titles, func(t string) bool { return claimed[t] != "" }); i >= 0 {
			left[l.Name] = Left{ReasonTitleConflict, fmt.Sprintf("PlexLibrary %s already declares %q", claimed[titles[i]], titles[i])}
			continue
		}
		var locations, missing []string
		for _, ref := range l.Spec.RootFolderRefs {
			rf, ok := roots[ref]
			if !ok {
				missing = append(missing, ref)
				continue
			}
			locations = append(locations, rf.Spec.Path)
		}
		if len(missing) > 0 {
			left[l.Name] = Left{ReasonRootFolderNotFound, "no RootFolder " + strings.Join(missing, ", ")}
			continue
		}
		provider := plexAgents[l.Spec.Agent]
		if l.Spec.Agent == catalogv1alpha1.PlexAgentClustarr {
			if base == "" {
				left[l.Name] = Left{ReasonNoProviderURL, "the manager has no --plex-provider-url, so clustarr's provider cannot be named"}
				continue
			}
			provider = clustarrIdentifiers[l.Spec.Type]
			providers[base+providerPaths[l.Spec.Type]] = true
		}
		for _, t := range titles {
			claimed[t] = l.Name
		}
		d.Libraries = append(d.Libraries, plexpush.Library{
			Name:        l.Spec.Title,
			FormerNames: slices.Clone(l.Spec.FormerTitles),
			Type:        libraryTypes[l.Spec.Type],
			Provider:    provider,
			Language:    cmp.Or(l.Spec.Language, "en-US"),
			Locations:   locations,
			SwitchAgent: l.Spec.SwitchAgent,
			Native:      l.Spec.Mode == catalogv1alpha1.PlexLibraryNative,
			Preferences: libraryPreferences(l.Spec.Settings),
		})
	}
	slices.SortFunc(d.Libraries, func(a, b plexpush.Library) int { return cmp.Compare(a.Name, b.Name) })
	for _, uri := range slices.Sorted(maps.Keys(providers)) {
		d.Providers = append(d.Providers, plexpush.Provider{URI: uri})
	}
	return d, left
}

// serverPreferences are the server's fields as Plex's preferences, by id;
// an unset field is not declared.
func serverPreferences(s catalogv1alpha1.PlexServerSpec) []plexpush.Preference {
	var p []plexpush.Preference
	if s.FriendlyName != "" {
		p = append(p, plexpush.Preference{Name: "FriendlyName", Value: s.FriendlyName})
	}
	if s.DebugLogging != nil {
		p = append(p, plexpush.Preference{Name: "logDebug", Value: flag(*s.DebugLogging)})
	}
	if w := s.MaintenanceWindow; w != nil {
		p = append(p,
			plexpush.Preference{Name: "ButlerStartHour", Value: strconv.Itoa(int(w.StartHour))},
			plexpush.Preference{Name: "ButlerEndHour", Value: strconv.Itoa(int(w.EndHour))})
	}
	if len(s.LANNetworks) > 0 {
		p = append(p, plexpush.Preference{Name: "LanNetworksBandwidth", Value: strings.Join(s.LANNetworks, ",")})
	}
	slices.SortFunc(p, func(a, b plexpush.Preference) int { return cmp.Compare(a.Name, b.Name) })
	return p
}

// libraryPreferences are a library's settings as Plex's section
// preferences.
func libraryPreferences(s *catalogv1alpha1.PlexLibrarySettings) []plexpush.Preference {
	if s == nil || s.SeasonTitles == nil {
		return nil
	}
	return []plexpush.Preference{{Name: "useSeasonTitles", Value: flag(*s.SeasonTitles)}}
}

func flag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
