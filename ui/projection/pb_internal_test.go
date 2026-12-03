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

package projection

import (
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// The internal tests build the manager's objects and read them as the
// data service sends them (pkg/data/mapping), so a summary under test reads
// what it would be given.

// pbFiles are files as the service carries them.
func pbFiles(in []*catalogv1.MediaFile) []*pb.MediaFile {
	out := make([]*pb.MediaFile, 0, len(in))
	for _, mf := range in {
		out = append(out, mapping.MediaFile(mf))
	}
	return out
}

// pbEntry is a grab as the service carries it.
func pbEntry(e catalogv1.DownloadEntry) *pb.Download {
	return mapping.Downloads([]catalogv1.DownloadEntry{e})[0]
}
