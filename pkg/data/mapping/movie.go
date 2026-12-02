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
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

var moviePhases = map[catalogv1.MoviePhase]pb.MoviePhase{
	catalogv1.MoviePhasePending:           pb.MoviePhase_MOVIE_PHASE_PENDING,
	catalogv1.MoviePhaseUnavailable:       pb.MoviePhase_MOVIE_PHASE_UNAVAILABLE,
	catalogv1.MoviePhaseWanted:            pb.MoviePhase_MOVIE_PHASE_WANTED,
	catalogv1.MoviePhaseDelayed:           pb.MoviePhase_MOVIE_PHASE_DELAYED,
	catalogv1.MoviePhaseDownloading:       pb.MoviePhase_MOVIE_PHASE_DOWNLOADING,
	catalogv1.MoviePhaseImported:          pb.MoviePhase_MOVIE_PHASE_IMPORTED,
	catalogv1.MoviePhaseTranscoded:        pb.MoviePhase_MOVIE_PHASE_TRANSCODED,
	catalogv1.MoviePhaseCutoffUnmet:       pb.MoviePhase_MOVIE_PHASE_CUTOFF_UNMET,
	catalogv1.MoviePhaseCutoffUnevaluated: pb.MoviePhase_MOVIE_PHASE_CUTOFF_UNEVALUATED,
	catalogv1.MoviePhaseUnmonitored:       pb.MoviePhase_MOVIE_PHASE_UNMONITORED,
}

// MoviePhaseName is the phase a controller writes for a phase on the wire,
// "" for one it has no name for: what a list filters by.
func MoviePhaseName(p pb.MoviePhase) string {
	for name, v := range moviePhases {
		if v == p {
			return string(name)
		}
	}
	return ""
}

var minimumAvailabilities = map[catalogv1.MinimumAvailability]pb.MinimumAvailability{
	catalogv1.MinimumAvailabilityTBA:       pb.MinimumAvailability_MINIMUM_AVAILABILITY_TBA,
	catalogv1.MinimumAvailabilityAnnounced: pb.MinimumAvailability_MINIMUM_AVAILABILITY_ANNOUNCED,
	catalogv1.MinimumAvailabilityInCinemas: pb.MinimumAvailability_MINIMUM_AVAILABILITY_IN_CINEMAS,
	catalogv1.MinimumAvailabilityReleased:  pb.MinimumAvailability_MINIMUM_AVAILABILITY_RELEASED,
}

// minimumAvailabilityName is the spec's value of an availability; "" for
// the unspecified one, which leaves the kind's default.
func minimumAvailabilityName(v pb.MinimumAvailability) (catalogv1.MinimumAvailability, error) {
	if v == pb.MinimumAvailability_MINIMUM_AVAILABILITY_UNSPECIFIED {
		return "", nil
	}
	for name, e := range minimumAvailabilities {
		if e == v {
			return name, nil
		}
	}
	return "", apierrors.NewBadRequest(fmt.Sprintf("minimum_availability %d is no availability", v))
}

