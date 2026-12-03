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
	"fmt"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation"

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
		clustarrv1.PlexMatchTimeshifted, clustarrv1.PlexMatchNotInLineup, clustarrv1.PlexMatchOff, clustarrv1.PlexMatchNoLineup)

	IptvProviders = Kind[clustarrv1.IPTVProvider, *clustarrv1.IPTVProvider, *pb.IptvProvider]{
		GVK: clustarrv1.GroupVersion.WithKind("IPTVProvider"),
		Unexposed: []string{
			"spec.guideSources.plex.credentialsRef.optional", "spec.plexGuide.credentialsRef.optional",
		},
	}
	IptvChannels = Kind[clustarrv1.IPTVChannel, *clustarrv1.IPTVChannel, *pb.IptvChannel]{
		GVK: clustarrv1.GroupVersion.WithKind("IPTVChannel"),
	}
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

// What an edit of a channel says in a word where a setting takes one.
const (
	// GuideDummy has a channel's guide made up.
	GuideDummy = "dummy"
	// PlexOff gives a channel no Plex station.
	PlexOff = "off"
	// CategoryAutomatic files a channel under what the lineup's rules give
	// it; CategoryOff under nothing.
	CategoryAutomatic = "Automatic"
	CategoryOff       = "Off"
	// maxCategory is the most characters a category's name has, and
	// maxGuideID the most a guide channel's id.
	maxCategory = 64
	maxGuideID  = 256
)

var (
	// channelNumber is a lineup number: "1001", or "5.1".
	channelNumber = regexp.MustCompile(`^[0-9]{1,5}(\.[0-9]{1,3})?$`)
	// plexStation is a Plex station's id.
	plexStation = regexp.MustCompile(`^[0-9a-f]{24}$`)
)

// ChannelNumber refuses what is no number of a channel in a lineup.
func ChannelNumber(number string) error {
	if !channelNumber.MatchString(number) {
		return apierrors.NewBadRequest(fmt.Sprintf("%q is not a channel number like 1001 or 5.1", number))
	}
	return nil
}

// ChannelRef refuses a channel named by no id, or as no page read it.
func ChannelRef(id string, generation int64) error {
	if errs := validation.IsDNS1123Subdomain(id); len(errs) > 0 {
		return apierrors.NewBadRequest(fmt.Sprintf("%q is not the id of a channel: %v", id, errs))
	}
	if generation < 1 {
		return apierrors.NewBadRequest(fmt.Sprintf("channel %s: the request names no generation", id))
	}
	return nil
}

// ChannelEditPatch is the merge patch an edit of a channel makes, applied
// only to version: each setting the edit names, one it names empty back to
// what the playlist or the lineup gives the channel.
func ChannelEditPatch(e *pb.IptvChannelEdit, version string) ([]byte, error) {
	id := e.GetId()
	if err := ChannelRef(id, e.GetGeneration()); err != nil {
		return nil, err
	}
	spec := map[string]any{}
	if e.Active != nil {
		spec["active"] = e.GetActive()
	}
	if e.Number != nil {
		if err := ChannelNumber(e.GetNumber()); err != nil {
			return nil, apierrors.NewBadRequest(fmt.Sprintf("channel %s: %v", id, err))
		}
		spec["number"] = e.GetNumber()
	}
	for field, v := range map[string]*string{"name": e.Name, "group": e.Group, "logo": e.Logo} {
		if v != nil {
			spec[field] = clearable(*v)
		}
	}
	// The guide's settings are one object: each mode clears the others'.
	epg := map[string]any{}
	if e.Guide != nil {
		switch guide := e.GetGuide(); {
		case len(guide) > maxGuideID:
			return nil, apierrors.NewBadRequest(fmt.Sprintf("channel %s: a guide channel's id has at most %d characters", id, maxGuideID))
		case guide == "":
			epg["channelID"], epg["dummy"], epg["dummyMinutes"] = nil, nil, nil
		case guide == GuideDummy:
			epg["dummy"], epg["channelID"] = true, nil
		default:
			epg["channelID"], epg["dummy"], epg["dummyMinutes"] = guide, nil, nil
		}
	}
	if e.Plex != nil {
		switch plex := e.GetPlex(); {
		case plex == "":
			epg["plex"] = nil
		case plex == PlexOff:
			epg["plex"] = map[string]any{"off": true, "station": nil}
		case !plexStation.MatchString(plex):
			return nil, apierrors.NewBadRequest(fmt.Sprintf("channel %s: Plex station %q is not a station's id", id, plex))
		default:
			epg["plex"] = map[string]any{"station": plex, "off": nil}
		}
	}
	if len(epg) > 0 {
		spec["epg"] = epg
	}
	// A category set to nothing files the channel under none; the setting
	// cleared leaves it to the lineup's rules.
	if e.Category != nil {
		switch category := e.GetCategory(); {
		case category == "" || utf8.RuneCountInString(category) > maxCategory:
			return nil, apierrors.NewBadRequest(fmt.Sprintf(
				"channel %s: category %q is neither %s, %s nor a category's name of at most %d characters",
				id, category, CategoryAutomatic, CategoryOff, maxCategory))
		case category == CategoryAutomatic:
			spec["category"] = nil
		case category == CategoryOff:
			spec["category"] = ""
		default:
			spec["category"] = category
		}
	}
	return versioned(map[string]any{"spec": spec}, version)
}
