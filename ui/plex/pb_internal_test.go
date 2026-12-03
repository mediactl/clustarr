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

package plex

import (
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// The internal tests build the manager's objects and read them as the
// data service sends them (pkg/data/mapping).

func seriesMsg(s *catalogv1.Series) *pb.Series { return mapping.Shows.Message(s) }

// ratingsMsg are ratings as a movie's message carries them.
func ratingsMsg(in []catalogv1.Rating) []*pb.Rating {
	m := &catalogv1.Movie{}
	m.Status.Metadata = &catalogv1.MovieMetadata{Ratings: in}
	return mapping.Movies.Message(m).GetMetadata().GetRatings()
}
