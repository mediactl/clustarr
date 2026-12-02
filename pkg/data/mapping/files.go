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
	"strconv"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	transcodev1 "github.com/mediactl/clustarr/api/transcode/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// What a person asks of a file is an annotation on its MediaFile (ADR-0016;
// the forms are api/catalog's mediafile annotations'): a one-shot request
// is a nonce, the time it was asked, and a standing one a value kept until
// it is taken back.

// The one-shot requests of a file.
const (
	RetryTranscode  = catalogv1.AnnotationTranscodeRetry
	CancelTranscode = catalogv1.AnnotationTranscodeCancel
	SearchSubtitles = catalogv1.AnnotationSubtitleSearch
	Reprobe         = catalogv1.AnnotationReprobe
)

// FileRequestPatch is the merge patch that makes a one-shot request of a
// file.
func FileRequestPatch(request string, now time.Time) ([]byte, error) {
	v := nonce(now)
	return AnnotationPatch(request, &v, "")
}

// TranscodeOptionsPatch is the merge patch that sets what a person asks of
// a file's transcode: each option the request carries, set or taken back,
// and the others left.
func TranscodeOptionsPatch(req *pb.SetTranscodeOptionsRequest) ([]byte, error) {
	a := map[string]any{}
	flag := func(key string, v *bool) {
		switch {
		case v == nil:
		case *v:
			a[key] = "true"
		default:
			a[key] = nil
		}
	}
	flag(catalogv1.AnnotationTranscodeSuspend, req.Suspended)
	flag(catalogv1.AnnotationTranscodeExclude, req.Excluded)
	flag(catalogv1.AnnotationUpgradeable, req.Upgradeable)
	switch {
	case req.Priority != nil && req.GetClearPriority():
		return nil, apierrors.NewBadRequest("a priority is set or cleared: not both")
	case req.Priority != nil:
		a[catalogv1.AnnotationTranscodePriority] = strconv.Itoa(int(req.GetPriority()))
	case req.GetClearPriority():
		a[catalogv1.AnnotationTranscodePriority] = nil
	}
	hardware := EnumName[transcodev1.Hardware](req.GetHardware())
	switch {
	case req.GetHardware() != pb.Hardware_HARDWARE_UNSPECIFIED && req.GetClearHardware():
		return nil, apierrors.NewBadRequest("an encoder is set or cleared: not both")
	case req.GetHardware() != pb.Hardware_HARDWARE_UNSPECIFIED && hardware == "":
		return nil, apierrors.NewBadRequest("hardware " + strconv.Itoa(int(req.GetHardware())) + " is no encoder")
	case hardware != "":
		a[catalogv1.AnnotationTranscodeHardware] = hardware
	case req.GetClearHardware():
		a[catalogv1.AnnotationTranscodeHardware] = nil
	}
	if len(a) == 0 {
		return nil, apierrors.NewBadRequest("the request sets no option")
	}
	return json.Marshal(map[string]any{"metadata": map[string]any{"annotations": a}})
}

// MediaKindName is the kind of item a list of files is of, as a file names
// it; "" for the unspecified one and for a number that is no kind.
func MediaKindName(kind pb.MediaKind) string { return EnumName[commonv1.MediaKind](kind) }
