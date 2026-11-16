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
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/iptv/xmltv"
)

var (
	t0     = time.Date(2026, 10, 27, 19, 0, 0, 0, time.UTC)
	sports = xmltv.LineupChannel{Number: "1286", Name: "ESPN", Group: "Sports"}
	plain  = xmltv.LineupChannel{Number: "1073", Name: "AMC", Group: "Entertainment"}
)

// tags is the order of element names in inner.
func tags(inner []byte) []string {
	var out []string
	for _, m := range regexp.MustCompile(`<([a-z-]+)[ />]`).FindAllSubmatch(inner, -1) {
		out = append(out, string(m[1]))
	}
	return out
}

// The provider's live game (iptv.example's own words for Monday Night
// Football): the title loses its Live prefix, the matchup becomes the
// sub-title, the categories put it under Sports as a live event of its
// sport, it is flagged live and new, and an SP programme id keeps it apart
// from every other channel's "NFL Football" -- all in XMLTV's element order.
func TestALiveGameIsASportsEventWithItsMatchup(t *testing.T) {
	inner := []byte(`<title>Live: NFL Football</title><desc>The Philadelphia Eagles host the Dallas Cowboys in NFL regular-season play at Lincoln Financial Field.</desc>`)
	out := string((&xmltv.Enricher{}).Enrich(inner, sports, t0, t0.Add(3*time.Hour)))
	assert.Contains(t, out, `<title>NFL Football</title>`)
	assert.Contains(t, out, `<sub-title lang="en">Dallas Cowboys at Philadelphia Eagles</sub-title>`)
	assert.Contains(t, out, `<category lang="en">Sports</category>`)
	assert.Contains(t, out, `<category lang="en">Sports event</category>`)
	assert.Contains(t, out, `<category lang="en">Football</category>`)
	assert.Regexp(t, `<episode-num system="dd_progid">SP\d{8}\.\d{4}</episode-num>`, out)
	assert.Contains(t, out, `<live/>`)
	assert.Contains(t, out, `<new/>`)
	assert.Equal(t, []string{"title", "sub-title", "desc", "category", "category", "category", "episode-num", "new", "live"}, tags([]byte(out)))
}

// Two channels airing "NFL Football" at the same hour are two games; the
// same game on the same channel is the same id at every build.
func TestEventIDsAreUniquePerChannelAndStable(t *testing.T) {
	inner := []byte(`<title>Live: NFL Football</title><desc>Teams play.</desc>`)
	e := &xmltv.Enricher{}
	a := string(e.Enrich(inner, sports, t0, t0.Add(time.Hour)))
	b := string(e.Enrich(inner, xmltv.LineupChannel{Number: "1291", Group: "Sports"}, t0, t0.Add(time.Hour)))
	id := regexp.MustCompile(`SP\d{8}\.\d{4}`)
	assert.NotEqual(t, id.FindString(a), id.FindString(b))
	assert.Equal(t, a, string(e.Enrich(inner, sports, t0, t0.Add(time.Hour))))
}

// A studio show on a sports channel is Sports but no event: no live flag,
// no matchup, an EP id that repeats carry too.
func TestASportsChannelsStudioShowIsNotAnEvent(t *testing.T) {
	inner := []byte(`<title>SportsCenter</title><desc>The day's news, highlights and analysis.</desc>`)
	out := string((&xmltv.Enricher{}).Enrich(inner, sports, t0, t0.Add(time.Hour)))
	assert.Contains(t, out, `<category lang="en">Sports</category>`)
	assert.NotContains(t, out, "Sports event")
	assert.NotContains(t, out, "<live/>")
	assert.NotContains(t, out, "<sub-title")
	assert.Regexp(t, `EP\d{8}\.\d{4}`, out)
	repeat := string((&xmltv.Enricher{}).Enrich(inner, sports, t0.Add(24*time.Hour), t0.Add(25*time.Hour)))
	assert.Equal(t, out, repeat, "the same episode is the same id a day later")
}

