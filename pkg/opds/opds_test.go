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

package opds

import (
	"bytes"
	"encoding/xml"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var (
	t0 = time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)
	t1 = time.Date(2020, 3, 1, 0, 0, 0, 0, time.FixedZone("x", 3600))
)

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("..", "..", "test", "data", "opds", name)
	if *update {
		require.NoError(t, os.WriteFile(path, got, 0o644)) //nolint:gosec // test data
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}

func navigationFeed() *Feed {
	return &Feed{
		ID: "urn:clustarr:opds:root", Title: "Clustarr", Updated: t0, Icon: "/favicon.ico",
		Links: []Link{
			{Rel: RelSelf, Type: NavigationType, Href: "/opds"},
			{Rel: RelStart, Type: NavigationType, Href: "/opds"},
			{Rel: RelSearch, Type: OpenSearchType, Href: "/opds/search.xml", Title: "Search"},
		},
		Entries: []Entry{{
			ID: "urn:clustarr:opds:comics", Title: "Comics", Updated: t0, Content: "Comics & <graphic novels>",
			Links: []Link{{Rel: RelSubsection, Type: NavigationType, Href: "/opds/comics"}},
		}},
	}
}

func acquisitionFeed() *Feed {
	pub := t1
	return &Feed{
		ID: "urn:clustarr:opds:recent", Title: "Recent issues", Updated: t0,
		TotalResults: 120, ItemsPerPage: 50,
		Links: []Link{
			{Rel: RelSelf, Type: AcquisitionType, Href: "/opds/recent/issues?page_token=a"},
			{Rel: RelNext, Type: AcquisitionType, Href: "/opds/recent/issues?page_token=b&x=1"},
		},
		Entries: []Entry{{
			ID: "urn:clustarr:issue:1", Title: "The Incal 1", Updated: t0, Published: &pub,
			Authors: []Person{{Name: "Moebius", URI: "/opds/authors/a/moebius"}, {Name: "Jodorowsky"}},
			Summary: "A detective & a bird.", Language: "fr", Publisher: "Humanoids",
			Categories: []string{"Science Fiction", "Comics"},
			Links: []Link{
				{Rel: RelImage, Type: "image/jpeg", Href: "/art/issue/1"},
				{Rel: RelThumbnail, Type: "image/jpeg", Href: "/art/issue/1?w=200"},
				{Rel: RelAcquisition, Type: MediaType("cbz"), Href: "/opds/files/9"},
				{Rel: RelPSEStream, Type: "image/jpeg", Href: "/opds/pages/9/{pageNumber}?maxWidth={maxWidth}", PSECount: 48},
			},
		}},
	}
}

func TestGoldenFeeds(t *testing.T) {
	for name, f := range map[string]*Feed{"navigation.xml": navigationFeed(), "acquisition.xml": acquisitionFeed()} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			n, err := f.WriteTo(&buf)
			require.NoError(t, err)
			assert.Equal(t, int64(buf.Len()), n)
			golden(t, name, buf.Bytes())
		})
	}
}

func TestOpenSearchGolden(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, WriteOpenSearch(&buf, "Clustarr", "Search books & comics", "/opds/search?q={searchTerms}"))
	golden(t, "opensearch.xml", buf.Bytes())
}

