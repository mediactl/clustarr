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

// Package plexitems tells Plex what it holds of a Movie and a Series that
// no metadata agent can set (ADR-0027): the manager's one push to
// cluster-plex's items route, through pkg/plexitems.
//
// PMS fills an item's two sortable ratings from no custom provider and
// sets them back to NULL at every metadata refresh, so the provider in
// cmd/ui cannot carry them. cluster-plex keeps what it is told and puts it
// back after each refresh; this package tells it. A Movie's or Series'
// document is told when it changes, everything is told again at a start
// and whenever the receiver's store is found not to be what was left
// there, and a deleted item is forgotten. The work is the change's: an
// item whose document is as last told costs one hash.
//
// It writes no Kubernetes object.
package plexitems

import (
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/plexitems"
)

// plexKey is the externalIDs key the metadata gateway records an item's
// Plex id under.
const plexKey = "plex"

// MovieItem is a Movie's document.
func MovieItem(m *catalogv1.Movie) plexitems.Item {
	it := plexitems.Item{RatingKey: string(m.UID), Type: plexitems.TypeMovie}
	var id string
	var ratings []catalogv1.Rating
	if md := m.Status.Metadata; md != nil {
		id, ratings = md.ExternalIDs[plexKey], md.Ratings
	}
	it.GUIDs = plexitems.GUIDs(plexitems.MoviesIdentifier, plexitems.TypeMovie, it.RatingKey, id)
	it.Rating, it.AudienceRating = sortable(ratings)
	return it
}

// SeriesItem is a Series' document.
func SeriesItem(s *catalogv1.Series) plexitems.Item {
	it := plexitems.Item{RatingKey: string(s.UID), Type: plexitems.TypeShow}
	var id string
	var ratings []catalogv1.Rating
	if md := s.Status.Metadata; md != nil {
		id, ratings = md.ExternalIDs[plexKey], md.Ratings
	}
	it.GUIDs = plexitems.GUIDs(plexitems.TVIdentifier, plexitems.TypeShow, it.RatingKey, id)
	it.Rating, it.AudienceRating = sortable(ratings)
	return it
}

// sortable picks the two ratings Plex sorts by from an item's ratings by
// source, in tenths of a point out of ten: the critics' is Rotten
// Tomatoes' Tomatometer; the audience's is IMDb's, else TMDB's, else
// Rotten Tomatoes' audience score. One audience source wherever it exists,
// so that a sort compares like with like: every film on talos had an IMDb
// rating on 2026-11-27, 59 of 1,279 no Rotten Tomatoes audience score. A
// score out of ten is stored in hundredths and one out of a hundred in
// hundredths too (Rating.ValueCentis); both round half up. The provider
// answers the same sources to one decimal as the item's badges.
//
// Both are always told, none included: clustarr is the authority for an
// item it holds, so a rating it no longer has is taken off Plex's row.
// (The rule was cluster-plex's clustarrobj.ratingsOf until 2026-12-02.)
func sortable(ratings []catalogv1.Rating) (critic, audience plexitems.Rating) {
	by := make(map[catalogv1.RatingSource]int, len(ratings))
	for _, r := range ratings {
		by[r.Source] = int(r.ValueCentis)
	}
	outOfTen := func(s catalogv1.RatingSource) int { return (by[s] + 5) / 10 }
	outOfHundred := func(s catalogv1.RatingSource) int { return (by[s] + 50) / 100 }
	a := 0
	for _, v := range []int{outOfTen(catalogv1.RatingSourceIMDb), outOfTen(catalogv1.RatingSourceTMDB), outOfHundred(catalogv1.RatingSourceRTAudience)} {
		if v > 0 {
			a = v
			break
		}
	}
	return plexitems.Rated(outOfHundred(catalogv1.RatingSourceRTCritic)), plexitems.Rated(a)
}
