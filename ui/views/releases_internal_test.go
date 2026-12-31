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

// A row's lines lead with what a release is chosen by (the owner,
// 2026-12-30: "the source, the download type, the size, the release group
// (if relevant - but parsed into another pill/label), the format, and the
// score"): those six are the primary facts, each a badge, the format or
// quality the filled one; the rest follow as text. A fact a release lacks
// is left out, so no badge is empty and no separator stands alone.
func TestARowsLinesLeadWithWhatAReleaseIsChosenBy(t *testing.T) {
	keys := func(facts []releaseFact) (all, primary []string) {
		for _, f := range facts {
			require.NotEmpty(t, f.Text, f.Key)
			all = append(all, f.Key)
			if f.Primary {
				primary = append(primary, f.Key)
			}
		}
		return all, primary
	}
	video := SearchPanel{Kind: mediakind.Episode}
	full := ReleaseRow{
		Quality: "WEBDL-1080p", Size: 1 << 30, Score: 25, Indexer: "nzbgeek", Protocol: "torrent", Group: "NTb",
		Languages: []string{"en", "fr"}, Age: "2 days", Peers: "12/3", Parts: 2,
	}
	all, primary := keys(releaseWhat(video, full))
	require.Equal(t, []string{"quality", "size", "score"}, all)
	require.Equal(t, all, primary)
	what := releaseWhat(video, full)
	require.Equal(t, "1.00 GiB", what[1].Text)
	// The score is its number behind a glyph, the word for a screen reader
	// alone (the owner, 2026-12-30: "Score should contain just the score
	// number and a relevant icon").
	require.Equal(t, releaseFact{Key: "score", Text: "25", Primary: true, Icon: "gauge", Label: "Score", Sign: "positive"}, what[2])

	none := releaseName{}
	where := releaseWhere(video, full, none)
	all, primary = keys(where)
	require.Equal(t, []string{"indexer", "protocol", "group", "languages", "parts", "age", "peers"}, all)
	require.Equal(t, []string{"indexer", "protocol", "group"}, primary)
	// A badge's fill and ink are its kind's (data-fact), the stylesheet's;
	// the vendored variant only says which is drawn as an outline.
	for _, f := range append(what, where[:3]...) {
		want := badge.VariantSecondary
		if f.Key == "group" {
			want = badge.VariantOutline
		}
		require.Equal(t, want, f.variant(), f.Key)
		require.Equal(t, f.Key, f.attrs()["data-fact"])
	}
	require.Equal(t, "Torrent", where[1].Text)
	require.Equal(t, "en, fr", where[3].Text)
	require.Equal(t, "2 parts", where[4].Text)
	require.Equal(t, "12/3 peers", where[6].Text)

	bare := ReleaseRow{Quality: "EPUB", Indexer: "libgen", Protocol: "direct"}
	book := SearchPanel{Kind: mediakind.Book}
	all, _ = keys(releaseWhat(book, bare))
	require.Equal(t, []string{"format", "score"}, all, "a release of unknown size prints none")
	all, _ = keys(releaseWhere(book, bare, none))
	require.Equal(t, []string{"indexer", "protocol"}, all, "no group, no languages for a book, no age, no peers")

	audiobook := SearchPanel{Kind: mediakind.Audiobook, RuntimeMinutes: 215}
	all, _ = keys(releaseWhere(audiobook, ReleaseRow{Indexer: "nzbgeek", Protocol: "usenet", Size: 300 << 20}, none))
	require.Equal(t, []string{"indexer", "protocol", "bitrate"}, all)
	all, _ = keys(releaseWhere(SearchPanel{Kind: mediakind.Audiobook}, ReleaseRow{Indexer: "nzbgeek", Protocol: "usenet", Size: 300 << 20}, none))
	require.Equal(t, []string{"indexer", "protocol"}, all, "no runtime, no guess at a bitrate")

	// The table's line under the name: the group and the parts stay at
	// every width, the age and the peers leave where they are columns, so
	// the last of the former is marked to take no separator there.
	under := releaseUnder(full, none)
	all, _ = keys(under)
	require.Equal(t, []string{"group", "parts", "age", "peers"}, all)
	require.False(t, under[0].FixedLast)
	require.True(t, under[1].FixedLast)
	require.True(t, underFixed(full, none))
	under = releaseUnder(ReleaseRow{Group: "NTb", Age: "2 days"}, none)
	require.True(t, under[0].FixedLast)
	under = releaseUnder(ReleaseRow{Age: "2 days"}, none)
	require.Len(t, under, 1)
	require.False(t, under[0].FixedLast)
	require.False(t, underFixed(ReleaseRow{Age: "2 days"}, none))

	// What a name's reading took out of it and no badge says follows the
	// badges as text, on the list's line and the table's.
	noted := releaseName{Notes: []string{"Read by Rob Inglis", "RETAIL"}}
	all, primary = keys(releaseWhere(book, bare, noted))
	require.Equal(t, []string{"indexer", "protocol", "note", "note"}, all)
	require.Equal(t, []string{"indexer", "protocol"}, primary)
	under = releaseUnder(ReleaseRow{Age: "2 days"}, noted)
	all, _ = keys(under)
	require.Equal(t, []string{"note", "note", "age"}, all)
	require.True(t, under[1].FixedLast)
	require.True(t, underFixed(ReleaseRow{}, noted))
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
	require.Equal(t, "Quality: PDF is not wanted; Size: too small (temporary)",
		rejectionSummary([]string{"quality: PDF is not wanted", "size: too small (temporary)"}))
	require.Empty(t, rejectionSummary(nil))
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
	require.Contains(t, row("g-failed"), `<span data-reason>No download client took it</span>`)

	require.Regexp(t, `^<button[^>]*aria-label="Download"`, tag("g-refused"))
	require.Contains(t, tag("g-refused"), "text-label-2", "a refused release's download does not ask for the eye")
	require.Contains(t, row("g-refused"), `data-confirm-action="Download Anyway"`)
}
