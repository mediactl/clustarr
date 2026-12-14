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

package ui_test

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/views"
)

// guideFrom is the guide index's first day; tvNow (19:10) puts now - 30
// min in window 3 (18:00-24:00).
var guideFrom = time.Date(2026, 10, 27, 0, 0, 0, 0, time.UTC)

// guideFixture is argon-tv with ESPN (1001, sports) and CNN (1002, news)
// and a guide index: 1001's Pregame 17:30-18:30 and NFL Football
// 19:00-20:00, 1002's News 18:00-19:00.
func guideFixture(t *testing.T, withIndex bool) (*ui.Server, client.Client) {
	t.Helper()
	store := liveTVStore(t)
	store.playlist(t, livetvstore.Playlist{Entries: []livetvstore.PlaylistEntry{
		{Key: "n:espn", Name: "ESPN HD", Group: "USA: SPORTS"}, {Key: "n:cnn", Name: "CNN", Group: "USA: NEWS"},
	}})
	if withIndex {
		at := func(h, m int) time.Time {
			return guideFrom.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
		}
		store.guide(t, livetvstore.GuideIndex{
			From:     guideFrom,
			Channels: []livetvstore.IndexChannel{{Number: "1001", Name: "ESPN HD", Logo: "https://epg.example/espn.png"}, {Number: "1002", Name: "CNN"}},
			Programmes: []livetvstore.IndexProgramme{
				{Channel: "1001", Start: at(17, 30), Stop: at(18, 30), Title: "Pregame"},
				{
					Channel: "1001", Start: at(19, 0), Stop: at(20, 0), Title: "NFL Football", SubTitle: "Cowboys at Eagles", Desc: "Week 9.",
					Episode: "S01E02", Image: "https://image.tmdb.org/t/p/w500/nfl.jpg", Live: true, New: true,
				},
				{Channel: "1002", Start: at(18, 0), Stop: at(19, 0), Title: "News", Image: "https://iptv-epg.example/news.jpg"},
			},
		})
	}
	espn := tvChannel("argon-tv-espn", "n:espn", "1001", true, "Active", "xmltv/US-ESPN")
	cnn := tvChannel("argon-tv-cnn", "n:cnn", "1002", true, "Active", "dummy/60")
	return tvServerWith(t, store, tvProvider(), espn, cnn)
}

// tileOf is tile (k, b)'s placeholder in body, opening tag to its body's
// end (the next tile's placeholder, or the canvas's end).
func tileOf(t *testing.T, body string, k, b int) string {
	t.Helper()
	i := strings.Index(body, fmt.Sprintf(`data-guide-tile data-k="%d" data-b="%d"`, k, b))
	require.GreaterOrEqual(t, i, 0, "tile %d,%d", k, b)
	end := strings.Index(body[i+1:], `data-guide-tile `)
	if end < 0 {
		return body[i:]
	}
	return body[i : i+1+end]
}

// block is the programme titled title in s: its opening tag.
func block(t *testing.T, s, title string) string {
	t.Helper()
	i := strings.Index(s, ">"+title+"<")
	require.GreaterOrEqual(t, i, 0, title)
	start := strings.LastIndex(s[:i], "<button")
	require.GreaterOrEqual(t, start, 0)
	return s[start : start+strings.Index(s[start:], ">")+1]
}

