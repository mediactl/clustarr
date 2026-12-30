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
	"context"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// home.html is the site's home page as it was served on 2026-12-29, cut to
// its line of alternative domains and its search form, with the site's
// hosts replaced one for one: shelf.xa to shelf.xg stand for its seven
// domains (x? are ISO 3166's user-assigned codes, which are no country's
// and no top-level domain), the last two struck through as the site had
// them.
var homePageDomains = []string{
	"https://shelf.xa", "https://shelf.xb", "https://shelf.xc", "https://shelf.xd", "https://shelf.xe",
}

func TestAlternativeDomainsReadsTheHomePagesLine(t *testing.T) {
	page := fixture(t, "home.html")
	assert.Equal(t, homePageDomains, AlternativeDomains(page, "https://shelf.xa"),
		"the domains in the page's order, its own among them, the struck ones and the news links left out")
	assert.Equal(t, homePageDomains, AlternativeDomains(page, "shelf.xd/index.php"),
		"whichever of them served the page")
	assert.Empty(t, AlternativeDomains(page, "https://books.example"), "another site's page names no mirror of this one")
	assert.Empty(t, AlternativeDomains(page, "http://127.0.0.1:8080"), "an address has no name to share")
	assert.Empty(t, AlternativeDomains(fixture(t, "search-empty.html"), "https://shelf.xa"), "a page without the line")
}

func TestAlternativeDomainsTakesOnlyTheSitesOwnNameOverHTTPS(t *testing.T) {
	const line = `<h6>alternative domains: %s <br><a href="https://shelf.xn">news</a></h6>`
	for name, tc := range map[string]struct {
		links string
		want  []string
	}{
		"another top-level domain": {`<a href="https://shelf.xb">b</a>`, []string{"https://shelf.xb"}},
		"a trailing slash and capitals, once": {
			`<a href="https://Shelf.XB/">b</a> <a href="https://shelf.xb">b</a>`, []string{"https://shelf.xb"},
		},
		"inside a wrapper":            {`<b><a href="https://shelf.xb">b</a></b>`, []string{"https://shelf.xb"}},
		"struck through in a wrapper": {`<b><s><a href="https://shelf.xb">b</a></s></b> <del><a href="https://shelf.xc">c</a></del>`, nil},
		"another site":                {`<a href="https://books.xb">b</a> <a href="https://evil.example">e</a>`, nil},
		"a subdomain":                 {`<a href="https://www.shelf.xb">b</a>`, nil},
		"an address":                  {`<a href="https://10.0.0.1">a</a> <a href="https://[::1]">b</a>`, nil},
		"a host of the cluster":       {`<a href="https://kubernetes.default.svc">k</a> <a href="https://localhost">l</a>`, nil},
		"plain http":                  {`<a href="http://shelf.xb">b</a>`, nil},
		"a port":                      {`<a href="https://shelf.xb:8443">b</a>`, nil},
		"a path or a query":           {`<a href="https://shelf.xb/x">b</a> <a href="https://shelf.xc/?a=1">c</a>`, nil},
		"an account":                  {`<a href="https://u:p@shelf.xb">b</a>`, nil},
		"a relative link":             {`<a href="/mirrors.php">m</a>`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			page := []byte(`<html><body>` + fmt.Sprintf(line, tc.links) + `</body></html>`)
			assert.Equal(t, tc.want, AlternativeDomains(page, "https://shelf.xa"))
		})
	}
}

func TestAlternativeDomainsStopsAtTheCap(t *testing.T) {
	page := `<h6>alternative domains: `
	for a := 'a'; a <= 'z'; a++ {
		page += `<a href="https://shelf.q` + string(a) + `">x</a> `
	}
	got := AlternativeDomains([]byte(page+`</h6>`), "https://shelf.xa")
	assert.Len(t, got, MaxAlternatives)
	assert.Equal(t, "https://shelf.qa", got[0])
}

func TestAlternative(t *testing.T) {
	assert.True(t, Alternative("https://shelf.xa", "https://shelf.xb"))
	assert.True(t, Alternative("shelf.xa", "https://shelf.xa"), "a mirror is its own")
	assert.False(t, Alternative("https://shelf.xa", "https://other.xb"))
	assert.False(t, Alternative("https://shelf.xa", "shelf.xb"), "a bare host is not what a page names")
	assert.False(t, Alternative("http://127.0.0.1:8080", "https://127.0.0.2"))
	assert.False(t, Alternative("https://localhost", "https://localhost"))
}

// toStub sends every request to one stub, whatever host it names.
type toStub struct{ stub *url.URL }

func (s toStub) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = s.stub.Scheme, s.stub.Host
	return http.DefaultTransport.RoundTrip(r)
}

func TestProbeReturnsTheDomainsTheHomePageLists(t *testing.T) {
	stub, err := url.Parse(site(t, nil).URL)
	require.NoError(t, err)
	c := &Client{Mirrors: []string{"https://shelf.xc"}, HTTP: &http.Client{Transport: toStub{stub}}}
	mirror, found, err := c.Probe(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "https://shelf.xc", mirror)
	assert.Equal(t, homePageDomains, found)
}

func TestAClientWithNoMirrorAsksNoOne(t *testing.T) {
	c := &Client{HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("asked %s: the package names no mirror of its own", r.URL.Host)
		return nil, http.ErrAbortHandler
	})}}
	assert.Empty(t, c.MirrorList())
	_, _, err := c.Probe(context.Background())
	require.ErrorIs(t, err, ErrNoMirrors)
	_, err = c.Search(context.Background(), Query{Text: "weir"})
	require.ErrorIs(t, err, ErrNoMirrors)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
