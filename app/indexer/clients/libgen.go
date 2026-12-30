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

package clients

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/pkg/download/direct/manifest"
	"github.com/mediactl/clustarr/pkg/libgen"
	"github.com/mediactl/clustarr/pkg/newznab"
	"github.com/mediactl/clustarr/pkg/ratelimit"
	"github.com/mediactl/clustarr/pkg/torznab"
)

// Library Genesis as an Indexer (spec.libgen, ADR-0031). The site has no
// Torznab face, so this is the third Client behind the fan-out, beside the
// Torznab client and the Cardigann engine: it searches the catalogue
// (pkg/libgen), which asks the mirrors in turn, and answers in the fan-out's
// own terms -- one torznab.Release a file -- so a LibGen release is deduped,
// counted, decided and ranked as any other.
//
// A release is one file. Its GUID is the file's MD5, the one identity every
// mirror shares; its link is the file's download page on the first mirror,
// with the name to publish it under and its size in the fragment
// (LibgenLink), which is everything the download verb needs to answer the
// direct engine with a manifest (LibgenManifest) without asking the site.

// LibgenClient is the Client of a spec.libgen Indexer.
type LibgenClient struct {
	lg *libgen.Client
}

var _ Client = (*LibgenClient)(nil)

// libgenPageSize is how many files one query asks the catalogue for. The
// site lists libgen.PageRows of them a page, so a query is up to four
// requests for pages and one for their details, each behind the limiter.
const libgenPageSize = libgen.MaxPerPage

