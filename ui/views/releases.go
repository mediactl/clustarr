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
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/a-h/templ"

	"github.com/mediactl/clustarr/ui/components/badge"
)

// What an interactive search's releases are drawn from (style guide §7.2,
// "The releases of an interactive search"; the owner and the designer,
// 2026-12-30). One markup serves both forms -- a list under 64rem of the
// panel's own width, a table from there -- so a row's text cell carries the
// facts the list prints (its Footnote lines) and the table's cells carry
// them again as columns; the stylesheet draws one or the other.

// releaseColumn is one column of the releases' table: Key is its head's
// data-col and its cells' data-cell, Head its heading, and Right whether
// its figures are right-aligned.
type releaseColumn struct {
	Key   string
	Head  string
	Right bool
}

// releaseColumns are the table's columns for a panel's kind
// (SearchPanel.Columns), in order; the download cell follows them. Every
// kind has Title, Size, Age, Source, Peers and Score; between Title and
// Size stand the kind's own: Quality and Languages for video, Quality for
// music, Format and the estimated Bitrate for an audiobook, Format for a
// book or an issue.
func releaseColumns(kind string) []releaseColumn {
	cols := []releaseColumn{{Key: "title", Head: "Title"}}
	switch kind {
	case "music":
		cols = append(cols, releaseColumn{Key: "quality", Head: "Quality"})
	case "audiobook":
		cols = append(cols, releaseColumn{Key: "format", Head: "Format"}, releaseColumn{Key: "bitrate", Head: "Bitrate"})
	case "format":
		cols = append(cols, releaseColumn{Key: "format", Head: "Format"})
	default:
		cols = append(cols, releaseColumn{Key: "quality", Head: "Quality"}, releaseColumn{Key: "languages", Head: "Languages"})
	}
	return append(cols,
		releaseColumn{Key: "size", Head: "Size", Right: true},
		releaseColumn{Key: "age", Head: "Age"},
		releaseColumn{Key: "source", Head: "Source"},
		releaseColumn{Key: "peers", Head: "Peers", Right: true},
		releaseColumn{Key: "score", Head: "Score", Right: true},
	)
}

// releaseFact is one fact of a release's row: Key names it (data-fact),
// Text is what is printed. A badge's fact is one a person chooses a
// release by (the owner, 2026-12-30: the source, the download type, the
// size, the release group, the format and the score); the rest are the
// text line's. Short is a score's short form, which the narrow list draws
// in Text's place ("1.25M" for "1,250,300"). Title is the fact as its
// source wrote it, a tooltip: the stylesheet draws every badge but the
// size and the score in lower case, and a name or a token is its owner's
// ("NTb", "MyAnonamouse", "WEBDL-1080p"); a short score's is the number in
// full. Icon is the glyph a badge leads with and Label the word it stands
// for, which a screen reader hears in its place (the score's: the owner,
// 2026-12-30, "Score should contain just the score number and a relevant
// icon"). Sign is a score's: "positive", "zero" or "negative".
type releaseFact struct {
	Key   string
	Text  string
	Short string
	Title string
	Parts int
	Icon  string
	Label string
	Sign  string
}

// attrs are the fact's attributes.
func (f releaseFact) attrs() templ.Attributes {
	a := templ.Attributes{"data-fact": f.Key}
	if f.Title != "" {
		a["title"] = f.Title
	}
	if f.Parts > 0 {
		a["data-parts"] = fmt.Sprint(f.Parts)
	}
	if f.Sign != "" {
		a["data-sign"] = f.Sign
	}
	return a
}

// variant is a fact's badge as the vendored component draws it: the
// release group outlined, every other filled. The fill and the ink are the
// stylesheet's, by the kind of fact (data-fact): the owner, 2026-12-30,
// "The badges should be colored/styled based on the information they hold.
// So EPUB and AZW3 would be styled the same as the format".
func (f releaseFact) variant() badge.Variant {
	if f.Key == "group" {
		return badge.VariantOutline
	}
	return badge.VariantSecondary
}

// factList collects a row's facts, leaving out the ones a release lacks,
// so no separator stands alone and an empty line is not drawn.
type factList []releaseFact

func (l *factList) add(key, text string) {
	if text != "" {
		*l = append(*l, releaseFact{Key: key, Text: text})
	}
}

// named adds a fact the stylesheet draws in lower case, with the text as
// its source wrote it for a tooltip when the two differ.
func (l *factList) named(key, text string) {
	if text == "" {
		return
	}
	f := releaseFact{Key: key, Text: text}
	if strings.ToLower(text) != text {
		f.Title = text
	}
	*l = append(*l, f)
}

