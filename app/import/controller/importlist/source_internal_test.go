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

package importlist

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	pkgimportlist "github.com/mediactl/clustarr/pkg/importlist"
)

// What a list declares as an added item's source: itself, and who asked
// where the provider says, within what the field takes, so that no name
// the schema would refuse keeps a title from being added.
func TestAddSourceNamesTheListAndWhoAskedWithinTheFieldsCaps(t *testing.T) {
	long := strings.Repeat("é", commonv1.MaxRequestedByNameLength+40)
	var crowd []string
	for i := range commonv1.MaxRequestedBy + 5 {
		crowd = append(crowd, "member-"+string(rune('a'+i)))
	}
	cases := []struct {
		name string
		by   []string
		want []string
	}{
		{name: "a list that is nobody's", by: nil, want: nil},
		{name: "the members, in the order read", by: []string{"Robin", "Sam"}, want: []string{"Robin", "Sam"}},
		{name: "no empty name and none twice", by: []string{" Robin ", "", "Robin", "  "}, want: []string{"Robin"}},
		{name: "a name longer than the field takes", by: []string{long}, want: []string{strings.Repeat("é", commonv1.MaxRequestedByNameLength)}},
		{name: "more members than the field takes", by: crowd, want: crowd[:commonv1.MaxRequestedBy]},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := pkgimportlist.Item{Title: "Dune", RequestedBy: tc.by}
			got := addSource("home", item)
			assert.Equal(t, commonv1.AddSource{ImportListRef: "home", RequestedBy: tc.want}, got)

			// Both kinds declare it.
			movie := movieSpecFor("home", item, catalogv1alpha1.ListDefaults{}, 438631)
			series := seriesSpecFor("home", item, catalogv1alpha1.ListDefaults{}, 82728)
			assert.Equal(t, got, *movie.Source)
			assert.Equal(t, got, *series.Source)
		})
	}
}
