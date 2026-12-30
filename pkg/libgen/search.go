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

// MaxPerPage is the most files one Search returns.
const MaxPerPage = 100

// PageRows is the number of files the site lists on a page of results. Its
// form offers 25, 50 and 100 and it serves 25 whichever is asked (the pages
// saved on 2026-12-08 show it, and four mirrors did on 2026-12-30), so a
// Search for more reads the pages that hold them.
const PageRows = 25

// Query is one file search.
type Query struct {
	// Text is what to look for: words matched across the title, author,
	// series and ISBN columns together, so "Andy Weir Project Hail Mary"
	// finds the book. Empty finds nothing, without a request.
	Text string

	// Topics are the collections to search; empty means sci-tech and
	// fiction, the two that hold books.
	Topics []Topic

	// Page is the page of results, from 1; 0 means 1. A page is PerPage
	// files, not the site's own page of PageRows.
	Page int

	// PerPage is how many files a page of results holds: 25, 50 or 100;
	// anything else means 100.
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
//
// A page of q is read from as many of the site's pages as hold it
// (PageRows each), one request apiece, until the site's last. Only the
// first has to come: a later one no mirror serves, or one the caller's
// deadline leaves no time for, leaves the pages read as the answer, and so
// does a deadline that passes before the details are read.
func (c *Client) Search(ctx context.Context, q Query) ([]File, error) {
	if strings.TrimSpace(q.Text) == "" {
		return nil, nil
	}
	sitePages := perPage(q.PerPage) / PageRows
	first := (max(q.Page, 1)-1)*sitePages + 1
	var (
		files   []File
		seen    = map[int64]bool{}
		mirror  string
		slowest time.Duration
	)
	for n := first; n < first+sitePages; n++ {
		if n > first && !timeFor(ctx, slowest) {
			break
		}
		started := time.Now()
		var pg resultPage
		m, err := c.each(ctx, searchPath(q, n), maxPageBytes, func(_ string, body []byte) error {
			if !isSitePage(body) {
				return errNotTheSite
			}
			parsed, err := parsePage(body)
			if err != nil {
				return err
			}
			pg = parsed
			return nil
		})
		if err != nil {
			if n == first || errors.Is(err, context.Canceled) {
				return nil, err
			}
			break
		}
		slowest = max(slowest, time.Since(started))
		mirror = m
		// A file is listed once: a row added between two requests moves
		// the ones after it onto the next page.
		for _, f := range pg.files {
			if !seen[f.ID] {
				seen[f.ID] = true
				files = append(files, f)
			}
		}
		if pg.rows < PageRows || (pg.pages > 0 && n >= pg.pages) {
			break
		}
	}
	if len(files) == 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return files, nil
	}
	// The enrichment is asked of the mirror that answered last, once: the
	// pages alone are a complete answer, only rounder.
	ids := make([]string, 0, len(files))
	for _, f := range files {
		ids = append(ids, strconv.FormatInt(f.ID, 10))
	}
	body, err := c.get(ctx, mirror+"/json.php?object=f&ids="+strings.Join(ids, ",")+"&fields="+fileFields, maxJSONBytes, false)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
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

// perPage is the page size a query asks for: 25, 50 or MaxPerPage.
func perPage(n int) int {
	if n != 25 && n != 50 && n != MaxPerPage {
		return MaxPerPage
	}
	return n
}

// timeFor reports whether the caller's deadline leaves time for one more
// of the site's pages and the details after it, going by the slowest page
// so far (its wait for the caller's rate limit included). A context with
// no deadline always has.
func timeFor(ctx context.Context, slowest time.Duration) bool {
	deadline, ok := ctx.Deadline()
	return !ok || time.Until(deadline) > 2*slowest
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

// searchPath is the path and query of the site's page number page (from 1)
// of what q finds. It asks for PageRows a page, the size the site serves
// whatever is asked, so that the page numbers mean what Search counts by.
func searchPath(q Query, page int) string {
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
	v.Set("res", strconv.Itoa(PageRows))
	v.Set("filesuns", "all")
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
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
	// paginatorRE reads the page's own count of its pages, the first number
	// of `new Paginator("paginator_example_top", 3, 25, 1, ...)`.
	paginatorRE = regexp.MustCompile(`new Paginator\(\s*"[^"]*"\s*,\s*(\d+)\s*,`)
)

// searchColumns is the number of cells in a result row: the title cell,
// authors, publisher, year, language, pages, size, extension, mirrors.
const searchColumns = 9

// resultPage is one of the site's pages of results.
type resultPage struct {
	// files are the rows that name a file.
	files []File
	// rows is the number of result rows on the page, the ones that name no
	// file included: fewer than PageRows is the last page.
	rows int
	// pages is the page's own count of the pages of results, 0 when it
	// carries none.
	pages int
}

// parseSearch reads the result table of a search page. A page with no table
// is a search that found nothing.
func parseSearch(body []byte) ([]File, error) {
	pg, err := parsePage(body)
	return pg.files, err
}

// parsePage reads a search page: its result table, and how many pages the
// site says the results fill.
func parsePage(body []byte) (resultPage, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return resultPage{}, fmt.Errorf("the page does not parse: %w", err)
	}
	var pg resultPage
	doc.Find("table#tablelibgen tbody tr").Each(func(_ int, tr *goquery.Selection) {
		cells := tr.ChildrenFiltered("td")
		if cells.Length() < searchColumns {
			return
		}
		pg.rows++
		f, ok := parseRow(cells)
		if ok {
			pg.files = append(pg.files, f)
		}
	})
	if m := paginatorRE.FindSubmatch(body); m != nil {
		pg.pages, _ = strconv.Atoi(string(m[1]))
	}
	return pg, nil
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
