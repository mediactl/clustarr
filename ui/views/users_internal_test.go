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
	"testing"

	"github.com/stretchr/testify/assert"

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

// A row's restrictions (the designer, 2026-12-30): the library types under
// one rule share a line, and a long list names its first three and counts
// the rest. Full is every word of it, for a pointer's title.
func TestRestrictionLinesMergeTypesUnderOneRuleAndCountALongList(t *testing.T) {
	kid := "only G, TV-G, TV-Y, TV-Y7, PG"
	got := restrictionLines([]string{"Movies: " + kid, "TV: " + kid, "Music: only labelled family, kids"})
	assert.Equal(t, []restrictionLine{
		{Short: "Movies, TV: only G, TV-G, TV-Y and 2 more", Full: "Movies, TV: " + kid},
		{Short: "Music: only labelled family, kids", Full: "Music: only labelled family, kids"},
	}, got)

	// Each clause of a rule is cut by itself; a list one over the limit is
	// shorter whole than counted.
	got = restrictionLines([]string{"TV: hides TV-MA, TV-14, R, NC-17, X; hides labelled private", "Movies: only G, PG, PG-13, R"})
	assert.Equal(t, []restrictionLine{
		{Short: "TV: hides TV-MA, TV-14, R and 2 more; hides labelled private", Full: "TV: hides TV-MA, TV-14, R, NC-17, X; hides labelled private"},
		{Short: "Movies: only G, PG, PG-13, R", Full: "Movies: only G, PG, PG-13, R"},
	}, got)
	assert.Empty(t, restrictionLines(nil))
}

// A phone's row says the share in words where a wider one has badges.
func TestUserShareLine(t *testing.T) {
	assert.Equal(t, "All libraries", userShareLine(UserRow{AllLibraries: true}))
	assert.Equal(t, "All libraries · Downloads · Live TV", userShareLine(UserRow{AllLibraries: true, Features: []string{"Downloads", "Live TV"}}))
	assert.Equal(t, "2 libraries · Downloads", userShareLine(UserRow{Libraries: []UserLibrary{{Title: "Movies"}, {Title: "TV"}}, Features: []string{"Downloads"}}))
	assert.Equal(t, "1 library", userShareLine(UserRow{Libraries: []UserLibrary{{Title: "Movies"}}}))
}

// Add Managed User is its own editor: its title, where it posts, and the
// profile its select shows.
func TestTheManagedEditorIsItsOwn(t *testing.T) {
	e := UserEditor{Managed: true, Home: true}
	assert.True(t, e.addsManaged())
	assert.Equal(t, "Add Managed User", userEditorTitle(e))
	assert.Equal(t, ManagedUserPath, userEditAction(e))
	assert.Equal(t, RestrictionNone, managedRestriction(e), "none until one is chosen")
	e.Restriction = "teen"
	assert.Equal(t, "teen", managedRestriction(e))
	e.Restriction = "adult"
	assert.Equal(t, RestrictionNone, managedRestriction(e), "what Plex has not is none")
	// An existing managed member's editor is the ordinary one.
	assert.False(t, UserEditor{Managed: true, Name: "kid"}.addsManaged())
	assert.Equal(t, "Invite Plex User", userEditorTitle(UserEditor{}))
}
