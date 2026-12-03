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

package ui_test

import (
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	downloadv1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// pbGrab is a grab entry as the data service carries it, which the
// projection's rows hold.
func pbGrab(e catalogv1.DownloadEntry) *pb.Download {
	return mapping.Downloads([]catalogv1.DownloadEntry{e})[0]
}

// pbClients are download clients as the data service carries them.
func pbClients(in []downloadv1.DownloadClient) []*pb.DownloadClient {
	out := make([]*pb.DownloadClient, 0, len(in))
	for i := range in {
		out = append(out, mapping.DownloadClients.Message(&in[i]))
	}
	return out
}
