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

package score_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/recommend/score"
)

func repeat(n int, near score.Near) []score.Near {
	out := make([]score.Near, n)
	for i := range out {
		out[i] = near
	}
	return out
}

// TestComputeDesignExamples are §5.4's two worked examples.
func TestComputeDesignExamples(t *testing.T) {
	tests := []struct {
		name                            string
		near                            []score.Near
		b                               float64
		wantScore, wantConf, wantSteady float64
	}{
		{
			// Five seeds weighing 9.6 on average, each alike at 0.5 at confidence 1:
			// E = 2.5, score = 9.6, confidence = 2.5 / 4 = 0.625,
			// steadied = 7.2 + (9.6 - 7.2) x 0.625 = 8.7.
			name: "five seeds",
			near: []score.Near{
				{Likeness: 0.5, Weight: 10, Confidence: 1},
				{Likeness: 0.5, Weight: 10, Confidence: 1},
				{Likeness: 0.5, Weight: 9, Confidence: 1},
				{Likeness: 0.5, Weight: 9, Confidence: 1},
				{Likeness: 0.5, Weight: 10, Confidence: 1},
			},
			b: 7.2, wantScore: 9.6, wantConf: 0.625, wantSteady: 8.7,
		},
		{
			// One loved film alike at 0.5: E = 0.5, confidence 0.25, steadied 7.2 + 2.8 x 0.25 = 7.9.
			name: "one loved film",
			near: []score.Near{{Likeness: 0.5, Weight: 10, Confidence: 1}},
			b:    7.2, wantScore: 10, wantConf: 0.25, wantSteady: 7.9,
		},
		{
			name: "nothing near falls back to the community",
			near: nil, b: 7.2, wantScore: 7.2, wantConf: 0, wantSteady: 7.2,
		},
		{
			// Under 0.2 is ignored, and so is evidence of no confidence.
			name: "below the bar and no confidence",
			near: []score.Near{{Likeness: 0.19, Weight: 10, Confidence: 1}, {Likeness: 0.9, Weight: 10, Confidence: 0}},
			b:    6, wantScore: 6, wantConf: 0, wantSteady: 6,
		},
		{
			// Likeness weights the average: 0.8 at weight 10 and 0.2 at weight 0 give 8.
			name: "likeness weights the mean",
			near: []score.Near{{Likeness: 0.8, Weight: 10, Confidence: 1}, {Likeness: 0.2, Weight: 0, Confidence: 1}},
			b:    8, wantScore: 8, wantConf: 1.0 / 2.5, wantSteady: 8,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := score.Compute(tt.near, tt.b)
			assert.InDelta(t, tt.wantScore, got.Score, 1e-9)
			assert.InDelta(t, tt.wantConf, got.Confidence, 1e-9)
			assert.InDelta(t, tt.wantSteady, got.Steadied, 1e-9)
		})
	}
}

// TestWindow: only the 20 most alike are read.
func TestWindow(t *testing.T) {
	near := repeat(20, score.Near{Likeness: 0.5, Weight: 10, Confidence: 1})
	near = append(near, repeat(5, score.Near{Likeness: 0.25, Weight: 0, Confidence: 1})...)
	got := score.Compute(near, 6)
	// The five at 0.25 are the 21st to 25th: they do not pull the 10 down.
	assert.InDelta(t, 10, got.Score, 1e-9)
	// E = 20 x 0.5 = 10, confidence 10 / 11.5.
	assert.InDelta(t, 10.0/11.5, got.Confidence, 1e-9)
}

func TestCommunity(t *testing.T) {
	assert.InDelta(t, 6.5, score.Community(0, 0), 1e-9, "no votes: an average title")
	assert.InDelta(t, 6.5, score.Community(9, 0), 1e-9)
	// 300 votes weigh as much as the prior of 300: the mean of 8 and 6.5.
	assert.InDelta(t, 7.25, score.Community(8, 300), 1e-9)
	assert.InDelta(t, 9.0, score.Community(9, 3_000_000), 1e-3, "many votes: the rating itself")
	assert.Less(t, score.Community(9.5, 5), score.Community(9.5, 5000))
}

func TestRuledOut(t *testing.T) {
	like := func(m map[string]float64) func(a, b string) float64 {
		return func(a, b string) float64 { return m[b] }
	}
	tests := []struct {
		name string
		like map[string]float64
		want bool
	}{
		{"more alike to a dislike at 0.6 than any seed", map[string]float64{"d": 0.7, "s1": 0.5, "s2": 0.3}, true},
		{"a seed is as alike", map[string]float64{"d": 0.7, "s1": 0.7}, false},
		{"a seed is more alike", map[string]float64{"d": 0.7, "s1": 0.8}, false},
		{"dislike under 0.6", map[string]float64{"d": 0.59, "s1": 0.1}, false},
		{"exactly 0.6", map[string]float64{"d": 0.6}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, score.RuledOut("c", like(tt.like), []string{"d"}, []string{"s1", "s2"}))
		})
	}
	assert.False(t, score.RuledOut("c", like(map[string]float64{"d": 1}), nil, []string{"s1"}), "no dislikes")
}