// LibgenMirrors is the mirrors a spec.libgen Indexer asks, in order:
// spec.baseURL, then spec.libgen.mirrors, or with none the ones the site
// itself named -- found, the Indexer's status.mirrors (LibgenFoundMirrors).
// Nothing here or in pkg/libgen names a mirror of its own (owner,
// 2026-12-29). A mirror named twice is asked once.
//
// A found mirror is asked only while the base URL's own page could have
// named it (libgen.Alternative): status is not what sends the client
// somewhere, and a base URL edited to another site's does not go on asking
// the old one's domains.
func LibgenMirrors(spec indexv1alpha1.IndexerSpec, found []string) ([]string, error) {
	first, err := libgen.NormalizeMirror(spec.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("indexer: spec.baseURL: %w", err)
	}
	out := []string{first}
	if spec.Libgen != nil && len(spec.Libgen.Mirrors) > 0 {
		for _, raw := range spec.Libgen.Mirrors {
			m, err := libgen.NormalizeMirror(raw)
			if err != nil {
				return nil, fmt.Errorf("indexer: spec.libgen.mirrors: %w", err)
			}
			if !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
		return out, nil
	}
	for _, raw := range found {
		if !libgen.Alternative(first, raw) {
			continue
		}
		if m, err := libgen.NormalizeMirror(raw); err == nil && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out, nil
}

// LibgenFoundMirrors is a spec.libgen Indexer's status.mirrors: the
// domains its site names, other than spec.baseURL. had is the list there
// is; mirror answered a probe and its home page listed alternatives
// (LibgenClient.Probe), both empty for a pass that probed nothing.
//
// A page that lists domains replaces the list, the mirror that served it
// kept in: it answered. A page that lists none -- the line gone from the
// markup, or a probe not made -- leaves the list there is, so a mirror
// outlives the base URL that named it. And the list is nothing at all for
// a spec that names its own mirrors or is not spec.libgen, and holds only
// what the base URL of this spec could have named, so an edit releases
// what an earlier spec found.
func LibgenFoundMirrors(spec indexv1alpha1.IndexerSpec, had []string, mirror string, alternatives []string) []string {
	if spec.Libgen == nil || len(spec.Libgen.Mirrors) > 0 {
		return nil
	}
	base, err := libgen.NormalizeMirror(spec.BaseURL)
	if err != nil {
		return nil
	}
	list := had
	if len(alternatives) > 0 {
		list = append(slices.Clone(alternatives), mirror)
	}
	var out []string
	for _, raw := range list {
		if !libgen.Alternative(base, raw) {
			continue
		}
		m, err := libgen.NormalizeMirror(raw)
		if err != nil || m == base || slices.Contains(out, m) || len(out) == libgen.MaxAlternatives {
			continue
		}
		out = append(out, m)
	}
	return out
}

// BuildLibgen assembles the catalogue client for one spec.libgen Indexer:
// its mirrors (found is the Indexer's status.mirrors, see LibgenMirrors),
// spec.timeout a mirror, spec.proxyRef's route (transport, nil for none)
// and the caller's limiter, waited on a mirror's host before each request
// to it ([ApplyRateLimit] writes each host's pace).
func BuildLibgen(
	spec indexv1alpha1.IndexerSpec, found []string, lim *ratelimit.Limiter, transport http.RoundTripper,
) (*LibgenClient, error) {
	if spec.Libgen == nil {
		return nil, errors.New("indexer: spec.libgen is not set")
	}
	mirrors, err := LibgenMirrors(spec, found)
	if err != nil {
		return nil, err
	}
	lg := &libgen.Client{Mirrors: mirrors, Timeout: timeoutFor(spec.Timeout)}
	if transport != nil {
		lg.HTTP = &http.Client{Transport: transport}
	}
	if lim != nil {
		// The client names a mirror "https://host"; the bucket is the
		// host's, the key ApplyRateLimit writes.
		lg.Wait = func(ctx context.Context, mirror string) error { return lim.Wait(ctx, ratelimit.HostKey(mirror)) }
	}
	return &LibgenClient{lg: lg}, nil
}

// Probe asks the mirrors in turn for the site's home page and returns the
// one that served it, and the alternative domains that page lists: the
// reachability check behind the Indexer's Ready, and where its
// status.mirrors come from (LibgenFoundMirrors).
func (c *LibgenClient) Probe(ctx context.Context) (mirror string, alternatives []string, err error) {
	return c.lg.Probe(ctx)
}

// LibgenCaps is what a spec.libgen Indexer can be asked: a text search, of
// ebooks and comics. The site advertises nothing, so the caps are stated
// here, and the reconciler writes them once a mirror has answered.
//
// No audio category: the library holds audiobooks only as archives of MP3s
// (a few hundred, found by the word in their title), which the direct
// engine does not unpack and the importer does not read. An audiobook
// search therefore skips this indexer at the category gate, and spends no
// request on it.
func LibgenCaps() indexv1alpha1.Caps {
	return indexv1alpha1.Caps{
		Modes: map[string][]string{string(torznab.ModeSearch): {"q"}},
		Categories: []indexv1alpha1.Category{
			{ID: int32(newznab.CatBooks), Name: "Books", Sub: []indexv1alpha1.SubCategory{
				{ID: int32(newznab.CatBooksEBook), Name: "EBook"},
				{ID: int32(newznab.CatBooksComics), Name: "Comics"},
			}},
		},
		LimitsMax:         libgenPageSize,
		LimitsDefault:     libgenPageSize,
		SupportsRawSearch: true,
	}
}

// libgenShelf is one of the two kinds of file a search may be for.
type libgenShelf int

const (
	shelfBook libgenShelf = iota
	shelfComic
)

// The formats a file is offered in, a shelf: the ones the importer knows a
// file of that kind by (pkg/fsops.MediaExtensions). The library holds every
// other format too -- LIT, RTF, archives -- and a release nothing could
// import is not offered.
var libgenFormats = map[libgenShelf]map[string]bool{
	shelfBook:  {"epub": true, "mobi": true, "azw": true, "azw3": true, "pdf": true, "fb2": true, "djvu": true},
	shelfComic: {"cbz": true, "cbr": true, "cb7": true, "cbt": true, "pdf": true},
}

// libgenShelves reads a query's categories as the shelves it asks for: both
// with none, and with some, each it names. Books/Comics is the comics
// shelf, the Books root both, and every other Books category (EBook, and
// the catch-all 8010 the book search adds) the book one. A query for
// anything else alone asks for neither.
func libgenShelves(cats []newznab.CategoryID) map[libgenShelf]bool {
	out := map[libgenShelf]bool{}
	for _, c := range cats {
		switch {
		case c == newznab.CatBooksComics:
			out[shelfComic] = true
		case c == newznab.CatBooks:
			out[shelfBook], out[shelfComic] = true, true
		case c.Parent() == newznab.CatBooks || c.Parent() == newznab.CatOther:
			out[shelfBook] = true
		}
	}
	if len(cats) == 0 {
		out[shelfBook], out[shelfComic] = true, true
	}
	return out
}

// shelfOf is the shelf a file belongs on: a file of the comics collection
// is a comic, and any other a book. False for a file whose format its
// shelf does not take, or whose shelf was not asked for.
func shelfOf(f libgen.File, want map[libgenShelf]bool) (libgenShelf, bool) {
	shelf := shelfBook
	if f.Topic == libgen.TopicComics {
		shelf = shelfComic
	}
	return shelf, want[shelf] && libgenFormats[shelf][f.Extension]
}

// Search implements Client. The catalogue matches a query's words across
// title, author, series and ISBN, so the fan-out's "<author> <title>" finds
// a book as a person typing it would. A query with no text asks nothing:
// the site lists nothing without one, which is also why a spec.libgen
// Indexer has no feed to poll (IndexerSpec.PollsFeed).
func (c *LibgenClient) Search(ctx context.Context, q torznab.Query) ([]torznab.Release, error) {
	text := strings.TrimSpace(q.Q)
	if text == "" {
		text = strings.TrimSpace(strings.TrimSpace(q.Author) + " " + strings.TrimSpace(q.Title))
	}
	if text == "" {
		return nil, nil
	}
	want := libgenShelves(q.Categories)
	var topics []libgen.Topic
	if want[shelfBook] {
		topics = append(topics, libgen.TopicSciTech, libgen.TopicFiction)
	}
	if want[shelfComic] {
		topics = append(topics, libgen.TopicComics)
	}
	if len(topics) == 0 {
		return nil, nil
	}
	files, err := c.lg.Search(ctx, libgen.Query{
		Text: text, Topics: topics, PerPage: libgenPageSize, Page: q.Offset/libgenPageSize + 1,
	})
	if err != nil {
		return nil, err
	}
	mirror := c.lg.MirrorList()[0]
	out := make([]torznab.Release, 0, len(files))
	for _, f := range files {
		shelf, ok := shelfOf(f, want)
		if !ok {
			continue
		}
		if r, ok := libgenRelease(f, shelf, mirror); ok {
			out = append(out, r)
		}
	}
	return out, nil
}

// libgenRelease is the release a catalogued file is offered as, false for a
// row with nothing to name it by. The title is written the way the release
// parser reads a release of its kind (pkg/release) -- the site has rows, not
// release names -- and the decision's identity check then holds the row's
// author and title against the item's, which is what keeps a row a
// contributor filled in wrongly from being taken for the book.
func libgenRelease(f libgen.File, shelf libgenShelf, mirror string) (torznab.Release, bool) {
	if len(f.MD5) != 32 || f.Extension == "" {
		return torznab.Release{}, false
	}
	var title, stem string
	var cat newznab.CategoryID
	authors := strings.Join(f.AuthorNames(), " & ")
	switch shelf {
	case shelfComic:
		cat = newznab.CatBooksComics
		stem = comicStem(f)
		if stem == "" {
			return torznab.Release{}, false
		}
		title = stem + "." + f.Extension
	default:
		name := oneLine(f.Title)
		if name == "" || authors == "" {
			return torznab.Release{}, false
		}
		stem = authors + " - " + name
		if f.Year > 0 {
			stem += " (" + strconv.Itoa(f.Year) + ")"
		}
		cat = newznab.CatBooksEBook
		title = stem + " [" + strings.ToUpper(f.Extension) + "]"
	}
	r := torznab.Release{
		Title:      title,
		GUID:       LibgenGUID(f.MD5),
		Link:       LibgenLink(mirror, f.MD5, fileName(stem, f.Extension), exactSize(f)),
		CommentURL: libgen.InfoPage(mirror, f.ID),
		PubDate:    f.AddedAt,
		Size:       f.SizeBytes,
		Categories: []newznab.CategoryID{cat},
		Author:     authors,
		Publisher:  f.Publisher,
		Attrs:      map[string][]string{},
	}
	if f.Language != "" {
		r.Attrs["language"] = []string{f.Language}
	}
	if f.Year > 0 {
		r.Attrs["year"] = []string{strconv.Itoa(f.Year)}
	}
	return r, true
}

// issueNumberRE reads the issue cell's number: "#1 1985-dec", "#25.1".
var issueNumberRE = regexp.MustCompile(`^#?\s*(\d{1,4})((?:\.\d{1,2})?)\b`)

// trailingVolumeRE is a comics series cell's own count of its volume, which
// the site appends to the name: "Marvel Saga: Official History 1".
var trailingVolumeRE = regexp.MustCompile(`\s+\d{1,2}$`)

// comicStem names a comic "<Series> <issue> (<year>)", the form the comic
// parser reads: the issue padded to three digits, the year the issue's.
// "" when the row names no series or no issue.
func comicStem(f libgen.File) string {
	series := oneLine(f.Series)
	if series == "" {
		series = oneLine(f.Title)
	}
	series = strings.TrimSpace(trailingVolumeRE.ReplaceAllString(series, ""))
	m := issueNumberRE.FindStringSubmatch(strings.TrimSpace(f.Issue))
	if series == "" || m == nil {
		return ""
	}
	n, _ := strconv.Atoi(m[1])
	stem := fmt.Sprintf("%s %03d%s", series, n, m[2])
	if f.Year > 0 {
		stem += " (" + strconv.Itoa(f.Year) + ")"
	}
	return stem
}

// oneLine is a cell as part of a release title: one line, with the brackets
// the parser reads as a format token taken out of the words.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '[' || r == '{':
			return '('
		case r == ']' || r == '}':
			return ')'
		case unicode.IsControl(r):
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// exactSize is the file's size when the catalogue gave it to the byte, else
// 0: a manifest's size is held against what a mirror serves, and the search
// page's "9 MB" is not that.
func exactSize(f libgen.File) int64 {
	if f.SizeExact {
		return f.SizeBytes
	}
	return 0
}

// maxFileName is a published file's longest name in bytes, extension
// included; most filesystems allow 255, and the importer's own renames add
// to it.
const maxFileName = 200

// fileName is the name a file is published under: the release's stem made
// one path element, and its extension.
func fileName(stem, ext string) string {
	stem = strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\' || r == 0 || unicode.IsControl(r):
			return ' '
		case r == ':':
			return '-'
		case strings.ContainsRune(`<>"|?*`, r):
			return -1
		}
		return r
	}, stem)
	stem = strings.Trim(strings.Join(strings.Fields(stem), " "), ". ")
	limit := maxFileName - len(ext) - 1
	for len(stem) > limit {
		_, n := utf8.DecodeLastRuneInString(stem)
		stem = stem[:len(stem)-n]
	}
	stem = strings.TrimRight(stem, ". ")
	if stem == "" {
		stem = "file"
	}
	return stem + "." + ext
}