// The provider titles a live studio show "Live:" too (iptv.example: "Live:
// SportsCenter", "Live: ACC PM"). It is flagged live and new and filed under
// Sports, but with no matchup or sport named it is no sports event: no
// "Sports event" category, an EP id rather than an SP one, so Plex's
// Upcoming Sports hub lists games, not desks.
func TestALiveStudioShowIsLiveButNoSportsEvent(t *testing.T) {
	inner := []byte(`<title>Live: SportsCenter</title><desc>The latest news, highlights and inside information from every corner of the sports world.</desc>`)
	out := string((&xmltv.Enricher{}).Enrich(inner, sports, t0, t0.Add(time.Hour)))
	assert.Contains(t, out, `<title>SportsCenter</title>`)
	assert.Contains(t, out, `<live/>`)
	assert.Contains(t, out, `<new/>`)
	assert.Contains(t, out, `<category lang="en">Sports</category>`)
	assert.NotContains(t, out, "Sports event")
	assert.NotContains(t, out, "<sub-title")
	assert.Regexp(t, `EP\d{8}\.\d{4}`, out)
	assert.NotRegexp(t, `SP\d{8}`, out)
}

// A game on a broadcast network is an event when its title names the sport
// and its description a matchup; "Celtics at Heat" reads as a matchup too.
func TestAGameOnAnyChannelIsAnEventWhenItNamesASportAndAMatchup(t *testing.T) {
	inner := []byte(`<title>NBA Basketball</title><desc>Boston Celtics at Miami Heat.</desc>`)
	out := string((&xmltv.Enricher{}).Enrich(inner, plain, t0, t0.Add(3*time.Hour)))
	assert.Contains(t, out, `<sub-title lang="en">Boston Celtics at Miami Heat</sub-title>`)
	assert.Contains(t, out, `<category lang="en">Basketball</category>`)
	assert.Contains(t, out, `<live/>`)
}

// A series the art resolver knows gets its poster and the Series category
// and a stable EP id; a movie gets Movie and an MV id; a programme the
// resolver has nothing for keeps the EP id only.
func TestArtworkAddsAnIconAndTheKind(t *testing.T) {
	art := func(q xmltv.ArtQuery) (xmltv.Art, bool) {
		switch q.Title {
		case "Friends":
			return xmltv.Art{URL: "https://img.example/friends.jpg", Kind: xmltv.ArtSeries}, true
		case "Heat":
			assert.Equal(t, 1995, q.Year)
			return xmltv.Art{URL: "https://img.example/heat.jpg", Kind: xmltv.ArtMovie}, true
		}
		return xmltv.Art{}, false
	}
	e := &xmltv.Enricher{Art: art}
	out := string(e.Enrich([]byte(`<title lang="en">Friends</title><desc>The One Where Ross Finds Out</desc>`), plain, t0, t0.Add(30*time.Minute)))
	assert.Contains(t, out, `<icon src="https://img.example/friends.jpg"/>`)
	assert.Contains(t, out, `<category lang="en">Series</category>`)
	assert.Regexp(t, `EP\d{8}\.\d{4}`, out)
	assert.Equal(t, []string{"title", "desc", "category", "icon", "episode-num", "previously-shown"}, tags([]byte(out)))

	out = string(e.Enrich([]byte(`<title>Heat (1995)</title><desc>A crew of thieves.</desc>`), plain, t0, t0.Add(3*time.Hour)))
	assert.Contains(t, out, `<category lang="en">Movie</category>`)
	assert.Regexp(t, `MV\d{8}\.\d{4}`, out)
	assert.Contains(t, out, `<title>Heat (1995)</title>`, "the title is kept as the source wrote it")

	out = string(e.Enrich([]byte(`<title>Paid Programming</title>`), plain, t0, t0.Add(30*time.Minute)))
	assert.NotContains(t, out, "<icon")
	assert.Regexp(t, `EP\d{8}\.\d{4}`, out)
}

