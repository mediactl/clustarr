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
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/components/badge"
)

// A release's name is drawn without what its badges already say (the
// owner, 2026-12-30: "minimal info in the title - possibly just the Author
// and title, maybe year - possible we should put author on another line"):
// a closing [tag] that is the quality and a closing -GROUP that is the
// parsed group leave; a book's and an audiobook's name is read into its
// parts (TestABooksNameIsReadIntoItsParts); an album's "Artist - Album
// (Year)" is cut at its first dash and gives its closing year. A video
// release's name is never read: a scene name keeps every token a person
// reads it by.
func TestAReleaseIsNamedWithoutWhatItsBadgesSay(t *testing.T) {
	cases := []struct {
		name string
		kind mediakind.Kind
		row  ReleaseRow
		want releaseName
	}{
		{
			"a direct book splits into author, title and year and drops its format",
			mediakind.Book,
			ReleaseRow{Title: "Fyodor Dostoyevsky - The Double (2017) [EPUB]", Quality: "EPUB", Protocol: "direct"},
			releaseName{Name: "The Double", By: "Fyodor Dostoyevsky", Year: "2017"},
		},
		{
			"a direct audiobook splits too",
			mediakind.Audiobook,
			ReleaseRow{Title: "Ursula K. Le Guin - A Wizard of Earthsea", Quality: "M4B", Protocol: "direct"},
			releaseName{Name: "A Wizard of Earthsea", By: "Ursula K. Le Guin"},
		},
		{
			"an album splits at the first dash alone, and its closing year is its year",
			mediakind.Album,
			ReleaseRow{Title: "Pink Floyd - Wish You Were Here - Remaster (1975) [FLAC 24bit]", Quality: "FLAC 24bit", Protocol: "torrent"},
			releaseName{Name: "Wish You Were Here - Remaster", By: "Pink Floyd", Year: "1975"},
		},
		{
			"an album's year is taken from its end alone",
			mediakind.Album,
			ReleaseRow{Title: "Taylor Swift - 1989 (Deluxe)", Protocol: "torrent"},
			releaseName{Name: "1989 (Deluxe)", By: "Taylor Swift"},
		},
		{
			"a scene album keeps its name whole: it has no break to cut at",
			mediakind.Album,
			ReleaseRow{Title: "Big.Boi-Boomiverse-2017-FLAC-GRP", Group: "GRP"},
			releaseName{Name: "Big.Boi-Boomiverse-2017-FLAC"},
		},
		{
			"a closing group leaves, whatever its case",
			mediakind.Episode,
			ReleaseRow{Title: "Andor.S01E02.1080p.WEB.h264-ntb", Quality: "WEBDL-1080p", Group: "NTb"},
			releaseName{Name: "Andor.S01E02.1080p.WEB.h264"},
		},
		{
			"a tag that is not the quality stays",
			mediakind.Movie,
			ReleaseRow{Title: "Arrival (2016) [1080p]", Quality: "Bluray-1080p"},
			releaseName{Name: "Arrival (2016) [1080p]"},
		},
		{
			"a video name is never split",
			mediakind.Episode,
			ReleaseRow{Title: "Andor - S01E02 - That Would Be Me", Quality: "WEBDL-1080p", Protocol: "direct"},
			releaseName{Name: "Andor - S01E02 - That Would Be Me"},
		},
		{
			"a group is not taken from the middle of a name",
			mediakind.Movie,
			ReleaseRow{Title: "Arrival.2016-NTb.1080p", Group: "NTb"},
			releaseName{Name: "Arrival.2016-NTb.1080p"},
		},
		{
			"a name with nothing before the dash is left alone",
			mediakind.Album,
			ReleaseRow{Title: " - Untitled"},
			releaseName{Name: "- Untitled"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := displayName(SearchPanel{Kind: tc.kind}, tc.row)
			require.Equal(t, tc.want, got)
			attrs := releaseTitleAttrs(tc.row, got)
			if got.Name == strings.TrimSpace(tc.row.Title) {
				require.NotContains(t, attrs, "title", "a name drawn whole needs no second copy")
			} else {
				require.Equal(t, tc.row.Title, attrs["title"], "a reduced name keeps the release's own in reach")
			}
		})
	}
}