// The guide is tiles (the owner, 2026-12-01: the installed app "appears to
// periodically crash"; the whole guide was 8,949 programmes, 21.6 MB and
// 1.8 GB on a phone): every window's hours and a placeholder for every
// tile of the first bands, with the first band of the window around now
// drawn, carrying what airs into it from the window before (R3-content-B2,
// 2026-12-13); guide.js fetches the rest near the view.
func TestGuidePageDrawsTheTilesAroundNow(t *testing.T) {
	srv, _ := guideFixture(t, true)
	rec := get(t, srv, "/livetv/guide")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Equal(t, "private, max-age=10", rec.Header().Get("Cache-Control"))
	assert.Equal(t, 28, strings.Count(body, `data-guide-tile `), "a placeholder per window, the two channels one band")
	assert.Equal(t, 28, strings.Count(body, `data-window="`), "every window's hours")
	t3 := tileOf(t, body, 3, 0)
	assert.Contains(t, t3, "data-loaded", "the window around now, drawn")
	// The window before is off screen to the left: what of it airs into
	// the view (Pregame, 17:30-18:30) is carried by the window around now,
	// placed from its 18:00, and the tile before is a placeholder.
	pre := block(t, t3, "Pregame")
	assert.Contains(t, pre, "left:-225px", "17:30 is 30 minutes before 18:00")
	assert.Contains(t, pre, "width:448px", "drawn whole, clipped at the tile's edge")
	assert.Less(t, strings.Index(t3, "data-guide-carry"), strings.Index(t3, ">Pregame<"), "in the carry")
	assert.Equal(t, 1, strings.Count(body, ">Pregame<"))
	for _, k := range []int{1, 2, 4, 27} {
		tile := tileOf(t, body, k, 0)
		assert.NotContains(t, tile, "data-loaded", k)
		assert.NotContains(t, tile, "data-programme", k)
		assert.Contains(t, tile, fmt.Sprintf(`data-src="/livetv/guide/tile?k=%d&amp;b=0&amp;provider=`, k), k)
	}
	assert.Contains(t, t3, "left:8100px;top:0px;width:2700px;height:180px", "window 3 at 6 h a window, two rows tall (the hours are a strip of their own)")
	nfl := block(t, t3, "NFL Football")
	// The request's target, swap and provider are the canvas's.
	assert.Contains(t, nfl, `hx-get="/livetv/guide/programme?channel=1001&amp;off=0&amp;start=2026-10-27T19:00:00Z"`)
	assert.NotContains(t, nfl, "hx-target")
	assert.Contains(t, nfl, `data-sheet-title="NFL Football"`, "the pending frame reads the title the sheet will have")
	requireTag(t, body, `id="guide-canvas"`, `hx-target="#guide-dialog"`, `hx-swap="innerHTML"`, `hx-vals="{&#34;provider&#34;:&#34;media/argon-tv&#34;}"`)
	assert.Contains(t, nfl, "left:450px", "19:00 is 60 minutes into 18:00-24:00, at 7.5 px a minute")
	assert.Contains(t, nfl, "width:448px")
	assert.Contains(t, nfl, "top:0px", "the band's first row")
	news := block(t, t3, "News")
	assert.Contains(t, news, "left:0px")
	assert.Contains(t, news, "top:90px", "the second row")
	for _, s := range []string{"S01E02", `data-guide-pill="live"`, `data-guide-pill="new"`} {
		assert.Contains(t, t3, s)
	}
	assert.NotContains(t, t3, `data-slot="button"`, "a programme is plain markup, not the vendored button")
	rows := regexp.MustCompile(`data-guide-channel="([0-9.]+)"`).FindAllStringSubmatch(body, -1)
	require.Len(t, rows, 2)
	assert.Equal(t, []string{"1001", "1002"}, []string{rows[0][1], rows[1][1]})
	requireTag(t, body, `src="`+views.LogoPath(views.ProviderKey(tvKey), "https://epg.example/espn.png")+`"`)
	requireTag(t, body, `id="guide-now"`)
	// The hours are a strip of their own above the guide's scroller, so
	// they can stay under the chrome as the page scrolls down (2026-12-08),
	// and every logo slot draws its tile until guide.js has the image.
	hoursAt, scrollAt := strings.Index(body, `data-guide-hours-bar`), strings.Index(body, `id="guide-scroll"`)
	require.GreaterOrEqual(t, hoursAt, 0)
	assert.Less(t, hoursAt, scrollAt, "the hours stand outside the guide's scroller")
	assert.Less(t, strings.Index(body, `id="guide-now-label"`), scrollAt, "the now capsule moves with the hours")
	assert.NotContains(t, body, `data-logo-tile hidden`, "a logo's tile stands in until its image is decoded")

	// The filter redraws the guide alone, never its own form (2026-11-17):
	// what was typed while a request was out is kept. Another provider has
	// other groups, so that choice redraws the page.
	form := requireTag(t, body, `hx-target="#guide-body"`, `hx-get="/livetv/guide"`, `hx-select="#guide-body"`, `hx-push-url="true"`)
	assert.Contains(t, form, `change[target.name!='provider']`)
	requireTag(t, body, `hx-include="closest form"`, `hx-target="#page-body"`, `hx-trigger="change"`)
	requireTag(t, body, `id="guide-q"`, `name="q"`)
	guideAt, formAt := strings.Index(body, `id="guide-body"`), strings.Index(body, `hx-target="#guide-body"`)
	require.Greater(t, guideAt, formAt, "the form stands outside what it redraws")
	require.Greater(t, strings.Index(body, `data-guide `), guideAt)
	requireTag(t, body, `id="guide-body"`, `hx-history="false"`)
}

