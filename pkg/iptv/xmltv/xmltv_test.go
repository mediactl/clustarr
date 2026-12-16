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

package xmltv_test

import (
	"bytes"
	"compress/gzip"
	"flag"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/iptv/xmltv"
)

var update = flag.Bool("update", false, "rewrite golden files")

var from = time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)

func open(t *testing.T) []byte {
	b, err := os.ReadFile("../../../test/data/iptv/guide.xml")
	require.NoError(t, err)
	return b
}

func TestParseReadsChannelsAndTheWantedProgrammesInTheWindow(t *testing.T) {
	g, err := xmltv.Parse(bytes.NewReader(open(t)), map[string]bool{"bbc1.uk": true}, from, from.AddDate(0, 0, 7))
	require.NoError(t, err)
	assert.Equal(t, []xmltv.Channel{
		{ID: "bbc1.uk", DisplayNames: []string{"BBC One HD"}, Icon: "http://logo.example/bbc1.png"},
		{ID: "news.uk", DisplayNames: []string{"News Live", "News, Live"}},
	}, g.Channels)
	require.Len(t, g.Programmes["bbc1.uk"], 2, "only the window, only wanted channels")
	assert.Empty(t, g.Programmes["news.uk"])
	p := g.Programmes["bbc1.uk"][0]
	assert.Equal(t, time.Date(2026, 10, 7, 18, 0, 0, 0, time.UTC), p.Start.UTC())
	assert.Contains(t, string(p.Inner), `<desc lang="en">Headlines &amp; weather.</desc>`, "inner XML is kept verbatim, escapes included")
}

func TestParseReadsGzip(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(open(t))
	require.NoError(t, zw.Close())
	g, err := xmltv.Parse(&buf, nil, from, from.AddDate(0, 0, 7))
	require.NoError(t, err)
	assert.Len(t, g.Channels, 2)
	assert.Empty(t, g.Programmes, "a nil want parses channels only")
}

func TestParseCapsTheUncompressedSize(t *testing.T) {
	defer xmltv.SetMaxBytes(1 << 20)()
	r := io.MultiReader(strings.NewReader("<tv>"), &repeat{b: []byte("<!-- padding -->"), n: 1<<20/16 + 1})
	_, err := xmltv.Parse(r, nil, from, from.AddDate(0, 0, 7))
	require.ErrorIs(t, err, xmltv.ErrResponseTooLarge)
}

func TestParseRefusesWhatIsNotXMLTV(t *testing.T) {
	_, err := xmltv.Parse(strings.NewReader("#EXTM3U\n"), nil, from, from.AddDate(0, 0, 7))
	require.Error(t, err)
}

func TestBuildGuide(t *testing.T) {
	g, err := xmltv.Parse(bytes.NewReader(open(t)), map[string]bool{"bbc1.uk": true}, from, from.AddDate(0, 0, 7))
	require.NoError(t, err)
	lineup := []xmltv.LineupChannel{
		{Number: "1002", Name: "Dummy Chan", DummyMinutes: 60},
		{Number: "1001", Name: "BBC One", Logo: "http://logo.example/bbc1.png", Map: &xmltv.Mapping{Guide: "main", ChannelID: "bbc1.uk"}, TimeshiftMinutes: 60},
	}
	var out bytes.Buffer
	require.NoError(t, xmltv.BuildGuide(&out, lineup, map[string]xmltv.Guide{"main": g}, from, 7))
	s := out.String()
	assert.Contains(t, s, `<channel id="1001"><display-name>BBC One</display-name><display-name>1001 BBC One</display-name><icon src="http://logo.example/bbc1.png"></icon></channel>`,
		"the shown name first (PMS's call sign), then the number and the name")
	assert.Contains(t, s, `<programme start="20261007190000 +0000" stop="20261007200000 +0000" channel="1001">`, "timeshifted by an hour")
	assert.Less(t, strings.Index(s, `channel id="1001"`), strings.Index(s, `channel id="1002"`), "channels sorted by number")
	assert.Equal(t, 7*24, strings.Count(s, `channel="1002"`), "one dummy block per hour for seven days")
	var again bytes.Buffer
	require.NoError(t, xmltv.BuildGuide(&again, lineup, map[string]xmltv.Guide{"main": g}, from, 7))
	assert.Equal(t, s, again.String(), "the same input gives the same bytes")
	golden := "../../../test/data/iptv/guide_built.golden.xml"
	if *update {
		require.NoError(t, os.WriteFile(golden, out.Bytes(), 0o644))
	}
	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	assert.Equal(t, string(want), s)
	built, err := xmltv.Parse(bytes.NewReader(out.Bytes()), map[string]bool{"1001": true}, from, from.AddDate(0, 0, 7))
	require.NoError(t, err, "the built guide parses as XMLTV")
	assert.Len(t, built.Programmes["1001"], 2)
	require.Len(t, built.Channels, 2)
	assert.Equal(t, []string{"BBC One", "1001 BBC One"}, built.Channels[0].DisplayNames)
	assert.Equal(t, []string{"Dummy Chan", "1002 Dummy Chan"}, built.Channels[1].DisplayNames)
}

