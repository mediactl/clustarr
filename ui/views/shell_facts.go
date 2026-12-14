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
	"context"
	"io"

	"github.com/a-h/templ"
)

// shellFacts are the page's facts that change the shell's geometry, as
// pageFacts (the inline script) marks them on <html>: rendered by the
// server in the document's first bytes, from the same Chrome and the same
// page markup, so the first frame a browser paints already has them (the
// designer, R4-carried-content-B4-regression-1, 2026-12-13: an anime
// series' hero was laid out once without data-with-hero when the parser
// yielded before the script at the body's end, and #page-body moved up by
// --topbar-h when it ran). The script still re-reads them after a swap or
// a restore and reaches the same values (TestShellFactsAreServerRendered).
type shellFacts struct {
	Hero        bool // [data-hero-art] or [data-hero-banner] in the page body
	Back        bool // the navigation row's back button (not the phone's root one)
	EmptyNavRow bool // a navigation row with nothing in it, off the library
	HeadActions bool // [data-page-head-actions]
	Library     bool // #library-page
	Strip       bool // the section strip
	SearchHome  bool // [data-page-search-home] in the page
	BottomBar   bool // a [data-bottom-bar] that shows (not select mode's)
	PageBar     bool // such a bar in the page itself
}

// hasPageActions reports whether the navigation row's trailing group holds
// anything: the neighbours, a child page's search circle, the Dashboard's
// Settings and Add (pageToolbar).
func (c Chrome) hasPageActions() bool {
	_, child := c.back()
	return c.Prev != "" || c.Next != "" || child || c.Title == "Dashboard" || c.addHere()
}

// facts reads the shell's facts from the Chrome and from the page's own
// markup (what the Shell's children rendered), by the selectors pageFacts
// queries: a page's markup names a hero, a head's actions, a search home or
// a foot bar only by these attributes.
func (c Chrome) facts(page []byte) shellFacts {
	_, back := c.back()
	f := shellFacts{
		Back:        back,
		Library:     c.Library,
		Strip:       c.sectionPage(),
		EmptyNavRow: !c.Library && !c.hasPageActions(),
		Hero:        hasAttr(page, "data-hero-art", "") || hasAttr(page, "data-hero-banner", ""),
		HeadActions: hasAttr(page, "data-page-head-actions", ""),
		SearchHome:  hasAttr(page, "data-page-search-home", ""),
	}
	// Select mode's bar shows only while the page is selecting, which no
	// page is when it is rendered.
	f.BottomBar = hasAttr(page, "data-bottom-bar", "data-selection-only")
	f.PageBar = f.BottomBar
	return f
}

// hasAttr reports whether markup holds a start tag carrying the attribute
// name (and, when unless is set, not carrying that one too). A match is a
// whole attribute name inside a tag: preceded by white space, followed by
// '=', white space, '/' or '>', after the tag's '<' and before its '>'.
func hasAttr(markup []byte, name, unless string) bool {
	key := []byte(name)
	for i := 0; ; {
		j := bytes.Index(markup[i:], key)
		if j < 0 {
			return false
		}
		at := i + j
		i = at + len(key)
		if at == 0 || !isSpace(markup[at-1]) || i >= len(markup) || !endsName(markup[i]) {
			continue
		}
		lt := bytes.LastIndexByte(markup[:at], '<')
		if lt < 0 || bytes.LastIndexByte(markup[:at], '>') > lt {
			continue
		}
		if unless == "" {
			return true
		}
		end := bytes.IndexByte(markup[i:], '>')
		if end < 0 {
			end = len(markup) - i
		}
		if !hasAttr(markup[lt:i+end+1], unless, "") {
			return true
		}
	}
}

func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' }

func endsName(b byte) bool { return isSpace(b) || b == '=' || b == '/' || b == '>' }

// Shell is the page chrome every ui page renders inside (shellPage). Its
// children -- the page -- are rendered first, so the facts they hold are
// known when <html> is written.
func Shell(c Chrome) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		var page bytes.Buffer
		if err := templ.GetChildren(ctx).Render(templ.ClearChildren(ctx), &page); err != nil {
			return err
		}
		body := templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
			_, err := w.Write(page.Bytes())
			return err
		})
		return shellPage(c, c.facts(page.Bytes())).Render(templ.WithChildren(ctx, body), w)
	})
}
