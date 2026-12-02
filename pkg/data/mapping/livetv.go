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

package mapping

import (
	"strconv"
	"time"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// IPTVProvider and IPTVChannel. A provider's type is its name, a string;
// whether a key of a credentials Secret may be missing is no setting of a
// person's.
var (
	_ = enum[clustarrv1.FilterType, pb.ChannelFilterType](clustarrv1.FilterGroupTitle, clustarrv1.FilterCustom)
	_ = enum[clustarrv1.PlexMatch, pb.ChannelPlexMatch](
		clustarrv1.PlexMatchManual, clustarrv1.PlexMatchAutomatic, clustarrv1.PlexMatchAmbiguous, clustarrv1.PlexMatchTaken,
		clustarrv1.PlexMatchTimeshifted, clustarrv1.PlexMatchNotInLineup)

	IptvProviders = Kind[clustarrv1.IPTVProvider, *clustarrv1.IPTVProvider, *pb.IptvProvider]{
		GVK: clustarrv1.GroupVersion.WithKind("IPTVProvider"),
		Unexposed: []string{
			"spec.guideSources.plex.credentialsRef.optional", "spec.plexGuide.credentialsRef.optional",
		},
	}
	IptvChannels = Kind[clustarrv1.IPTVChannel, *clustarrv1.IPTVChannel, *pb.IptvChannel]{
		GVK: clustarrv1.GroupVersion.WithKind("IPTVChannel")}
)

// LiveTVRefreshPatch is the merge patch that asks for a provider's sources
// to be fetched now: the annotation its controller hands the tuner.
func LiveTVRefreshPatch(at time.Time) ([]byte, error) {
	v := strconv.FormatInt(at.Unix(), 10)
	return AnnotationPatch(clustarrv1.AnnotationLiveTVRefresh, &v, "")
}

// LineupCollapsePatch is the merge patch that lets one change of a
// provider's lineup turn off most of its channels, or takes that leave
// back.
func LineupCollapsePatch(allow bool) ([]byte, error) {
	if !allow {
		return AnnotationPatch(clustarrv1.AnnotationLineupAllowCollapse, nil, "")
	}
	v := "true"
	return AnnotationPatch(clustarrv1.AnnotationLineupAllowCollapse, &v, "")
}
