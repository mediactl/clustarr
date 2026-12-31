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

package train_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend/linear/ease"
	"github.com/mediactl/clustarr/pkg/recommend/train"
)

// The contract writes EASE's two parameters again, to keep gonum out of the
// manager.
func TestEaseParametersAreTheTrainers(t *testing.T) {
	assert.InDelta(t, ease.Lambda, train.Defaults().Lambda, 0)
	assert.Equal(t, ease.K, train.Defaults().EaseK)
}

func TestEncoder(t *testing.T) {
	for _, configured := range []string{"", "auto", "facts", "cards"} {
		got, err := train.Encoder(configured)
		require.NoError(t, err, configured)
		assert.Equal(t, "facts", got, configured)
	}
	_, err := train.Encoder("other")
	assert.Error(t, err)
}

func TestMetaRoundTripsAndTheDigestFollowsTheInputs(t *testing.T) {
	m := train.Meta{
		Library: "Films", Kind: "movie", Built: time.UnixMilli(1234567).UTC(),
		Dataset: "d", DatasetVersion: "v", Universe: "u", Titles: 3, Params: "p", Encoder: "facts",
		Quality: train.Quality{"join": {"5": {NDCG: 12, Recall: 34, People: 5}}},
		LastDay: time.Date(2023, 10, 12, 0, 0, 0, 0, time.UTC), Judged: true, People: 120,
	}
	assert.Equal(t, m, train.ParseMeta(m.Metadata("test")))
	assert.Equal(t, "2023-10-12", m.Metadata("test")[train.MetaLastDay])
	content := train.Meta{Library: "Films", Kind: "movie", Built: m.Built}
	assert.NotContains(t, content.Metadata("test"), train.MetaLastDay)
	assert.Zero(t, train.ParseMeta(content.Metadata("test")).LastDay)
	p := train.Defaults()
	q := p
	q.Version++
	assert.NotEqual(t, p.Digest("facts"), q.Digest("facts"))
	assert.NotEqual(t, p.Digest("facts"), p.Digest("cards"))
}
