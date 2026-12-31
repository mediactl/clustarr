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

package ui

import (
	"strings"

	"golang.org/x/net/html"

	"github.com/mediactl/clustarr/ui/prose"
)

// providerBreaks are the elements that end a paragraph of a provider's
// text: a block, a line break, a list item, a table's row.
var providerBreaks = map[string]bool{
	"p": true, "br": true, "li": true, "div": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"ul": true, "ol": true, "blockquote": true, "table": true, "tr": true,
}

// providerHidden are the elements whose text is never prose.
var providerHidden = map[string]bool{"script": true, "style": true, "template": true}

// providerText is a provider's HTML description (ComicVine's volume and
// issue descriptions: "<p>…<a data-ref-id=… href=…>…</a>…</p>") as plain
// prose (2026-12-14, R5-item-other-2: the comic page printed the markup as
// text): its text kept, every tag and attribute dropped, entities
// unescaped, whitespace collapsed, each block element (p, br, li, div, a
// heading, a list or table row) a paragraph break -- paragraphs joined by
// a blank line, which views.Paragraphs splits again -- and the whole
// trimmed. Text with no markup comes back with its whitespace collapsed.
func providerText(s string) string {
	if !strings.ContainsAny(s, "<&") {
		return strings.Join(strings.Fields(s), " ")
	}
	z := html.NewTokenizer(strings.NewReader(s))
	var (
		paras  []string
		cur    strings.Builder
		hidden int
	)
	flush := func() {
		if p := strings.Join(strings.Fields(cur.String()), " "); p != "" {
			paras = append(paras, p)
		}
		cur.Reset()
	}
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			flush()
			return strings.Join(paras, "\n\n")
		case html.TextToken:
			if hidden == 0 {
				cur.Write(z.Text()) // Text unescapes the entities
			}
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			switch {
			case providerHidden[tag] && tt == html.StartTagToken:
				hidden++
			case providerHidden[tag] && tt == html.EndTagToken:
				hidden = max(0, hidden-1)
			case providerBreaks[tag]:
				flush()
			case tag == "td" || tag == "th":
				// A table's cells are words apart; an inline element
				// ("<b>a</b>b") is a word's edge only where the source
				// spaced it.
				cur.WriteByte(' ')
			}
		}
	}
}

// proseText is a provider's Markdown description (Open Library's, a book's
// or an author's) as plain prose, for a reader that draws no markup (a
// feed's summary): the Markdown read as the page reads it (prose.Render),
// then its text, so no "**" or "[Source](http…)" is left in it.
func proseText(s string) string { return providerText(prose.Render(s)) }
