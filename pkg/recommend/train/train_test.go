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

	"github.com/mediactl/clustarr/pkg/recommend"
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
	for configured, want := range map[string]string{"": "auto", "auto": "auto", "facts": "facts", "cards": "cards"} {
		got, err := train.Encoder(configured)
		require.NoError(t, err, configured)
		assert.Equal(t, want, got, configured)
	}
	_, err := train.Encoder("other")
	assert.Error(t, err)
}

// Section 6.3's table.
func TestEncoderFor(t *testing.T) {
	for _, tc := range []struct {
		name, configured string
		kind             recommend.Kind
		embeds           bool
		want             string
	}{
		{"a kind with a dataset", "auto", recommend.KindMovie, true, "facts"},
		{"a kind with none, an endpoint", "auto", recommend.KindSeries, true, "cards"},
		{"a kind with none, no endpoint", "auto", recommend.KindSeries, false, "facts"},
		{"unset is auto", "", recommend.KindSeries, true, "cards"},
		{"facts forces", "facts", recommend.KindSeries, true, "facts"},
		{"cards forces films", "cards", recommend.KindMovie, true, "cards"},
		{"cards forces with no endpoint", "cards", recommend.KindSeries, false, "cards"},
	} {
		assert.Equal(t, tc.want, train.EncoderFor(tc.configured, tc.kind, tc.embeds), tc.name)
	}
}

func TestParamsEncoderNamesTheCardsModel(t *testing.T) {
	assert.Equal(t, "facts", train.ParamsEncoder("facts", "nomic"))
	assert.Equal(t, "cards:nomic/card1", train.ParamsEncoder("cards", "nomic"))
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