func TestTheGuideOpensWithWhatIsAiringThoughItStartedBeforeTheWindow(t *testing.T) {
	store := liveTVStore(t)
	store.guide(t, livetvstore.GuideIndex{
		From:     guideFrom,
		Channels: []livetvstore.IndexChannel{{Number: "1001", Name: "ESPN HD"}},
		Programmes: []livetvstore.IndexProgramme{
			// 17:00-21:00 starts in window 2 (12:00-18:00) and airs at
			// 19:10, when the page opens on window 3.
			{Channel: "1001", Start: guideFrom.Add(17 * time.Hour), Stop: guideFrom.Add(21 * time.Hour), Title: "Marathon"},
		},
	})
	srv, _ := tvServerWith(t, store, tvProvider(), tvChannel("argon-tv-espn", "n:espn", "1001", true, "Active", "xmltv/US-ESPN"))
	body := get(t, srv, "/livetv/guide").Body.String()
	assert.Equal(t, 1, strings.Count(body, ">Marathon<"), "drawn at the now line on load, once")
}

func TestAProgrammeBelongsToTheTileOfTheWindowItStartsIn(t *testing.T) {
	srv, _ := guideFixture(t, true)
	t2 := get(t, srv, "/livetv/guide/tile?k=2&b=0").Body.String()
	pre := block(t, t2, "Pregame")
	assert.Contains(t, pre, "left:2475px", "17:30 is 330 minutes into 12:00-18:00")
	assert.Contains(t, pre, "width:448px", "drawn whole, across the window's edge")
	t3 := get(t, srv, "/livetv/guide/tile?k=3&b=0").Body.String()
	assert.NotContains(t, t3, ">Pregame<", "once, in the window it starts in")
	assert.Contains(t, t3, ">NFL Football<")
}

func TestGuideTileClampsItsInputs(t *testing.T) {
	srv, _ := guideFixture(t, true)
	for _, q := range []string{"k=-1&b=0", "k=28&b=0", "k=3&b=1", "k=3&b=-1"} {
		rec := get(t, srv, "/livetv/guide/tile?"+q)
		require.Equal(t, http.StatusOK, rec.Code, q)
		assert.NotContains(t, rec.Body.String(), "data-programme", q)
	}
	assert.Equal(t, http.StatusBadRequest, get(t, srv, "/livetv/guide/tile?k=x&b=0").Code)
	assert.Equal(t, http.StatusBadRequest, get(t, srv, "/livetv/guide/tile?k=3").Code)
}

