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

package tuner_test

import (
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/livetv/tuner"
)

// The fixture playlist (test/data/iptv/m3u_plus.m3u) as an Xtream panel's
// API lists it: its groups as live categories, its entries as live streams,
// ids and category ids as numbers or strings, as panels send them.
const (
	fixtureCategories = `[{"category_id":"1","category_name":"UK | Entertainment","parent_id":0},
{"category_id":"2","category_name":"UK | News","parent_id":0},
{"category_id":3,"category_name":"Sports","parent_id":0},
{"category_id":"4","category_name":"Misc","parent_id":0}]`
	fixtureStreams = `[
{"num":1,"name":"BBC One HD","stream_type":"live","stream_id":1001,"stream_icon":"http://logo.example/bbc1.png","epg_channel_id":"bbc1.uk","category_id":"1"},
{"num":2,"name":"News, Live","stream_type":"live","stream_id":"1002","stream_icon":"","epg_channel_id":"","category_id":"2"},
{"num":3,"name":"Sports 1","stream_type":"live","stream_id":1003,"stream_icon":"","epg_channel_id":"dup.id","category_id":3},
{"num":4,"name":"Sports 2","stream_type":"live","stream_id":1004,"stream_icon":null,"epg_channel_id":"dup.id","category_id":"3"},
{"num":5,"name":"No Attributes","stream_type":"live","stream_id":1005,"epg_channel_id":null,"category_id":"4"},
{"num":6,"name":"Orphan","stream_type":"live","stream_id":1006,"epg_channel_id":"nogroup","category_id":null}]`
)

// refusingPanel is the fixture panel answering get.php with code and an
// empty body, its API listing the fixture playlist.
func refusingPanel(t *testing.T, code int32) *provider {
	p := newProvider(t)
	p.refusePlaylist.Store(code)
	cats, streams := fixtureCategories, fixtureStreams
	p.categories.Store(&cats)
	p.streams.Store(&streams)
	return p
}

// TestAPanelThatRefusesItsPlaylistIsReadFromItsAPI: one panel answers every
// get.php with HTTP 884 and an empty body, whatever the client, while its
// player_api.php lists 57,432 live streams that play (owner, 2026-12-14,
// asking for a second IPTV provider on such a panel). The tuner reads the live
// playlist from the API instead, and it is the playlist get.php would have
// given: the same channels under the same keys, mapped to the same guide,
// the same blocks, and a stream that plays from /live/.
func TestAPanelThatRefusesItsPlaylistIsReadFromItsAPI(t *testing.T) {
	served := newProvider(t)
	want := start(t, newStore(t), config(served.srv.URL)).fetched(t)

	p := refusingPanel(t, 884)
	h := start(t, newStore(t), config(p.srv.URL))
	got := h.fetched(t)

	assert.Empty(t, got.Playlist.Error)
	assert.Equal(t, want.Channels, got.Channels, "each channel finds its entry and its guide as from get.php")
	assert.Equal(t, want.Lineup, got.Lineup)
	assert.Equal(t, want.Blocks, got.Blocks, "the blocks' lineups and guides are the ones get.php's playlist gives")
	assert.Equal(t, int32(1), p.count("/player_api.php?categories"))
	assert.Equal(t, int32(1), p.count("/player_api.php?streams"), "the stream list is read once, for the playlist and its guide ids")

	resp := h.do(t, "x", "/livetv/media/news/stream/1001", nil)
	head := make([]byte, 188)
	_, err := io.ReadFull(resp.Body, head)
	_ = resp.Body.Close()
	require.NoError(t, err)
	assert.Equal(t, byte(0x47), head[0])
	assert.Equal(t, int32(1), p.count("/live/user/pass/1001.ts"), "the stream is the panel's /live/ URL for its id")
}

// TestACredentialRefusalOfThePlaylistIsNotReadFromTheAPI: a panel that
// refuses the credentials is not asked again another way; the playlist
// fails as it did.
func TestACredentialRefusalOfThePlaylistIsNotReadFromTheAPI(t *testing.T) {
	for _, code := range []int32{http.StatusUnauthorized, http.StatusForbidden} {
		p := refusingPanel(t, code)
		h := start(t, newStore(t), config(p.srv.URL))
		var s tuner.Snapshot
		require.Eventually(t, func() bool { s, _ = h.tn.Snapshot(key); return s.Playlist.Error != "" }, 5*time.Second, 10*time.Millisecond)
		assert.Contains(t, s.Playlist.Error, fmt.Sprintf("status %d", code))
		assert.False(t, s.PlaylistFetched)
		assert.Zero(t, p.count("/player_api.php?categories"))
	}
}

// TestAFailedAPIAfterARefusedPlaylistNamesBoth: when the API fails too, the
// playlist's error says what get.php answered and what the API did.
func TestAFailedAPIAfterARefusedPlaylistNamesBoth(t *testing.T) {
	p := refusingPanel(t, 884)
	p.failStreams.Store(true)
	h := start(t, newStore(t), config(p.srv.URL))
	var s tuner.Snapshot
	require.Eventually(t, func() bool { s, _ = h.tn.Snapshot(key); return s.Playlist.Error != "" }, 5*time.Second, 10*time.Millisecond)
	assert.Contains(t, s.Playlist.Error, "status 884")
	assert.Contains(t, s.Playlist.Error, "from the panel's API")
	assert.Contains(t, s.Playlist.Error, "status 500")
	assert.NotContains(t, s.Playlist.Error, "pass")
	assert.False(t, s.PlaylistFetched)
}
