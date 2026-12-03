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

package cards_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// An item's pages read it from the data service's message
// (clustarr.v1.LibraryItem): every field set, by reflection -- a field
// added later is covered without anyone listing it -- must come back.
func TestAnItemSurvivesItsMessage(t *testing.T) {
	var li cards.LibraryItem
	v := reflect.ValueOf(&li).Elem()
	for i := range v.NumField() {
		f, name := v.Field(i), v.Type().Field(i).Name
		switch f.Kind() {
		case reflect.String:
			f.SetString(name + "-value")
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Int32, reflect.Int64:
			f.SetInt(int64(i + 1))
		case reflect.Slice:
			if f.Type().Elem() == reflect.TypeFor[*pb.Rating]() {
				f.Set(reflect.ValueOf([]*pb.Rating{{Source: "tmdb", ValueCentis: 780, Votes: 9}}))
			} else {
				f.Set(reflect.ValueOf([]string{name + "-a", name + "-b"}))
			}
		case reflect.Struct:
			switch f.Type() {
			case reflect.TypeFor[time.Time]():
				f.Set(reflect.ValueOf(time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC)))
			case reflect.TypeFor[cards.Ref]():
				f.Set(reflect.ValueOf(cards.Ref{Namespace: "media", Name: "dune"}))
			default:
				t.Fatalf("LibraryItem.%s is a %s; teach the test to set it", name, f.Type())
			}
		default:
			t.Fatalf("LibraryItem.%s is a %s; teach the test to set it", name, f.Type())
		}
	}
	li.Kind, li.Tab = mediakind.Movie, cards.TabMovies
	back := cards.ItemOf("media", cards.ItemMessage(li))
	require.Len(t, back.Ratings, 1)
	assert.Equal(t, li.Ratings[0].GetValueCentis(), back.Ratings[0].GetValueCentis())
	back.Ratings, li.Ratings = nil, nil
	for i := range v.NumField() {
		name := v.Type().Field(i).Name
		assert.Equal(t, reflect.ValueOf(li).Field(i).Interface(), reflect.ValueOf(back).Field(i).Interface(), "LibraryItem.%s does not survive its message", name)
	}
}
