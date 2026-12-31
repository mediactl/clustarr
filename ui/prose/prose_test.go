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

package prose

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// fixture is a provider's stored text, as the library holds it: the
// overviews of an author and three books on the owner's library, written
// to test/data/prose from the store and not retyped.
func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "test", "data", "prose", name))
	require.NoError(t, err)
	return string(b)
}

// written are the elements Render may write and, for each, the attributes
// it may carry.
var written = map[string][]string{
	"p": {"lang"}, "blockquote": {"lang"}, "pre": {"lang"}, "hr": nil,
	"ul": {"lang"}, "ol": {"lang", "start"}, "li": {"lang"}, "dl": {"lang"}, "dt": {"lang"}, "dd": {"lang"},
	"h3": {"lang"}, "h4": {"lang"}, "h5": {"lang"}, "h6": {"lang"},
	"table": {"lang"}, "thead": {"lang"}, "tbody": {"lang"}, "tfoot": {"lang"}, "tr": {"lang"}, "th": {"lang"}, "td": {"lang"},
	"a": {"href", "target", "rel", "lang"}, "strong": {"lang"}, "em": {"lang"}, "code": {"lang"}, "br": nil,
	"sub": {"lang"}, "sup": {"lang"}, "s": {"lang"}, "q": {"lang"}, "cite": {"lang"},
	"div": {"class"},
}

