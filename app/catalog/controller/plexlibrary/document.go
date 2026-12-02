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

// Package plexlibrary posts the library to Plex (ADR-0027): the documents
// cluster-plex's library routes take, built from a MediaFile and the items
// it is on, with the guids the provider in cmd/ui answers for them.
//
// cluster-plex wrote Plex's rows from these same objects by reading them
// itself, with the provider's guid rules copied into it. The rules are
// here now, beside the objects, and cluster-plex is told the result: a
// file's document names every row Plex needs for it.
package plexlibrary

import (
	"fmt"
	"regexp"
	"strings"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

// plexKey is the externalIDs key the metadata gateway records an item's
// Plex id under.
const plexKey = "plex"

// plexID is a Plex metadata id: 24 lowercase hex digits.
var plexID = regexp.MustCompile(`^[0-9a-f]{24}$`)

// Shared reports whether more than one thing records a Plex id: two items,
// an item and a season, two seasons. Such an id names nothing. The
// provider publishes it for neither (ui/projection.Index.ByPlexID: "an id
// two items claim resolves to neither"), PMS could read neither item by
// it, and a Plex row keyed by it is one Plex can never refresh (talos,
// 2026-11-26: two Series recorded one show's ids, and Plex's refreshes of
// both seasons never ended).
type Shared func(id string) bool

// guids are the guid the provider answers for an item and the other form
// a Plex row of it may still carry. With a Plex id of its own the item is
// plex://<type>/<id>, and a row may hold the provider's form from before
// the id was known. With none it is the provider's form and no other,
// unless it records an id something else records too: then a row may still
// be keyed by that id from before the second recorded it.
func guids(identifier, itemType, ratingKey, id string, shared Shared) (guid, prior string) {
	own := identifier + "://" + itemType + "/" + ratingKey
	switch {
	case !plexID.MatchString(id):
		return own, ""
	case shared != nil && shared(id):
		return own, "plex://" + itemType + "/" + id
	}
	return "plex://" + itemType + "/" + id, own
}

// labels are an item's Plex labels: its keywords, then its tags (its own,
// and the ones an ImportList's spec.listed put on it), so a smart
// collection filtering on a tag gathers that list. A tag a keyword already
// spells is not repeated; with no tags the keywords are as the provider
// gave them.
func labels(keywords, tags []string) []string {
	if len(tags) == 0 {
		return keywords
	}
	out := make([]string, 0, len(keywords)+len(tags))
	seen := make(map[string]bool, len(keywords)+len(tags))
	for _, l := range append(append([]string(nil), keywords...), tags...) {
		k := strings.ToLower(strings.TrimSpace(l))
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, l)
	}
	return out
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// file is the part of a document that is the file's own.
func file(mf *catalogv1.MediaFile) plexpush.File {
	f := plexpush.File{
		Path: mf.Spec.Path, SizeBytes: mf.Spec.SizeBytes, ProbeHash: mf.Status.ProbeHash,
		MediaInfo: mf.Status.MediaInfo, Sidecars: mf.Status.Sidecars,
	}
	if m := mf.Status.Markers; m != nil {
		f.Markers = &plexpush.Markers{Result: m.Result, Segments: m.Segments}
		if m.Analysis != nil {
			f.Markers.Analysis = &plexpush.MarkersAnalysis{Result: string(m.Analysis.Result)}
		}
	}
	return f
}

// MovieFile is the document of a Movie's file. The file's edition
// (spec.edition, frozen at import) is the movie node's: Plex keeps an
// edition as an item of its own under the movie's guid.
func MovieFile(mf *catalogv1.MediaFile, movie *catalogv1.Movie, shared Shared) plexpush.File {
	f := file(mf)
	var id, title, language string
	var year int32
	var keywords []string
	if md := movie.Status.Metadata; md != nil {
		id, title, year, language, keywords = md.ExternalIDs[plexKey], md.Title, md.Year, md.OriginalLanguage, md.Keywords
	}
	guid, prior := guids(plexpush.MoviesIdentifier, plexpush.TypeMovie, string(movie.UID), id, shared)
	f.Items = []plexpush.FileItem{{
		OriginalLanguage: language,
		Chain: []plexpush.Node{{
			Type: plexpush.TypeMovie, ID: string(movie.UID), GUID: guid, PriorGUID: prior, Edition: mf.Spec.Edition,
			Title: firstOf(title, movie.Name), Year: year, AddedAt: movie.CreationTimestamp.Time,
			Labels: labels(keywords, movie.Spec.Tags),
		}},
	}}
	return f.Stamp()
}

// Covered is one Episode a file is on: the one its mediaRef names (Key
// ""), or another one a file holding several episodes lists in
// mediaRef.keys (Key the Episode's name).
type Covered struct {
	Key     string
	Episode *catalogv1.Episode
}

// EpisodeFile is the document of a Series' file: one item per Episode it
// is on, each the show, the season and the episode.
func EpisodeFile(mf *catalogv1.MediaFile, series *catalogv1.Series, episodes []Covered, shared Shared) plexpush.File {
	f := file(mf)
	var showID, title, language string
	var year int32
	var keywords []string
	var seasons []catalogv1.PlexSeasonRef
	if md := series.Status.Metadata; md != nil {
		showID, title, year, language, keywords, seasons = md.ExternalIDs[plexKey], md.Title, md.Year, md.OriginalLanguage, md.Keywords, md.PlexSeasons
	}
	seriesUID := string(series.UID)
	showGUID, showPrior := guids(plexpush.TVIdentifier, plexpush.TypeShow, seriesUID, showID, shared)
	show := plexpush.Node{
		Type: plexpush.TypeShow, ID: seriesUID, GUID: showGUID, PriorGUID: showPrior,
		Title: firstOf(title, series.Name), Year: year, AddedAt: series.CreationTimestamp.Time,
		Labels: labels(keywords, series.Spec.Tags),
	}
	for _, c := range episodes {
		ep := c.Episode
		number := ep.Spec.SeasonNumber
		seasonKey := fmt.Sprintf("%s-s%02d", seriesUID, number)
		own, other := seasonIDs(seasons, number, shared)
		seasonGUID, seasonPrior := guids(plexpush.TVIdentifier, plexpush.TypeSeason, seasonKey, firstOf(own, other), shared)
		// An episode is answered under its plex:// GUID only inside a
		// season Plex knows too: TVDB splits some runs into seasons Plex
		// keeps as one, and a plex:// episode under clustarr's own season
		// contradicts Plex's hierarchy (ui/plex, 2026-10-06). Keyed by it
		// regardless, Plex's next refresh wrote the provider's form back
		// and the episode's next file found no row and got a second one
		// (talos, 2026-10-27).
		episodeID := ep.Status.PlexID
		epGUID, epPrior := guids(plexpush.TVIdentifier, plexpush.TypeEpisode, string(ep.UID), episodeID, shared)
		if own == "" && strings.HasPrefix(epGUID, "plex://") {
			epGUID, epPrior = epPrior, ""
		}
		f.Items = append(f.Items, plexpush.FileItem{
			Key: c.Key, OriginalLanguage: language,
			Chain: []plexpush.Node{
				show,
				{
					Type: plexpush.TypeSeason, ID: seasonKey, GUID: seasonGUID, PriorGUID: seasonPrior,
					Title: fmt.Sprintf("Season %d", number), Index: number, AddedAt: ep.CreationTimestamp.Time,
				},
				{
					Type: plexpush.TypeEpisode, ID: string(ep.UID), GUID: epGUID, PriorGUID: epPrior,
					Title: firstOf(ep.Status.Title, fmt.Sprintf("Episode %d", ep.Spec.EpisodeNumber)),
					Index: ep.Spec.EpisodeNumber, AddedAt: ep.CreationTimestamp.Time,
				},
			},
		})
	}
	return f.Stamp()
}

// seasonIDs are the Plex id a Series records for a season that nothing
// else records (own), and the one it records that something else does too
// (other); "" for none.
func seasonIDs(seasons []catalogv1.PlexSeasonRef, number int32, shared Shared) (own, other string) {
	for _, s := range seasons {
		if s.Number != number || !plexID.MatchString(s.ID) {
			continue
		}
		if shared != nil && shared(s.ID) {
			if other == "" {
				other = s.ID
			}
			continue
		}
		if own == "" {
			own = s.ID
		}
	}
	return own, other
}