// Twenty channels a band: the twenty-first channel's programme is the
// second band's, on its first row, and the last band is as tall as the
// channels left.
func TestGuideBandsAreTwentyChannelsTall(t *testing.T) {
	store := liveTVStore(t)
	var chans []livetvstore.IndexChannel
	var progs []livetvstore.IndexProgramme
	var crs []client.Object
	for i := range 25 {
		n := strconv.Itoa(1001 + i)
		chans = append(chans, livetvstore.IndexChannel{Number: n, Name: "Channel " + n})
		progs = append(progs, livetvstore.IndexProgramme{Channel: n, Start: guideFrom.Add(19 * time.Hour), Stop: guideFrom.Add(20 * time.Hour), Title: "Show " + n})
		crs = append(crs, tvChannel("argon-tv-"+n, "n:"+n, n, true, "Active", "xmltv/US-"+n))
	}
	store.guide(t, livetvstore.GuideIndex{From: guideFrom, Channels: chans, Programmes: progs})
	srv, _ := tvServerWith(t, store, append([]client.Object{tvProvider()}, crs...)...)
	body := get(t, srv, "/livetv/guide").Body.String()
	assert.Equal(t, 56, strings.Count(body, `data-guide-tile `), "28 windows, two bands")
	assert.Contains(t, tileOf(t, body, 3, 1), "left:8100px;top:1800px;width:2700px;height:450px", "under the first band's 20 rows, five rows tall")
	first := tileOf(t, body, 3, 0)
	assert.Contains(t, first, ">Show 1020<", "the twentieth channel, the first band")
	assert.NotContains(t, first, ">Show 1021<")
	second := get(t, srv, "/livetv/guide/tile?k=3&b=1").Body.String()
	assert.Contains(t, block(t, second, "Show 1021"), "top:0px", "the second band's first row")
	assert.Contains(t, block(t, second, "Show 1025"), "top:360px")
}

// The page carries the first two bands' heads and tiles (R3-content-B2,
// 2026-12-13: all 622 heads were 581 KB and 4,230 nodes of the Guide's
// first answer, and the tab froze 2.8 s): a band below is a slot of its
// height in the channel column and a strip on the canvas, and a tile asked
// for with heads=1 brings its band's heads in a template.
func TestTheGuidePageCarriesTheFirstBandsHeads(t *testing.T) {
	store := liveTVStore(t)
	var chans []livetvstore.IndexChannel
	var progs []livetvstore.IndexProgramme
	var crs []client.Object
	group := func(i int) string {
		if i%2 == 0 {
			return "EVEN"
		}
		return "ODD"
	}
	var entries []livetvstore.PlaylistEntry
	for i := range 45 {
		n := strconv.Itoa(1001 + i)
		chans = append(chans, livetvstore.IndexChannel{Number: n, Name: "Channel " + n})
		progs = append(progs, livetvstore.IndexProgramme{Channel: n, Start: guideFrom.Add(19 * time.Hour), Stop: guideFrom.Add(20 * time.Hour), Title: "Show " + n})
		entries = append(entries, livetvstore.PlaylistEntry{Key: "n:" + n, Name: "Channel " + n, Group: group(i)})
		crs = append(crs, tvChannel("argon-tv-"+n, "n:"+n, n, true, "Active", "xmltv/US-"+n))
	}
	store.playlist(t, livetvstore.Playlist{Entries: entries})
	store.guide(t, livetvstore.GuideIndex{From: guideFrom, Channels: chans, Programmes: progs})
	srv, _ := tvServerWith(t, store, append([]client.Object{tvProvider()}, crs...)...)

	body := get(t, srv, "/livetv/guide").Body.String()
	assert.Equal(t, 40, strings.Count(body, "data-guide-channel="), "the first two bands' heads")
	assert.Equal(t, 56, strings.Count(body, `data-guide-tile `), "the first two bands' placeholders")
	assert.NotContains(t, body, `data-guide-channel="1041"`)
	requireTag(t, body, `data-guide-band="1"`, `data-loaded`, `style="height:1800px;"`)
	slot := requireTag(t, body, `data-guide-band="2"`, `style="height:450px;"`)
	assert.NotContains(t, slot, "data-loaded", "the third band's slot is its five rows' height, empty")
	requireTag(t, body, `data-guide-strip`, `data-b="2"`, `top:3600px`, `height:450px`)
	requireTag(t, body, `id="guide-canvas"`, `data-rows="45"`, `data-windows="28"`, `data-tile-query="provider=media%2Fargon-tv"`)

	heads := get(t, srv, "/livetv/guide/tile?k=3&b=2&heads=1&provider=media%2Fargon-tv").Body.String()
	require.True(t, strings.HasPrefix(strings.TrimSpace(heads), `<template data-guide-heads data-b="2">`), heads)
	tpl := heads[:strings.Index(heads, "</template>")]
	assert.Equal(t, 5, strings.Count(tpl, "data-guide-channel="))
	assert.Contains(t, tpl, `data-guide-channel="1041"`)
	assert.Contains(t, tpl, `data-guide-channel="1045"`)
	assert.Contains(t, heads[len(tpl):], ">Show 1041<", "and the tile's programmes after them")
	assert.NotContains(t, get(t, srv, "/livetv/guide/tile?k=3&b=2").Body.String(), "data-guide-heads", "heads only when asked for")

	// A filtered guide's band is the channels the filter kept.
	odd := get(t, srv, "/livetv/guide?group=ODD").Body.String()
	assert.Equal(t, 22, strings.Count(odd, "data-guide-channel="), "22 odd channels, two bands")
	heads = get(t, srv, "/livetv/guide/tile?k=3&b=1&heads=1&group=ODD").Body.String()
	tpl = heads[:strings.Index(heads, "</template>")]
	assert.Equal(t, 2, strings.Count(tpl, "data-guide-channel="), "the band's last two kept channels")
	assert.Contains(t, tpl, `data-guide-channel="1042"`)
	assert.Contains(t, tpl, `data-guide-channel="1044"`)
}

