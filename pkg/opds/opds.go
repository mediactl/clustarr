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

// Package opds writes OPDS 1.2 catalogs (Atom) with the OpenSearch and
// OPDS-PSE extensions.
package opds

import (
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"time"
)

// Media types of a catalog's feeds.
const (
	NavigationType  = "application/atom+xml;profile=opds-catalog;kind=navigation"
	AcquisitionType = "application/atom+xml;profile=opds-catalog;kind=acquisition"
	OpenSearchType  = "application/opensearchdescription+xml"
)

// Link relations.
const (
	RelSelf        = "self"
	RelStart       = "start"
	RelUp          = "up"
	RelNext        = "next"
	RelPrevious    = "previous"
	RelSearch      = "search"
	RelSubsection  = "subsection"
	RelAcquisition = "http://opds-spec.org/acquisition"
	RelImage       = "http://opds-spec.org/image"
	RelThumbnail   = "http://opds-spec.org/image/thumbnail"
	RelPSEStream   = "http://vaemendis.net/opds-pse/stream"
	RelNew         = "http://opds-spec.org/sort/new"
)

// Namespaces of the feed's root.
const (
	nsAtom       = "http://www.w3.org/2005/Atom"
	nsDC         = "http://purl.org/dc/terms/"
	nsOPDS       = "http://opds-spec.org/2010/catalog"
	nsOpenSearch = "http://a9.com/-/spec/opensearch/1.1/"
	nsPSE        = "http://vaemendis.net/opds-pse/ns"
)

// Feed is one catalog document.
type Feed struct {
	ID, Title string
	Updated   time.Time
	Icon      string
	Links     []Link
	Entries   []Entry
	// TotalResults and ItemsPerPage are OpenSearch's; omitted when 0.
	TotalResults, ItemsPerPage int
}

// Entry is a catalog item: a subsection or a publication.
type Entry struct {
	ID, Title string
	Updated   time.Time
	Published *time.Time
	Authors   []Person
	Summary   string
	// Content is text, or HTML when ContentHTML is set: what a reader
	// shows of an entry beside its summary, as calibre writes a book's
	// series, rating and tags there.
	Content     string
	ContentHTML bool
	Language    string // dc:language
	Publisher   string // dc:publisher
	// Issued is dc:issued, the publication date as the item knows it:
	// "2006", "2006-01" or "2006-01-02".
	Issued string
	// Identifiers are dc:identifier URNs: "urn:isbn:9780008465865".
	Identifiers []string
	Categories  []string
	Links       []Link
}

// Person is an author.
type Person struct{ Name, URI string }

// Link is an atom:link. Length is the size in bytes of what an
// acquisition link fetches, omitted when 0. PSECount and PSELastRead are
// OPDS-PSE's, omitted when 0. A PSE stream link's Href carries the literal
// {pageNumber} and {maxWidth} placeholders.
type Link struct {
	Rel, Type, Href, Title string
	Length                 int64
	PSECount               int
	PSELastRead            int
}

type xmlLink struct {
	Rel      string `xml:"rel,attr,omitempty"`
	Type     string `xml:"type,attr,omitempty"`
	Href     string `xml:"href,attr"`
	Title    string `xml:"title,attr,omitempty"`
	Length   int64  `xml:"length,attr,omitempty"`
	PSECount int    `xml:"pse:count,attr,omitempty"`
	PSERead  int    `xml:"pse:lastRead,attr,omitempty"`
}

type xmlPerson struct {
	Name string `xml:"name"`
	URI  string `xml:"uri,omitempty"`
}

type xmlText struct {
	Type string `xml:"type,attr"`
	Text string `xml:",chardata"`
}

type xmlCategory struct {
	Term string `xml:"term,attr"`
}

type xmlEntry struct {
	ID          string        `xml:"id"`
	Title       string        `xml:"title"`
	Updated     string        `xml:"updated"`
	Published   string        `xml:"published,omitempty"`
	Authors     []xmlPerson   `xml:"author"`
	Language    string        `xml:"dc:language,omitempty"`
	Publisher   string        `xml:"dc:publisher,omitempty"`
	Issued      string        `xml:"dc:issued,omitempty"`
	Identifiers []string      `xml:"dc:identifier"`
	Categories  []xmlCategory `xml:"category"`
	Summary     *xmlText      `xml:"summary"`
	Content     *xmlText      `xml:"content"`
	Links       []xmlLink     `xml:"link"`
}