// libgenGUIDPrefix marks a release's GUID as a file's MD5.
const libgenGUIDPrefix = "md5:"

// LibgenGUID is a file's release GUID: its MD5, the same on every mirror.
func LibgenGUID(md5 string) string { return libgenGUIDPrefix + strings.ToLower(md5) }

var md5RE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// LibgenLink is a release's link: the file's download page on mirror, a
// page a person can open, with what the manifest needs in the fragment --
// the name to publish the file under and, when the catalogue gave it to
// the byte, its size. A fragment is never sent to the site.
func LibgenLink(mirror, md5, name string, size int64) string {
	frag := url.Values{"name": {name}}
	if size > 0 {
		frag.Set("size", strconv.FormatInt(size, 10))
	}
	return libgen.DownloadPage(mirror, md5) + "#" + frag.Encode()
}

// EncodedLibgenManifest is the index agent's download.ManifestFor for a
// spec.libgen Indexer: LibgenManifest, encoded as the direct engine reads
// it.
func EncodedLibgenManifest(idx *indexv1alpha1.Indexer, guid, rawURL string) ([]byte, error) {
	m, err := LibgenManifest(idx.Spec, idx.Status.Mirrors, guid, rawURL)
	if err != nil {
		return nil, err
	}
	return manifest.Encode(m)
}

