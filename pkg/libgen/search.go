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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// MaxPerPage is the most files the site lists on one page.
const MaxPerPage = 100

// Query is one file search.
type Query struct {
	// Text is what to look for: words matched across the title, author,
	// series and ISBN columns together, so "Andy Weir Project Hail Mary"
	// finds the book. Empty finds nothing, without a request.
	Text string

	// Topics are the collections to search; empty means sci-tech and
	// fiction, the two that hold books.
	Topics []Topic

	// Page is the page of results, from 1; 0 means 1.
	Page int

	// PerPage is 25, 50 or 100; anything else means 100.
	PerPage int
}

// File is one file of the catalogue, as its search row and the JSON
// interface describe it.
type File struct {
	// ID is the file's id in the catalogue.
	ID int64
	// MD5 is the file's checksum in lower-case hex: its identity on every
	// mirror, and what a download is asked for by.
	MD5 string
	// Topic is the collection the file is in.
	Topic Topic
	// Title is the edition's title.
	Title string
	// Series is the series cell: a book's series and position, a comic's
	// volume.
	Series string
	// Issue is a comic's issue as the row gives it ("#1 1985-dec").
	Issue string
	// Authors is the author cell, split at its semicolons, as written.
	Authors []string
	// Publisher is the publisher cell.
	Publisher string
	// Year is the year of the edition, 0 when the row has none.
	Year int
	// Language is the language cell ("English").
	Language string
	// Pages is the page count, 0 when unknown.
	Pages int
	// SizeBytes is the file's size: exact when SizeExact, else the row's
	// rounded figure ("799 kB").
	SizeBytes int64
	// SizeExact reports a size the JSON interface gave.
	SizeExact bool
	// Extension is the file's format in lower case, without a dot.
	Extension string
	// Locator is the name the file was added under, without its folders;
	// "" when the catalogue kept none.
	Locator string
	// AddedAt is when the file was added.
	AddedAt time.Time
	// ISBNs are the edition's, as listed.
	ISBNs []string
}

// errNotTheSite is a mirror's answer that is not the site's own page: a
// challenge, a parking page, a seized domain's notice.
var errNotTheSite = errors.New("answered with a page that is not the catalogue's")

// isSitePage reports the site's own search page, with or without results:
// its search form is on every one.
func isSitePage(body []byte) bool {
	return bytes.Contains(body, []byte(`name="req"`)) && bytes.Contains(body, []byte("index.php"))
}

// Search returns the files q finds, the page of them q asks for. The size,
// extension, file name and date come from the JSON interface when it
// answers.
func (c *Client) Search(ctx context.Context, q Query) ([]File, error) {
	if strings.TrimSpace(q.Text) == "" {
		return nil, nil
	}
	var files []File
	mirror, err := c.each(ctx, searchPath(q), maxPageBytes, func(_ string, body []byte) error {
		if !isSitePage(body) {
			return errNotTheSite
		}
		parsed, err := parseSearch(body)
		if err != nil {
			return err
		}
		files = parsed
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, nil
	}
	// The enrichment is asked of the mirror that answered, once: the page
	// alone is a complete answer, only rounder.
	ids := make([]string, 0, len(files))
	for _, f := range files {
		ids = append(ids, strconv.FormatInt(f.ID, 10))
	}
	body, err := c.get(ctx, mirror+"/json.php?object=f&ids="+strings.Join(ids, ",")+"&fields="+fileFields, maxJSONBytes)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return files, nil
	}
	details, err := parseFiles(body)
	if err != nil {
		return files, nil //nolint:nilerr // the rows stand without the enrichment
	}
	for i := range files {
		if d, ok := details[files[i].ID]; ok {
			applyDetail(&files[i], d)
		}
	}
	return files, nil
}

// Lookup returns the file with the checksum md5, from the JSON interface
// alone: its size, extension, file name and date, and none of the edition's
// words. ErrNotFound when the catalogue has none.
func (c *Client) Lookup(ctx context.Context, md5 string) (File, error) {
	md5 = strings.ToLower(strings.TrimSpace(md5))
	if !md5RE.MatchString(md5) {
		return File{}, fmt.Errorf("%w: %q is not a checksum", ErrNotFound, md5)
	}
	var out File
	_, err := c.each(ctx, "/json.php?object=f&md5="+md5+"&fields="+fileFields, maxJSONBytes, func(_ string, body []byte) error {
		details, err := parseFiles(body)
		if err != nil {
			return err
		}
		for id, d := range details {
			if strings.EqualFold(d.MD5, md5) {
				out = File{ID: id, MD5: md5}
				applyDetail(&out, d)
				return nil
			}
		}
		return ErrNotFound
	})
	return out, err
}

// fileFields are the JSON interface's fields a search reads.
const fileFields = "md5,filesize,extension,locator,time_added"