// What is written parses back under the right namespaces.
func TestFeedParsesBack(t *testing.T) {
	var buf bytes.Buffer
	_, err := acquisitionFeed().WriteTo(&buf)
	require.NoError(t, err)

	var got struct {
		XMLName      xml.Name `xml:"http://www.w3.org/2005/Atom feed"`
		TotalResults int      `xml:"http://a9.com/-/spec/opensearch/1.1/ totalResults"`
		ItemsPerPage int      `xml:"http://a9.com/-/spec/opensearch/1.1/ itemsPerPage"`
		Updated      string   `xml:"updated"`
		Entries      []struct {
			Published string `xml:"published"`
			Language  string `xml:"http://purl.org/dc/terms/ language"`
			Publisher string `xml:"http://purl.org/dc/terms/ publisher"`
			Summary   struct {
				Type string `xml:"type,attr"`
				Text string `xml:",chardata"`
			} `xml:"summary"`
			Links []struct {
				Rel   string `xml:"rel,attr"`
				Href  string `xml:"href,attr"`
				Count int    `xml:"http://vaemendis.net/opds-pse/ns count,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	require.NoError(t, xml.Unmarshal(buf.Bytes(), &got))
	assert.Equal(t, 120, got.TotalResults)
	assert.Equal(t, 50, got.ItemsPerPage)
	assert.Equal(t, "2026-12-15T10:30:00Z", got.Updated)
	require.Len(t, got.Entries, 1)
	e := got.Entries[0]
	assert.Equal(t, "2020-02-29T23:00:00Z", e.Published)
	assert.Equal(t, "fr", e.Language)
	assert.Equal(t, "Humanoids", e.Publisher)
	assert.Equal(t, "A detective & a bird.", e.Summary.Text)
	require.Len(t, e.Links, 4)
	assert.Equal(t, RelPSEStream, e.Links[3].Rel)
	assert.Equal(t, 48, e.Links[3].Count)
}

// The PSE placeholders' braces reach the reader as they were given.
func TestPSEPlaceholdersNotMangled(t *testing.T) {
	var buf bytes.Buffer
	_, err := acquisitionFeed().WriteTo(&buf)
	require.NoError(t, err)
	assert.Contains(t, buf.String(), `href="/opds/pages/9/{pageNumber}?maxWidth={maxWidth}"`)
	assert.NotContains(t, buf.String(), "%7B")
	assert.Contains(t, buf.String(), `pse:count="48"`)
}

func TestOmittedWhenZero(t *testing.T) {
	var buf bytes.Buffer
	_, err := navigationFeed().WriteTo(&buf)
	require.NoError(t, err)
	for _, s := range []string{"totalResults", "itemsPerPage", "pse:count", "lastRead", "published", "dc:language"} {
		assert.NotContains(t, buf.String(), s)
	}
}

func TestMediaType(t *testing.T) {
	tests := map[string]string{
		"epub": "application/epub+zip", ".EPUB": "application/epub+zip",
		"azw3": "application/x-mobipocket-ebook", "AZW": "application/x-mobipocket-ebook", ".mobi": "application/x-mobipocket-ebook",
		"pdf": "application/pdf", "cbz": "application/vnd.comicbook+zip", "Cbr": "application/vnd.comicbook-rar",
		"cb7": "application/x-cb7", "cbt": "application/x-cbt", "fb2": "application/x-fictionbook+xml",
		"djvu": "image/vnd.djvu", "": "application/octet-stream", "exe": "application/octet-stream",
	}
	for in, want := range tests {
		assert.Equal(t, want, MediaType(in), in)
	}
}

// A book entry carries what calibre's does: identifiers, the issued date,
// HTML content and each file's length, under the Dublin Core namespace.
func TestBookEntryDetailsParseBack(t *testing.T) {
	f := &Feed{ID: "urn:x", Title: "Books", Updated: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), Entries: []Entry{{
		ID: "urn:clustarr:book:1", Title: "The Fall of Arthur", Updated: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
		Issued: "2013-05-23", Identifiers: []string{"urn:isbn:9780007489947", "urn:openlibrary:OL17062644W"},
		Content: "<p>SERIES: Arthur [1]</p>", ContentHTML: true,
		Links: []Link{{Rel: RelAcquisition, Type: "application/epub+zip", Href: "/opds/files/f", Length: 1234567}},
	}}}
	var buf bytes.Buffer
	_, err := f.WriteTo(&buf)
	require.NoError(t, err)
	var got struct {
		Entries []struct {
			Issued      string   `xml:"http://purl.org/dc/terms/ issued"`
			Identifiers []string `xml:"http://purl.org/dc/terms/ identifier"`
			Content     struct {
				Type string `xml:"type,attr"`
				Text string `xml:",chardata"`
			} `xml:"content"`
			Links []struct {
				Length int64 `xml:"length,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	require.NoError(t, xml.Unmarshal(buf.Bytes(), &got))
	require.Len(t, got.Entries, 1)
	e := got.Entries[0]
	assert.Equal(t, "2013-05-23", e.Issued)
	assert.Equal(t, []string{"urn:isbn:9780007489947", "urn:openlibrary:OL17062644W"}, e.Identifiers)
	assert.Equal(t, "html", e.Content.Type)
	assert.Equal(t, "<p>SERIES: Arthur [1]</p>", e.Content.Text)
	assert.Equal(t, int64(1234567), e.Links[0].Length)
}