// Every programme that is not live is previously shown (owner, 2026-11-16:
// the iOS app badged every listing Live): PMS and cluster-plex's builder
// read an episode without previously-shown as a premiere, so the Enricher
// adds it unless the source says live or the programme is a live event, and
// never doubles one the source wrote.
func TestOnlyALiveProgrammeGoesWithoutPreviouslyShown(t *testing.T) {
	e := &xmltv.Enricher{}
	enrich := func(inner string, ch xmltv.LineupChannel) string {
		return string(e.Enrich([]byte(inner), ch, t0, t0.Add(time.Hour)))
	}
	for _, inner := range []string{
		`<title>Paid Programming</title>`,
		`<title>Grimm</title><episode-num system="xmltv_ns">1.10.</episode-num>`,
		`<title>SportsCenter</title>`,
	} {
		out := enrich(inner, sports)
		assert.Equal(t, 1, strings.Count(out, "<previously-shown"), out)
		assert.NotContains(t, out, "<new", out)
	}
	// A source's new or premiere is no exception: only what is live goes
	// without (owner, 2026-11-16), and the source's own element stays.
	for _, inner := range []string{
		`<title>Grimm</title><new/>`,
		`<title>Grimm</title><premiere>Series premiere</premiere>`,
	} {
		out := enrich(inner, plain)
		assert.Equal(t, 1, strings.Count(out, "<previously-shown"), out)
		assert.True(t, strings.Contains(out, "<new/>") || strings.Contains(out, "<premiere>"), out)
	}
	assert.NotContains(t, enrich(`<title>Good Morning America</title><live/>`, plain), "<previously-shown")

	event := enrich(`<title>Live: NFL Football</title><desc>The Eagles host the Cowboys.</desc>`, sports)
	assert.Contains(t, event, "<live/>")
	assert.Contains(t, event, "<new/>")
	assert.NotContains(t, event, "<previously-shown", "a live event is a first showing")

	shown := enrich(`<title>Grimm</title><previously-shown start="20260101"/>`, plain)
	assert.Equal(t, 1, strings.Count(shown, "<previously-shown"), shown)
	assert.Contains(t, shown, `<previously-shown start="20260101"/>`, "the source's own is kept")
}

// A programme its source already gives an image and a kind is not looked
// up (iptv-epg.org's guide); one with an image but no kind still is, for
// its Movie or Series category.
func TestADescribedProgrammeIsNotLookedUp(t *testing.T) {
	var asked []string
	e := &xmltv.Enricher{Art: func(q xmltv.ArtQuery) (xmltv.Art, bool) {
		asked = append(asked, q.Title)
		return xmltv.Art{URL: "y.png", Kind: xmltv.ArtSeries}, true
	}}
	out := string(e.Enrich([]byte(`<title lang="en">Storage Wars</title><category lang="en">Reality</category><category lang="en">Series</category><icon src="https://iptv-epg.org/images/x"/>`), plain, t0, t0.Add(30*time.Minute)))
	assert.Empty(t, asked)
	assert.Equal(t, 1, strings.Count(out, "<icon"), out)
	assert.Equal(t, 2, strings.Count(out, "<category"), out)

	_ = e.Enrich([]byte(`<title>Friends</title><icon src="https://iptv-epg.org/images/y"/>`), plain, t0, t0.Add(30*time.Minute))
	assert.Equal(t, []string{"Friends"}, asked)
}

// A Plex grid's programme (the custom-guides design §5.3) carries its plex
// guid: the guide service already said what it is, so it is not looked up,
// poster or not.
func TestAGridProgrammeIsNotLookedUp(t *testing.T) {
	var asked []string
	e := &xmltv.Enricher{Art: func(q xmltv.ArtQuery) (xmltv.Art, bool) {
		asked = append(asked, q.Title)
		return xmltv.Art{URL: "y.png", Kind: xmltv.ArtSeries}, true
	}}
	inner := xmltv.Listing{Kind: xmltv.KindEpisode, Title: "The Outer Limits", SubTitle: "The Shroud", PlexGUID: "plex://episode/5fc6bf9abcd67c002d0836c8"}.Inner()
	out := string(e.Enrich(inner, plain, t0, t0.Add(time.Hour)))
	assert.Empty(t, asked, "a programme with a plex guid is described")
	assert.NotContains(t, out, "<icon", "no art lookup, so no icon added")
	assert.Contains(t, out, `<episode-num system="plex">plex://episode/5fc6bf9abcd67c002d0836c8</episode-num>`)

	_ = e.Enrich(xmltv.Listing{Kind: xmltv.KindEpisode, Title: "Friends"}.Inner(), plain, t0, t0.Add(30*time.Minute))
	assert.Equal(t, []string{"Friends"}, asked, "without a plex guid the lookup stands")
}