// releaseBadgeLines are the facts a release is chosen by, each a badge, on
// the list row's two lines (style guide §7.2; the owner, 2026-12-30:
// "(badge)(badge)(badge) ... so we don't have multi rows of badges with
// the time in the same row"; the designer's ruling, made on the built
// row): what the release is -- its format or quality, its size, its score
// -- then how it comes -- its protocol (the download's type), its indexer
// and the release group the parser read from its name. The protocol leads
// its line because its three words are nearly one width, so the indexer
// starts at nearly one place from row to row with no column to hold it;
// the names, whose lengths vary, end the line. A badge follows the one
// before it: a fact a release lacks leaves no hole. A release with no
// protocol, indexer or group has one line.
func releaseBadgeLines(p SearchPanel, r ReleaseRow) [][]releaseFact {
	var what, from factList
	what.named(qualityKey(p), r.Quality)
	if r.Size > 0 {
		what.add("size", formatBytes(r.Size))
	}
	what = append(what, scoreFact(r))
	from.add("protocol", protocolLabel(r.Protocol))
	from.named("indexer", r.Indexer)
	from.named("group", r.Group)
	if len(from) == 0 {
		return [][]releaseFact{what}
	}
	return [][]releaseFact{what, from}
}

// qualityKey names a release's quality by the panel's kind: a book's, an
// issue's and an audiobook's is its format.
func qualityKey(p SearchPanel) string {
	switch p.Columns() {
	case "audiobook", "format":
		return "format"
	}
	return "quality"
}

// qualityFact and groupFact are the two badges of the table's format or
// quality cell: the release group stands under what the release is, as
// the protocol stands under the indexer in the source's.
func qualityFact(p SearchPanel, r ReleaseRow) []releaseFact {
	var out factList
	out.named(qualityKey(p), r.Quality)
	out.named("group", r.Group)
	return out
}

// scoreFact is a release's score as a badge: its number behind a gauge.
func scoreFact(r ReleaseRow) releaseFact {
	f := releaseFact{Key: "score", Text: scoreNumber(r), Icon: "gauge", Label: "Score", Sign: scoreSign(r)}
	if short := scoreShort(r); short != f.Text {
		f.Short, f.Title = short, f.Text
	}
	return f
}

// scoreNumber is a release's score as a row prints it: releaseScore
// without a plus, and with a true minus ("−5") for a hyphen.
func scoreNumber(r ReleaseRow) string {
	s := strings.TrimPrefix(releaseScore(r), "+")
	if rest, neg := strings.CutPrefix(s, "-"); neg {
		return "−" + rest
	}
	return s
}

// scoreValue is the number releaseScore prints.
func scoreValue(r ReleaseRow) int64 {
	if r.RankScore != 0 {
		return r.RankScore
	}
	return int64(r.Score)
}

// scoreShort is a release's score in the narrow list's grid, where a
// rank's seven figures would take the row ("1,250,300" is 95 wide of
// 290): from ten thousand it is three significant figures and a unit
// ("1.25M", "−10K"), under that the number itself. The list is in the
// rank's order already, and the number in full is the badge's tooltip.
func scoreShort(r ReleaseRow) string {
	n := scoreValue(r)
	abs := n
	if abs < 0 {
		abs = -abs
	}
	if abs < 10_000 {
		return scoreNumber(r)
	}
	sign := ""
	if n < 0 {
		sign = "−"
	}
	units := []struct {
		of     int64
		suffix string
	}{{1_000, "K"}, {1_000_000, "M"}, {1_000_000_000, "B"}, {1_000_000_000_000, "T"}}
	for i, u := range units {
		// Thousandths of the unit, to the nearest of three significant figures.
		milli := abs / (u.of / 1_000)
		var step int64 = 1_000
		switch {
		case milli < 10_000:
			step = 10
		case milli < 100_000:
			step = 100
		}
		milli = (milli + step/2) / step * step
		if milli >= 1_000_000 && i < len(units)-1 {
			continue
		}
		text := strconv.FormatInt(milli/1_000, 10)
		if frac := milli % 1_000; frac != 0 {
			text += "." + strings.TrimRight(fmt.Sprintf("%03d", frac), "0")
		}
		return sign + text + u.suffix
	}
	return scoreNumber(r)
}

// scoreSign is which side of nothing a release's score stands on, by the
// number releaseScore prints: a score of nothing or less is drawn in the
// secondary label. It is no state, so it takes no status colour.
func scoreSign(r ReleaseRow) string {
	switch n := scoreValue(r); {
	case n > 0:
		return "positive"
	case n < 0:
		return "negative"
	}
	return "zero"
}

