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

package plexlibrary_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/plexlibrary"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

const (
	moviePlexID   = "5d776825880197001ec9038f"
	showPlexID    = "5d9c086c46115600200aa2aa"
	seasonPlexID  = "5d9c086c46115600200aa2fe"
	episodePlexID = "5d9c0874e9d5a1001f4ff2b1"
)

var added = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)

func meta(name, uid string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: "media", Name: name, UID: types.UID(uid), CreationTimestamp: metav1.NewTime(added)}
}

func movieFile() *catalogv1.MediaFile {
	mf := &catalogv1.MediaFile{ObjectMeta: meta("f1", "uid-f1")}
	mf.Spec.Path, mf.Spec.SizeBytes, mf.Spec.Edition = "/data/media/movies/Heat (1995)/Heat.mkv", 42, "Director's Cut"
	mf.Spec.MediaRef = commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"}
	mf.Status.ProbeHash = "ph"
	mf.Status.MediaInfo = &commonv1.MediaInfo{Container: "mkv", VideoCodec: "hevc"}
	mf.Status.Sidecars = []catalogv1.Sidecar{{Name: "Heat.en.srt", Language: "en"}}
	mf.Status.Markers = &catalogv1.FileMarkers{
		Result: "found", FetchedAt: metav1.NewTime(added), Message: "from theintrodb",
		Segments: []catalogv1.MarkerSegment{{Kind: "credits", StartMs: 9000, EndMs: 9900}},
	}
	return mf
}

func heat(plexID string) *catalogv1.Movie {
	m := &catalogv1.Movie{ObjectMeta: meta("heat", "uid-heat")}
	m.Spec.Tags = []string{"criterion", "Heist"}
	m.Status.Metadata = &catalogv1.MovieMetadata{Title: "The Heat", Year: 1995, OriginalLanguage: "en", Keywords: []string{"heist"}}
	if plexID != "" {
		m.Status.Metadata.ExternalIDs = map[string]string{"plex": plexID}
	}
	return m
}

func unshared(string) bool { return false }

