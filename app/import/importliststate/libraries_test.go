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

package importliststate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importliststate"
)

func TestLibraryOfSortsOnlyWhenItDecidesSomething(t *testing.T) {
	yes, no := new(true), new(false)
	on := &catalogv1alpha1.ListLibrary{}
	off := &catalogv1alpha1.ListLibrary{Enabled: new(false)}
	rooted := &catalogv1alpha1.ListLibrary{RootFolderRef: "anime"}
	tests := map[string]struct {
		libs  *catalogv1alpha1.ListLibraries
		kind  commonv1.MediaKind
		anime *bool
		sorts bool
		want  importliststate.Library
		known bool
	}{
		"no libraries":                       {nil, commonv1.MediaKindSeries, nil, false, importliststate.LibraryNone, true},
		"a film with Movies":                 {&catalogv1alpha1.ListLibraries{Movies: on}, commonv1.MediaKindMovie, nil, false, importliststate.LibraryMovies, true},
		"a film without Movies":              {&catalogv1alpha1.ListLibraries{TV: on}, commonv1.MediaKindMovie, nil, false, importliststate.LibraryNone, true},
		"both on: TV's, unsorted":            {&catalogv1alpha1.ListLibraries{TV: on, Anime: on}, commonv1.MediaKindSeries, nil, false, importliststate.LibraryTV, true},
		"Movies alone: a series is nobody's": {&catalogv1alpha1.ListLibraries{Movies: on}, commonv1.MediaKindSeries, nil, false, importliststate.LibraryNone, true},
		"Anime rooted, not yet sorted":       {&catalogv1alpha1.ListLibraries{Anime: rooted}, commonv1.MediaKindSeries, nil, true, importliststate.LibraryNone, false},
		"Anime rooted, an anime":             {&catalogv1alpha1.ListLibraries{Anime: rooted}, commonv1.MediaKindSeries, yes, true, importliststate.LibraryAnime, true},
		"Anime rooted, a drama":              {&catalogv1alpha1.ListLibraries{Anime: rooted}, commonv1.MediaKindSeries, no, true, importliststate.LibraryTV, true},
		"Anime off, an anime":                {&catalogv1alpha1.ListLibraries{Anime: off}, commonv1.MediaKindSeries, yes, true, importliststate.LibraryAnime, true},
		"TV off, a drama":                    {&catalogv1alpha1.ListLibraries{TV: off}, commonv1.MediaKindSeries, no, true, importliststate.LibraryTV, true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			spec := catalogv1alpha1.ImportListSpec{Libraries: tc.libs}
			assert.Equal(t, tc.sorts, importliststate.SortsSeries(spec))
			lib, known := importliststate.LibraryOf(spec, tc.kind, tc.anime)
			assert.Equal(t, tc.want, lib)
			assert.Equal(t, tc.known, known)
		})
	}
}

func TestALibraryAddsUnlessSwitchedOff(t *testing.T) {
	spec := catalogv1alpha1.ImportListSpec{Libraries: &catalogv1alpha1.ListLibraries{
		Movies: &catalogv1alpha1.ListLibrary{Enabled: new(false)},
		TV:     &catalogv1alpha1.ListLibrary{Enabled: new(true)},
	}}
	assert.False(t, importliststate.LibraryMovies.Adds(spec))
	assert.True(t, importliststate.LibraryTV.Adds(spec))
	assert.True(t, importliststate.LibraryAnime.Adds(spec), "absent adds")
	assert.True(t, importliststate.LibraryNone.Adds(spec))
}
