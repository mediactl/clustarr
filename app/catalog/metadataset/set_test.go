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

package metadataset_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/metadataset"
)

// TestARenditionMovesTheArtwork: a width stored a moment after its image
// (kind, 2026-12-02: status kept the original alone, its widths in S3 and
// never in status) changes only the renditions, and is a change.
func TestARenditionMovesTheArtwork(t *testing.T) {
	at := metav1.NewTime(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	entry := func(rs ...catalogv1alpha1.ArtworkRendition) []catalogv1alpha1.ArtworkEntry {
		return []catalogv1alpha1.ArtworkEntry{{
			Type: catalogv1alpha1.ImageTypePoster, Source: catalogv1alpha1.ArtworkSourceCustom,
			SourceURL: "http://x/p.jpg", Digest: "d", SizeBytes: 1, UpdatedAt: at, Renditions: rs,
		}}
	}
	original := catalogv1alpha1.ArtworkRendition{Variant: "original", Width: 500, Height: 750, URL: "u500"}
	w185 := catalogv1alpha1.ArtworkRendition{Variant: "original-w185", Width: 185, Height: 278, URL: "u185"}
	assert.True(t, metadataset.SameEntries(entry(original), entry(original)))
	assert.False(t, metadataset.SameEntries(entry(original), entry(w185, original)), "a width arrived")
	assert.False(t, metadataset.SameEntries(entry(original), entry()), "the public base was removed")
	moved := original
	moved.URL = "elsewhere"
	assert.False(t, metadataset.SameEntries(entry(original), entry(moved)), "the public base moved")
}
