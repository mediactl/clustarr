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
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// Search. Where a result is downloaded from is left out: an indexer's
// download links carry its key. Its page on the indexer is answered, since
// that is the link a person follows from a result.
var (
	_ = enum[catalogv1.SearchPhase, pb.SearchPhase](
		catalogv1.SearchPhasePending, catalogv1.SearchPhaseRunning, catalogv1.SearchPhaseCompleted, catalogv1.SearchPhaseFailed)
	_ = enum[catalogv1.IndexerOutcomeState, pb.IndexerOutcomeState](
		catalogv1.IndexerOutcomeOK, catalogv1.IndexerOutcomeTimeout, catalogv1.IndexerOutcomeError, catalogv1.IndexerOutcomeSkipped)
	_ = enum[commonv1.ReleaseType, pb.ReleaseType](
		commonv1.ReleaseTypeSingle, commonv1.ReleaseTypeMulti, commonv1.ReleaseTypeSeasonPack, commonv1.ReleaseTypeAlbum,
		commonv1.ReleaseTypeBook, commonv1.ReleaseTypeIssue)
	_ = enum[commonv1.RejectionType, pb.RejectionType](commonv1.RejectionPermanent, commonv1.RejectionTemporary)

	Searches = Kind[catalogv1.Search, *catalogv1.Search, *pb.Search]{
		GVK: catalogv1.GroupVersion.WithKind("Search"),
		Unexposed: []string{
			"status.results.downloadURL", "status.results.magnetURL",
			"status.results.parts.downloadURL", "status.results.parts.infoURL", "status.results.parts.magnetURL",
		},
	}
)

// MaxGrabs is the most results one search is asked to grab: the size of
// the Search's list (its CRD's MaxItems, which TestASearchTakesFiftyGrabs
// holds this to).
const MaxGrabs = 50

// Grabbed says every one of guids is already asked for of a search, past
// its rejection when override: a grab asked again changes nothing.
func Grabbed(search *catalogv1.Search, guids []string, override bool) bool {
	for _, g := range guids {
		if !slices.Contains(search.Spec.Grab, g) {
			return false
		}
	}
	return len(guids) > 0 && (!override || search.Spec.Override)
}

// GrabPatch is the merge patch that asks for results of a search to be
// grabbed: the search's list of guids with these added (a merge patch
// replaces a list), at the version the search was read at.
func GrabPatch(search *catalogv1.Search, guids []string, override bool) ([]byte, error) {
	if len(guids) == 0 {
		return nil, apierrors.NewBadRequest("a grab names the guids of the results to grab")
	}
	grab := slices.Clone(search.Spec.Grab)
	for _, g := range guids {
		if g == "" {
			return nil, apierrors.NewBadRequest("a guid is not empty")
		}
		if !slices.Contains(grab, g) {
			grab = append(grab, g)
		}
	}
	if len(grab) > MaxGrabs {
		return nil, apierrors.NewBadRequest(fmt.Sprintf(
			"search %s already holds %d grabs of the %d it takes", search.Name, len(search.Spec.Grab), MaxGrabs))
	}
	spec := map[string]any{"grab": grab}
	if override {
		spec["override"] = true
	}
	return versioned(map[string]any{"spec": spec}, search.ResourceVersion)
}
