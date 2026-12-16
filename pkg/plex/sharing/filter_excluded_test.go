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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

func TestWithExcludedKeepsTheFiltersOwnLabelsFirstAndAddsTheNew(t *testing.T) {
	for name, tc := range map[string]struct {
		have      []string
		add       []string
		max       int
		want      []string
		wantAdded []string
	}{
		"none held":          {nil, []string{"a", "b"}, 64, []string{"a", "b"}, []string{"a", "b"}},
		"its own come first": {[]string{"mine"}, []string{"a", "b"}, 64, []string{"mine", "a", "b"}, []string{"a", "b"}},
		"already held":       {[]string{"a"}, []string{"a", "b"}, 64, []string{"a", "b"}, []string{"b"}},
		"repeated":           {nil, []string{"a", "a"}, 64, []string{"a"}, []string{"a"}},
		"blank is skipped":   {nil, []string{"", "a"}, 64, []string{"a"}, []string{"a"}},
		"capped":             {[]string{"mine"}, []string{"a", "b", "c"}, 3, []string{"mine", "a", "b"}, []string{"a", "b"}},
		"full already":       {[]string{"x", "y"}, []string{"a"}, 2, []string{"x", "y"}, nil},
		"no cap":             {nil, []string{"a", "b", "c"}, 0, []string{"a", "b", "c"}, []string{"a", "b", "c"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := sharing.Filter{AllowRatings: []string{"G"}, ExcludeLabels: tc.have}
			got, added := f.WithExcluded(tc.max, tc.add...)
			assert.Equal(t, tc.want, got.ExcludeLabels)
			assert.Equal(t, tc.wantAdded, added)
			assert.Equal(t, []string{"G"}, got.AllowRatings, "the rest of the filter is as it was")
			assert.Equal(t, tc.have, f.ExcludeLabels, "the filter itself is not changed")
		})
	}
}

func TestWithExcludedPutsTheLabelsOnTheWire(t *testing.T) {
	var none sharing.Filter
	f, _ := none.WithExcluded(64, "clustarr-rec-1", "clustarr-rec-2")
	assert.Equal(t, "label!=clustarr-rec-1%2Cclustarr-rec-2", f.Encode())
	big := sharing.Filter{}
	for i := range 70 {
		big, _ = big.WithExcluded(64, fmt.Sprintf("l%d", i))
	}
	assert.Len(t, big.ExcludeLabels, 64)
}