// Movie maps a Movie and its files to the message.
func Movie(m *catalogv1.Movie, files []*catalogv1.MediaFile) *pb.Movie {
	out := &pb.Movie{
		Id: m.Name, TmdbId: m.Spec.TmdbID, Monitored: ptr.Deref(m.Spec.Monitored, false),
		MinimumAvailability:   minimumAvailabilities[m.Spec.MinimumAvailability],
		AvailabilityDelayDays: m.Spec.AvailabilityDelayDays,
		QualityProfile:        m.Spec.QualityProfileRef, RootFolder: m.Spec.RootFolderRef,
		DelayProfile: ptr.Deref(m.Spec.DelayProfileRef, ""), TranscodeProfile: ptr.Deref(m.Spec.TranscodeProfileRef, ""),
		SubtitleProfile: ptr.Deref(m.Spec.SubtitleProfileRef, ""), Folder: ptr.Deref(m.Spec.Folder, ""),
		Region: m.Spec.Region, Tags: m.Spec.Tags,
		CreatedAt: timeValue(m.CreationTimestamp), Version: m.ResourceVersion,
	}
	if md := m.Status.Metadata; md != nil {
		out.Title, out.OriginalTitle, out.SortTitle, out.Year = md.Title, md.OriginalTitle, md.SortTitle, md.Year
		out.Overview, out.RuntimeMinutes, out.Genres, out.Certification = md.Overview, md.RuntimeMinutes, md.Genres, md.Certification
		out.Tagline, out.Studios, out.ReleaseStatus = md.Tagline, md.Studios, string(md.Status)
		out.InCinemas, out.DigitalRelease, out.PhysicalRelease = timeOf(md.InCinemas), timeOf(md.DigitalRelease), timeOf(md.PhysicalRelease)
		out.ExternalIds, out.Images, out.MetadataRefreshedAt = md.ExternalIDs, Images(md.Images), timeValue(md.RefreshedAt)
	}
	st := m.Status
	out.State = &pb.MovieState{
		Phase: moviePhases[st.Phase], Available: st.Available, AvailableAt: timeOf(st.AvailableAt), Path: st.Path,
		HasFile: st.HasFile, CutoffMet: st.CutoffMet, Downloads: Downloads(st.Downloads), LastSearchedAt: timeOf(st.LastSearchedAt),
		DeleteRequested: m.Annotations[catalogv1.AnnotationDelete] != "", DeleteError: m.Annotations[catalogv1.AnnotationDeleteError],
	}
	if st.FileQuality != nil {
		out.State.FileQuality = Quality(*st.FileQuality)
	}
	for _, f := range files {
		out.Files = append(out.Files, MediaFile(f))
	}
	return out
}

