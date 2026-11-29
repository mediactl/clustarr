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

package itemstatus

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

// movedFields names what an apply changed, by top-level status field and by
// condition type, with the enumerated values that moved and never another:
// a film whose phase moved, whose Available condition's transition time
// moved, and that gained a path.
func TestMovedFieldsNamesTheFieldsAnApplyChanged(t *testing.T) {
	at := metav1.NewTime(time.Date(2026, 11, 28, 20, 0, 0, 0, time.UTC))
	later := metav1.NewTime(at.Add(time.Minute))
	before := &catalogv1alpha1.Movie{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "heat"}}
	before.Status.Phase = catalogv1alpha1.MoviePhaseUnavailable
	before.Status.Conditions = []metav1.Condition{
		{Type: "Available", Status: metav1.ConditionFalse, Reason: "Pending", LastTransitionTime: at},
		{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Reconciled", LastTransitionTime: at},
	}
	after := before.DeepCopy()
	assert.Empty(t, MovedFields(before, after), "an apply that changed nothing named a field")

	after.Status.Phase = catalogv1alpha1.MoviePhaseTranscoded
	after.Status.Path = "/data/media/movies/Heat (1995)"
	after.Status.Conditions[0].LastTransitionTime = later
	got := MovedFields(before, after)
	assert.Equal(t, []string{"conditions[Available]", "path", "phase{Unavailable>Transcoded}"}, got)
	for _, f := range got {
		assert.NotContains(t, f, "Heat", "a value was named")
	}

	gone := before.DeepCopy()
	gone.Status.Conditions = gone.Status.Conditions[:1]
	gone.Status.Phase = ""
	assert.Equal(t, []string{"conditions[Ready]{reason:Reconciled>-,status:True>-}", "phase{Unavailable>-}"}, MovedFields(before, gone), "a field or a condition an apply released is not named")
}

// A block's enumerated values are named before and after -- the transcode
// block's reason -- and its free text never is: the message, the profile's
// path, a title.
func TestMovedFieldsNamesABlocksEnumsAndNoText(t *testing.T) {
	before := &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "one-piece-s14e26"}}
	before.Status.Transcode = &catalogv1alpha1.TranscodeState{
		Phase: catalogv1alpha1.TranscodePhasePlanned, Reason: "WaitingForSlot", Message: "waiting for a free intel slot",
	}
	after := before.DeepCopy()
	after.Status.Transcode.Reason, after.Status.Transcode.Message = "PoolDraining", "the pool for One Piece is draining at /data/media/tv"
	got := MovedFields(before, after)
	assert.Equal(t, []string{"transcode{phase:Planned,reason:WaitingForSlot>PoolDraining}"}, got, "the block's phase, which did not move, is named as where the wait stood")
	for _, f := range got {
		assert.NotContains(t, f, "One Piece")
		assert.NotContains(t, f, "/data")
		assert.NotContains(t, f, "waiting")
	}
	text := before.DeepCopy()
	text.Status.Transcode.Message = "something else entirely"
	assert.Equal(t, []string{"transcode"}, MovedFields(before, text), "a block whose text alone moved names no value")
}

// A top-level flag or count is named with its direction (an Album's hasFile
// and trackFileCount at set 15's start could not be read as a correction or
// a regression); its text siblings are not.
func TestMovedFieldsNamesAFlagsAndACountsDirection(t *testing.T) {
	before := &catalogv1alpha1.Album{ObjectMeta: metav1.ObjectMeta{Namespace: "music", Name: "midland"}}
	before.Status.HasFile, before.Status.TrackFileCount, before.Status.Path = true, 14, "/data/media/music/Midland"
	after := before.DeepCopy()
	after.Status.HasFile, after.Status.TrackFileCount, after.Status.Path = false, 0, "/data/media/music/Midland (Deluxe)"
	got := MovedFields(before, after)
	slices.Sort(got)
	// false and 0 are omitted from the stored status, and read as "-".
	assert.Equal(t, []string{"hasFile{true>-}", "path", "trackFileCount{14>-}"}, got)
	assert.Equal(t, []string{"hasFile{->true}"}, MovedFields(after, &catalogv1alpha1.Album{
		ObjectMeta: after.ObjectMeta, Status: catalogv1alpha1.AlbumStatus{HasFile: true, Path: after.Status.Path},
	}))
}

// What the apply answered is compared in the item's own type: an apply
// configuration keeps the zeros it was sent (false, 0) that the typed item
// omits, and compared as it came every such field read as moved -- sets 15
// and 16b logged hasFile{->false} on every file-less Album a start wrote.
func TestTheAnswerIsComparedInTheItemsOwnType(t *testing.T) {
	item := &catalogv1alpha1.Album{ObjectMeta: metav1.ObjectMeta{Namespace: "music", Name: "midland"}}
	item.Status.Path = "/data/media/music/Midland"
	applied := catalogac.Album("midland", "music").WithStatus(catalogac.AlbumStatus().
		WithPath("/data/media/music/Midland").WithHasFile(false).WithTrackFileCount(0).WithFileFormatScore(0).WithCutoffMet(false))
	assert.NotEmpty(t, MovedFields(item, applied), "setup: the apply configuration as it came reads its zeros as moved")
	assert.Empty(t, MovedFields(item, typedLike(item, applied)))
	moved := catalogac.Album("midland", "music").WithStatus(catalogac.AlbumStatus().
		WithPath("/data/media/music/Midland").WithHasFile(true).WithTrackFileCount(3))
	got := MovedFields(item, typedLike(item, moved))
	slices.Sort(got)
	assert.Equal(t, []string{"hasFile{->true}", "trackFileCount{->3}"}, got)
}