// searchPath is the search page's path and query for q.
func searchPath(q Query) string {
	v := url.Values{}
	v.Set("req", strings.TrimSpace(q.Text))
	for _, col := range []string{"t", "a", "s", "i"} {
		v.Add("columns[]", col)
	}
	v.Add("objects[]", "f")
	topics := q.Topics
	if len(topics) == 0 {
		topics = []Topic{TopicSciTech, TopicFiction}
	}
	for _, t := range topics {
		if t.Valid() {
			v.Add("topics[]", string(t))
		}
	}
	per := q.PerPage
	if per != 25 && per != 50 && per != MaxPerPage {
		per = MaxPerPage
	}
	v.Set("res", strconv.Itoa(per))
	v.Set("filesuns", "all")
	if q.Page > 1 {
		v.Set("page", strconv.Itoa(q.Page))
	}
	return "/index.php?" + v.Encode()
}

var (
	md5RE      = regexp.MustCompile(`^[0-9a-f]{32}$`)
	md5LinkRE  = regexp.MustCompile(`md5=([0-9a-fA-F]{32})`)
	fileIDRE   = regexp.MustCompile(`file\.php\?id=(\d+)`)
	tooltipRE  = regexp.MustCompile(`(?s)Add/Edit\s*:\s*(\d{4}-\d{2}-\d{2})[^;]*;\s*ID:\s*(\d+)(?:<br\s*/?>(.*))?$`)
	yearRE     = regexp.MustCompile(`\b(1[4-9]\d{2}|20\d{2})\b`)
	sizeRE     = regexp.MustCompile(`(?i)^\s*([0-9]+(?:[.,][0-9]+)?)\s*([kmgt]?i?b)\s*$`)
	spacesRE   = regexp.MustCompile(`\s+`)
	isbnRE     = regexp.MustCompile(`\b[0-9]{9}[0-9Xx]\b|\b97[89][0-9]{10}\b`)
	topicTagRE = regexp.MustCompile(`^([a-z])\s+\d+$`)
)

// searchColumns is the number of cells in a result row: the title cell,
// authors, publisher, year, language, pages, size, extension, mirrors.
const searchColumns = 9

// parseSearch reads the result table of a search page. A page with no table
// is a search that found nothing.
func parseSearch(body []byte) ([]File, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("the page does not parse: %w", err)
	}
	var out []File
	doc.Find("table#tablelibgen tbody tr").Each(func(_ int, tr *goquery.Selection) {
		cells := tr.ChildrenFiltered("td")
		if cells.Length() < searchColumns {
			return
		}
		f, ok := parseRow(cells)
		if ok {
			out = append(out, f)
		}
	})
	return out, nil
}

// parseRow reads one result row; ok is false for a row with no checksum or
// no file id, which is no file.
func parseRow(cells *goquery.Selection) (File, bool) {
	var f File
	title := cells.Eq(0)

	// The mirrors cell and the size cell carry the two identities.
	cells.Eq(8).Find("a[href]").EachWithBreak(func(_ int, a *goquery.Selection) bool {
		if m := md5LinkRE.FindStringSubmatch(a.AttrOr("href", "")); m != nil {
			f.MD5 = strings.ToLower(m[1])
			return false
		}
		return true
	})
	if m := fileIDRE.FindStringSubmatch(cells.Eq(6).Find("a[href]").First().AttrOr("href", "")); m != nil {
		f.ID, _ = strconv.ParseInt(m[1], 10, 64)
	}
	if f.MD5 == "" || f.ID == 0 {
		return File{}, false
	}

	// The title cell: an optional bold series line (a comic's holds its
	// issue), the edition's link, its ISBNs in green, and badges.
	editions := title.Find(`a[href^="edition.php"]`)
	editions.EachWithBreak(func(_ int, a *goquery.Selection) bool {
		if a.Find("font").Length() > 0 {
			return true // the ISBN line
		}
		if a.ParentsFiltered("b").Length() > 0 {
			f.Issue = clean(a.Text())
			return true
		}
		f.Title = clean(a.Text())
		return f.Title == ""
	})
	if b := title.ChildrenFiltered("b").First(); b.Length() > 0 {
		if s := b.Find(`a[href^="series.php"]`).First(); s.Length() > 0 {
			f.Series = clean(s.Text())
		} else {
			f.Series = clean(b.Text())
		}
	}
	if tip, ok := editions.First().Attr("title"); ok {
		if m := tooltipRE.FindStringSubmatch(tip); m != nil {
			f.AddedAt, _ = time.Parse("2006-01-02", m[1])
			f.Locator = baseName(clean(m[3]))
		}
	}
	for _, isbn := range isbnRE.FindAllString(title.Find("font[color=green]").Text(), -1) {
		if !contains(f.ISBNs, isbn) {
			f.ISBNs = append(f.ISBNs, isbn)
		}
	}
	title.Find("span.badge-secondary").EachWithBreak(func(_ int, s *goquery.Selection) bool {
		if m := topicTagRE.FindStringSubmatch(clean(s.Text())); m != nil {
			f.Topic = Topic(m[1])
			return false
		}
		return true
	})
	if f.Title == "" {
		f.Title = f.Series
	}

	for a := range strings.SplitSeq(cells.Eq(1).Text(), ";") {
		if a = clean(a); a != "" {
			f.Authors = append(f.Authors, a)
		}
	}
	f.Publisher = clean(cells.Eq(2).Text())
	if m := yearRE.FindString(cells.Eq(3).Text()); m != "" {
		f.Year, _ = strconv.Atoi(m)
	}
	f.Language = clean(cells.Eq(4).Text())
	f.Pages, _ = strconv.Atoi(clean(cells.Eq(5).Text()))
	f.SizeBytes = parseSize(cells.Eq(6).Text())
	f.Extension = strings.ToLower(clean(cells.Eq(7).Text()))
	return f, true
}

