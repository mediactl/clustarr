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

// releaseFact is one fact of a row's Footnote lines: Key names it
// (data-fact), Text is what is printed. Primary marks one of the facts a
// person chooses a release by (the owner, 2026-12-30: the source, the
// download type, the size, the release group, the format and the score),
// drawn in the primary label where a line mixes it with secondary ones.
// FixedLast marks the last fact of a line that every table width draws:
// the ones after it leave from 76rem, so it takes no separator there.
// Icon is the glyph a badge leads with and Label the word it stands for,
// which a screen reader hears in its place (the score's: the owner,
// 2026-12-30, "Score should contain just the score number and a relevant
// icon"). Sign is a score's: "positive", "zero" or "negative".
type releaseFact struct {
	Key       string
	Text      string
	Primary   bool
	FixedLast bool
	Parts     int
	Icon      string
	Label     string
	Sign      string
}

// attrs are the fact's attributes.
func (f releaseFact) attrs() templ.Attributes {
	a := templ.Attributes{"data-fact": f.Key}
	if f.Primary {
		a["data-primary"] = true
	}
	if f.FixedLast {
		a["data-fixed-last"] = true
	}
	if f.Parts > 0 {
		a["data-parts"] = fmt.Sprint(f.Parts)
	}
	if f.Sign != "" {
		a["data-sign"] = f.Sign
	}
	return a
}

// variant is a primary fact's badge as the vendored component draws it:
// the release group outlined, every other filled. The fill and the ink
// are the stylesheet's, by the kind of fact (data-fact): the owner,
// 2026-12-30, "The badges should be colored/styled based on the
// information they hold. So EPUB and AZW3 would be styled the same as the
// format".
func (f releaseFact) variant() badge.Variant {
	if f.Key == "group" {
		return badge.VariantOutline
	}
	return badge.VariantSecondary
}

// factList collects a line's facts, leaving out the ones a release lacks,
// so no separator stands alone and an empty line is not drawn.
type factList []releaseFact

func (l *factList) add(key, text string, primary bool) {
	if text != "" {
		*l = append(*l, releaseFact{Key: key, Text: text, Primary: primary})
	}
}

// releaseWhat is the list row's first line of facts: what the release is
// and how it ranks -- its format or quality, its size, its score.
func releaseWhat(p SearchPanel, r ReleaseRow) []releaseFact {
	var out factList
	switch p.Columns() {
	case "audiobook", "format":
		out.add("format", r.Quality, true)
	default:
		out.add("quality", r.Quality, true)
	}
	if r.Size > 0 {
		out.add("size", formatBytes(r.Size), true)
	}
	return append(out, releaseFact{
		Key: "score", Text: scoreNumber(r), Primary: true, Icon: "gauge", Label: "Score", Sign: scoreSign(r),
	})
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

// scoreSign is which side of nothing a release's score stands on, by the
// number releaseScore prints: a score of nothing or less is drawn in the
// secondary label. It is no state, so it takes no status colour.
func scoreSign(r ReleaseRow) string {
	n := r.RankScore
	if n == 0 {
		n = int64(r.Score)
	}
	switch {
	case n > 0:
		return "positive"
	case n < 0:
		return "negative"
	}
	return "zero"
}

// releaseWhere is the list row's second line of facts: where the release
// comes from -- its indexer, its protocol (the download's type) and the
// release group the parser read from its name -- and then, in the
// secondary label and for as long as the line has room, the rest: a video
// release's languages, an audiobook's estimated bitrate, the posted parts
// it is fetched in, its age and a torrent's peers, after what the name's
// reading took out of it and no badge says (releaseName.Notes).
func releaseWhere(p SearchPanel, r ReleaseRow, n releaseName) []releaseFact {
	var out factList
	out.add("indexer", r.Indexer, true)
	out.add("protocol", protocolLabel(r.Protocol), true)
	out.add("group", r.Group, true)
	for _, note := range n.Notes {
		out.add("note", note, false)
	}
	switch p.Columns() {
	case "video":
		out.add("languages", strings.Join(r.Languages, ", "), false)
	case "audiobook":
		out.add("bitrate", estimatedBitrate(r.Size, p.RuntimeMinutes), false)
	}
	if r.Parts > 0 {
		out = append(out, releaseFact{Key: "parts", Text: countOf(r.Parts, "part", "parts"), Parts: r.Parts})
	}
	out.add("age", r.Age, false)
	out.add("peers", peersLabel(r.Peers), false)
	return out
}

// releaseUnder is the one line the table draws under a release's name,
// for what has no column: its release group, what the name's reading took
// out of it (releaseName.Notes) and its posted parts, and, under 76rem,
// where Age and Peers are not columns, those two.
func releaseUnder(r ReleaseRow, n releaseName) []releaseFact {
	var out factList
	out.add("group", r.Group, true)
	for _, note := range n.Notes {
		out.add("note", note, false)
	}
	if r.Parts > 0 {
		out = append(out, releaseFact{Key: "parts", Text: countOf(r.Parts, "part", "parts"), Parts: r.Parts})
	}
	if len(out) > 0 {
		out[len(out)-1].FixedLast = true
	}
	out.add("age", r.Age, false)
	out.add("peers", peersLabel(r.Peers), false)
	return out
}

// underFixed is whether releaseUnder has a fact every table width draws
// (a group, a note or parts): a line without one is not drawn from 76rem.
func underFixed(r ReleaseRow, n releaseName) bool {
	return r.Group != "" || len(n.Notes) > 0 || r.Parts > 0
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

// rejectionSummary is a release's rejections on one line, which the row
// cuts at its width: every reason, "; " between two.
func rejectionSummary(reasons []string) string {
	out := make([]string, len(reasons))
	for i, reason := range reasons {
		out[i] = sentence(reason)
	}
	return strings.Join(out, "; ")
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
