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

package actions

import (
	"context"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// A search is asked of the data service (clustarr.v1.SearchService,
// ADR-0028), which makes the Search request object the search controller
// acts on. With grab_best the search grabs the best release it finds; an
// interactive one only answers its ranked results, which a person picks
// from with [Actions.GrabRelease]. The search an action answers is the
// service's message, as made: where its results will be read.

// VolumeNumber is the one season a comic has, its volume: the season a
// comic's volume search names (catalogv1alpha1.VolumeSearchSeason, which
// TestTheVolumeIsTheSeasonAComicHas holds this to -- the ui links no CRD
// type).
const VolumeNumber int32 = 1

// search asks for a search for the item kind/name: one season of it when
// season names one.
func (a *Actions) search(ctx context.Context, action, kind, name string, season *int32, grabBest bool) (*pb.Search, error) {
	return ask(ctx, a, action, searchService, func(ctx context.Context, c pb.SearchServiceClient) (*pb.Search, error) {
		return c.CreateSearch(ctx, &pb.CreateSearchRequest{Search: &pb.Search{
			Media: &pb.MediaRef{Kind: MediaKind(kind), Name: name}, Season: season, GrabBest: grabBest,
		}})
	})
}

// SearchNow searches for an item and grabs the best release (§A3.2).
func (a *Actions) SearchNow(ctx context.Context, kind, name string) error {
	_, err := a.search(ctx, "SearchNow", kind, name, nil, true)
	return err
}

// InteractiveSearch is Sonarr's and Radarr's interactive search: the
// search [Actions.SearchNow] makes without the grab, so it only answers
// its ranked results.
func (a *Actions) InteractiveSearch(ctx context.Context, kind, name string) (*pb.Search, error) {
	return a.search(ctx, "InteractiveSearch", kind, name, nil, false)
}

// SearchSeason is Sonarr's season search (Wave S): one season of a series
// searched, the best release for each wanted episode grabbed, packs
// preferred on a tie. Season 0 is the specials.
func (a *Actions) SearchSeason(ctx context.Context, series string, season int32) error {
	_, err := a.search(ctx, "SearchSeason", "series", series, &season, true)
	return err
}

// InteractiveSeasonSearch is the season search without the grab: its
// results list season packs first.
func (a *Actions) InteractiveSeasonSearch(ctx context.Context, series string, season int32) (*pb.Search, error) {
	return a.search(ctx, "InteractiveSeasonSearch", "series", series, &season, false)
}

// SearchVolume is a comic's volume search (2026-11-10 design D10, §9.4):
// one pack search of every missing issue, the best release grabbed.
func (a *Actions) SearchVolume(ctx context.Context, comic string) error {
	volume := VolumeNumber
	_, err := a.search(ctx, "SearchVolume", "comic", comic, &volume, true)
	return err
}

// InteractiveVolumeSearch is the volume search without the grab.
func (a *Actions) InteractiveVolumeSearch(ctx context.Context, comic string) (*pb.Search, error) {
	volume := VolumeNumber
	return a.search(ctx, "InteractiveVolumeSearch", "comic", comic, &volume, false)
}

// GrabRelease asks for one result of an interactive search to be grabbed:
// the release guid names, past its rejection when override. Asked again
// for a release already asked for, it changes nothing. It answers the
// search as it then stands.
func (a *Actions) GrabRelease(ctx context.Context, search, guid string, override bool) (*pb.Search, error) {
	return ask(ctx, a, "GrabRelease", searchService, func(ctx context.Context, c pb.SearchServiceClient) (*pb.Search, error) {
		return c.GrabSearchResults(ctx, &pb.GrabSearchResultsRequest{Id: search, Guids: []string{guid}, Override: override})
	})
}
