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

package tables_test

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/iptv/filter"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/m3u"
	"github.com/mediactl/clustarr/pkg/iptv/tables"
	"github.com/mediactl/clustarr/test/librarytest"
)

func open(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", librarytest.Start(t).DSN(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, tables.Migrate(t.Context(), db, ""))
	require.NoError(t, tables.Migrate(t.Context(), db, ""), "a migration runs again")
	return db
}

var argon = tables.Provider{Namespace: "media", Name: "argon"}

// A playlist is replaced whole when its digest moves, and only then; a
// reader pages it by name, by group and by a piece of a name.
func TestAPlaylistIsReplacedByDigestAndReadAPageAtATime(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	w, r := tables.NewWriter(db), tables.NewReader(db)
	var entries []livetvstore.PlaylistEntry
	for i := range 250 {
		grp := "News"
		if i%2 == 1 {
			grp = "Sports"
		}
		entries = append(entries, livetvstore.PlaylistEntry{Key: fmt.Sprintf("k%03d", i), Name: fmt.Sprintf("Channel %03d", i), Group: grp, URL: "http://x/{username}"})
	}
	entries = append(entries, livetvstore.PlaylistEntry{Key: "k000", Name: "a duplicate key", URL: "http://dup"})
	pl := livetvstore.Playlist{Account: "acct", FetchedAt: time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC), Entries: entries}

	done, err := w.ReplacePlaylist(ctx, argon, "d1", pl)
	require.NoError(t, err)
	assert.True(t, done)
	done, err = w.ReplacePlaylist(ctx, argon, "d1", livetvstore.Playlist{})
	require.NoError(t, err)
	assert.False(t, done, "the same digest writes nothing")

	page, total, err := r.PlaylistPage(ctx, argon, tables.PlaylistQuery{Limit: 10, Offset: 20})
	require.NoError(t, err)
	assert.Equal(t, 250, total, "a duplicate key is one entry")
	require.Len(t, page, 10)
	assert.Equal(t, "Channel 020", page[0].Name)
	_, total, err = r.PlaylistPage(ctx, argon, tables.PlaylistQuery{Group: "Sports", Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, 125, total)
	hits, total, err := r.PlaylistPage(ctx, argon, tables.PlaylistQuery{Query: "NEL 024", Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, 1, total, "a name's piece, in any case: 024")
	assert.Equal(t, "k024", hits[0].Key)
	_, total, err = r.PlaylistPage(ctx, argon, tables.PlaylistQuery{Query: "100%", Limit: 10})
	require.NoError(t, err)
	assert.Zero(t, total, "a query's % is a character, not a pattern")

	groups, err := r.PlaylistGroups(ctx, argon)
	require.NoError(t, err)
	assert.Equal(t, []tables.Group{{Name: "News", Entries: 125}, {Name: "Sports", Entries: 125}}, groups)
	byKey, err := r.PlaylistEntries(ctx, argon, []string{"k001", "nope"})
	require.NoError(t, err)
	require.Len(t, byKey, 1)
	assert.Equal(t, "Sports", byKey["k001"].Group)

	// A moved digest replaces every row.
	done, err = w.ReplacePlaylist(ctx, argon, "d2", livetvstore.Playlist{Entries: []livetvstore.PlaylistEntry{{Key: "only", Name: "Only", URL: "u"}}})
	require.NoError(t, err)
	assert.True(t, done)
	_, total, err = r.PlaylistPage(ctx, argon, tables.PlaylistQuery{Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	src, err := r.Sources(ctx, argon)
	require.NoError(t, err)
	assert.Equal(t, "d2", src[tables.KindPlaylist].Digest)
	assert.Equal(t, 1, src[tables.KindPlaylist].RowCount)
}

// A guide window is a page of its channels in the guide's order and the
// programmes overlapping the window; a guide channel is found by its name,
// the closest first.
func TestAGuideIsReadAWindowAtATime(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	w, r := tables.NewWriter(db), tables.NewReader(db)
	at := func(h int) time.Time { return time.Date(2026, 12, 3, h, 0, 0, 0, time.UTC) }
	g := livetvstore.GuideIndex{
		From:     at(0),
		Channels: []livetvstore.IndexChannel{{Number: "5", Name: "Five"}, {Number: "2", Name: "Two"}, {Number: "9", Name: "Nine"}},
		Programmes: []livetvstore.IndexProgramme{
			{Channel: "5", Start: at(1), Stop: at(2), Title: "Early", Categories: []string{"News"}},
			{Channel: "5", Start: at(3), Stop: at(5), Title: "Spans"},
			{Channel: "2", Start: at(4), Stop: at(6), Title: "Two's"},
			{Channel: "9", Start: at(3), Stop: at(4), Title: "Off the page"},
		},
	}
	_, err := w.ReplaceGuide(ctx, argon, "g1", g)
	require.NoError(t, err)
	win, err := r.GuideWindow(ctx, argon, at(4), at(8), 2, 0)
	require.NoError(t, err)
	assert.Equal(t, 3, win.Total)
	require.Len(t, win.Channels, 2)
	assert.Equal(t, "5", win.Channels[0].Number, "the guide's own order")
	var titles []string
	for _, p := range win.Programmes {
		titles = append(titles, p.Title)
	}
	assert.Equal(t, []string{"Two's", "Spans"}, titles, "overlapping the window, the page's channels only")
	early, err := r.GuideWindow(ctx, argon, at(0), at(2), 1, 0)
	require.NoError(t, err)
	require.Len(t, early.Programmes, 1)
	assert.Equal(t, []string{"News"}, early.Programmes[0].Categories)

	_, err = w.ReplaceGuideChannels(ctx, argon, "c1", []livetvstore.GuideChannel{
		{ID: "bbc.uk", DisplayName: "BBC One HD"}, {ID: "one.us", DisplayName: "One"}, {ID: "xone", DisplayName: "Xone"},
	})
	require.NoError(t, err)
	chs, err := r.GuideChannels(ctx, argon, "one", 10)
	require.NoError(t, err)
	var ids []string
	for _, c := range chs {
		ids = append(ids, c.ID)
	}
	assert.Equal(t, []string{"one.us", "bbc.uk", "xone"}, ids, "equal, then the rest by name")
}

// A provider's filters select in SQL exactly what pkg/iptv/filter selects:
// a groupTitle rule by its group, a custom one by a piece of the name, then
// include and exclude, any case unless the rule says otherwise; no rule,
// nothing.
func TestTheFiltersSelectInSQLWhatTheySelectInGo(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	w, r := tables.NewWriter(db), tables.NewReader(db)
	names := []string{"BBC One HD", "bbc two", "CNN International", "Sky Sports 1", "sky sports news", "Disney Junior", "ESPN 2 [backup]", "UK: ITV 1"}
	groups := []string{"UK | Entertainment", "uk | entertainment", "US | News", "UK | Sports", "Misc"}
	var entries []livetvstore.PlaylistEntry
	var m3us []m3u.Entry
	for i := range 80 {
		e := livetvstore.PlaylistEntry{Key: fmt.Sprintf("k%02d", i), Name: names[i%len(names)], Group: groups[i%len(groups)], URL: "u"}
		entries = append(entries, e)
		m3us = append(m3us, m3u.Entry{Key: e.Key, Name: e.Name, Group: e.Group})
	}
	_, err := w.ReplacePlaylist(ctx, argon, "d", livetvstore.Playlist{Entries: entries})
	require.NoError(t, err)
	for name, rules := range map[string][]filter.Rule{
		"none":            nil,
		"disabled":        {{Type: filter.TypeGroupTitle, Match: "Misc"}},
		"group any case":  {{Type: filter.TypeGroupTitle, Match: "UK | ENTERTAINMENT", Enabled: true}},
		"group exact":     {{Type: filter.TypeGroupTitle, Match: "UK | Entertainment", CaseSensitive: true, Enabled: true}},
		"custom":          {{Type: filter.TypeCustom, Match: "sports", Enabled: true}},
		"custom exact":    {{Type: filter.TypeCustom, Match: "Sports", CaseSensitive: true, Enabled: true}},
		"include exclude": {{Type: filter.TypeGroupTitle, Match: "uk | sports", Include: []string{"sky", "espn"}, Exclude: []string{"news"}, Enabled: true}},
		"unknown type":    {{Type: "regex", Match: ".*", Enabled: true}},
		"either": {
			{Type: filter.TypeCustom, Match: "bbc", Enabled: true},
			{Type: filter.TypeGroupTitle, Match: "Misc", Enabled: true},
		},
	} {
		want := map[string]bool{}
		for _, e := range filter.Candidates(m3us, rules) {
			want[e.Key] = true
		}
		page, total, err := r.PlaylistPage(ctx, argon, tables.PlaylistQuery{Candidates: true, Rules: rules, Limit: 1000})
		require.NoError(t, err, name)
		got := map[string]bool{}
		for _, e := range page {
			got[e.Key] = true
		}
		assert.Equal(t, want, got, name)
		assert.Equal(t, len(want), total, name)
	}
}
