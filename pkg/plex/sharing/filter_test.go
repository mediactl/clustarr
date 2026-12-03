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

package sharing_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

func TestFilterEncodeParseRoundTrip(t *testing.T) {
	for name, tc := range map[string]struct {
		f    sharing.Filter
		wire string
	}{
		"empty":       {sharing.Filter{}, ""},
		"ratings":     {sharing.Filter{AllowRatings: []string{"G", "PG"}}, "contentRating=G%2CPG"},
		"all four":    {sharing.Filter{AllowRatings: []string{"G"}, ExcludeRatings: []string{"R", "NC-17"}, AllowLabels: []string{"kids"}, ExcludeLabels: []string{"private"}}, "contentRating=G|contentRating!=R%2CNC-17|label=kids|label!=private"},
		"labels only": {sharing.Filter{ExcludeLabels: []string{"private", "adult"}}, "label!=private%2Cadult"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.wire, tc.f.Encode())
			back := sharing.ParseFilter(tc.wire)
			assert.True(t, tc.f.Equal(&back), "%v != %v", tc.f, back)
		})
	}
}

func TestFilterParseIsTolerantAndOrderInsensitive(t *testing.T) {
	got := sharing.ParseFilter("label!=b,a|bogus=x|contentRating=PG%2cG|contentRating!=")
	assert.Equal(t, sharing.Filter{AllowRatings: []string{"PG", "G"}, ExcludeLabels: []string{"b", "a"}}, got)
	other := sharing.Filter{AllowRatings: []string{"G", "PG"}, ExcludeLabels: []string{"a", "b"}}
	assert.True(t, got.Equal(&other))
	diff := sharing.Filter{AllowRatings: []string{"G"}, ExcludeLabels: []string{"a", "b"}}
	assert.False(t, got.Equal(&diff))
	var nilF *sharing.Filter
	empty := sharing.Filter{}
	assert.True(t, nilF.Equal(&empty), "no filter equals an empty one")
}

func TestFilterPasses(t *testing.T) {
	for name, tc := range map[string]struct {
		f      *sharing.Filter
		rating string
		want   bool
	}{
		"no filter":      {nil, "R", true},
		"allow lists it": {&sharing.Filter{AllowRatings: []string{"G", "PG"}}, "PG", true},
		"allow omits it": {&sharing.Filter{AllowRatings: []string{"G", "PG"}}, "R", false},
		"exclude hides":  {&sharing.Filter{ExcludeRatings: []string{"R"}}, "R", false},
		"exclude spares": {&sharing.Filter{ExcludeRatings: []string{"R"}}, "PG", true},
		"labels only":    {&sharing.Filter{AllowLabels: []string{"kids"}}, "R", true},
	} {
		t.Run(name, func(t *testing.T) { assert.Equal(t, tc.want, tc.f.Passes(tc.rating)) })
	}
}
