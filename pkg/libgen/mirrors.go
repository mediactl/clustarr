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

package libgen

import (
	"bytes"
	"net"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// MaxAlternatives caps the domains one page may name.
const MaxAlternatives = 16

// alternativesMarker is the words the site's home page puts before the
// list of the domains it is served under.
const alternativesMarker = "alternative domains"

// AlternativeDomains reads the site's own list of the domains it is served
// under from its home page, as mirror served it: the links that follow the
// words "alternative domains" on their line, each as an origin
// ("https://host"), in the page's order. A domain the page strikes through
// is one the site says is dead, and is left out. The domain that served
// the page is in the list when the page names it.
//
// A page is not trusted to send the client anywhere: a link is taken only
// when [Alternative] holds for it, so what a page can add is the site's own
// name under another top-level domain, over https. Anything else -- an
// address, a host of the cluster, another site -- is not a mirror, whatever
// the page says. A page without the line names none.
func AlternativeDomains(page []byte, mirror string) []string {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(page))
	if err != nil {
		return nil
	}
	var out []string
	add := func(a *goquery.Selection) {
		href, _ := a.Attr("href")
		origin, ok := alternative(mirror, href)
		if !ok || contains(out, origin) || len(out) == MaxAlternatives {
			return
		}
		out = append(out, origin)
	}
	doc.Find("*").EachWithBreak(func(_ int, el *goquery.Selection) bool {
		kids := el.Contents()
		start := -1
		kids.EachWithBreak(func(i int, k *goquery.Selection) bool {
			if goquery.NodeName(k) == "#text" && strings.Contains(strings.ToLower(k.Text()), alternativesMarker) {
				start = i
			}
			return start < 0
		})
		if start < 0 {
			return true
		}
		// The list is the rest of the line: the page breaks it before
		// its news, whose links are not domains.
		kids.Slice(start+1, kids.Length()).EachWithBreak(func(_ int, k *goquery.Selection) bool {
			switch goquery.NodeName(k) {
			case "br":
				return false
			case "s", "strike", "del":
			case "a":
				add(k)
			default:
				k.Find("a[href]").Each(func(_ int, a *goquery.Selection) {
					if a.Closest("s,strike,del").Length() == 0 {
						add(a)
					}
				})
			}
			return true
		})
		// The words with no domain after them are not the list: a later
		// element may be.
		return len(out) == 0
	})
	return out
}

// Alternative reports whether candidate is a mirror a page served by mirror
// may name ([AlternativeDomains]): an https origin, with no port, path,
// query or account, whose host is mirror's own but for the top-level
// domain. A mirror that is an address, or a name of one label, has none.
func Alternative(mirror, candidate string) bool {
	_, ok := alternative(mirror, candidate)
	return ok
}

func alternative(mirror, candidate string) (string, bool) {
	own, err := NormalizeMirror(mirror)
	if err != nil {
		return "", false
	}
	ownURL, err := url.Parse(own)
	if err != nil {
		return "", false
	}
	u, err := url.Parse(strings.TrimSpace(candidate))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" ||
		u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	name := siteName(host)
	if name == "" || name != siteName(ownURL.Hostname()) {
		return "", false
	}
	return "https://" + host, true
}

// siteName is a host without its top-level domain, which is what the
// site's domains share. "" for an address and for a name of one label.
func siteName(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if net.ParseIP(host) != nil {
		return ""
	}
	i := strings.LastIndexByte(host, '.')
	if i <= 0 {
		return ""
	}
	return host[:i]
}