// releaseText is the one line of text under a row's badges, which holds
// no badge (the owner, 2026-12-30: "2 years - ext data"): the release's
// age first, a torrent's peers, a video release's languages or an
// audiobook's estimated bitrate, what the name's reading took out of it
// and no badge says (releaseName.Notes), and the posted parts it is
// fetched in. The table draws the same line under the name, less what its
// columns say (the stylesheet's).
func releaseText(p SearchPanel, r ReleaseRow, n releaseName) []releaseFact {
	var out factList
	out.add("age", r.Age)
	out.add("peers", peersLabel(r.Peers))
	switch p.Columns() {
	case "video":
		out.add("languages", strings.Join(r.Languages, ", "))
	case "audiobook":
		out.add("bitrate", estimatedBitrate(r.Size, p.RuntimeMinutes))
	}
	for _, note := range n.Notes {
		out.add("note", note)
	}
	if r.Parts > 0 {
		out = append(out, releaseFact{Key: "parts", Text: countOf(r.Parts, "part", "parts"), Parts: r.Parts})
	}
	return out
}

// releaseTextAttrs are the text line's attributes. data-has-kept says it
// holds a fact no column of the table says (a note, or the posted parts),
// and data-has-when its age or peers, which are columns only from 76rem:
// the table draws no line whose every fact a column says.
func releaseTextAttrs(r ReleaseRow, n releaseName) templ.Attributes {
	a := templ.Attributes{"data-release-text": true}
	if len(n.Notes) > 0 || r.Parts > 0 {
		a["data-has-kept"] = true
	}
	if r.Age != "" || r.Peers != "" {
		a["data-has-when"] = true
	}
	return a
}

// peersLabel is a torrent's peers in the row's words: "12/3 peers".
func peersLabel(peers string) string {
	if peers == "" {
		return ""
	}
	return peers + " peers"
}

// releaseTitleAttrs are the name's attributes: its tooltip is the name as
// the indexer gave it whenever the row prints less.
func releaseTitleAttrs(r ReleaseRow, n releaseName) templ.Attributes {
	a := templ.Attributes{"data-release-title": true}
	if n.Name != strings.TrimSpace(r.Title) {
		a["title"] = r.Title
	}
	return a
}

// protocolLabel is a release's protocol in words: "Usenet", "Torrent".
func protocolLabel(protocol string) string {
	if protocol == "" {
		return ""
	}
	r, n := utf8.DecodeRuneInString(protocol)
	return string(unicode.ToUpper(r)) + protocol[n:]
}

// estimatedBitrate is an audiobook release's bitrate, estimated from its
// size over the audiobook's runtime and written so ("≈ 64 kbps"); "" for a
// runtime the cache does not hold.
func estimatedBitrate(sizeBytes int64, runtimeMinutes int32) string {
	if b := audiobookBitrate(sizeBytes, runtimeMinutes); b != "" {
		return "≈ " + b
	}
	return ""
}

// titleBreaks cuts a release's name where a line may break: after each
// "." and "_" that a digit does not follow, so "5.1", "H.264" and
// "S01.1080p" stay whole. A release name has no spaces, so without these
// the browser breaks it mid-word wherever the line ends; titleHTML joins
// the pieces with <wbr>.
func titleBreaks(title string) []string {
	rs := []rune(title)
	var parts []string
	start := 0
	for i, r := range rs {
		if (r != '.' && r != '_') || i+1 >= len(rs) || unicode.IsDigit(rs[i+1]) {
			continue
		}
		parts = append(parts, string(rs[start:i+1]))
		start = i + 1
	}
	return append(parts, string(rs[start:]))
}

// titleHTML is a release's name as markup: titleBreaks' pieces, each
// escaped, joined with <wbr>. One string and not a loop in the template,
// which writes a space between two texts it writes in turn: the name
// would read "The. Show. S01".
func titleHTML(title string) string {
	parts := titleBreaks(title)
	for i, part := range parts {
		parts[i] = templ.EscapeString(part)
	}
	return strings.Join(parts, "<wbr>")
}

// nameLead is a release's name as markup, up to the year it gives:
// titleHTML, and the one space the year follows it by. The space is
// written here for titleHTML's reason: the template would write none
// after a raw string.
func nameLead(n releaseName) string {
	if n.Year == "" {
		return titleHTML(n.Name)
	}
	return titleHTML(n.Name) + " "
}

