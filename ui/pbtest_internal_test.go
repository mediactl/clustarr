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

package ui

import (
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// A test of a page's own functions builds its input the way the page gets
// it: the object as the manager holds it, through the data service's own
// mapping (pkg/data/mapping) to the message the page reads. A message
// written out by hand here would be shaped like the answer.

func albumMsg(a *catalogv1.Album) *pb.Album    { return mapping.Albums.Message(a) }
func artistMsg(a *catalogv1.Artist) *pb.Artist { return mapping.Artists.Message(a) }
func bookMsg(b *catalogv1.Book) *pb.Book       { return mapping.Books.Message(b) }
func audiobookMsg(a *catalogv1.Audiobook) *pb.Audiobook {
	return mapping.Audiobooks.Message(a)
}

// tracksMsg are an album's tracks as its message carries them.
func tracksMsg(tracks ...catalogv1.Track) []*pb.Track {
	return albumMsg(&catalogv1.Album{Status: catalogv1.AlbumStatus{Tracks: tracks}}).GetTracks()
}

func comicMsg(c *catalogv1.Comic) *pb.Comic { return mapping.Comics.Message(c) }
func issueMsg(i *catalogv1.Issue) *pb.Issue { return mapping.Issues.Message(i) }

// volumeSearchMsg is a comic's volume search as its message carries it;
// nil for none.
func volumeSearchMsg(st *catalogv1.SeasonSearchState) *pb.SeasonSearchState {
	return comicMsg(&catalogv1.Comic{Status: catalogv1.ComicStatus{VolumeSearch: st}}).GetState().GetVolumeSearch()
}

func movieMsg(m *catalogv1.Movie) *pb.Movie    { return mapping.Movies.Message(m) }
func seriesMsg(s *catalogv1.Series) *pb.Series { return mapping.Shows.Message(s) }

// episodeMsg is an episode as the service answers it, with its file when
// one is given.
func episodeMsg(e *catalogv1.Episode, file *catalogv1.MediaFile) *pb.Episode {
	msg := mapping.Episodes.Message(e)
	if file != nil {
		msg.Files = []*pb.MediaFile{mapping.MediaFile(file)}
	}
	return msg
}

func fileMsg(f *catalogv1.MediaFile) *pb.MediaFile { return mapping.MediaFile(f) }

func audioMsg(a *catalogv1.AudioState) *pb.AudioState {
	return episodeMsg(&catalogv1.Episode{Status: catalogv1.EpisodeStatus{Audio: a}}, nil).GetState().GetAudio()
}

func subtitlesMsg(st *catalogv1.SubtitlesStatus) *pb.FileSubtitles {
	return fileMsg(&catalogv1.MediaFile{Status: catalogv1.MediaFileStatus{Subtitles: st}}).GetSubtitles()
}

func markersMsg(m *catalogv1.FileMarkers) *pb.FileMarkers {
	return fileMsg(&catalogv1.MediaFile{Status: catalogv1.MediaFileStatus{Markers: m}}).GetMarkers()
}

func imageSetMsg(set *catalogv1.ImageSetStatus) *pb.ImageSetStatus {
	return movieMsg(&catalogv1.Movie{Status: catalogv1.MovieStatus{ImageSet: set}}).GetState().GetImageSet()
}