// What the source says stands: a category, an episode number and an icon
// already there are never doubled, and a movie channel's unknown film keeps
// Plex's movie fallback by getting no episode number.
func TestExistingElementsAreKeptAndNotDoubled(t *testing.T) {
	inner := []byte(`<title>NFL Football</title><sub-title>Eagles vs. Cowboys</sub-title><category>Sports</category><episode-num system="xmltv_ns">0.3.</episode-num><icon src="x.png"/>`)
	e := &xmltv.Enricher{Art: func(xmltv.ArtQuery) (xmltv.Art, bool) { return xmltv.Art{URL: "y.png", Kind: xmltv.ArtSeries}, true }}
	out := string(e.Enrich(inner, sports, t0, t0.Add(3*time.Hour)))
	assert.Equal(t, 1, strings.Count(out, "<category"), out)
	assert.Equal(t, 1, strings.Count(out, "<episode-num"), out)
	assert.Equal(t, 1, strings.Count(out, "<icon"), out)
	assert.Equal(t, 1, strings.Count(out, "<sub-title"), out)

	movies := xmltv.LineupChannel{Number: "1211", Group: "Movies"}
	out = string((&xmltv.Enricher{}).Enrich([]byte(`<title>An Unknown Film</title>`), movies, t0, t0.Add(2*time.Hour)))
	assert.NotContains(t, out, "<episode-num")
}

// News and kids channels are filed by their group; a dummy guide's or a
// malformed programme's inner XML comes back untouched.
func TestGroupsAndPassThrough(t *testing.T) {
	e := &xmltv.Enricher{}
	out := string(e.Enrich([]byte(`<title>CNN Newsroom</title>`), xmltv.LineupChannel{Number: "1030", Group: "News"}, t0, t0.Add(time.Hour)))
	assert.Contains(t, out, `<category lang="en">News</category>`)
	out = string(e.Enrich([]byte(`<title>Bluey</title>`), xmltv.LineupChannel{Number: "1264", Group: "Kids"}, t0, t0.Add(time.Hour)))
	assert.Contains(t, out, `<category lang="en">Children</category>`)
	assert.Contains(t, out, `<category lang="en">Kids</category>`, "PMS builds Kids On Now from a genre named Kids")
	out = string(e.Enrich([]byte(`<title>Arthur</title><category>Children</category>`), plain, t0, t0.Add(time.Hour)))
	assert.Equal(t, 1, strings.Count(out, ">Kids</category>"), "a source's own Children programme is Kids too: %s", out)
	out = string(e.Enrich([]byte(`<title>CNN Newsroom</title>`), plain, t0, t0.Add(time.Hour)))
	assert.NotContains(t, out, "Kids")
	broken := []byte(`<title>Unclosed`)
	assert.Equal(t, broken, e.Enrich(broken, plain, t0, t0.Add(time.Hour)))
}

// BuildGuideWith passes every mapped programme through the enricher, and
// BuildGuide is the same guide with nothing added.
func TestBuildGuideWithEnrichesProgrammes(t *testing.T) {
	g := xmltv.Guide{Programmes: map[string][]xmltv.Programme{
		"espn.us": {{Channel: "espn.us", Start: t0, Stop: t0.Add(time.Hour), Inner: []byte(`<title>Live: NFL Football</title><desc>The Eagles host the Cowboys.</desc>`)}},
	}}
	lineup := []xmltv.LineupChannel{{Number: "1286", Name: "ESPN", Group: "Sports", Map: &xmltv.Mapping{Guide: "main", ChannelID: "espn.us"}}}
	var plainOut, enriched strings.Builder
	require.NoError(t, xmltv.BuildGuide(&plainOut, lineup, map[string]xmltv.Guide{"main": g}, t0, 1))
	require.NoError(t, xmltv.BuildGuideWith(&enriched, lineup, map[string]xmltv.Guide{"main": g}, t0, 1, &xmltv.Enricher{}))
	assert.Contains(t, plainOut.String(), "Live: NFL Football")
	assert.Contains(t, enriched.String(), `<sub-title lang="en">Cowboys at Eagles</sub-title>`)
	assert.Contains(t, enriched.String(), "<live/>")
}

