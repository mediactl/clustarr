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

package views

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// A library's type is hidden when its title already says it: a word, whole,
// in either case, singular or plural (R3-content-B5, review 209-5). 'Movies'
// of type show is the falsifying case: its title says nothing of a show.
func TestTitleSaysType(t *testing.T) {
	for _, tc := range []struct {
		title, libType string
		want           bool
	}{
		{"TV Shows", "show", true},
		{"tv", "show", true},
		{"Shows", "show", true},
		{"Movies", "movie", true},
		{"MOVIE night", "movie", true},
		{"Anime TV", "show", true},
		{"Movies", "show", false},
		{"Anime", "show", false},
		{"Television", "show", false},
		{"Music", "artist", true},
		{"Family", "movie", false},
	} {
		assert.Equal(t, tc.want, titleSaysType(tc.title, tc.libType), "%q of type %s", tc.title, tc.libType)
	}
}

// A secondary line joins only what is there: no leading, trailing or doubled
// dot (R3-content-B5, users-7).
func TestUnmanagedSubHasNoOrphanDot(t *testing.T) {
	got := unmanagedSub(UnmanagedRow{Libraries: []string{"Movies", "TV"}, Features: []string{"", "Live TV"}})
	var texts []string
	for _, p := range got {
		texts = append(texts, p.Text)
	}
	assert.Equal(t, []string{"Movies, TV", "Live TV"}, texts)
	assert.Empty(t, unmanagedSub(UnmanagedRow{}))
	u := userSub(UserRow{Account: "a", Email: "a", Expires: "", LastSeen: "2d ago"})
	assert.Len(t, u, 2)
}

func TestCountOf(t *testing.T) {
	assert.Equal(t, "1 language", countOf(1, "language", "languages"))
	assert.Equal(t, "2 languages", countOf(2, "language", "languages"))
	assert.Equal(t, "0 languages", countOf(0, "language", "languages"))
}

// A grab's headline leads with the library's title and the episode it is
// for (R3-content-B5, activity-dashboard-1).
func TestDownloadHeadline(t *testing.T) {
	row := func(title string, kind mediakind.Kind, name string, eps ...[2]int32) DownloadRow {
		d := &pb.Download{Title: name}
		for _, e := range eps {
			d.Episodes = append(d.Episodes, &pb.EpisodeNumber{Season: e[0], Number: e[1]})
		}
		return DownloadRow{OwnerKind: kind, OwnerTitle: title, Owner: schema.ItemRef{Ref: schema.Ref{Name: "series-key"}}, Entry: d}
	}
	for _, tc := range []struct {
		name      string
		row       DownloadRow
		head, sub string
	}{
		{"one episode", row("Cardcaptor Sakura", mediakind.Series, "Cardcaptor.Sakura.S01E14.Bluray-1080p-MiniMTBB", [2]int32{1, 14}), "Cardcaptor Sakura", "S01E14 · Bluray-1080p · MiniMTBB"},
		{"dotted release, library title", row("Cardcaptor Sakura", mediakind.Series, "Cardcaptor.Sakura.S01E30.1080p.BluRay.x264-DHD", [2]int32{1, 30}), "Cardcaptor Sakura", "S01E30 · Bluray-1080p · DHD"},
		{"two episodes", row("Show", mediakind.Series, "Show.S01E13E14.1080p.BluRay.x264-GRP", [2]int32{1, 14}, [2]int32{1, 13}), "Show", "S01E13–E14 · Bluray-1080p · GRP"},
		{"season pack", row("Show", mediakind.Series, "Show.S01.1080p.BluRay.x264-GRP"), "Show", "Season 1 · Bluray-1080p · GRP"},
		{"no library title, dotted", row("", mediakind.Series, "Cardcaptor.Sakura.S01E14.1080p.BluRay.x264-GRP", [2]int32{1, 14}), "Cardcaptor Sakura", "S01E14 · Bluray-1080p · GRP"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			head, sub := downloadHeadline(tc.row)
			assert.Equal(t, tc.head, head)
			assert.Equal(t, tc.sub, sub)
			assert.NotContains(t, head+sub, "series-key")
		})
	}
}

// libraryType draws nothing for a title that says its type, and the type
// for one that does not (R3-content-B5): the template, not only the helper.
func TestLibraryTypeTemplate(t *testing.T) {
	render := func(title, libType string) string {
		var b strings.Builder
		require.NoError(t, libraryType(CatalogLibrary{Title: title, Type: libType}).Render(context.Background(), &b))
		return b.String()
	}
	assert.NotContains(t, render("TV Shows", "show"), "data-library-type")
	assert.NotContains(t, render("Movies", "movie"), "data-library-type")
	assert.Contains(t, render("Movies", "show"), "data-library-type")
}