// reasonsHTML is a release's rejections as its line's own text: every
// reason a span (data-reason), "; " between two (data-reason-sep). Closed,
// the line is that text on one line, cut at the row's width; open, the
// stylesheet stops cutting it and sets a reason a line, so the press
// shows the rest of the text and prints nothing twice (the owner,
// 2026-12-30: "the warning text appears to be duplicated - can we have
// the dropdown simply reveal the remaining text instead of re-printing
// the first line?"). It is written here so no space stands before a "; ".
func reasonsHTML(reasons []string) string {
	var b strings.Builder
	for i, reason := range reasons {
		if i > 0 {
			b.WriteString(`<span data-reason-sep>; </span>`)
		}
		b.WriteString(`<span data-reason>`)
		b.WriteString(templ.EscapeString(sentence(reason)))
		b.WriteString(`</span>`)
	}
	return b.String()
}

// sentence is a reason with its first letter a capital.
func sentence(reason string) string {
	r, n := utf8.DecodeRuneInString(reason)
	if r == utf8.RuneError {
		return reason
	}
	return string(unicode.ToUpper(r)) + reason[n:]
}

// rejectionKind is "permanent" for a release whose grab needs the override
// and "temporary" for one every reason of which may pass later.
func rejectionKind(r ReleaseRow) string {
	if r.Override {
		return "permanent"
	}
	return "temporary"
}

// grabID is the id of a row's download control, whatever its state: the
// panel is swapped whole on a grab and on every poll, and htmx returns the
// focus to the element under the id it had.
func grabID(guid string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(guid))
	return fmt.Sprintf("grab-%x", h.Sum64())
}

// releaseRowAttrs are a row's data attributes: the release, its verdict,
// its grab's state and whether it is for another title; a video row says
// too whether it covers the season (nothing but a series search has
// packs).
func releaseRowAttrs(p SearchPanel, r ReleaseRow) templ.Attributes {
	a := templ.Attributes{
		"role":             "row",
		"data-release":     r.GUID,
		"data-approved":    strconv.FormatBool(r.Approved),
		"data-grab":        r.Grab,
		"data-other-title": strconv.FormatBool(r.OtherTitle),
	}
	if p.Columns() == "video" {
		a["data-covers-season"] = strconv.FormatBool(r.CoversSeason)
	}
	return a
}

// releaseTableAttrs are the releases' table's attributes: attr marks it
// (data-release-table, or data-other-titles-table in the band),
// data-releases names its kind for the stylesheet, and a table other than
// the video one carries data-release-columns too.
func releaseTableAttrs(p SearchPanel, attr string) templ.Attributes {
	a := templ.Attributes{attr: "", "role": "table", "data-releases": p.Columns()}
	if kind := p.Columns(); kind != "video" {
		a["data-release-columns"] = kind
	}
	return a
}

// releaseCellAttrs are a plain cell's attributes under column c; title,
// when it has one, is its tooltip.
func releaseCellAttrs(c releaseColumn, title string) templ.Attributes {
	a := templ.Attributes{"role": "cell", "data-cell": c.Key}
	if title != "" {
		a["title"] = title
	}
	return a
}

// scoreCellAttrs are the table's score cell: its tooltip the score's parts
// (scoreTitle), its sign the badge's (scoreSign), which the stylesheet
// draws the same way in both.
func scoreCellAttrs(c releaseColumn, r ReleaseRow) templ.Attributes {
	a := releaseCellAttrs(c, scoreTitle(r))
	a["data-sign"] = scoreSign(r)
	return a
}

// rejectionConfirm is what the alert asks before a permanently rejected
// release is downloaded: the release's name as the indexer gave it, then
// one reason a line.
func rejectionConfirm(r ReleaseRow) string {
	return r.Title + "\n\n" + strings.Join(r.Rejections, "\n")
}

// lineTrigger are the attributes of a row line's trigger: it names its
// panel open or closed, as every disclosure here does (disclosureTrigger;
// the vendored trigger names it only while open, but the line's panel is
// kept in the document, hidden, under the line's id), and boost.js names it
// again after a close ([data-disclosure]).
func lineTrigger(id string) templ.Attributes {
	return templ.Attributes{"aria-controls": id, "data-disclosure": true}
}

// lineID is the id of a row's line that opens (kind "rej" for its
// rejections, "err" for its failed grab): stable across the panel's
// swaps, so shell.js can open again the ones a person opened.
func lineID(kind, guid string) string {
	return kind + "-" + strings.TrimPrefix(grabID(guid), "grab-")
}