// iptv-epg.org's own programmes (talos, 2026-11-10, Comet and PBS Kids):
// the episode is numbered in an episode-num naming no system and in the
// description's first line, "S02 E11 — To Protect and Serve Man". The
// episode title becomes the sub-title, the numbers xmltv_ns and onscreen,
// and the description is the description; nothing else the source said is
// lost, and no dd_progid is added to a numbered episode.
func TestAnEpisodeNumberedInItsDescriptionGetsXMLTVsFields(t *testing.T) {
	inner := []byte(`
    <category lang="en">Drama</category>
    <category lang="en">Series</category>
    <credits>
      <actor>David Giuntoli</actor>
    </credits>
    <desc lang="en">S02 E11 — To Protect and Serve Man
Hank remembers an arrest he made earlier in his career when a man claimed he committed murder in self-defense against monsters; Monroe gets involved in an unexpected situation.</desc>
    <episode-num>S02 E11</episode-num>
    <icon src="https://iptv-epg.org/images/0sJ"/>
    <previously-shown/>
    <title lang="en">Grimm</title>
  `)
	out := string((&xmltv.Enricher{}).Enrich(inner, plain, t0, t0.Add(time.Hour)))
	assert.Contains(t, out, `<sub-title lang="en">To Protect and Serve Man</sub-title>`)
	assert.Contains(t, out, `<desc lang="en">Hank remembers an arrest he made`)
	assert.NotContains(t, out, `S02 E11 — `)
	assert.Contains(t, out, `<episode-num system="xmltv_ns">1.10.</episode-num>`)
	assert.Contains(t, out, `<episode-num system="onscreen">S02E11</episode-num>`)
	assert.NotContains(t, out, `<episode-num>`, "the episode-num naming no system is replaced")
	assert.NotContains(t, out, `dd_progid`)
	for _, kept := range []string{`<actor>David Giuntoli</actor>`, `<icon src="https://iptv-epg.org/images/0sJ"/>`, `<previously-shown/>`, `<title lang="en">Grimm</title>`, `<category lang="en">Drama</category>`} {
		assert.Contains(t, out, kept)
	}
	assert.Equal(t, []string{"title", "sub-title", "desc", "credits", "actor", "category", "category", "icon", "episode-num", "episode-num", "previously-shown"}, tags([]byte(out)), "XMLTV's order")
}

func TestEpisodeNumbersInTheSourcesShapes(t *testing.T) {
	for name, tc := range map[string]struct {
		inner              string
		subtitle, desc, ns string
		onscreen           string
	}{
		"numbers alone on the first line": {
			inner: `<title>The Listening Post</title><desc lang="en">S2026 E41
Trump told Americans to vote as if he were on the ballot.</desc><episode-num>S2026 E41</episode-num>`,
			desc: `<desc lang="en">Trump told Americans to vote as if he were on the ballot.</desc>`, ns: "2025.40.", onscreen: "S2026E41",
		},
		"a description that is only the numbered line": {
			inner:    `<title>Arthur</title><desc lang="en">S02 E12 — Arthur's Faraway Friend</desc>`,
			subtitle: `<sub-title lang="en">Arthur&#39;s Faraway Friend</sub-title>`, ns: "1.11.", onscreen: "S02E12",
		},
		"the source's own sub-title is kept": {
			inner: `<title>Grimm</title><sub-title>Its Own</sub-title><desc>S02 E11 — To Protect and Serve Man
Hank remembers.</desc>`,
			subtitle: `<sub-title>Its Own</sub-title>`, desc: `<desc>Hank remembers.</desc>`, ns: "1.10.", onscreen: "S02E11",
		},
		"an onscreen number gains xmltv_ns": {
			inner: `<title>Grimm</title><episode-num system="onscreen">S02E11</episode-num>`, ns: "1.10.", onscreen: "S02E11",
		},
	} {
		t.Run(name, func(t *testing.T) {
			out := string((&xmltv.Enricher{}).Enrich([]byte(tc.inner), plain, t0, t0.Add(time.Hour)))
			if tc.subtitle != "" {
				assert.Contains(t, out, tc.subtitle)
			}
			if tc.desc != "" {
				assert.Contains(t, out, tc.desc)
			} else {
				assert.NotContains(t, out, "<desc", "a description of the numbered line alone is dropped")
			}
			assert.Contains(t, out, `<episode-num system="xmltv_ns">`+tc.ns+`</episode-num>`)
			assert.Equal(t, 1, strings.Count(out, `system="onscreen"`), out)
			assert.Contains(t, out, `>`+tc.onscreen+`</episode-num>`)
		})
	}
}

