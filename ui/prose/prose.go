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

// Package prose reads a provider's description for the page.
//
// Open Library's biographies and descriptions are Markdown, often inside
// HTML wrappers of the provider's own ("<div lang="en">…</div>", "<hr/>");
// a page that prints one as text shows the marks (the owner, 2026-12-30:
// "Dostoyevsky's author page has html and markdown"). Render makes one the
// HTML of a typeset container: the Markdown read, and nothing written but
// what this package's own list of elements allows.
package prose

import (
	"bytes"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	// maxSource caps what is read of one description. A stored overview is
	// a few kilobytes (the longest on the owner's library is 7.4 KB) and no
	// schema caps one; the text is a provider's, and Open Library's is
	// anyone's to edit. goldmark reads ordinary prose in time linear in its
	// length, but some inputs cost it the square (a line of mismatched
	// emphasis marks, of unclosed links, of nested brackets or list
	// markers: 2 to 4 s at 64 KiB, measured 2026-12-30), so the cap is what
	// bounds a page's render: about 0.15 s at this size for the worst of
	// them. What is past it is cut and marked.
	maxSource = 16 << 10
	// maxDepth caps the nesting written: below it an element's text is
	// kept and its markup is not.
	maxDepth = 32
)

// markdown reads CommonMark, a bare URL a link (Linkify) and a line break
// a line break (WithHardWraps: a description typed with single newlines
// reads as it was typed, as the page's pre-line did). The provider's raw
// HTML is let through (WithUnsafe) only as far as sanitize, which is the
// one writer of what Render returns.
var markdown = goldmark.New(
	goldmark.WithExtensions(extension.Linkify),
	goldmark.WithRendererOptions(gmhtml.WithUnsafe(), gmhtml.WithHardWraps()),
)

// wrapper finds the tags a provider wraps its Markdown in: a div's open
// and close, and a rule. CommonMark reads a line that opens with one as a
// block of raw HTML to the next blank line, so the Markdown beside it on
// the line would be left unread ("<div lang="en">Russian novelist
// **Fyodor…" kept its asterisks). A blank line each side makes the tag a
// block of its own.
var wrapper = regexp.MustCompile(`(?i)</?div\b[^>]*>|<hr\b[^>]*>`)

// langTag is a language tag worth writing: "en", "pt-BR", "zh-Hant-TW".
var langTag = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)

// dropped are the elements that go with everything inside them: what
// runs, what loads from somewhere else, and what is not prose.
var dropped = map[string]bool{
	"script": true, "style": true, "template": true, "noscript": true,
	"iframe": true, "frame": true, "frameset": true, "object": true, "embed": true, "applet": true,
	"svg": true, "math": true, "canvas": true,
	"img": true, "picture": true, "source": true, "video": true, "audio": true, "track": true, "figure": true, "map": true, "area": true,
	"form": true, "input": true, "button": true, "select": true, "option": true, "textarea": true, "label": true, "fieldset": true,
	"head": true, "title": true, "link": true, "meta": true, "base": true,
}

// blocks are the block elements written, each under the name it is written
// by. A description's headings start below the page's own (the item's h1,
// a section's h2).
var blocks = map[string]string{
	"p": "p", "blockquote": "blockquote", "pre": "pre", "hr": "hr",
	"ul": "ul", "ol": "ol", "li": "li", "dl": "dl", "dt": "dt", "dd": "dd",
	"h1": "h3", "h2": "h3", "h3": "h3", "h4": "h4", "h5": "h5", "h6": "h6",
	"table": "table", "thead": "thead", "tbody": "tbody", "tfoot": "tfoot", "tr": "tr", "th": "th", "td": "td",
}

// inlines are the inline elements written, each under the name it is
// written by.
var inlines = map[string]string{
	"a": "a", "strong": "strong", "b": "strong", "em": "em", "i": "em",
	"code": "code", "br": "br", "sub": "sub", "sup": "sup",
	"s": "s", "del": "s", "strike": "s", "q": "q", "cite": "cite",
}

