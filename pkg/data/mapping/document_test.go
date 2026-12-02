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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	downloadv1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	subtitlev1 "github.com/mediactl/clustarr/api/subtitle/v1alpha1"
	transcodev1 "github.com/mediactl/clustarr/api/transcode/v1alpha1"
)

// spec is the spec of an update's document.
func spec(t *testing.T, doc []byte, err error) map[string]any {
	t.Helper()
	require.NoError(t, err)
	var whole struct {
		Spec map[string]any `json:"spec"`
	}
	require.NoError(t, json.Unmarshal(doc, &whole))
	return whole.Spec
}

// TestAnUpdateWritesTheZerosASchemaWouldDefaultAway: a custom resource's
// type leaves a zero setting out of its JSON, and the kind's schema gives
// an absent setting its default, so a cutoff score, a priority or a
// threshold a person set to 0 through the typed service would read back
// as its default (the typed-client defaulting trap; the ui's forms wrote
// maps and never met it). An update's document writes those zeros out:
// the numbers and switches the schema defaults to something else and
// allows to be zero, wherever they are in the spec, and nothing more -- a
// count whose least value is 1 is absent because it is unset, and a
// setting with no default is left to the type.
func TestAnUpdateWritesTheZerosASchemaWouldDefaultAway(t *testing.T) {
	qp := &catalogv1.QualityProfile{}
	qp.Name = "hd"
	doc, err := QualityProfiles.Document(qp)
	got := spec(t, doc, err)
	assert.EqualValues(t, 0, got["cutoffFormatScore"], "defaults to 10000, and 0 is a score")
	assert.EqualValues(t, 0, got["minUpgradeFormatScore"])
	assert.NotContains(t, got, "language", "an empty string is no value of a setting with a default")
	assert.NotContains(t, got, "upgradeAllowed", "a pointer says for itself whether it is set")
	qp.Spec.CutoffFormatScore = 400
	doc, err = QualityProfiles.Document(qp)
	assert.EqualValues(t, 400, spec(t, doc, err)["cutoffFormatScore"], "what is set is what is written")

	tp := &transcodev1.TranscodeProfile{}
	doc, err = TranscodeProfiles.Document(tp)
	got = spec(t, doc, err)
	assert.EqualValues(t, 0, got["priority"])
	assert.EqualValues(t, 0, got["ttlSecondsAfterFinished"])

	// A count whose least value is 1 is left out: zero there is unset.
	dp := &catalogv1.DelayProfile{}
	doc, err = DelayProfiles.Document(dp)
	assert.NotContains(t, spec(t, doc, err), "order")
	mp := &catalogv1.MetadataProvider{}
	doc, err = MetadataProviders.Document(mp)
	assert.NotContains(t, spec(t, doc, err), "priority")

	// Inside the spec: a nested object's, and one that is not there is
	// not made for it.
	sp := &subtitlev1.SubtitleProfile{}
	doc, err = SubtitleProfiles.Document(sp)
	got = spec(t, doc, err)
	assert.Equal(t, map[string]any{"episode": float64(0), "movie": float64(0)}, got["minScorePercent"])
	dc := &downloadv1.DownloadClient{}
	doc, err = DownloadClients.Document(dc)
	got = spec(t, doc, err)
	assert.NotContains(t, got, "usenet")
	assert.NotContains(t, got, "replicas", "at least one replica")
	dc.Spec.Usenet = &downloadv1.UsenetSpec{}
	doc, err = DownloadClients.Document(dc)
	usenet, _ := spec(t, doc, err)["usenet"].(map[string]any)
	require.NotNil(t, usenet)
	assert.EqualValues(t, 0, usenet["abortHealthPercent"], "0 never aborts a download for its health")

	// A library row has no schema here: the store defaults it.
	album := &catalogv1.Album{}
	doc, err = Albums.Document(album)
	require.NoError(t, err)
	plain, err := json.Marshal(album)
	require.NoError(t, err)
	assert.JSONEq(t, string(plain), string(doc))
}