// ErrNotLibgenRelease is a GUID and link that name no file of the library:
// the release is not this indexer's, and asking again changes nothing.
var ErrNotLibgenRelease = errors.New("indexer: not a Library Genesis release")

// LibgenManifest is the direct engine's payload for a release of a
// spec.libgen Indexer (rpc.index.download): the file's name, size and MD5,
// and a source a mirror -- its download page, and the pattern that finds on
// it the link the mirror hands out for this one download. It asks the site
// nothing: the mirrors are asked by the engine, at the moment of the
// download, in the Indexer's order: found is its status.mirrors, as
// LibgenMirrors reads it.
//
// guid and rawURL are the release's, as LibgenGUID and LibgenLink wrote
// them; the MD5 is read from the GUID, or from the link's query for a
// release that came with another.
func LibgenManifest(spec indexv1alpha1.IndexerSpec, found []string, guid, rawURL string) (manifest.Manifest, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("%w: its link does not parse", ErrNotLibgenRelease)
	}
	md5 := strings.ToLower(strings.TrimPrefix(guid, libgenGUIDPrefix))
	if !md5RE.MatchString(md5) {
		md5 = strings.ToLower(u.Query().Get("md5"))
	}
	if !md5RE.MatchString(md5) {
		return manifest.Manifest{}, fmt.Errorf("%w: neither its guid nor its link names a file's MD5", ErrNotLibgenRelease)
	}
	frag, err := url.ParseQuery(u.Fragment)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("%w: its link's fragment does not parse", ErrNotLibgenRelease)
	}
	name := frag.Get("name")
	if name == "" {
		return manifest.Manifest{}, fmt.Errorf("%w: its link names no file", ErrNotLibgenRelease)
	}
	size, _ := strconv.ParseInt(frag.Get("size"), 10, 64)
	if size < 0 {
		size = 0
	}
	mirrors, err := LibgenMirrors(spec, found)
	if err != nil {
		return manifest.Manifest{}, err
	}
	m := manifest.Manifest{Name: name, SizeBytes: size, MD5: md5}
	for _, mirror := range mirrors {
		m.Sources = append(m.Sources, manifest.Source{
			URL:  libgen.DownloadPage(mirror, md5),
			Link: libgen.DownloadLinkPattern(md5),
		})
	}
	if err := m.Validate(); err != nil {
		return manifest.Manifest{}, fmt.Errorf("%w: %w", ErrNotLibgenRelease, err)
	}
	return m, nil
}