func TestGuideWithNoIndexSaysTheGuideIsNotBuiltYet(t *testing.T) {
	srv, _ := guideFixture(t, false)
	rec := get(t, srv, "/livetv/guide")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "not built yet")
	assert.NotContains(t, rec.Body.String(), "data-programme")
}

func TestGuideFiltersByGroupAndSearch(t *testing.T) {
	srv, _ := guideFixture(t, true)
	body := get(t, srv, "/livetv/guide?q=espn").Body.String()
	assert.Equal(t, 1, strings.Count(body, "data-guide-channel="))
	assert.NotContains(t, body, ">News<")
	body = get(t, srv, "/livetv/guide?group=USA%3A+NEWS").Body.String()
	assert.Equal(t, 1, strings.Count(body, "data-guide-channel="))
	assert.Contains(t, body, `data-guide-channel="1002"`)
	body = get(t, srv, "/livetv/guide?q=1001").Body.String()
	assert.Contains(t, body, `data-guide-channel="1001"`)
}

// A filtered guide's band holds channels that are scattered in the guide's
// own order: its tile still carries the programmes of the channels the
// filter kept, on the rows the filter left, and its programme link names
// the channel's offset in the guide.
func TestAFilteredGuidesTileHoldsTheKeptChannelsProgrammes(t *testing.T) {
	srv, _ := guideFixture(t, true)
	body := get(t, srv, "/livetv/guide/tile?k=3&b=0&group=USA%3A+NEWS").Body.String()
	assert.Contains(t, body, ">News<")
	assert.NotContains(t, body, ">NFL Football<", "ESPN is filtered out")
	assert.Contains(t, body, "off=1", "CNN is the guide's second channel")
	assert.Contains(t, block(t, body, "News"), "top:0px", "and the first row the filter left")
}

func TestProgrammeDialogShowsDetailsAndTheStreamURL(t *testing.T) {
	srv, _ := guideFixture(t, true)
	rec := get(t, srv, "/livetv/guide/programme?provider=media%2Fargon-tv&channel=1001&start=2026-10-27T19:00:00Z")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	for _, s := range []string{"NFL Football", "Cowboys at Eagles", "Week 9.", "S01E02"} {
		assert.Contains(t, body, s)
	}
	requireTag(t, body, `data-copy="http://`+tvAddr+`/hdhr/AAAA0001/stream/1001"`)
	assert.Contains(t, body, "/art/search?src=", "a TMDB image through the signed proxy")
	assert.NotContains(t, body, `src="https://image.tmdb.org`, "never hot-linked")
	news := get(t, srv, "/livetv/guide/programme?provider=media%2Fargon-tv&channel=1002&start=2026-10-27T18:00:00Z").Body.String()
	assert.NotContains(t, news, "iptv-epg.example", "an image on a host the proxy does not fetch is left out")
	assert.Equal(t, http.StatusNotFound, get(t, srv, "/livetv/guide/programme?provider=media%2Fargon-tv&channel=1001&start=2026-10-27T05:00:00Z").Code)
}

