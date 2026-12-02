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
