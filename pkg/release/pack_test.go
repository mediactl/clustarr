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

package release

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fillValue sets v, and everything under it that a ParsedRelease packs, to a
// non-zero value; slices get two elements. Fields pack leaves to a clone
// (pointers, maps) are skipped by the caller.
func fillValue(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		v.SetString("v")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int32, reflect.Int64:
		v.SetInt(-7)
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 2, 2)
		for i := range 2 {
			fillValue(s.Index(i))
		}
		v.Set(s)
	case reflect.Struct:
		for _, f := range v.Fields() {
			fillValue(f)
		}
	}
}

// TestPackRoundTripsEveryField: each field of ParsedRelease set alone comes
// back from pack and unpack unchanged. Falsify by dropping a field from pack.
func TestPackRoundTripsEveryField(t *testing.T) {
	typ := reflect.TypeFor[ParsedRelease]()
	for i := range typ.NumField() {
		f := typ.Field(i)
		switch f.Type.Kind() {
		case reflect.Pointer, reflect.Map:
			continue // kept whole; see TestPointerAnswersAreKeptWhole
		}
		t.Run(f.Name, func(t *testing.T) {
			var p ParsedRelease
			fillValue(reflect.ValueOf(&p).Elem().Field(i))
			require.True(t, packable(&p))
			assert.Equal(t, p, *unpack(pack(&p)))
		})
	}
	var all ParsedRelease
	fillValue(reflect.ValueOf(&all).Elem())
	all.AirDate, all.Music, all.Book, all.Comic, all.IDs = nil, nil, nil, nil, nil
	assert.Equal(t, all, *unpack(pack(&all)))
}

// TestPackKeepsNilApartFromEmpty: callers range over both but compare with
// reflect.DeepEqual and encode them to JSON differently.
func TestPackKeepsNilApartFromEmpty(t *testing.T) {
	p := ParsedRelease{Titles: []string{}, Seasons: []int{}, Hints: Hints{Codec: []string{}}}
	got := unpack(pack(&p))
	assert.NotNil(t, got.Titles)
	assert.NotNil(t, got.Seasons)
	assert.NotNil(t, got.Hints.Codec)
	assert.Nil(t, got.Languages)
	assert.Nil(t, got.Episodes)
	assert.Nil(t, got.Hints.HDR)
}

// TestPointerAnswersAreKeptWhole: an answer with a pointer or a map is not
// packed, and is still the caller's own copy.
func TestPointerAnswersAreKeptWhole(t *testing.T) {
	p := &ParsedRelease{Title: "x", IDs: map[string]string{"tmdb": "1"}, Music: &MusicInfo{Artist: "a"}}
	a := keep(p, nil)
	require.NotNil(t, a.whole)
	got := a.release()
	assert.Equal(t, p, got)
	got.IDs["tmdb"] = "2"
	assert.Equal(t, "1", a.release().IDs["tmdb"])
	assert.Nil(t, keep(nil, assert.AnError).release())
}

// TestCachedAnswerEqualsTheRead: over the fixture corpus, a hit is what the
// read answered, field for field and nil for nil.
func TestCachedAnswerEqualsTheRead(t *testing.T) {
	titles, kinds := corpusTitles(t, 1800)
	parseCache.Purge()
	t.Cleanup(parseCache.Purge)
	for i, title := range titles {
		o := Options{Kind: kinds[i]}
		read, rerr := Parse(title, o)
		hit, herr := Parse(title, o)
		assert.Equal(t, rerr, herr, title)
		assert.Equal(t, read, hit, title)
	}
}