// A release's name may break after a dot or an underscore and nowhere
// else, so a long one wraps between its tokens and is never set one letter
// to a line; it never breaks before a digit, which would part "H.265" or
// "5.1". The pieces are the name, no character added or lost, and each is
// escaped where they are joined.
func TestAReleaseNameBreaksAfterItsDotsButNeverBeforeADigit(t *testing.T) {
	cases := map[string][]string{
		"Andor.S01E02.1080p.WEB.H.265-GRP": {"Andor.", "S01E02.1080p.", "WEB.", "H.265-GRP"},
		"The_Long_Name.DDP5.1.mkv":         {"The_", "Long_", "Name.", "DDP5.1.", "mkv"},
		"The Double (2017)":                {"The Double (2017)"},
		"ends.with.a.dot.":                 {"ends.", "with.", "a.", "dot."},
		"":                                 {""},
	}
	for title, want := range cases {
		got := titleBreaks(title)
		require.Equal(t, want, got, title)
		require.Equal(t, title, strings.Join(got, ""), "the pieces are the name")
	}
	require.Equal(t, "A&amp;B.<wbr>&lt;i&gt;x", titleHTML("A&B.<i>x"))
	require.NotContains(t, titleHTML("Andor.S01E02.1080p"), " ", "nothing is written between the pieces")
	// The year a name gives follows it after one space.
	require.Equal(t, "The Double ", nameLead(releaseName{Name: "The Double", Year: "2017"}))
	require.Equal(t, "The Double", nameLead(releaseName{Name: "The Double"}))
}

// Whether the band of other titles is open, and a season search's filter,
// ride every URL of the panel: the poll, the filter, the band's own link
// (which asks for the other state) and the grab. A panel that is not a
// season search carries no filter.
func TestThePanelsViewRidesEveryURL(t *testing.T) {
	plain := SearchPanel{Namespace: "media", Name: "s1", Filter: "packs"}
	require.Equal(t, "/searches/media/s1", plain.PollURL())
	require.Equal(t, "/searches/media/s1?others=open", plain.OthersURL())
	require.Equal(t, "/searches/media/s1/grab", plain.GrabURL())

	open := plain
	open.Others = true
	require.Equal(t, "/searches/media/s1?others=open", open.PollURL())
	require.Equal(t, "/searches/media/s1", open.OthersURL(), "the open band's link closes it")
	require.Equal(t, "/searches/media/s1/grab?others=open", open.GrabURL())

	season := SearchPanel{Namespace: "media", Name: "s2", Season: true, Filter: "all"}
	require.Equal(t, "/searches/media/s2?filter=all", season.PollURL())
	require.Equal(t, "/searches/media/s2?filter=packs", season.FilterURL("packs"))
	require.Equal(t, "/searches/media/s2?filter=all&others=open", season.OthersURL())
	require.Equal(t, "/searches/media/s2/grab?filter=all", season.GrabURL())
	season.Others = true
	require.Equal(t, "/searches/media/s2?filter=all&others=open", season.PollURL())
	require.Equal(t, "/searches/media/s2?filter=packs&others=open", season.FilterURL("packs"))
	require.Equal(t, "/searches/media/s2?filter=all", season.OthersURL())
	require.Equal(t, "/searches/media/s2/grab?filter=all&others=open", season.GrabURL())
}