type xmlFeed struct {
	XMLName      xml.Name   `xml:"feed"`
	XMLNS        string     `xml:"xmlns,attr"`
	NSDC         string     `xml:"xmlns:dc,attr"`
	NSOPDS       string     `xml:"xmlns:opds,attr"`
	NSOpenSearch string     `xml:"xmlns:opensearch,attr"`
	NSPSE        string     `xml:"xmlns:pse,attr"`
	ID           string     `xml:"id"`
	Title        string     `xml:"title"`
	Updated      string     `xml:"updated"`
	Icon         string     `xml:"icon,omitempty"`
	TotalResults int        `xml:"opensearch:totalResults,omitempty"`
	ItemsPerPage int        `xml:"opensearch:itemsPerPage,omitempty"`
	Links        []xmlLink  `xml:"link"`
	Entries      []xmlEntry `xml:"entry"`
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func links(in []Link) []xmlLink {
	out := make([]xmlLink, len(in))
	for i, l := range in {
		out[i] = xmlLink{Rel: l.Rel, Type: l.Type, Href: l.Href, Title: l.Title, Length: l.Length, PSECount: l.PSECount, PSERead: l.PSELastRead}
	}
	return out
}

func (f *Feed) marshal() xmlFeed {
	x := xmlFeed{
		XMLNS: nsAtom, NSDC: nsDC, NSOPDS: nsOPDS, NSOpenSearch: nsOpenSearch, NSPSE: nsPSE,
		ID: f.ID, Title: f.Title, Updated: ts(f.Updated), Icon: f.Icon,
		TotalResults: f.TotalResults, ItemsPerPage: f.ItemsPerPage,
		Links: links(f.Links),
	}
	for _, e := range f.Entries {
		xe := xmlEntry{
			ID: e.ID, Title: e.Title, Updated: ts(e.Updated),
			Language: e.Language, Publisher: e.Publisher, Issued: e.Issued, Identifiers: e.Identifiers,
			Links: links(e.Links),
		}
		if e.Published != nil {
			xe.Published = ts(*e.Published)
		}
		for _, a := range e.Authors {
			xe.Authors = append(xe.Authors, xmlPerson(a))
		}
		for _, c := range e.Categories {
			xe.Categories = append(xe.Categories, xmlCategory{Term: c})
		}
		if e.Summary != "" {
			xe.Summary = &xmlText{Type: "text", Text: e.Summary}
		}
		if e.Content != "" {
			xe.Content = &xmlText{Type: "text", Text: e.Content}
			if e.ContentHTML {
				xe.Content.Type = "html"
			}
		}
		x.Entries = append(x.Entries, xe)
	}
	return x
}

type counter struct {
	w io.Writer
	n int64
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// WriteTo writes the feed as an XML document.
func (f *Feed) WriteTo(w io.Writer) (int64, error) {
	cw := &counter{w: w}
	if _, err := io.WriteString(cw, xml.Header); err != nil {
		return cw.n, err
	}
	enc := xml.NewEncoder(cw)
	enc.Indent("", "  ")
	if err := enc.Encode(f.marshal()); err != nil {
		return cw.n, fmt.Errorf("opds: encode feed: %w", err)
	}
	if _, err := io.WriteString(cw, "\n"); err != nil {
		return cw.n, err
	}
	return cw.n, nil
}

var mediaTypes = map[string]string{
	"epub": "application/epub+zip",
	"azw3": "application/x-mobipocket-ebook", "azw": "application/x-mobipocket-ebook", "mobi": "application/x-mobipocket-ebook",
	"pdf":  "application/pdf",
	"cbz":  "application/vnd.comicbook+zip",
	"cbr":  "application/vnd.comicbook-rar",
	"cb7":  "application/x-cb7",
	"cbt":  "application/x-cbt",
	"fb2":  "application/x-fictionbook+xml",
	"djvu": "image/vnd.djvu",
}

// MediaType is the media type of a file format or extension, with or
// without the dot, in any case.
func MediaType(format string) string {
	if t, ok := mediaTypes[strings.ToLower(strings.TrimPrefix(strings.TrimSpace(format), "."))]; ok {
		return t
	}
	return "application/octet-stream"
}

type openSearchURL struct {
	Type     string `xml:"type,attr"`
	Template string `xml:"template,attr"`
}

type openSearch struct {
	XMLName     xml.Name      `xml:"OpenSearchDescription"`
	XMLNS       string        `xml:"xmlns,attr"`
	ShortName   string        `xml:"ShortName"`
	Description string        `xml:"Description"`
	URL         openSearchURL `xml:"Url"`
}

// WriteOpenSearch writes an OpenSearch 1.1 description whose one Url is an
// acquisition feed at template (which holds {searchTerms}).
func WriteOpenSearch(w io.Writer, shortName, description, template string) error {
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	err := enc.Encode(openSearch{
		XMLNS: nsOpenSearch, ShortName: shortName, Description: description,
		URL: openSearchURL{Type: AcquisitionType, Template: template},
	})
	if err != nil {
		return fmt.Errorf("opds: encode opensearch: %w", err)
	}
	_, err = io.WriteString(w, "\n")
	return err
}