// containers are the elements opened that stand as blocks: what is inside
// one is apart from what is beside it. Any other element not written
// (a span, a font, an abbr) is opened where it stands, in its line.
var containers = map[string]bool{
	"div": true, "section": true, "article": true, "main": true, "aside": true, "header": true, "footer": true, "nav": true,
	"center": true, "address": true, "details": true, "summary": true, "figcaption": true, "caption": true,
	"html": true, "body": true,
}

// void are the written elements with no end tag.
var void = map[string]bool{"br": true, "hr": true}

// Render is a provider's description as HTML for a typeset container
// ("typeset typeset-docs"): its Markdown read, its paragraphs, emphasis,
// links, lists, quotes, rules, headings and tables kept, every other
// element dropped (what runs or loads, with what is inside it) or opened
// (a wrapper, its contents kept), and every attribute but a link's http or
// https address, a list's start and a language. A wrapper's language is
// written on the blocks inside it. Plain text comes back as paragraphs;
// nothing worth drawing comes back empty.
//
// The result is safe to write unescaped: every tag and attribute name in
// it is one of this package's constants, and every value and all text is
// escaped here.
func Render(src string) string {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src, cut := capped(src)
	if strings.TrimSpace(src) == "" {
		return ""
	}
	src = wrapper.ReplaceAllString(src, "\n\n$0\n\n")
	var read bytes.Buffer
	if err := markdown.Convert([]byte(src), &read); err != nil {
		// A description goldmark cannot read is drawn as the text it is.
		read.Reset()
		read.WriteString(html.EscapeString(src))
	}
	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(&read, root)
	if err != nil {
		// Markup the parser gives up on (nesting past its limit) is drawn
		// as the text it is, which is how it looked before this package.
		return "<p>" + html.EscapeString(src) + "</p>"
	}
	var w writer
	for _, n := range nodes {
		w.flow(n, "", 0)
	}
	w.closeParagraph()
	if cut && w.b.Len() > 0 {
		w.b.WriteString("<p>…</p>")
	}
	return w.b.String()
}

// capped is src within maxSource, and whether it was cut: at its last
// blank line when one stands in the cap's last quarter, so no paragraph is
// left half read, else at a rune's edge.
func capped(src string) (string, bool) {
	if len(src) <= maxSource {
		return src, false
	}
	src = src[:maxSource]
	for len(src) > 0 {
		if r, size := utf8.DecodeLastRuneInString(src); r != utf8.RuneError || size != 1 {
			break
		}
		src = src[:len(src)-1]
	}
	if i := strings.LastIndex(src, "\n\n"); i >= maxSource*3/4 {
		src = src[:i]
	}
	return src, true
}

// writer writes the sanitized description. At the top a run of text and
// inline elements is given a paragraph of its own (a provider's "<div>one
// line<br>another</div>" has none): open is whether one is, and gap the
// space its last text ended with, written only if more of the paragraph
// follows.
type writer struct {
	b    strings.Builder
	open bool
	gap  string
}

func (w *writer) closeParagraph() {
	if w.open {
		w.b.WriteString("</p>")
		w.open = false
	}
	w.gap = ""
}

// flow writes a node met where blocks stand: the top, or a wrapper opened
// there. lang is the language of the wrappers around it.
func (w *writer) flow(n *html.Node, lang string, depth int) {
	switch n.Type {
	case html.TextNode:
		s := n.Data
		if !w.open {
			if s = strings.TrimLeft(s, space); s == "" {
				return
			}
		}
		w.paragraph(lang)
		body := strings.TrimRight(s, space)
		w.b.WriteString(html.EscapeString(body))
		w.gap = s[len(body):]
	case html.ElementNode:
		name := n.Data
		switch {
		case dropped[name]:
		case blocks[name] != "":
			w.closeParagraph()
			w.element(n, blocks[name], lang, "", depth)
		case name == "br" && !w.open:
			// A break between two blocks breaks nothing.
		case inlines[name] != "":
			w.paragraph(lang)
			w.element(n, inlines[name], lang, lang, depth)
		default:
			// An element opened: its contents stand where it stood, in its
			// language. A container's are apart from what is beside it.
			if containers[name] {
				w.closeParagraph()
			}
			inner := own(n, lang)
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				w.flow(c, inner, depth)
			}
			if containers[name] {
				w.closeParagraph()
			}
		}
	}
}