// A row's badges are what a release is chosen by (the owner, 2026-12-30:
// "the source, the download type, the size, the release group (if
// relevant - but parsed into another pill/label), the format, and the
// score"), on two lines: what it is, then how it comes, the protocol
// first and the names last. The rest is one line of text that leads with the age (the owner,
// the same day: "2 years - ext data ... so we don't have multi rows of
// badges with the time in the same row"). A fact a release lacks is left
// out, so no badge is empty and no separator stands alone.
func TestARowsBadgesAndItsTextLine(t *testing.T) {
	keys := func(facts []releaseFact) (all []string) {
		for _, f := range facts {
			require.NotEmpty(t, f.Text, f.Key)
			all = append(all, f.Key)
		}
		return all
	}
	video := SearchPanel{Kind: mediakind.Episode}
	full := ReleaseRow{
		Quality: "WEBDL-1080p", Size: 1 << 30, Score: 25, Indexer: "nzbgeek", Protocol: "torrent", Group: "NTb",
		Languages: []string{"en", "fr"}, Age: "2 days", Peers: "12/3", Parts: 2,
	}
	none := releaseName{}
	lines := releaseBadgeLines(video, full)
	require.Len(t, lines, 2)
	require.Equal(t, []string{"quality", "size", "score"}, keys(lines[0]))
	require.Equal(t, []string{"protocol", "indexer", "group"}, keys(lines[1]), "the protocol leads, the names end the line")
	badges := append(append([]releaseFact{}, lines[0]...), lines[1]...)
	require.Equal(t, "1.00 GiB", badges[1].Text)
	// The score is its number behind a glyph, the word for a screen reader
	// alone (the owner, 2026-12-30: "Score should contain just the score
	// number and a relevant icon").
	require.Equal(t, releaseFact{Key: "score", Text: "25", Icon: "gauge", Label: "Score", Sign: "positive"}, badges[2])
	require.Equal(t, "Torrent", badges[3].Text)
	// A badge's fill and ink are its kind's (data-fact), the stylesheet's;
	// the vendored variant only says which is drawn as an outline.
	for _, f := range badges {
		want := badge.VariantSecondary
		if f.Key == "group" {
			want = badge.VariantOutline
		}
		require.Equal(t, want, f.variant(), f.Key)
		require.Equal(t, f.Key, f.attrs()["data-fact"])
	}
	// The stylesheet draws a badge in lower case, so a name or a token
	// written otherwise keeps its own casing as the badge's tooltip; one
	// already in lower case has none, and the protocol is a word of ours.
	titles := map[string]string{}
	for _, f := range badges {
		if title, ok := f.attrs()["title"]; ok {
			titles[f.Key] = title.(string)
		}
	}
	require.Equal(t, map[string]string{"quality": "WEBDL-1080p", "group": "NTb"}, titles)

	text := releaseText(video, full, none)
	require.Equal(t, []string{"age", "peers", "languages", "parts"}, keys(text))
	require.Equal(t, "2 days", text[0].Text)
	require.Equal(t, "12/3 peers", text[1].Text)
	require.Equal(t, "en, fr", text[2].Text)
	require.Equal(t, "2 parts", text[3].Text)

	bare := ReleaseRow{Quality: "EPUB", Indexer: "libgen", Protocol: "direct"}
	book := SearchPanel{Kind: mediakind.Book}
	lines = releaseBadgeLines(book, bare)
	require.Equal(t, []string{"format", "score"}, keys(lines[0]), "a release of unknown size prints none")
	require.Equal(t, []string{"protocol", "indexer"}, keys(lines[1]), "and one with no group no group")
	require.Len(t, releaseBadgeLines(book, ReleaseRow{Quality: "EPUB"}), 1, "nothing to say of where it comes from: one line")
	require.Empty(t, releaseText(book, bare, none), "no age, no peers, no languages for a book: no line")

	audiobook := SearchPanel{Kind: mediakind.Audiobook, RuntimeMinutes: 215}
	sized := ReleaseRow{Indexer: "nzbgeek", Protocol: "usenet", Size: 300 << 20, Age: "3 years"}
	require.Equal(t, []string{"age", "bitrate"}, keys(releaseText(audiobook, sized, none)))
	require.Equal(t, []string{"age"}, keys(releaseText(SearchPanel{Kind: mediakind.Audiobook}, sized, none)), "no runtime, no guess at a bitrate")

	// What a name's reading took out of it and no badge says follows the
	// age, before the parts.
	noted := releaseName{Notes: []string{"Read by Rob Inglis", "RETAIL"}}
	require.Equal(t, []string{"age", "note", "note", "parts"}, keys(releaseText(book, ReleaseRow{Age: "2 days", Parts: 3}, noted)))

	// The table draws the line for what no column says: a note or the
	// parts at every width, the age and the peers under 76rem.
	marks := func(r ReleaseRow, n releaseName) (kept, when bool) {
		a := releaseTextAttrs(r, n)
		require.Equal(t, true, a["data-release-text"])
		_, kept = a["data-has-kept"]
		_, when = a["data-has-when"]
		return kept, when
	}
	kept, when := marks(full, none)
	require.True(t, kept, "the parts")
	require.True(t, when)
	kept, when = marks(ReleaseRow{Age: "2 days"}, none)
	require.False(t, kept)
	require.True(t, when)
	kept, when = marks(ReleaseRow{Languages: []string{"en"}}, none)
	require.False(t, kept, "languages are a column at every table width")
	require.False(t, when)
	kept, _ = marks(ReleaseRow{}, noted)
	require.True(t, kept)

	// The table's format or quality cell: the group under it.
	require.Equal(t, []string{"quality", "group"}, keys(qualityFact(video, full)))
	require.Equal(t, []string{"format"}, keys(qualityFact(book, bare)))
}