func TestNumbersSortNumerically(t *testing.T) {
	lineup := []xmltv.LineupChannel{
		{Number: "10", Name: "Ten", DummyMinutes: 180},
		{Number: "9.2", Name: "Nine two", DummyMinutes: 180},
		{Number: "9", Name: "Nine", DummyMinutes: 180},
	}
	var out bytes.Buffer
	require.NoError(t, xmltv.BuildGuide(&out, lineup, nil, from, 1))
	s := out.String()
	assert.Less(t, strings.Index(s, `channel id="9"`), strings.Index(s, `channel id="9.2"`))
	assert.Less(t, strings.Index(s, `channel id="9.2"`), strings.Index(s, `channel id="10"`))
}

func TestAutoMap(t *testing.T) {
	g, err := xmltv.Parse(bytes.NewReader(open(t)), nil, from, from.AddDate(0, 0, 7))
	require.NoError(t, err)
	guides := map[string]xmltv.Guide{"main": g}
	m, ok := xmltv.AutoMap("bbc1.uk", "anything", guides)
	assert.True(t, ok)
	assert.Equal(t, xmltv.Mapping{Guide: "main", ChannelID: "bbc1.uk"}, m, "tvg-id first")
	m, ok = xmltv.AutoMap("", "NEWS LIVE", guides)
	assert.True(t, ok)
	assert.Equal(t, xmltv.Mapping{Guide: "main", ChannelID: "news.uk"}, m, "then a normalised display name")
	_, ok = xmltv.AutoMap("", "Unknown Channel", guides)
	assert.False(t, ok)
}

// TestLooseMapFindsTheOneChannelOfACleanedName: iptv-epg.org names its
// channels "<Channel>.<country or source>" under display names such as
// "US - FilmRise Action", and argon-tv's playlist carries no tvg-id since
// 2026-12-13, so the lineup's cleaned name is matched to an id's stem or a
// display name with case, spaces and punctuation dropped. A name two
// channels share, or one of two letters, finds none.
func TestLooseMapFindsTheOneChannelOfACleanedName(t *testing.T) {
	ix := xmltv.NewIndex(map[string]xmltv.Guide{"main": {Channels: []xmltv.Channel{
		{ID: "FilmRiseAction.us", DisplayNames: []string{"US - FilmRise Action"}},
		{ID: "CrimeAndJustice.paramount+", DisplayNames: []string{"PARAMOUNT+ - Crime & Justice"}},
		{ID: "Survivor.paramount+", DisplayNames: []string{"PARAMOUNT+ - Survivor"}},
		{ID: "Survivor.pluto", DisplayNames: []string{"PLUTO - Survivor"}},
		{ID: "tsn1.ca", DisplayNames: []string{"TSN 1"}},
		{ID: "T2.us", DisplayNames: []string{"T2"}},
	}}})
	for name, want := range map[string]string{
		"FILMRISE ACTION":   "FilmRiseAction.us",
		"Crime and Justice": "CrimeAndJustice.paramount+",
		"CRIME & JUSTICE":   "CrimeAndJustice.paramount+",
		"TSN 1":             "tsn1.ca",
		"SURVIVOR":          "", // two services' channels: which one is meant is unknown
		"T2":                "", // too short to tell
		"FILMRISE":          "",
	} {
		m, ok := ix.LooseMap(name)
		assert.Equal(t, want != "", ok, name)
		assert.Equal(t, want, m.ChannelID, name)
	}
}