// space is what HTML counts as white space.
const space = " \t\n\r\f"

// paragraph opens the top's paragraph for loose text, if none is, and
// writes the space the paragraph's last text ended with.
func (w *writer) paragraph(lang string) {
	if w.open {
		w.b.WriteString(html.EscapeString(w.gap))
		w.gap = ""
		return
	}
	w.b.WriteString("<p")
	w.lang(lang, "")
	w.b.WriteString(">")
	w.open = true
}

// inside writes a node met inside a written element: text, the elements
// written, and the contents of the ones that are not.
func (w *writer) inside(n *html.Node, lang, said string, depth int) {
	switch n.Type {
	case html.TextNode:
		w.b.WriteString(html.EscapeString(n.Data))
	case html.ElementNode:
		name := n.Data
		switch {
		case dropped[name]:
		case blocks[name] != "":
			w.element(n, blocks[name], lang, said, depth)
		case inlines[name] != "":
			w.element(n, inlines[name], lang, said, depth)
		default:
			inner := own(n, lang)
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				w.inside(c, inner, said, depth)
			}
		}
	}
}

// element writes n under the name as, then what is inside it. lang is the
// language it stands in and said the one an element around it has already
// written. Below maxDepth only its text is written.
func (w *writer) element(n *html.Node, as, lang, said string, depth int) {
	if depth >= maxDepth {
		w.b.WriteString(html.EscapeString(text(n)))
		return
	}
	if as == "p" && strings.TrimSpace(text(n)) == "" {
		// A paragraph of nothing: the one a stray end tag makes, or one
		// that held only what was dropped.
		return
	}
	lang = own(n, lang)
	if as == "a" {
		href := address(n)
		if href == "" {
			// A link to nowhere we would send a person is its text.
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				w.inside(c, lang, said, depth+1)
			}
			return
		}
		w.b.WriteString(`<a href="` + html.EscapeString(href) + `" target="_blank" rel="noreferrer nofollow"`)
	} else {
		if as == "table" {
			// A wide table scrolls in its own box (the typeset's).
			w.b.WriteString(`<div class="typeset-scroll">`)
			defer w.b.WriteString("</div>")
		}
		w.b.WriteString("<" + as)
		if as == "ol" {
			if start := attr(n, "start"); start != "" && len(start) <= 9 && strings.Trim(start, "0123456789") == "" {
				w.b.WriteString(` start="` + start + `"`)
			}
		}
	}
	if void[as] {
		w.b.WriteString(">")
		return
	}
	w.lang(lang, said)
	w.b.WriteString(">")
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.inside(c, lang, lang, depth+1)
	}
	w.b.WriteString("</" + as + ">")
}

// lang writes the language of an element, unless the one around it said
// the same.
func (w *writer) lang(lang, said string) {
	if lang != "" && lang != said {
		w.b.WriteString(` lang="` + lang + `"`)
	}
}

// own is n's language: its lang attribute when that is a language tag,
// else the one it stands in.
func own(n *html.Node, lang string) string {
	if v := attr(n, "lang"); langTag.MatchString(v) {
		return v
	}
	return lang
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == key {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

// address is a link's href when it is an absolute http or https URL with
// a host, "" for anything else: a script, a data URL, a relative path
// (which would point into this site), a protocol-relative one.
func address(n *html.Node) string {
	raw := attr(n, "href")
	if raw == "" || strings.ContainsAny(raw, "\x00\t\n\r") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return u.String()
}

// text is the text inside n, the dropped elements' left out.
func text(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node, int)
	walk = func(n *html.Node, depth int) {
		if depth > 4*maxDepth {
			return
		}
		switch {
		case n.Type == html.TextNode:
			b.WriteString(n.Data)
		case n.Type == html.ElementNode && dropped[n.Data]:
		default:
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c, depth+1)
			}
		}
	}
	walk(n, 0)
	return b.String()
}