// iptv-epg.org writes a programme's elements alphabetically, title last.
// One the enricher adds nothing to still comes out in XMLTV's order, every
// element as the source wrote it, so PMS and the builder read every
// source's programmes in one shape.
func TestTheEnricherReordersAnUnchangedProgramme(t *testing.T) {
	inner := []byte(`
    <category lang="en">Drama</category>
    <category lang="en">Series</category>
    <desc lang="en">Hank remembers an arrest.</desc>
    <episode-num system="onscreen">S02E11</episode-num>
    <episode-num system="xmltv_ns">1.10.</episode-num>
    <icon src="https://iptv-epg.org/images/0sJ"/>
    <image type="backdrop" size="3" orient="L">https://iptv-epg.org/images/bg</image>
    <previously-shown/>
    <title lang="en">Grimm</title>
  `)
	out := string((&xmltv.Enricher{}).Enrich(inner, plain, t0, t0.Add(time.Hour)))
	assert.Equal(t, `<title lang="en">Grimm</title>`+
		`<desc lang="en">Hank remembers an arrest.</desc>`+
		`<category lang="en">Drama</category><category lang="en">Series</category>`+
		`<icon src="https://iptv-epg.org/images/0sJ"/>`+
		`<episode-num system="onscreen">S02E11</episode-num><episode-num system="xmltv_ns">1.10.</episode-num>`+
		`<previously-shown/>`+
		`<image type="backdrop" size="3" orient="L">https://iptv-epg.org/images/bg</image>`, out)
}

// The profile's plex guids are no episode numbers: they pass through as
// they are, never read as the episode-num naming no system, and leave a
// numberless programme to the dd_progid rule.
func TestPlexEpisodeNumsPassThroughAndNumberNothing(t *testing.T) {
	inner := []byte(`<title>CNN Newsroom</title><episode-num system="plex">plex://episode/6720a1b2c3d4e5f6a7b8c9d0</episode-num>` +
		`<episode-num system="plex.show">plex://show/5d9c08a0e9d5a1001f4f3c1b</episode-num><episode-num system="plex.season">plex://season/5d9c08a0e9d5a1001f4f3c1b/2026</episode-num>`)
	out := string((&xmltv.Enricher{}).Enrich(inner, plain, t0, t0.Add(time.Hour)))
	assert.Contains(t, out, `<episode-num system="plex">plex://episode/6720a1b2c3d4e5f6a7b8c9d0</episode-num>`+
		`<episode-num system="plex.show">plex://show/5d9c08a0e9d5a1001f4f3c1b</episode-num>`+
		`<episode-num system="plex.season">plex://season/5d9c08a0e9d5a1001f4f3c1b/2026</episode-num>`)
	assert.Regexp(t, `<episode-num system="dd_progid">EP\d{8}\.\d{4}</episode-num>`, out)
	assert.NotContains(t, out, `system="xmltv_ns"`)
	assert.NotContains(t, out, `system="onscreen"`)
}

// A matchup alone does not make a broadcast live: one the source marks as
// shown before, or whose own words say it is a replay or name a past
// season, is a recording, and Plex's apps are to badge only what is live.
func TestARecordedGameIsNotLive(t *testing.T) {
	for name, inner := range map[string]string{
		"previously shown": `<title lang="en">NHL Hockey</title><desc lang="en">Boston Bruins at Toronto Maple Leafs.</desc><previously-shown/>`,
		"a past season":    `<title lang="en">2022 Softball Championship -- Clemson vs. Florida State</title>`,
		"a replay":         `<title lang="en">Football Replay</title><desc lang="en">Alabama vs. Auburn.</desc>`,
		"a classic":        `<title lang="en">NBA Classic Games</title><desc lang="en">Celtics vs. Lakers.</desc>`,
	} {
		out := string((&xmltv.Enricher{}).Enrich([]byte(inner), sports, t0, t0.Add(3*time.Hour)))
		assert.NotContains(t, out, "<live/>", name)
		assert.NotContains(t, out, "<new/>", name)
		assert.Contains(t, out, "<previously-shown/>", name)
		assert.Contains(t, out, "Sports event", name)
	}
	// The source's own word still decides: it says live, so it is.
	said := string((&xmltv.Enricher{}).Enrich([]byte(`<title lang="en">Football Replay</title><live/>`), sports, t0, t0.Add(time.Hour)))
	assert.Equal(t, 1, strings.Count(said, "<live/>"))
	// A game in the airing's own year is live.
	now := string((&xmltv.Enricher{}).Enrich([]byte(`<title lang="en">`+t0.Format("2006")+` Softball Championship -- Clemson vs. Florida State</title>`), sports, t0, t0.Add(time.Hour)))
	assert.Contains(t, now, "<live/>")
	// So is one of a season named by both its years, in its second.
	jan := time.Date(2026, 1, 10, 19, 0, 0, 0, time.UTC)
	season := string((&xmltv.Enricher{}).Enrich([]byte(`<title lang="en">2025-26 NBA Basketball: Celtics vs. Lakers</title>`), sports, jan, jan.Add(time.Hour)))
	assert.Contains(t, season, "<live/>")
}