// TestTheProgrammeDialogShowsTheStillAndThePlexLink is the custom-guides
// design's §5.7: a programme the guide index carries images and a Plex
// identity for shows its still (else its poster, else its icon) through
// /art/search, its backdrop behind the dialog, and a link to the item's
// page on Plex; a programme with neither renders as it did.
func TestTheProgrammeDialogShowsTheStillAndThePlexLink(t *testing.T) {
	const (
		still    = "https://metadata-static.plex.tv/a/gracenote/still.jpg"
		poster   = "https://metadata-static.plex.tv/a/gracenote/poster.jpg"
		backdrop = "https://metadata-static.plex.tv/a/gracenote/backdrop.jpg"
		icon     = "https://image.tmdb.org/t/p/w500/icon.jpg"
		plexID   = "5d9c08b5e9d5a1001f5fc1aa"
		plexLink = "https://app.plex.tv/desktop/#!/provider/tv.plex.provider.epg/details?key=/library/metadata/" + plexID
	)
	at := func(h int) time.Time { return guideFrom.Add(time.Duration(h) * time.Hour) }
	store := liveTVStore(t)
	store.guide(t, livetvstore.GuideIndex{
		From:     guideFrom,
		Channels: []livetvstore.IndexChannel{{Number: "1001", Name: "ESPN HD"}},
		Programmes: []livetvstore.IndexProgramme{
			{
				Channel: "1001", Start: at(18), Stop: at(19), Title: "SportsCenter", Image: icon, Poster: poster, Still: still,
				Backdrop: backdrop, PlexGUID: "plex://episode/" + plexID,
			},
			{Channel: "1001", Start: at(19), Stop: at(20), Title: "NFL Live", Image: icon, Poster: poster},
			{Channel: "1001", Start: at(20), Stop: at(21), Title: "Pardon the Interruption", Image: icon},
		},
	})
	srv, _ := tvServerWith(t, store, tvProvider(), tvChannel("argon-tv-espn", "n:espn", "1001", true, "Active", "plex/abc"))
	programme := func(start string) string {
		rec := get(t, srv, "/livetv/guide/programme?provider=media%2Fargon-tv&channel=1001&start=2026-10-27T"+start+":00:00Z")
		require.Equal(t, http.StatusOK, rec.Code, start)
		return rec.Body.String()
	}
	signed := func(src string) string { return `src="/art/search?src=` + url.QueryEscape(src) + `&amp;sig=` }

	body := programme("18")
	requireTag(t, body, `data-programme-image`, signed(still))
	requireTag(t, body, `data-programme-backdrop`, signed(backdrop))
	requireTag(t, body, `data-plex-link`, `href="`+plexLink+`"`, `target="_blank"`, `rel="noopener noreferrer"`)
	assert.Contains(t, body, "Open in Plex")
	assert.NotContains(t, body, `src="https://metadata-static.plex.tv`, "never hot-linked")

	body = programme("19")
	requireTag(t, body, `data-programme-image`, signed(poster))
	assert.NotContains(t, body, "data-programme-backdrop")
	assert.NotContains(t, body, "data-plex-link", "no Plex identity, no link")

	body = programme("20")
	requireTag(t, body, `data-programme-image`, signed(icon)) // the icon, as before
	assert.NotContains(t, body, "data-programme-backdrop")
	assert.NotContains(t, body, "Open in Plex")
}

func TestGuideTimesAreLabelledInTheBrowsersZone(t *testing.T) {
	srv, _ := guideFixture(t, true)
	body := get(t, srv, "/livetv/guide").Body.String()
	labels := regexp.MustCompile(`<time data-local="hour" datetime="([^"]+)"`).FindAllStringSubmatch(body, -1)
	require.NotEmpty(t, labels)
	for _, l := range labels {
		assert.True(t, strings.HasSuffix(l[1], "Z"), l[1])
	}
}
