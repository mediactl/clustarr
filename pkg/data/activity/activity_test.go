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

package activity_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/activity"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// file is a probed file of kind, as the data service maps one.
func file(kind commonv1.MediaKind) *pb.MediaFile {
	mf := &catalogv1.MediaFile{ObjectMeta: metav1.ObjectMeta{Name: "f", Namespace: "media"}}
	mf.Spec.MediaRef, mf.Spec.Path = commonv1.MediaRef{Kind: kind, Name: "x"}, "/data/media/f.mkv"
	mf.Status.ProbeHash = "p"
	return mapping.MediaFile(mf)
}

// Only a movie's or an episode's file has markers to look for.
func TestOnlyVideoFilesHaveMarkers(t *testing.T) {
	_, list, ok := activity.Markers(file(commonv1.MediaKindEpisode))
	assert.True(t, ok)
	assert.Equal(t, pb.ActivityList_ACTIVITY_LIST_MARKERS_PENDING, list)
	for _, k := range []commonv1.MediaKind{commonv1.MediaKindAlbum, commonv1.MediaKindAudiobook, commonv1.MediaKindBook} {
		_, _, ok := activity.Markers(file(k))
		assert.False(t, ok, k)
	}
}