// A row as the template draws it: the author on a line of its own under
// the name, the badges in a group that holds nothing but badges, and the
// text in a line that holds none. A score from ten thousand has two
// forms, the short one for the narrow list, and the number in full as its
// tooltip.
func TestARowKeepsItsBadgesAndItsTextApart(t *testing.T) {
	rows := []ReleaseRow{
		{
			GUID: "g-book", Title: "Fyodor Dostoyevsky - The Double (2017) [EPUB]-CTO", Quality: "EPUB", Size: 716 << 10,
			Score: 40, Indexer: "MyAnonamouse", Protocol: "usenet", Group: "CTO", Age: "410 days", Parts: 2,
		},
		{GUID: "g-rank", Title: "Fyodor Dostoyevsky - The Double (2005) [AZW3]", Quality: "AZW3", RankScore: 1250300, Indexer: "libgen", Protocol: "direct"},
	}
	var b bytes.Buffer
	require.NoError(t, SearchPanelView(SearchPanel{Namespace: "media", Name: "s1", Kind: mediakind.Book, Phase: "Completed", Results: rows}).Render(t.Context(), &b))
	doc, err := goquery.NewDocumentFromReader(&b)
	require.NoError(t, err)

	require.Zero(t, doc.Find("[data-release-head]").Length(), "the author is not on the name's line")
	row := doc.Find(`tr[data-release="g-book"]`)
	require.Equal(t, 1, row.Length())
	cell := row.Find(`td[data-cell="title"]`)
	var order []string
	cell.Children().Each(func(_ int, e *goquery.Selection) {
		for _, a := range []string{"data-release-title", "data-release-by", "data-release-edition", "data-release-badges", "data-release-text", "data-row-lines"} {
			if _, ok := e.Attr(a); ok {
				order = append(order, a)
			}
		}
	})
	require.Equal(t, []string{"data-release-title", "data-release-by", "data-release-badges", "data-release-text"}, order)
	require.Equal(t, "Fyodor Dostoyevsky", strings.TrimSpace(cell.Find("[data-release-by]").Text()))

	badges := cell.Find("[data-release-badges]")
	badgeLines := badges.ChildrenFiltered("[data-release-badge-line]")
	require.Equal(t, 2, badgeLines.Length())
	require.Equal(t, 2, badges.Children().Length(), "nothing but its two lines")
	var facts, words []string
	badgeLines.Each(func(i int, line *goquery.Selection) {
		require.Equal(t, line.Children().Length(), line.ChildrenFiltered(`[data-slot="badge"][data-fact]`).Length(), "nothing but badges")
		if i > 0 {
			facts, words = append(facts, "/"), append(words, "/")
		}
		line.Children().Each(func(_ int, e *goquery.Selection) {
			facts = append(facts, e.AttrOr("data-fact", ""))
			words = append(words, strings.TrimSpace(e.Find("[data-badge-text]").Text()))
		})
	})
	require.Equal(t, []string{"format", "size", "score", "/", "protocol", "indexer", "group"}, facts)
	require.Equal(t, []string{"EPUB", "716.00 KiB", "40", "/", "Usenet", "MyAnonamouse", "CTO"}, words, "the text is its source's: the casing is drawn")
	require.Equal(t, "MyAnonamouse", badges.Find(`[data-fact="indexer"]`).AttrOr("title", ""))
	require.Equal(t, "CTO", badges.Find(`[data-fact="group"]`).AttrOr("title", ""))

	text := cell.Find("[data-release-text]")
	require.Zero(t, text.Find(`[data-slot="badge"]`).Length(), "no badge on the text line")
	var line []string
	text.Children().Each(func(_ int, e *goquery.Selection) {
		line = append(line, e.AttrOr("data-fact", "")+"="+strings.TrimSpace(e.Text()))
	})
	require.Equal(t, []string{"age=410 days", "parts=2 parts"}, line, "the age leads")

	// The table's cell: the group under the format.
	var stack []string
	row.Find(`td[data-cell="format"] [data-slot="badge"]`).Each(func(_ int, e *goquery.Selection) { stack = append(stack, e.AttrOr("data-fact", "")) })
	require.Equal(t, []string{"format", "group"}, stack)

	score := doc.Find(`tr[data-release="g-rank"] [data-release-badges] [data-fact="score"]`)
	require.Equal(t, "1,250,300", score.AttrOr("title", ""))
	require.Equal(t, "1,250,300", score.Find("[data-badge-text][data-full]").Text())
	require.Equal(t, "1.25M", score.Find("[data-badge-text][data-short]").Text())
	require.Zero(t, doc.Find(`tr[data-release="g-rank"] [data-release-text]`).Length(), "a row with no text draws no line")
	small := row.Find(`[data-release-badges] [data-fact="score"]`)
	require.Zero(t, small.Find("[data-short]").Length(), "a small score has one form")
	_, titled := small.Attr("title")
	require.False(t, titled)
}