// movieSettable is p with only what a person sets, and the title a new
// Movie's id is made from.
func movieSettable(p *pb.Movie) *pb.Movie {
	return &pb.Movie{
		Id: p.GetId(), TmdbId: p.GetTmdbId(), Monitored: p.GetMonitored(), MinimumAvailability: p.GetMinimumAvailability(),
		AvailabilityDelayDays: p.GetAvailabilityDelayDays(), QualityProfile: p.GetQualityProfile(), RootFolder: p.GetRootFolder(),
		DelayProfile: p.GetDelayProfile(), TranscodeProfile: p.GetTranscodeProfile(), SubtitleProfile: p.GetSubtitleProfile(),
		Folder: p.GetFolder(), Region: p.GetRegion(), Tags: p.GetTags(), Title: p.GetTitle(),
	}
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// NewMovie is the Movie a create request asks for, named name: its spec
// from what the message sets. A message that sets what only a provider or
// a controller writes is refused.
func NewMovie(p *pb.Movie, namespace, name string) (*catalogv1.Movie, error) {
	if !proto.Equal(p, movieSettable(p)) {
		return nil, apierrors.NewBadRequest("a new movie carries what a person sets, and a title to name it by: its metadata, state and files are output only")
	}
	if p.GetTmdbId() <= 0 {
		return nil, apierrors.NewBadRequest("a movie is added by its TMDB id")
	}
	availability, err := minimumAvailabilityName(p.GetMinimumAvailability())
	if err != nil {
		return nil, err
	}
	m := &catalogv1.Movie{
		TypeMeta:   metav1.TypeMeta{APIVersion: catalogv1.GroupVersion.String(), Kind: "Movie"},
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: catalogv1.MovieSpec{
			TmdbID: p.GetTmdbId(), Monitored: ptr.To(p.GetMonitored()), MinimumAvailability: availability,
			AvailabilityDelayDays: p.GetAvailabilityDelayDays(), QualityProfileRef: p.GetQualityProfile(), RootFolderRef: p.GetRootFolder(),
			DelayProfileRef: optional(p.GetDelayProfile()), TranscodeProfileRef: optional(p.GetTranscodeProfile()),
			SubtitleProfileRef: optional(p.GetSubtitleProfile()), Folder: optional(p.GetFolder()), Region: p.GetRegion(), Tags: p.GetTags(),
		},
	}
	return m, nil
}

// movieFields are the settings an update's mask may name: each is the spec
// leaf it is, and its value in a merge patch (nil clears an optional one).
var movieFields = map[string]field[*pb.Movie]{
	"monitored": func(p *pb.Movie) (string, any, error) { return "monitored", p.GetMonitored(), nil },
	"minimum_availability": func(p *pb.Movie) (string, any, error) {
		v, err := minimumAvailabilityName(p.GetMinimumAvailability())
		if err == nil && v == "" {
			err = apierrors.NewBadRequest("minimum_availability is set to an availability")
		}
		return "minimumAvailability", string(v), err
	},
	"availability_delay_days": func(p *pb.Movie) (string, any, error) {
		return "availabilityDelayDays", p.GetAvailabilityDelayDays(), nil
	},
	"quality_profile": func(p *pb.Movie) (string, any, error) {
		return "qualityProfileRef", p.GetQualityProfile(), required("quality_profile", p.GetQualityProfile())
	},
	"root_folder": func(p *pb.Movie) (string, any, error) {
		return "rootFolderRef", p.GetRootFolder(), required("root_folder", p.GetRootFolder())
	},
	"delay_profile": func(p *pb.Movie) (string, any, error) { return "delayProfileRef", clearable(p.GetDelayProfile()), nil },
	"transcode_profile": func(p *pb.Movie) (string, any, error) {
		return "transcodeProfileRef", clearable(p.GetTranscodeProfile()), nil
	},
	"subtitle_profile": func(p *pb.Movie) (string, any, error) {
		return "subtitleProfileRef", clearable(p.GetSubtitleProfile()), nil
	},
	"folder": func(p *pb.Movie) (string, any, error) { return "folder", clearable(p.GetFolder()), nil },
	"region": func(p *pb.Movie) (string, any, error) { return "region", clearable(p.GetRegion()), nil },
	"tags": func(p *pb.Movie) (string, any, error) {
		if len(p.GetTags()) == 0 {
			return "tags", nil, nil
		}
		return "tags", p.GetTags(), nil
	},
}

func required(field, v string) error {
	if v == "" {
		return apierrors.NewBadRequest(field + " cannot be cleared")
	}
	return nil
}

// clearable is a string as a merge patch sets it: null removes the leaf.
func clearable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// MoviePatch is the merge patch an update of the fields mask names makes:
// each named field's spec leaf, and the version the update was read at
// when it carries one.
func MoviePatch(p *pb.Movie, mask []string) ([]byte, error) {
	return specPatch("movie", p, mask, movieFields, p.GetVersion())
}

// DeletePatch is the merge patch that asks for an item's removal from the
// library, as the library-delete controller reads it: the mode, whether
// import lists are kept from adding it again, and any earlier refusal
// cleared.
func DeletePatch(files, addExclusion bool) ([]byte, error) {
	mode := catalogv1.DeleteRecords
	if files {
		mode = catalogv1.DeleteFiles
	}
	annotations := map[string]any{
		catalogv1.AnnotationDelete:             mode,
		catalogv1.AnnotationDeleteAddExclusion: nil,
		catalogv1.AnnotationDeleteError:        nil,
	}
	if addExclusion {
		annotations[catalogv1.AnnotationDeleteAddExclusion] = "true"
	}
	return json.Marshal(map[string]any{"metadata": map[string]any{"annotations": annotations}})
}

// RefreshPatch is the merge patch that asks for an item's metadata to be
// fetched again: the request's time, which the metadata stage acts on once.
func RefreshPatch(at time.Time) ([]byte, error) {
	return json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]any{
		catalogv1.AnnotationRefreshMetadata: strconv.FormatInt(unixSeconds(at), 10),
	}}})
}