// TestLooseMapReadsADisplayNameWithoutItsSource: iptv-epg.org puts its
// source before every display name ("US - Big Ten Network") and names the
// id otherwise (BigTen.us), so a lineup name equal to the rest matched
// neither key (owner, 2026-12-14: BIG TEN NETWORK, THE FIGHT NETWORK and
// GAME+ stayed on placeholder guides). A source is one word: "Beach TV -
// Key West" is a name, and "KEY WEST" finds none.
func TestLooseMapReadsADisplayNameWithoutItsSource(t *testing.T) {
	ix := xmltv.NewIndex(map[string]xmltv.Guide{"main": {Channels: []xmltv.Channel{
		{ID: "BigTen.us", DisplayNames: []string{"US - Big Ten Network"}},
		{ID: "FightNetwork.us", DisplayNames: []string{"US - The Fight Network"}},
		{ID: "BarRescue.pluto", DisplayNames: []string{"PLUTO - Bar Rescue"}},
		{ID: "24/7Laughs.paramount+", DisplayNames: []string{"PARAMOUNT+ - 24/7 Laughs"}},
		{ID: "BeachTVKeyWest.us", DisplayNames: []string{"Beach TV - Key West"}},
		{ID: "Movies!.us", DisplayNames: []string{"US - MOVIES!"}},
		{ID: "Movies.paramount+", DisplayNames: []string{"PARAMOUNT+ - Movies"}},
	}}})
	for name, want := range map[string]string{
		"BIG TEN NETWORK":   "BigTen.us",
		"THE FIGHT NETWORK": "FightNetwork.us",
		"BAR RESCUE":        "BarRescue.pluto",
		"24/7 LAUGHS":       "24/7Laughs.paramount+",
		"BEACH TV KEY WEST": "BeachTVKeyWest.us",
		"KEY WEST":          "", // "Beach TV" is no source
		"MOVIES":            "", // two channels' names without their sources
	} {
		m, ok := ix.LooseMap(name)
		assert.Equal(t, want != "", ok, name)
		assert.Equal(t, want, m.ChannelID, name)
	}
}

type repeat struct {
	b []byte
	n int64
}

func (r *repeat) Read(p []byte) (int, error) {
	if r.n == 0 {
		return 0, io.EOF
	}
	n := 0
	for r.n > 0 && len(p)-n >= len(r.b) {
		n += copy(p[n:], r.b)
		r.n--
	}
	if n == 0 {
		r.n--
		return copy(p, r.b), nil
	}
	return n, nil
}

func TestParseFuncChoosesTheWantedSetFromTheChannels(t *testing.T) {
	var seen []string
	g, err := xmltv.ParseFunc(bytes.NewReader(open(t)), func(chans []xmltv.Channel) map[string]bool {
		for _, c := range chans {
			seen = append(seen, c.ID)
		}
		return map[string]bool{"news.uk": true}
	}, from, from.AddDate(0, 0, 7))
	require.NoError(t, err)
	assert.Equal(t, []string{"bbc1.uk", "news.uk"}, seen, "every channel is read before the first programme")
	assert.Len(t, g.Programmes["news.uk"], 1)
	assert.Empty(t, g.Programmes["bbc1.uk"])
}

func TestTheIndexAnswersAsAutoMapDoes(t *testing.T) {
	g, err := xmltv.Parse(bytes.NewReader(open(t)), nil, from, from.AddDate(0, 0, 7))
	require.NoError(t, err)
	other := xmltv.Guide{Channels: []xmltv.Channel{{ID: "bbc1.uk", DisplayNames: []string{"BBC One"}}}}
	guides := map[string]xmltv.Guide{"main": g, "a-first": other}
	ix := xmltv.NewIndex(guides)
	for _, q := range [][2]string{{"bbc1.uk", ""}, {"", "News Live"}, {"", "bbc one"}, {"", "nothing"}, {"news.uk", "BBC One"}} {
		want, wok := xmltv.AutoMap(q[0], q[1], guides)
		got, gok := ix.AutoMap(q[0], q[1])
		assert.Equal(t, wok, gok, q)
		assert.Equal(t, want, got, q)
	}
	m, _ := ix.AutoMap("bbc1.uk", "")
	assert.Equal(t, "a-first", m.Guide, "guides are taken in name order")
}

// TestADummyBlockIsAnEpisodeOfItsOwn: a channel without listings gets blocks
// titled by its name, and each block is its own episode of one show (a
// dd_progid whose show part is the channel's and whose episode part is the
// block's). Bare titles made PMS file every block of a channel as one movie
// with an airing per block (160 over two weeks), and a Live TV session reads
// every airing of whatever is on now on every channel of its DVR: on
// 2026-11-16 478 such channels on one DVR made that 76,480 rows, minutes of
// PMS's time per tune, and Plex stopped answering.
func TestADummyBlockIsAnEpisodeOfItsOwn(t *testing.T) {
	lineup := []xmltv.LineupChannel{
		{Number: "7", Name: "Seven", DummyMinutes: 60},
		{Number: "8", Name: "Eight", DummyMinutes: 60},
	}
	var out bytes.Buffer
	require.NoError(t, xmltv.BuildGuide(&out, lineup, nil, from, 14))
	ids := map[string]map[string]int{} // channel -> dd_progid -> airings
	shows := map[string]map[string]bool{}
	re := regexp.MustCompile(`channel="(\d+)"><title>([^<]+)</title><sub-title>[^<]+</sub-title><episode-num system="dd_progid">(EP\d{8})\.(\d{4})</episode-num><previously-shown></previously-shown></programme>`) // the title, the block's own id, and never a first showing
	for _, m := range re.FindAllStringSubmatch(out.String(), -1) {
		if ids[m[1]] == nil {
			ids[m[1]], shows[m[1]] = map[string]int{}, map[string]bool{}
		}
		ids[m[1]][m[3]+"."+m[4]]++
		shows[m[1]][m[3]] = true
	}
	require.Len(t, ids, 2)
	for ch, byID := range ids {
		assert.Len(t, byID, 14*24, "channel %s: every block has an id of its own", ch)
		assert.Len(t, shows[ch], 1, "channel %s: one show", ch)
	}
	assert.NotEqual(t, shows["7"], shows["8"], "each channel's show is its own")
	assert.Equal(t, strings.Count(out.String(), "<programme "), strings.Count(out.String(), "<previously-shown>"),
		"no block is a first showing: PMS reads an episode without previously-shown as a premiere, which Plex's apps badge New or Live")

	var later bytes.Buffer
	require.NoError(t, xmltv.BuildGuide(&later, lineup, nil, from.Add(24*time.Hour), 14))
	block := regexp.MustCompile(`<programme start="` + from.Add(36*time.Hour).UTC().Format("20060102150405") + ` \+0000"[^>]*channel="7">.*</programme>`)
	require.NotEmpty(t, block.FindString(out.String()))
	assert.Equal(t, block.FindString(out.String()), block.FindString(later.String()), "a block keeps its id from one day's guide to the next")
}