// A score in the narrow list's grid: from ten thousand, three significant
// figures and a unit; under that the number itself.
func TestAScoreInTheNarrowList(t *testing.T) {
	cases := []struct {
		rank int64
		want string
	}{
		{0, "0"},
		{40, "40"},
		{9999, "9,999"},
		{-2500, "−2,500"},
		{10000, "10K"},
		{-10000, "−10K"},
		{12345, "12.3K"},
		{99950, "100K"},
		{123456, "123K"},
		{999499, "999K"},
		{999950, "1M"},
		{1250300, "1.25M"},
		{2100080, "2.1M"},
		{-34500000, "−34.5M"},
		{7000000000, "7B"},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, scoreShort(ReleaseRow{RankScore: tc.rank}), "%d", tc.rank)
	}
	require.Equal(t, "−10K", scoreShort(ReleaseRow{Score: -10000}), "a plain score too")
	f := scoreFact(ReleaseRow{RankScore: 1250300})
	require.Equal(t, "1,250,300", f.Text)
	require.Equal(t, "1.25M", f.Short)
	require.Equal(t, "1,250,300", f.Title)
	require.Empty(t, scoreFact(ReleaseRow{Score: 40}).Short)
}

// A score is printed without a plus and with a true minus, and says which
// side of nothing it stands on: a score of nothing or less is drawn in the
// secondary label, never in a status colour. A rank score keeps its
// thousands separators.
func TestAScoreIsItsNumberAndItsSign(t *testing.T) {
	cases := []struct {
		row        ReleaseRow
		text, sign string
	}{
		{ReleaseRow{Score: 25}, "25", "positive"},
		{ReleaseRow{Score: 0}, "0", "zero"},
		{ReleaseRow{Score: -10000}, "−10000", "negative"},
		{ReleaseRow{Score: -5, RankScore: 1234567}, "1,234,567", "positive"},
		{ReleaseRow{Score: 40, RankScore: -2500}, "−2,500", "negative"},
	}
	for _, tc := range cases {
		require.Equal(t, tc.text, scoreNumber(tc.row))
		require.Equal(t, tc.sign, scoreSign(tc.row))
		require.Equal(t, tc.sign, scoreCellAttrs(releaseColumn{Key: "score"}, tc.row)["data-sign"])
	}
}

// The words of a rejection: its one line reads every reason as a sentence,
// the alert before a download names the release and gives a reason a line,
// and a line is permanent when the download needs the override.
func TestARejectionsWords(t *testing.T) {
	require.Equal(t, `<span data-reason>Quality: PDF is not wanted</span><span data-reason-sep>; </span><span data-reason>Size: too small (temporary)</span>`,
		reasonsHTML([]string{"quality: PDF is not wanted", "size: too small (temporary)"}))
	require.Equal(t, `<span data-reason>A &lt;b&gt; &amp; c</span>`, reasonsHTML([]string{"a <b> & c"}), "a reason is text, never markup")
	require.Empty(t, reasonsHTML(nil))
	require.Equal(t, "Über", sentence("über"))
	require.Empty(t, sentence(""))
	r := ReleaseRow{Title: "Show.S01E01.720p", Rejections: []string{"Quality: not wanted", "Size: too small"}, Override: true}
	require.Equal(t, "Show.S01E01.720p\n\nQuality: not wanted\nSize: too small", rejectionConfirm(r))
	require.Equal(t, "permanent", rejectionKind(r))
	require.Equal(t, "temporary", rejectionKind(ReleaseRow{Rejections: []string{"Queue: busy (temporary)"}}))
}