// requireSafe parses what Render wrote and fails on anything but the
// elements and attributes it is allowed: the check every case below runs,
// whatever else it asserts.
func requireSafe(t *testing.T, out string) {
	t.Helper()
	require.True(t, utf8.ValidString(out))
	nodes, err := html.ParseFragment(strings.NewReader(out), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	require.NoError(t, err)
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.ElementNode:
			allowed, ok := written[n.Data]
			require.True(t, ok, "element <%s> in %q", n.Data, out)
			for _, a := range n.Attr {
				require.Contains(t, allowed, a.Key, "attribute %s on <%s> in %q", a.Key, n.Data, out)
				switch a.Key {
				case "href":
					require.True(t, strings.HasPrefix(a.Val, "http://") || strings.HasPrefix(a.Val, "https://"), "href %q", a.Val)
				case "class":
					require.Equal(t, "typeset-scroll", a.Val)
				case "target":
					require.Equal(t, "_blank", a.Val)
				case "rel":
					require.Equal(t, "noreferrer nofollow", a.Val)
				case "lang":
					require.Regexp(t, langTag, a.Val)
				case "start":
					require.Regexp(t, `^\d{1,9}$`, a.Val)
				}
			}
		case html.CommentNode, html.DoctypeNode:
			require.Fail(t, "a comment or doctype", "%q", out)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	for _, n := range nodes {
		walk(n)
	}
}

// The defect (the owner, 2026-12-30: "Dostoyevsky's author page has html
// and markdown"): Open Library's biography is Markdown inside wrappers of
// its own, one per language with a rule between, and the page printed
// "<div lang="en">Russian novelist **Fyodor…". Read, the wrappers are gone
// and their language is on the paragraphs inside; the bold, the emphasis,
// the links and the escaped brackets are what they mean.
func TestRenderReadsOpenLibrarysMarkdownInsideItsWrappers(t *testing.T) {
	src := fixture(t, "openlibrary-author-bio.md")
	require.True(t, strings.HasPrefix(src, `<div lang="en">Russian novelist **Fyodor`), "the fixture is the stored text")
	out := Render(src)
	requireSafe(t, out)

	require.True(t, strings.HasPrefix(out, `<p lang="en">Russian novelist <strong>Fyodor Mikhailovitch Dostoyevsky</strong> was a journalist`), out[:120])
	for _, mark := range []string{"**", "&lt;div", "<div", "</div", "](", `\[`, "lang=\"en\">Russian novelist **"} {
		require.NotContains(t, out, mark)
	}
	require.Contains(t, out, `his <em>Notes from Underground</em> (1864)`)
	require.Contains(t, out, `(<a href="http://www.kirjasto.sci.fi/fdosto.htm" target="_blank" rel="noreferrer nofollow">Source</a>)</p>`)
	require.Equal(t, 1, strings.Count(out, "<hr>"), "the rule between the two languages")
	require.Less(t, strings.Index(out, "<hr>"), strings.Index(out, `<p lang="ru">Фёдор`))
	require.Contains(t, out, "30 октября [11 ноября] 1821", "an escaped bracket is a bracket")
	require.Equal(t, 2, strings.Count(out, `<p lang="en">`))
	require.Equal(t, 4, strings.Count(out, `<p lang="ru">`))
	require.Equal(t, 6, strings.Count(out, "<p"), "every paragraph is one of a language's")
}

// Three books' descriptions, as stored: one of HTML (its paragraphs,
// emphasis and link kept, an <abbr> opened), one a list of contents typed a
// line each (every line break kept, as the page's pre-line kept them), and
// one with inline and reference links.
func TestRenderReadsOpenLibrarysBookDescriptions(t *testing.T) {
	out := Render(fixture(t, "openlibrary-book-html.md"))
	requireSafe(t, out)
	require.True(t, strings.HasPrefix(out, "<p>In 1840s St. Petersburg the ageing copyist"), out[:80])
	require.Equal(t, 2, strings.Count(out, "<p>"))
	require.Contains(t, out, `<em>Poor Folk</em> was <a href="https://standardebooks.org/ebooks/fyodor-dostoevsky" target="_blank" rel="noreferrer nofollow">`)
	require.NotContains(t, out, "abbr")

	src := fixture(t, "openlibrary-book-list.md")
	out = Render(src)
	requireSafe(t, out)
	lines := strings.Count(strings.TrimSpace(src), "\n")
	require.Greater(t, lines, 20)
	require.Equal(t, lines, strings.Count(out, "<br>"), "a line typed is a line drawn")
	require.Equal(t, 1, strings.Count(out, "<p>"))
	require.Contains(t, out, `<a href="https://openlibrary.org/works/OL20570121W" target="_blank" rel="noreferrer nofollow">Araby</a> / James Joyce --<br>`)

	out = Render(fixture(t, "openlibrary-book-links.md"))
	requireSafe(t, out)
	require.Contains(t, out, `<p>From <a href="https://en.wikipedia.org/wiki/Crime_and_Punishment" target="_blank" rel="noreferrer nofollow">wikipedia</a>:`)
	require.NotContains(t, out, "](")
	require.NotContains(t, out, "]: http", "a reference's definition is not prose")
}

// What Render makes of each construct, and of each thing it must not let
// through. Every case is also checked whole by requireSafe.
func TestRender(t *testing.T) {
	link := func(href, text string) string {
		return `<a href="` + href + `" target="_blank" rel="noreferrer nofollow">` + text + `</a>`
	}
	cases := []struct {
		name, in, want string
	}{
		{"nothing", "", ""},
		{"blank", " \n\t\n", ""},
		{"plain text is a paragraph", "One line.", "<p>One line.</p>"},
		{"a blank line parts paragraphs", "One.\n\nTwo.", "<p>One.</p><p>Two.</p>"},
		{"a line break is kept", "One\r\nTwo", "<p>One<br>\nTwo</p>"},
		{"text is escaped", `a < b & "c" > d`, "<p>a &lt; b &amp; &#34;c&#34; &gt; d</p>"},
		{"escaped markup stays text", "&lt;script&gt;alert(1)&lt;/script&gt;", "<p>&lt;script&gt;alert(1)&lt;/script&gt;</p>"},
		{"emphasis", "**bold** and *soft* and `code`", "<p><strong>bold</strong> and <em>soft</em> and <code>code</code></p>"},
		{"html emphasis is one vocabulary", "<b>bold</b> <i>soft</i> <strike>gone</strike>", "<p><strong>bold</strong> <em>soft</em> <s>gone</s></p>"},
		{"an inline link", "[Open Library](https://openlibrary.org/a?b=1&c=2)", "<p>" + link("https://openlibrary.org/a?b=1&amp;c=2", "Open Library") + "</p>"},
		{"a reference link", "Text ([Source][1])\n\n[1]: http://example.org/a", "<p>Text (" + link("http://example.org/a", "Source") + ")</p>"},
		{"a bare address", "See https://example.org/x.", "<p>See " + link("https://example.org/x", "https://example.org/x") + ".</p>"},
		{"a mail address is text", "Write to a@example.org", "<p>Write to a@example.org</p>"},
		{"headings start below the page's", "# One\n\n## Two\n\n#### Four\n\ntext", "<h3>One</h3><h3>Two</h3><h4>Four</h4><p>text</p>"},
		{"a list", "- a\n- b", "<ul>\n<li>a</li>\n<li>b</li>\n</ul>"},
		{"a numbered list keeps its start", "1984. A year", "<ol start=\"1984\">\n<li>A year</li>\n</ol>"},
		{"a quote", "> said", "<blockquote>\n<p>said</p>\n</blockquote>"},
		{"a rule", "a\n\n---\n\nb", "<p>a</p><hr><p>b</p>"},
		{"a wrapper's text gets a paragraph", "<div>one line<br>another</div>", "<p>one line<br>another</p>"},
		{"loose text around a block", "intro<p>para</p>tail", "<p>intro</p><p>para</p><p>tail</p>"},
		{"a break between blocks is none", "<p>a</p><br><br><p>b</p>", "<p>a</p><p>b</p>"},
		{"a wrapper's language is its blocks'", `<div lang="fr"><p>un</p><ul><li>deux</li></ul>trois</div>`, `<p lang="fr">un</p><ul lang="fr"><li>deux</li></ul><p lang="fr">trois</p>`},
		{"an element's own language", `<p lang="de">eins <span lang="en">two</span></p>`, `<p lang="de">eins two</p>`},
		{"a language that is not one", `<p lang="en&quot; onmouseover=&quot;alert(1)">x</p>`, "<p>x</p>"},
		{"a table scrolls in its own box", "<table><tr><th>a</th><td>b</td></tr></table>", `<div class="typeset-scroll"><table><tbody><tr><th>a</th><td>b</td></tr></tbody></table></div>`},
		{"unknown elements are opened", "<center><font color=red>x</font> <u>y</u> <abbr title=t>z</abbr></center>", "<p>x y z</p>"},

		{"a script goes with its text", "<script>alert(1)</script>Hello", "<p>Hello</p>"},
		{"a style goes with its text", "<style>p{display:none}</style>x", "<p>x</p>"},
		{"an image goes", "Hello <img src=x onerror=alert(1)> world", "<p>Hello  world</p>"},
		{"a Markdown image goes", "![alt](https://example.org/a.png) text", "<p> text</p>"},
		{"a figure goes with its caption", "<figure><img src=a><figcaption>cap</figcaption></figure>x", "<p>x</p>"},
		{"a frame goes", `<iframe src="https://example.org"></iframe>after`, "<p>after</p>"},
		{"an svg goes", "<svg onload=alert(1)><text>t</text></svg>x", "<p>x</p>"},
		{"a form goes", `<form action="/x"><input name=a><button>go</button></form>x`, "<p>x</p>"},
		{"attributes go", `<p onclick="alert(1)" style="position:fixed" class="x" id="y">hi</p>`, "<p>hi</p>"},
		{"a wrapper's handlers go", `<div onmouseover="x"><b>bold</b> text</div>`, "<p><strong>bold</strong> text</p>"},
		{"a script link is its text", `<a href="javascript:alert(1)">x</a>`, "<p>x</p>"},
		{"a script link in any case", `<a href="JaVaScRiPt:alert(1)">x</a>`, "<p>x</p>"},
		{"a script link behind a space", `<a href=" javascript:alert(1)">x</a>`, "<p>x</p>"},
		{"a script link behind a tab", "<a href=\"java&#9;script:alert(1)\">x</a>", "<p>x</p>"},
		{"a Markdown script link", "[x](javascript:alert(1))", "<p>x</p>"},
		{"a data link", `<a href="data:text/html,<script>alert(1)</script>">x</a>`, "<p>x</p>"},
		{"a link with no scheme", `<a href="//example.org/x">x</a>`, "<p>x</p>"},
		{"a link into this site", `<a href="/settings/account">x</a> [y](/plex/users)`, "<p>x y</p>"},
		{"a link's address is escaped", `<a href="https://example.org/?q=&quot;><script>alert(1)</script>">l</a>`, "<p>" + link("https://example.org/?q=&#34;&gt;&lt;script&gt;alert(1)&lt;/script&gt;", "l") + "</p>"},
		{"a link keeps nothing else", `<a href="https://example.org" onclick="x()" target="_top" rel="opener" style="x">l</a>`, "<p>" + link("https://example.org", "l") + "</p>"},
		{"a broken script tag", "<scr<script>ipt>alert(1)</scr</script>ipt>", ""},
		{"a comment goes", "a<!-- <script>alert(1)</script> -->b", "<p>ab</p>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Render(tc.in)
			requireSafe(t, got)
			if tc.name == "a broken script tag" {
				require.NotContains(t, got, "<script")
				require.NotContains(t, got, "alert(1)<")
				return
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// A description past the cap is cut, at a paragraph's end where one is
// near, and says so; what is drawn is whole runes. The cap is what bounds
// a page's render (maxSource): the inputs that cost goldmark the square of
// their length finish in a fraction of a second at this size.
func TestRenderCutsWhatIsPastTheCap(t *testing.T) {
	long := strings.Repeat("語", maxSource) // three bytes a rune: the cap falls inside one
	out := Render(long)
	requireSafe(t, out)
	require.True(t, strings.HasSuffix(out, "<p>…</p>"))
	require.LessOrEqual(t, len(out), maxSource+32)
	require.Equal(t, maxSource/3, strings.Count(out, "語"), "cut at a rune's edge, nothing more lost")

	paras := strings.Repeat(strings.Repeat("word ", 40)+"\n\n", 200)
	out = Render(paras)
	requireSafe(t, out)
	require.True(t, strings.HasSuffix(out, "</p><p>…</p>"))
	body := strings.TrimSuffix(out, "<p>…</p>")
	require.Equal(t, strings.Count(body, "<p>"), strings.Count(body, strings.Repeat("word ", 39)+"word</p>"), "no paragraph is left half read")

	require.NotContains(t, Render(strings.Repeat("a", maxSource)), "…", "a description at the cap is whole")

	for name, in := range map[string]string{
		"mismatched emphasis": strings.Repeat("*a_ ", 1<<18),
		"unclosed links":      strings.Repeat("[a](b", 1<<18),
		"nested brackets":     strings.Repeat("[", 1<<19) + "a" + strings.Repeat("]", 1<<19),
		"nested list markers": strings.Repeat("- ", 1<<19) + "x",
		"nested elements":     strings.Repeat("<b>", 1<<19) + "x",
		"nested wrappers":     strings.Repeat("<div>", 1<<19) + "x",
	} {
		start := time.Now()
		out := Render(in)
		requireSafe(t, out)
		require.Less(t, time.Since(start), 5*time.Second, name) // 0.02 to 0.3 s measured; the bound is loose for a loaded machine
		require.Less(t, len(out), 8*maxSource, name)
	}
}

// Markup nested past what is written keeps its text, and markup nested
// past what the parser reads is drawn as the text it is; neither is lost
// or let through.
func TestRenderBoundsNesting(t *testing.T) {
	deep := strings.Repeat("<blockquote>", maxDepth+8) + "kept" + strings.Repeat("</blockquote>", maxDepth+8)
	out := Render(deep)
	requireSafe(t, out)
	require.Equal(t, maxDepth, strings.Count(out, "<blockquote>"))
	require.Contains(t, out, "kept")

	out = Render(strings.Repeat("<b>", 600) + "kept")
	requireSafe(t, out)
	require.Contains(t, out, "kept")
	require.NotContains(t, out, "<b>")
}

// FuzzRender holds Render to its one promise on any input: nothing comes
// out but the elements and attributes it is allowed. Its seeds run with
// every `go test`.
func FuzzRender(f *testing.F) {
	for _, seed := range []string{
		"", "plain", "**b** *i* [l](https://e.org) `c`", "<div lang=\"en\">a **b**</div>\n\n<hr/>",
		"<script>alert(1)</script>", "<img src=x onerror=alert(1)>", "[x](javascript:alert(1))",
		"<a href=\"jav&#x0A;ascript:alert(1)\">x</a>", "<svg><script>alert(1)</script></svg>",
		"<math><mi//xlink:href=\"data:x,<script>alert(1)</script>\">", "<table><td><a href=//x>y</a>",
		"<p lang=\"x\" onmouseover=alert(1)>", "```\n<script>\n```", "<![CDATA[<script>]]>", "<?php ?>",
		"<!--><script>alert(1)</script>-->", "<noscript><p title=\"</noscript><img src=x onerror=alert(1)>\">",
		"<plaintext><script>", "<textarea></textarea><script>alert(1)</script>", "1984. x\n- a\n  - b\n> q",
		"<a href=\"https://e.org/\" + onclick=x>l</a>", "<ol start=\"1 onload=x\"><li>a", "\x00<b\x00>x", "&#60;script&#62;",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		if !utf8.ValidString(in) {
			t.Skip()
		}
		out := Render(in)
		requireSafe(t, out)
		for _, bad := range []string{"<script", "javascript:", "onerror=", "onload=", "onclick=", "onmouseover="} {
			if strings.Contains(strings.ToLower(out), bad) {
				// The words may stand in escaped text; an element or an
				// attribute of that name may not, which requireSafe held.
				require.NotContains(t, strings.ToLower(out), "<script")
			}
		}
	})
}
