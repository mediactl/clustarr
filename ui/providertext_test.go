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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A provider's HTML description reads as plain prose (2026-12-14,
// R5-item-other-2): ComicVine's volume description, with its paragraphs,
// links carrying data-ref-id, a line break and entities, keeps its words
// and its paragraphs and loses every tag and attribute.
func TestProviderTextIsPlainProse(t *testing.T) {
	cases := map[string]struct{ in, want string }{
		"comicvine volume": {
			in: `<p>German publication, each issue reprints/collects two issues of <a data-ref-id="4050-5989" href="/transmetropolitan/4050-5989/" slug="transmetropolitan">Transmetropolitan</a>.</p>` +
				`<p>Spider&nbsp;Jerusalem &amp; his &quot;filthy assistants&quot;&#8230;<br/>Ten volumes &lt;in all&gt;.</p>`,
			want: "German publication, each issue reprints/collects two issues of Transmetropolitan.\n\n" +
				"Spider Jerusalem & his \"filthy assistants\"…\n\nTen volumes <in all>.",
		},
		"headings, lists and a table": {
			in:   "<h4>Collects</h4><ul><li>Issue #1</li><li>Issue   #2</li></ul><table><tr><td>Cover</td><td>Darick Robertson</td></tr></table>",
			want: "Collects\n\nIssue #1\n\nIssue #2\n\nCover Darick Robertson",
		},
		"a script is not prose": {
			in:   "<div>Before<script>alert('x')</script> after</div>",
			want: "Before after",
		},
		"inline elements keep their words joined": {
			in:   "<p>Spider <b>Jer</b>usalem <i>returns</i></p>",
			want: "Spider Jerusalem returns",
		},
		"plain text": {in: "  A plain\n overview.  ", want: "A plain overview."},
		"empty":      {in: "<p> </p><br>", want: ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := providerText(tc.in)
			require.Equal(t, tc.want, got)
			require.NotContains(t, got, "data-ref-id")
		})
	}
}

// A feed's summary of a book is the description read, not printed: Open
// Library's stored text (test/data/prose) loses its Markdown and its
// wrappers and keeps its words, a paragraph or a typed line apart.
func TestProseTextIsMarkdownReadAsPlainProse(t *testing.T) {
	stored := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "test", "data", "prose", name))
		require.NoError(t, err)
		return string(b)
	}
	bio := proseText(stored("openlibrary-author-bio.md"))
	require.True(t, strings.HasPrefix(bio, "Russian novelist Fyodor Mikhailovitch Dostoyevsky was a journalist"), bio[:80])
	require.Contains(t, bio, "(Source)\n\nDostoyevsky's literary output")
	for _, mark := range []string{"<", ">", "**", "](", "&#39;", `\[`} {
		require.NotContains(t, bio, mark)
	}
	list := proseText(stored("openlibrary-book-list.md"))
	require.True(t, strings.HasPrefix(list, "Collection contains:\n\nThe kiss / Anton Chekhov --\n\nHer first ball"), list[:80])
	require.Contains(t, list, "Araby / James Joyce --")
	require.Equal(t, "A plain description.", proseText("A plain description."))
	require.Empty(t, proseText(""))
}