// A release's download control and its lines keep one id each through
// every poll's swap, whatever its guid holds: the control's so focus has an
// element to return to as its state changes, a line's so an open one is
// found again (shell.js).
func TestARowsIDsAreStableAndSafe(t *testing.T) {
	id := regexp.MustCompile(`^[a-z]+-[0-9a-f]+$`)
	guids := []string{"guid-best", "https://indexer.example/details?id=1&x=\"2\"", "", "a b"}
	seen := map[string]string{}
	for _, guid := range guids {
		for _, got := range []string{grabID(guid), lineID("rej", guid), lineID("err", guid)} {
			require.Regexp(t, id, got)
			require.NotContains(t, seen, got, "%q and %q share an id", guid, seen[got])
			seen[got] = guid
		}
	}
	require.Equal(t, "grab-409b6a23ff942185", grabID("guid-best"), "the id is the guid's alone, the same from every process")
}

// The download control says its state in words, under one id: a button to
// download, a spinner while the grab is asked, a check once it is handed
// over, and a button to try again beside the failure's own line.
func TestTheDownloadControlSaysItsState(t *testing.T) {
	rows := []ReleaseRow{
		{GUID: "g-new", Title: "New"},
		{GUID: "g-asked", Title: "Asked", Grab: "requested"},
		{GUID: "g-done", Title: "Done", Grab: "grabbed"},
		{GUID: "g-failed", Title: "Failed", Grab: "failed", GrabError: "no download client took it"},
		{GUID: "g-refused", Title: "Refused", Rejections: []string{"Quality: not wanted"}, Override: true},
	}
	var b bytes.Buffer
	require.NoError(t, SearchPanelView(SearchPanel{Namespace: "media", Name: "s1", Phase: "Completed", Results: rows}).Render(t.Context(), &b))
	panel := b.String()
	tag := func(guid string) string {
		m := regexp.MustCompile(`<[a-z]+[^>]*id="` + grabID(guid) + `"[^>]*>`).FindString(panel)
		require.NotEmpty(t, m, guid)
		return m
	}
	row := func(guid string) string {
		from := strings.Index(panel, `data-release="`+guid+`"`)
		require.Positive(t, from, guid)
		if to := strings.Index(panel[from+1:], `data-release="`); to > 0 {
			return panel[from : from+1+to]
		}
		return panel[from:]
	}

	require.Regexp(t, `^<button[^>]*aria-label="Download"`, tag("g-new"))
	require.Contains(t, tag("g-new"), "text-tint")
	require.NotContains(t, row("g-new"), "hx-confirm")

	require.Contains(t, tag("g-asked"), `aria-label="Downloading"`)
	require.Contains(t, tag("g-asked"), `data-grab-state="requested"`)
	require.NotContains(t, row("g-asked"), `name="guid"`, "nothing to press while it is asked")

	require.Contains(t, tag("g-done"), `aria-label="Download requested"`)
	require.Contains(t, tag("g-done"), "text-status-ok")
	require.NotContains(t, row("g-done"), `name="guid"`)

	require.Regexp(t, `^<button[^>]*aria-label="Try again"`, tag("g-failed"))
	require.Contains(t, tag("g-failed"), "text-status-fail")
	require.Contains(t, row("g-failed"), `name="guid"`, "a failed grab can be asked again")
	require.Regexp(t, `data-grab-error[^>]*>`, row("g-failed"))
	require.Contains(t, row("g-failed"), "Download failed: no download client took it")
	require.Equal(t, 1, strings.Count(row("g-failed"), ">Download failed: no download client took it<"), "the reason is printed once: the line opens in place")
	require.Regexp(t, `data-slot="trace-collapsible-content-inner"[^>]*>\s*</div>`, row("g-failed"), "nothing beneath the line")

	// A rejection's line is its reasons, once: the press stops cutting the
	// line, and the trace's panel under it is empty (the owner, 2026-12-30:
	// "can we have the dropdown simply reveal the remaining text instead of
	// re-printing the first line?").
	refused := row("g-refused")
	require.Equal(t, 1, strings.Count(refused, ">Quality: not wanted<"), "once on the row (the alert before a download holds it too)")
	require.Regexp(t, `data-slot="trace-title"[^>]*>\s*<span class="sr-only">Rejected: </span>\s*<span data-reason>Quality: not wanted</span>`, refused)
	require.Regexp(t, `data-slot="trace-collapsible-content-inner"[^>]*>\s*</div>`, refused, "nothing beneath the line")

	require.Regexp(t, `^<button[^>]*aria-label="Download"`, tag("g-refused"))
	require.Contains(t, tag("g-refused"), "text-label-2", "a refused release's download does not ask for the eye")
	require.Contains(t, row("g-refused"), `data-confirm-action="Download Anyway"`)
}