// fileDetail is one file of a json.php answer. The interface sends every
// value as a string.
type fileDetail struct {
	MD5       string `json:"md5"`
	FileSize  string `json:"filesize"`
	Extension string `json:"extension"`
	Locator   string `json:"locator"`
	TimeAdded string `json:"time_added"`
}

// parseFiles reads a json.php answer of files, keyed by file id. An empty
// list ("[]") is the interface's answer for none.
func parseFiles(body []byte) (map[int64]fileDetail, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] == '[' {
		var none []json.RawMessage
		if err := json.Unmarshal(trimmed, &none); err != nil {
			return nil, errors.New("answered with something that is not the catalogue's JSON")
		}
		return nil, nil
	}
	var raw map[string]fileDetail
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return nil, errors.New("answered with something that is not the catalogue's JSON")
	}
	out := make(map[int64]fileDetail, len(raw))
	for k, v := range raw {
		id, err := strconv.ParseInt(k, 10, 64)
		if err != nil {
			continue
		}
		out[id] = v
	}
	return out, nil
}

// applyDetail overlays the JSON interface's figures on a row's.
func applyDetail(f *File, d fileDetail) {
	if n, err := strconv.ParseInt(strings.TrimSpace(d.FileSize), 10, 64); err == nil && n > 0 {
		f.SizeBytes, f.SizeExact = n, true
	}
	if ext := strings.ToLower(strings.TrimSpace(d.Extension)); ext != "" {
		f.Extension = ext
	}
	if loc := baseName(strings.TrimSpace(d.Locator)); loc != "" {
		f.Locator = loc
	}
	if t, err := time.Parse("2006-01-02 15:04:05", strings.TrimSpace(d.TimeAdded)); err == nil {
		f.AddedAt = t
	}
}

// AuthorNames is the authors in reading order: "Weir, Andy" is "Andy Weir",
// and a name written any other way stays as it is. A cell the catalogue's
// contributors filled with something that is no list of names comes back as
// found.
func (f File) AuthorNames() []string {
	out := make([]string, 0, len(f.Authors))
	for _, a := range f.Authors {
		if n := PersonName(a); n != "" && !contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// PersonName puts one catalogued name in reading order: "Last, First"
// becomes "First Last"; anything else is trimmed and returned. Only a
// one-word surname is turned: a cell also lists two people with a comma
// ("J.K. Rowling, Stephen Fry"), which turned would be neither of them. A
// surname of several words ("Le Guin, Ursula K.") stays as catalogued, a
// form a reader of names knows.
func PersonName(s string) string {
	s = strings.Trim(clean(s), ",; ")
	last, first, ok := strings.Cut(s, ",")
	if !ok {
		return s
	}
	last, first = strings.TrimSpace(last), strings.TrimSpace(first)
	if last == "" || first == "" || strings.Contains(first, ",") || strings.Contains(last, " ") {
		return s
	}
	return first + " " + last
}

// clean collapses a cell's whitespace.
func clean(s string) string {
	return strings.TrimSpace(spacesRE.ReplaceAllString(strings.ReplaceAll(s, "\u00a0", " "), " "))
}

// baseName is a locator without its folders, whichever separator its
// contributor's system wrote them with.
func baseName(s string) string {
	if i := strings.LastIndexAny(s, `\/`); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(s)
}

// parseSize reads the row's size ("799 kB", "13 MB", "1.2 GB") in bytes,
// the site's units being powers of 1024; 0 when it does not read.
func parseSize(s string) int64 {
	m := sizeRE.FindStringSubmatch(clean(s))
	if m == nil {
		return 0
	}
	n, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", "."), 64)
	if err != nil {
		return 0
	}
	mult := float64(1)
	switch strings.ToLower(m[2])[0] {
	case 'k':
		mult = 1 << 10
	case 'm':
		mult = 1 << 20
	case 'g':
		mult = 1 << 30
	case 't':
		mult = 1 << 40
	}
	return int64(n * mult)
}
