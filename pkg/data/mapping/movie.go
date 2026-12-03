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

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/names"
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

// Movie: its metadata is its provider's and is lifted beside its settings;
// its files are joined by the service; what a controller keeps for its own
// bookkeeping is left out.
var (
	_ = enumTable(moviePhases)

	Movies = Kind[catalogv1.Movie, *catalogv1.Movie, *pb.Movie]{
		GVK: catalogv1.GroupVersion.WithKind("Movie"), Lifted: []string{"metadata"},
		Computed: append([]string{"files", "state.downloads", "state.grab_pending"}, removal...),
		Unexposed: []string{
			"status.addOptionsApplied", "status.donorSearchAttempts", "status.downloadNonces", "status.downloads",
			"status.fileRef", "status.metadata.schemaVersion", "status.metadataDispatch", "status.pendingGrab",
			"status.searchAttempts", "status.searchDispatch",
		},
		Read: func(m *catalogv1.Movie, p *pb.Movie) {
			asked(m, p)
			p.State.Downloads = Downloads(m.Status.Downloads)
			p.State.GrabPending = m.Status.PendingGrab != nil
		},
	}
)

// MovieName is the name of a new Movie that names no id: made from its
// title and its TMDB id, as every other adder makes it.
func MovieName(p *pb.Movie) (string, error) {
	if p.GetTmdbId() <= 0 {
		return "", apierrors.NewBadRequest("a movie is added by its TMDB id")
	}
	if p.GetMetadata().GetTitle() == "" {
		return "", apierrors.NewBadRequest("a new movie names its id, or the title (in its metadata) its id is made from")
	}
	return names.Movie(p.GetMetadata().GetTitle(), p.GetTmdbId()), nil
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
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