// talos, 2026-12-16: three sources' listings, as they were served. A free
// channel's guide listed an episode twice at one start, the first with no
// length; a network's ran a two-hour block an hour into the next; a sports
// feed's replay ended a minute after the next game began, and listed out
// of order.
func TestABuiltChannelGivesEachMomentToOneProgramme(t *testing.T) {
	at := func(h, m int) string {
		return from.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute).UTC().Format("20060102150405 +0000")
	}
	prog := func(ch string, h1, m1, h2, m2 int, title string) string {
		return `<programme start="` + at(h1, m1) + `" stop="` + at(h2, m2) + `" channel="` + ch + `"><title>` + title + `</title></programme>`
	}
	doc := `<?xml version="1.0" encoding="UTF-8"?><tv>` +
		`<channel id="vault"><display-name>Vault</display-name></channel>` +
		`<channel id="trade"><display-name>Trade</display-name></channel>` +
		`<channel id="acc"><display-name>ACC</display-name></channel>` +
		prog("vault", 1, 17, 1, 17, "Sketches") + prog("vault", 1, 17, 2, 23, "Sketches") + prog("vault", 2, 23, 3, 0, "Later") +
		prog("trade", 3, 0, 5, 0, "The Asia Trade") + prog("trade", 4, 0, 6, 0, "The Asia Trade") +
		prog("acc", 5, 59, 9, 0, "Softball Championship") + prog("acc", 3, 30, 6, 0, "Football Replay") +
		`</tv>`
	g, err := xmltv.Parse(strings.NewReader(doc), map[string]bool{"vault": true, "trade": true, "acc": true}, from, from.AddDate(0, 0, 1))
	require.NoError(t, err)
	lineup := []xmltv.LineupChannel{
		{Number: "1", Name: "Vault", Map: &xmltv.Mapping{Guide: "main", ChannelID: "vault"}},
		{Number: "2", Name: "Trade", Map: &xmltv.Mapping{Guide: "main", ChannelID: "trade"}},
		{Number: "3", Name: "ACC", Map: &xmltv.Mapping{Guide: "main", ChannelID: "acc"}},
	}
	var out bytes.Buffer
	require.NoError(t, xmltv.BuildGuide(&out, lineup, map[string]xmltv.Guide{"main": g}, from, 1))
	built, err := xmltv.Parse(bytes.NewReader(out.Bytes()), map[string]bool{"1": true, "2": true, "3": true}, from, from.AddDate(0, 0, 1))
	require.NoError(t, err)
	type span struct{ start, stop, title string }
	spans := func(number string) []span {
		var s []span
		for _, p := range built.Programmes[number] {
			title := string(p.Inner)
			title = title[strings.Index(title, "<title>")+len("<title>") : strings.Index(title, "</title>")]
			s = append(s, span{p.Start.UTC().Format("20060102150405 +0000"), p.Stop.UTC().Format("20060102150405 +0000"), title})
		}
		return s
	}
	assert.Equal(t, []span{{at(1, 17), at(2, 23), "Sketches"}, {at(2, 23), at(3, 0), "Later"}}, spans("1"),
		"the listing with no length is no programme, and its twin stands alone")
	assert.Equal(t, []span{{at(3, 0), at(4, 0), "The Asia Trade"}, {at(4, 0), at(6, 0), "The Asia Trade"}}, spans("2"),
		"a programme ends where the next begins")
	assert.Equal(t, []span{{at(3, 30), at(5, 59), "Football Replay"}, {at(5, 59), at(9, 0), "Softball Championship"}}, spans("3"),
		"in start order, the replay cut at the game")
}
