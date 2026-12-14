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

package author_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/author"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
)

func TestRollup(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		count, fileCount := author.Rollup(nil)
		assert.Equal(t, int32(0), count)
		assert.Equal(t, int32(0), fileCount)
	})

	t.Run("counts total and file-backed books", func(t *testing.T) {
		books := []catalogv1alpha1.Book{
			{Status: catalogv1alpha1.BookStatus{HasFile: true}},
			{Status: catalogv1alpha1.BookStatus{HasFile: false}},
			{Status: catalogv1alpha1.BookStatus{HasFile: true}},
		}
		count, fileCount := author.Rollup(books)
		assert.Equal(t, int32(3), count)
		assert.Equal(t, int32(2), fileCount)
	})
}

// An author known by its Audible id holds audiobooks: its counts are theirs
// and its container rollup reads each one's monitor flag (true unset),
// phase, file and release date, as it reads a Book's.
func TestAudiobookRollup(t *testing.T) {
	released := metav1.NewTime(time.Date(2015, time.November, 20, 0, 0, 0, 0, time.UTC))
	audiobooks := []catalogv1alpha1.Audiobook{
		{Status: catalogv1alpha1.AudiobookStatus{HasFile: true, Phase: commonv1.LeafPhaseImported, Metadata: &catalogv1alpha1.AudiobookMetadata{ReleaseDate: &released}}},
		{Spec: catalogv1alpha1.AudiobookSpec{Monitored: new(false)}, Status: catalogv1alpha1.AudiobookStatus{Phase: commonv1.LeafPhaseUnmonitored}},
		{Status: catalogv1alpha1.AudiobookStatus{Phase: commonv1.LeafPhaseWanted}},
	}
	count, fileCount := author.AudiobookRollup(audiobooks)
	assert.Equal(t, int32(3), count)
	assert.Equal(t, int32(1), fileCount)

	assert.Equal(t, []rollup.ContainerChild{
		{Monitored: true, Phase: commonv1.LeafPhaseImported, HasFile: true, ReleaseDate: &released},
		{Monitored: false, Phase: commonv1.LeafPhaseUnmonitored},
		{Monitored: true, Phase: commonv1.LeafPhaseWanted},
	}, author.AudiobookChildren(audiobooks))

	count, fileCount = author.AudiobookRollup(nil)
	assert.Zero(t, count)
	assert.Zero(t, fileCount)
	assert.Empty(t, author.AudiobookChildren(nil))
}