// A Movie's file is one item: the movie, under the guid the provider
// answers for it -- Plex's own once the Movie records a Plex id nothing
// else records -- with the form a row may still carry beside it, the
// file's edition, and the movie's keywords and tags as its labels. The
// file's part is what Plex's rows are written from and no more.
func TestAMoviesFileDocument(t *testing.T) {
	doc := plexlibrary.MovieFile(movieFile(), heat(moviePlexID), unshared)
	b, err := json.Marshal(doc)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"version": "`+doc.Version+`",
		"path": "/data/media/movies/Heat (1995)/Heat.mkv", "sizeBytes": 42, "probeHash": "ph",
		"mediaInfo": {"container": "mkv", "videoCodec": "hevc"},
		"markers": {"result": "found", "segments": [{"kind": "credits", "startMs": 9000, "endMs": 9900}]},
		"sidecars": [{"name": "Heat.en.srt", "language": "en"}],
		"items": [{"originalLanguage": "en", "chain": [{
			"type": "movie", "id": "uid-heat",
			"guid": "plex://movie/5d776825880197001ec9038f",
			"priorGuid": "tv.plex.agents.custom.clustarr.movies://movie/uid-heat",
			"edition": "Director's Cut", "title": "The Heat", "year": 1995,
			"addedAt": "2026-10-01T00:00:00Z", "labels": ["heist", "criterion"]}]}]}`, string(b))
	require.Len(t, doc.Version, 24)

	// Before its Plex id is known, and when another item records the same
	// one: the provider's own form, with the id's as what a row may carry.
	bare := plexlibrary.MovieFile(movieFile(), heat(""), unshared).Items[0].Chain[0]
	assert.Equal(t, "tv.plex.agents.custom.clustarr.movies://movie/uid-heat", bare.GUID)
	assert.Empty(t, bare.PriorGUID)
	twice := plexlibrary.MovieFile(movieFile(), heat(moviePlexID), func(id string) bool { return id == moviePlexID }).Items[0].Chain[0]
	assert.Equal(t, "tv.plex.agents.custom.clustarr.movies://movie/uid-heat", twice.GUID)
	assert.Equal(t, "plex://movie/"+moviePlexID, twice.PriorGUID)
	malformed := plexlibrary.MovieFile(movieFile(), heat("not-a-plex-id"), unshared).Items[0].Chain[0]
	assert.Equal(t, "tv.plex.agents.custom.clustarr.movies://movie/uid-heat", malformed.GUID, "an id that is not Plex's is not one Plex stored")

	// A Movie with no metadata yet is titled by its name.
	unknown := &catalogv1.Movie{ObjectMeta: meta("heat-1995", "uid-heat")}
	assert.Equal(t, "heat-1995", plexlibrary.MovieFile(movieFile(), unknown, unshared).Items[0].Chain[0].Title)
}

// The version is the document's: it moves when anything Plex's rows are
// written from moves, and only then. A status write that changes none of
// it posts nothing.
func TestTheVersionMovesWithWhatPlexIsToldAndOnlyThen(t *testing.T) {
	base := plexlibrary.MovieFile(movieFile(), heat(moviePlexID), unshared).Version

	same := movieFile()
	same.ResourceVersion, same.Generation = "999", 7
	same.Status.Markers.FetchedAt = metav1.NewTime(added.Add(48 * time.Hour))
	same.Status.Markers.Message = "fetched again"
	same.Status.Markers.NotFoundSince = &metav1.Time{Time: added}
	movie := heat(moviePlexID)
	movie.Status.Metadata.Ratings = []catalogv1.Rating{{Source: catalogv1.RatingSourceIMDb, ValueCentis: 830}}
	movie.Status.Metadata.Overview = "A new overview is the provider's to answer."
	assert.Equal(t, base, plexlibrary.MovieFile(same, movie, unshared).Version)

	for name, edit := range map[string]func(*catalogv1.MediaFile, *catalogv1.Movie){
		"a transcode's new probe": func(mf *catalogv1.MediaFile, _ *catalogv1.Movie) { mf.Status.ProbeHash = "ph2" },
		"an audio track added": func(mf *catalogv1.MediaFile, _ *catalogv1.Movie) {
			mf.Status.MediaInfo.Audio = []commonv1.AudioStream{{Codec: "eac3", Language: "en", Channels: 6}}
		},
		"a subtitle file beside it": func(mf *catalogv1.MediaFile, _ *catalogv1.Movie) {
			mf.Status.Sidecars = append(mf.Status.Sidecars, catalogv1.Sidecar{Name: "Heat.fr.srt", Language: "fr"})
		},
		"a marker": func(mf *catalogv1.MediaFile, _ *catalogv1.Movie) { mf.Status.Markers.Segments[0].EndMs = 9950 },
		"a rename": func(mf *catalogv1.MediaFile, _ *catalogv1.Movie) {
			mf.Spec.Path = "/data/media/movies/Heat (1995)/Heat.1995.mkv"
		},
		"a tag":             func(_ *catalogv1.MediaFile, m *catalogv1.Movie) { m.Spec.Tags = append(m.Spec.Tags, "watchlist") },
		"its Plex id going": func(_ *catalogv1.MediaFile, m *catalogv1.Movie) { m.Status.Metadata.ExternalIDs = nil },
	} {
		t.Run(name, func(t *testing.T) {
			mf, m := movieFile(), heat(moviePlexID)
			edit(mf, m)
			assert.NotEqual(t, base, plexlibrary.MovieFile(mf, m, unshared).Version)
		})
	}
}

func show() *catalogv1.Series {
	s := &catalogv1.Series{ObjectMeta: meta("show", "uid-show")}
	s.Status.Metadata = &catalogv1.SeriesMetadata{
		Title: "A Show", Year: 2010, OriginalLanguage: "ja", Keywords: []string{"anime"},
		ExternalIDs: map[string]string{"plex": showPlexID},
		PlexSeasons: []catalogv1.PlexSeasonRef{{Number: 1, ID: seasonPlexID}},
	}
	return s
}

func episode(name, uid string, season, number int32, plexID, title string) *catalogv1.Episode {
	e := &catalogv1.Episode{ObjectMeta: meta(name, uid)}
	e.Spec.SeriesRef, e.Spec.SeasonNumber, e.Spec.EpisodeNumber = "show", season, number
	e.Status.PlexID, e.Status.Title = plexID, title
	return e
}

func episodeFile() *catalogv1.MediaFile {
	mf := &catalogv1.MediaFile{ObjectMeta: meta("f2", "uid-f2")}
	mf.Spec.Path = "/data/media/tv/Show/S01E01-E02.mkv"
	mf.Spec.MediaRef = commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "s01e01", Keys: []string{"s01e01", "s01e02"}}
	return mf
}

// A Series' file is one item per Episode it is on, each the show, the
// season and the episode, the Episodes beside the first by their names.
// The season is keyed by the Plex id the Series records for it, and an
// episode by its own only inside such a season.
func TestAFileHoldingTwoEpisodesIsOnBoth(t *testing.T) {
	doc := plexlibrary.EpisodeFile(episodeFile(), show(), []plexlibrary.Covered{
		{Episode: episode("s01e01", "uid-e1", 1, 1, episodePlexID, "Pilot")},
		{Key: "s01e02", Episode: episode("s01e02", "uid-e2", 1, 2, "", "")},
	}, unshared)
	require.Len(t, doc.Items, 2)
	require.Equal(t, []string{"s01e02"}, doc.Keys())
	first, second := doc.Items[0], doc.Items[1]
	assert.Empty(t, first.Key)
	assert.Equal(t, "ja", first.OriginalLanguage)
	assert.Equal(t, []plexpush.Node{
		{
			Type: "show", ID: "uid-show", GUID: "plex://show/" + showPlexID, PriorGUID: "tv.plex.agents.custom.clustarr.tv://show/uid-show",
			Title: "A Show", Year: 2010, AddedAt: added, Labels: []string{"anime"},
		},
		{
			Type: "season", ID: "uid-show-s01", GUID: "plex://season/" + seasonPlexID, PriorGUID: "tv.plex.agents.custom.clustarr.tv://season/uid-show-s01",
			Title: "Season 1", Index: 1, AddedAt: added,
		},
		{
			Type: "episode", ID: "uid-e1", GUID: "plex://episode/" + episodePlexID, PriorGUID: "tv.plex.agents.custom.clustarr.tv://episode/uid-e1",
			Title: "Pilot", Index: 1, AddedAt: added,
		},
	}, first.Chain)
	assert.Equal(t, "s01e02", second.Key)
	assert.Equal(t, plexpush.Node{
		Type: "episode", ID: "uid-e2", GUID: "tv.plex.agents.custom.clustarr.tv://episode/uid-e2",
		Title: "Episode 2", Index: 2, AddedAt: added,
	}, second.Chain[2])
	assert.Equal(t, first.Chain[0], second.Chain[0], "one show")
}

// An episode's own Plex id keys it only inside a season Plex knows: in a
// season the Series records no id for, or one whose id something else
// records too, the provider answers its own form, and so does the
// document. An id two things record names neither, and is only what a row
// may still carry.
func TestAnEpisodeIsKeyedByItsPlexIDOnlyInsideASeasonPlexKnows(t *testing.T) {
	ep := []plexlibrary.Covered{{Episode: episode("s02e01", "uid-e9", 2, 1, episodePlexID, "Return")}}
	own := "tv.plex.agents.custom.clustarr.tv://episode/uid-e9"

	unknownSeason := plexlibrary.EpisodeFile(episodeFile(), show(), ep, unshared).Items[0].Chain
	assert.Equal(t, "tv.plex.agents.custom.clustarr.tv://season/uid-show-s02", unknownSeason[1].GUID)
	assert.Empty(t, unknownSeason[1].PriorGUID)
	assert.Equal(t, own, unknownSeason[2].GUID)
	assert.Empty(t, unknownSeason[2].PriorGUID)

	first := []plexlibrary.Covered{{Episode: episode("s01e01", "uid-e9", 1, 1, episodePlexID, "Pilot")}}
	sharedSeason := plexlibrary.EpisodeFile(episodeFile(), show(), first, func(id string) bool { return id == seasonPlexID }).Items[0].Chain
	assert.Equal(t, "tv.plex.agents.custom.clustarr.tv://season/uid-show-s01", sharedSeason[1].GUID)
	assert.Equal(t, "plex://season/"+seasonPlexID, sharedSeason[1].PriorGUID)
	assert.Equal(t, own, sharedSeason[2].GUID, "a season Plex does not know the Series' season by")
	assert.Empty(t, sharedSeason[2].PriorGUID)

	sharedEpisode := plexlibrary.EpisodeFile(episodeFile(), show(), first, func(id string) bool { return id == episodePlexID }).Items[0].Chain
	assert.Equal(t, "plex://season/"+seasonPlexID, sharedEpisode[1].GUID)
	assert.Equal(t, own, sharedEpisode[2].GUID)
	assert.Equal(t, "plex://episode/"+episodePlexID, sharedEpisode[2].PriorGUID)
}
