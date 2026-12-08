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

package grabplan_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/grabplan"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// An indexer's release text reaches status.downloads[].release, and the
// apiserver and the library store refuse an apply holding a C1 rune
// ("control characters are not allowed"): the entry keeps it as U+FFFD.
func TestDownloadReleaseScrubsAnIndexersText(t *testing.T) {
	r := grabplan.DownloadRelease(commonv1.ReleaseInfo{
		Title: "Movie\u0086.2020", IndexerName: "idx\u009f", ReleaseGroup: "GRP￿", Edition: "Ext\u0080ended",
	}, 0)
	for _, s := range []string{r.Title, r.IndexerName, r.ReleaseGroup, r.Edition} {
		assert.False(t, k8s.HasUnapplyable(s), "%q", s)
		assert.Contains(t, s, "�")
	}
}
