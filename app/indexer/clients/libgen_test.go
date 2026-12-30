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

package clients_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	idxclients "github.com/mediactl/clustarr/app/indexer/clients"
	idxstatus "github.com/mediactl/clustarr/app/indexer/status"
	"github.com/mediactl/clustarr/app/indexer/worker/rss"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/download/direct/manifest"
	"github.com/mediactl/clustarr/pkg/libgen"
	"github.com/mediactl/clustarr/pkg/newznab"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
	"github.com/mediactl/clustarr/pkg/ratelimit"
	"github.com/mediactl/clustarr/pkg/torznab"
)

// libgenPage is a page saved from the live site (shelf.xa, 2026-12-08),
// its scripts and styles cut.
func libgenPage(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "test", "data", "libgen", name))
	require.NoError(t, err)
	return b
}

// libgenSite serves one saved search page for every search, and no file
// details, as a mirror whose JSON interface is down does. hits counts the
// searches.
func libgenSite(t *testing.T, page string, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	body := libgenPage(t, page)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.php":
			if hits != nil {
				hits.Add(1)
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func libgenSpec(mirrors ...string) indexv1alpha1.IndexerSpec {
	return indexv1alpha1.IndexerSpec{
		BaseURL: mirrors[0],
		Libgen:  &indexv1alpha1.LibgenSpec{Mirrors: mirrors},
	}
}

func libgenSearch(t *testing.T, page string, q torznab.Query) []torznab.Release {
	t.Helper()
	srv := libgenSite(t, page, nil)
	c, err := idxclients.BuildLibgen(libgenSpec(srv.URL), nil, nil, nil)
	require.NoError(t, err)
	rels, err := c.Search(context.Background(), q)
	require.NoError(t, err)
	return rels
}

var bookCategories = []newznab.CategoryID{newznab.CatBooksEBook, newznab.CatOtherMisc}

func TestLibgenOffersACataloguedBookAsAReleaseAFile(t *testing.T) {
	rels := libgenSearch(t, "search-weir.html", torznab.Query{
		Type: torznab.ModeSearch, Q: "Andy Weir Project Hail Mary", Categories: bookCategories,
	})
	// The page lists 25 files: 14 EPUB, 7 MOBI, 3 PDF and a LIT, which no
	// importer reads and is not offered.
	require.Len(t, rels, 24)
	byFormat := map[string]int{}
	guids := map[string]bool{}
	for _, r := range rels {
		assert.Regexp(t, `^md5:[0-9a-f]{32}$`, r.GUID)
		assert.False(t, guids[r.GUID], "a file is one release")
		guids[r.GUID] = true
		assert.Equal(t, []newznab.CategoryID{newznab.CatBooksEBook}, r.Categories)
		assert.Equal(t, []string{"English"}, r.Attrs["language"])
		assert.NotZero(t, r.Size)
		assert.False(t, r.PubDate.IsZero())
		assert.Empty(t, r.Enclosures, "the link is the payload")
		assert.Regexp(t, `/file\.php\?id=\d+$`, r.CommentURL)
		byFormat[r.Title[strings.LastIndex(r.Title, "["):]]++
	}
	assert.Equal(t, map[string]int{"[EPUB]": 14, "[MOBI]": 7, "[PDF]": 3}, byFormat)

	first := rels[0]
	assert.Equal(t, "Andy Weir - Project Hail Mary (2021) [EPUB]", first.Title)
	assert.Equal(t, "Andy Weir", first.Author)
	u, err := url.Parse(first.Link)
	require.NoError(t, err)
	assert.Equal(t, "/ads.php", u.Path)
	assert.Equal(t, strings.TrimPrefix(first.GUID, "md5:"), u.Query().Get("md5"))
	frag, err := url.ParseQuery(u.Fragment)
	require.NoError(t, err)
	assert.Equal(t, "Andy Weir - Project Hail Mary (2021).epub", frag.Get("name"))
	assert.Empty(t, frag.Get("size"), "the page's \"9 MB\" is no size to hold a download to")
}

// builtinProfile is a built-in quality profile and the catalogue it reads.
func builtinProfile(t *testing.T, name string) (quality.Profile, *catalogue.Catalogue) {
	t.Helper()
	cat := catalogue.LoadedCatalogue()
	profiles, errs := quality.BuiltinProfiles(cat)
	require.Empty(t, errs)
	p, ok := profiles[name]
	require.True(t, ok, "built-in %s", name)
	return p, cat
}

// decide runs a search's answer through the projection every release takes
// (rss.ProjectRelease) and the decision a search makes of it.
func decide(t *testing.T, rels []torznab.Release, profile string, target decision.Target) []decision.Decision {
	t.Helper()
	p, cat := builtinProfile(t, profile)
	infos := releaseInfos(rels)
	// The profile's preference is between usenet and torrent, set here to
	// the one a library of usenet indexers has: a direct release loses
	// nothing to it (ADR-0031).
	p.PreferredProtocol = "usenet"
	o := decision.Options{ProtocolsEnabled: map[string]bool{string(commonv1.ProtocolDirect): true}}
	return decision.Evaluate(context.Background(), target, p, cat, infos, o)
}

// releaseInfos are rels as the projection every release takes hands them on.
func releaseInfos(rels []torznab.Release) []commonv1.ReleaseInfo {
	infos := make([]commonv1.ReleaseInfo, 0, len(rels))
	for _, r := range rels {
		infos = append(infos, rss.ProjectRelease(r, "libgen", string(commonv1.ProtocolDirect)).Info)
	}
	return infos
}

func approved(ds []decision.Decision) []decision.Decision {
	var out []decision.Decision
	for _, d := range ds {
		if d.Approved {
			out = append(out, d)
		}
	}
	return out
}

func TestLibgenBookReleasesAreDecidedAsAnyRelease(t *testing.T) {
	rels := libgenSearch(t, "search-weir.html", torznab.Query{
		Type: torznab.ModeSearch, Q: "Andy Weir Project Hail Mary", Categories: bookCategories,
	})
	for _, r := range rels {
		rel := rss.ProjectRelease(r, "libgen", string(commonv1.ProtocolDirect))
		assert.Equal(t, commonv1.MediaKindBook, rel.Kind, r.Title)
		assert.Equal(t, "Andy Weir", rel.Author, r.Title)
		assert.Equal(t, "Project Hail Mary", rel.ParsedTitle, r.Title)
		assert.Equal(t, commonv1.ProtocolDirect, rel.Info.Protocol)
		assert.Equal(t, []string{"English"}, rel.Info.IndexerLanguages)
		assert.Equal(t, r.Link, rel.Info.DownloadURL)
		assert.Empty(t, rel.Info.MagnetURL)
	}

	book := decision.Target{Kind: commonv1.MediaKindBook, Monitored: true, Available: true, Identity: decision.Identity{
		Titles: []string{"Project Hail Mary"}, Creators: []string{"Andy Weir"}, Year: 2021,
	}}
	ds := decide(t, rels, "ebook", book)
	require.Len(t, ds, len(rels))
	for _, d := range ds {
		assert.True(t, d.Approved, "%s: %v", d.Release.Title, d.Rejections)
		assert.True(t, d.Rank.PreferredProtocolMatch, "a direct release is not ranked below the preferred protocol")
	}

	// With no direct DownloadClient the protocol is not enabled, and every
	// release is refused for it: nothing is grabbed that nothing can fetch.
	p, cat := builtinProfile(t, "ebook")
	for _, d := range decision.Evaluate(context.Background(), book, p, cat, releaseInfos(rels),
		decision.Options{ProtocolsEnabled: map[string]bool{"usenet": true, "torrent": true}}) {
		assert.False(t, d.Approved, d.Release.Title)
	}

	other := book
	other.Identity = decision.Identity{Titles: []string{"The Martian"}, Creators: []string{"Andy Weir"}, Year: 2011}
	assert.Empty(t, approved(decide(t, rels, "ebook", other)), "another book by the author is not this one")
}

// The site lists 25 files a page whatever is asked: a query reads the pages
// that hold its hundred, and a file past the first page is offered and
// decided as any other. The pages are the three the site served for this
// query on 2026-12-30.
func TestLibgenOffersTheFilesPastTheSitesFirstPage(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/index.php" {
			http.NotFound(w, r)
			return
		}
		n := r.URL.Query().Get("page")
		if n == "" {
			n = "1"
		}
		asked = append(asked, n)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(libgenPage(t, "search-pages-"+n+".html"))
	}))
	t.Cleanup(srv.Close)
	c, err := idxclients.BuildLibgen(libgenSpec(srv.URL), nil, nil, nil)
	require.NoError(t, err)
	rels, err := c.Search(context.Background(), torznab.Query{
		Type: torznab.ModeSearch, Q: "Fyodor Dostoyevsky The Idiot", Categories: bookCategories, Limit: 100,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2", "3"}, asked)

	first, err := (&libgen.Client{Mirrors: []string{srv.URL}}).Search(context.Background(),
		libgen.Query{Text: "Fyodor Dostoyevsky The Idiot", PerPage: libgen.PageRows})
	require.NoError(t, err)
	onFirst := map[string]bool{}
	for _, f := range first {
		onFirst[idxclients.LibgenGUID(f.MD5)] = true
	}
	require.Len(t, onFirst, libgen.PageRows)

	book := decision.Target{Kind: commonv1.MediaKindBook, Monitored: true, Available: true, Identity: decision.Identity{
		Titles: []string{"The Idiot"}, Creators: []string{"Fyodor Dostoyevsky", "Dostoyevsky, Fyodor"},
	}}
	var past, pastApproved int
	for _, d := range decide(t, rels, "ebook", book) {
		if onFirst[d.Release.GUID] {
			continue
		}
		past++
		if d.Approved {
			pastApproved++
		}
	}
	assert.Greater(t, len(rels), past, "the first page's files are offered too")
	assert.Positive(t, past, "files past the first page are offered")
	assert.Positive(t, pastApproved, "and one of them is the book")
}

// The catalogue's rows are its contributors': an author cell holding the
// title, a title cell holding a whole series. The identity check every
// release meets is what keeps such a row from being taken for the book.
func TestLibgenRowsACataloguerFilledWronglyAreNotTakenForTheBook(t *testing.T) {
	rels := libgenSearch(t, "search-books.html", torznab.Query{
		Type: torznab.ModeSearch, Q: "J. K. Rowling Harry Potter and the Chamber of Secrets", Categories: bookCategories,
	})
	require.NotEmpty(t, rels)
	ds := decide(t, rels, "ebook", decision.Target{Kind: commonv1.MediaKindBook, Monitored: true, Available: true, Identity: decision.Identity{
		Titles: []string{"Harry Potter and the Chamber of Secrets"}, Creators: []string{"J. K. Rowling", "J.K. Rowling"},
	}})
	for _, d := range approved(ds) {
		assert.Contains(t, d.Release.Title, "Chamber of Secrets", "approved: %s", d.Release.Title)
		assert.NotContains(t, d.Release.Title, "Series Book 1-7")
		assert.NotContains(t, d.Release.Title, "Complete Harry Potter")
	}
	rejected := 0
	for _, d := range ds {
		if !d.Approved {
			rejected++
		}
	}
	assert.Positive(t, rejected, "the page's box sets and mis-filed rows")
}

func TestLibgenNamesAComicAsTheComicParserReadsIt(t *testing.T) {
	rels := libgenSearch(t, "search-comics.html", torznab.Query{
		Type: torznab.ModeSearch, Q: "saga", Categories: []newznab.CategoryID{newznab.CatBooksComics},
	})
	var titles []string
	for _, r := range rels {
		titles = append(titles, r.Title)
		assert.Equal(t, []newznab.CategoryID{newznab.CatBooksComics}, r.Categories)
		rel := rss.ProjectRelease(r, "libgen", string(commonv1.ProtocolDirect))
		assert.Equal(t, commonv1.MediaKindComic, rel.Kind, r.Title)
		assert.NotEmpty(t, rel.Issue, r.Title)
	}
	assert.Equal(t, []string{
		"Marvel Saga: Official History of Marvel Universe 001 (1985).cbz",
		"Marvel Saga: Official History of Marvel Universe 001 (1985).cbr",
		"Saga 025 (1978).pdf",
		"Saga d'Iron-Jaw (La) os 001 (1976).cbz",
	}, titles)

	// The French "Saga" of 1978 is the comic a search for it wants, and
	// Marvel's of 1985 is not.
	ds := decide(t, rels, "comic", decision.Target{Kind: commonv1.MediaKindIssue, Monitored: true, Available: true, Identity: decision.Identity{
		Titles: []string{"Saga"}, Year: 1978, Issue: "25",
	}})
	got := approved(ds)
	require.Len(t, got, 1)
	assert.Equal(t, "Saga 025 (1978).pdf", got[0].Release.Title)
}

func TestLibgenOffersNothingTheImporterCouldNotRead(t *testing.T) {
	// The library's audiobooks are archives of MP3s.
	var hits atomic.Int32
	srv := libgenSite(t, "search-audiobook.html", &hits)
	c, err := idxclients.BuildLibgen(libgenSpec(srv.URL), nil, nil, nil)
	require.NoError(t, err)

	rels, err := c.Search(context.Background(), torznab.Query{Type: torznab.ModeSearch, Q: "harry potter audiobook"})
	require.NoError(t, err)
	assert.Empty(t, rels, "a zip is no book")
	assert.EqualValues(t, 1, hits.Load())

	// A search for audio alone is for neither shelf, and asks nothing.
	rels, err = c.Search(context.Background(), torznab.Query{
		Type: torznab.ModeSearch, Q: "harry potter", Categories: []newznab.CategoryID{newznab.CatAudioAudiobook},
	})
	require.NoError(t, err)
	assert.Empty(t, rels)
	// Nor does a query with no text: the feed poll's, were one ever sent.
	rels, err = c.Search(context.Background(), torznab.Query{Type: torznab.ModeSearch, Categories: bookCategories})
	require.NoError(t, err)
	assert.Empty(t, rels)
	assert.EqualValues(t, 1, hits.Load(), "neither search reached the site")
}

func TestLibgenCapsPassTheSearchGates(t *testing.T) {
	caps := idxclients.LibgenCaps()
	assert.True(t, idxstatus.SupportsMode(caps, string(torznab.ModeSearch)))
	served := map[int32]bool{}
	for _, c := range caps.Categories {
		served[c.ID] = true
		for _, s := range c.Sub {
			served[s.ID] = true
		}
	}
	assert.True(t, served[int32(newznab.CatBooksEBook)], "the book search's category")
	assert.True(t, served[int32(newznab.CatBooksComics)], "the issue search's category")
	assert.False(t, served[int32(newznab.CatAudioAudiobook)], "an audiobook search does not ask the library")
}

// The x? top-level domains stand for the site's: ISO 3166's user-assigned
// codes, which are no country's and no top-level domain (pkg/libgen's
// home.html fixture).
func TestLibgenMirrors(t *testing.T) {
	unnamed := indexv1alpha1.IndexerSpec{BaseURL: "https://shelf.xc/", Libgen: &indexv1alpha1.LibgenSpec{}}
	t.Run("with none named and none found, the base URL alone", func(t *testing.T) {
		got, err := idxclients.LibgenMirrors(unnamed, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"https://shelf.xc"}, got, "no mirror is named in this tree")
	})
	t.Run("the mirrors the site named follow the base URL", func(t *testing.T) {
		got, err := idxclients.LibgenMirrors(unnamed, []string{"https://shelf.xa", "https://shelf.xc", "https://shelf.xb"})
		require.NoError(t, err)
		assert.Equal(t, []string{"https://shelf.xc", "https://shelf.xa", "https://shelf.xb"}, got, "the base URL asked once")
	})
	t.Run("a found mirror the base URL's page could not have named is not asked", func(t *testing.T) {
		got, err := idxclients.LibgenMirrors(unnamed, []string{
			"https://other.xa", "http://shelf.xa", "https://10.0.0.1", "https://kubernetes.default.svc", "shelf.xb", "https://shelf.xd",
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"https://shelf.xc", "https://shelf.xd"}, got)
	})
	t.Run("spec.libgen.mirrors is the whole list", func(t *testing.T) {
		got, err := idxclients.LibgenMirrors(indexv1alpha1.IndexerSpec{
			BaseURL: "https://shelf.xc",
			Libgen:  &indexv1alpha1.LibgenSpec{Mirrors: []string{"https://mirror.example/", "https://shelf.xc"}},
		}, []string{"https://shelf.xa"})
		require.NoError(t, err)
		assert.Equal(t, []string{"https://shelf.xc", "https://mirror.example"}, got, "what the site named is not asked")
	})
	t.Run("a base URL that is no address", func(t *testing.T) {
		_, err := idxclients.LibgenMirrors(indexv1alpha1.IndexerSpec{BaseURL: "ftp://shelf.xc", Libgen: &indexv1alpha1.LibgenSpec{}}, nil)
		require.Error(t, err)
	})
}

func TestLibgenFoundMirrors(t *testing.T) {
	unnamed := indexv1alpha1.IndexerSpec{BaseURL: "https://shelf.xc", Libgen: &indexv1alpha1.LibgenSpec{}}
	page := []string{"https://shelf.xa", "https://shelf.xb", "https://shelf.xc", "https://shelf.xd"}
	had := []string{"https://shelf.xa", "https://shelf.xe"}
	for name, tc := range map[string]struct {
		spec         indexv1alpha1.IndexerSpec
		had          []string
		mirror       string
		alternatives []string
		want         []string
	}{
		"the page's list, without the base URL": {unnamed, nil, "https://shelf.xc", page, []string{"https://shelf.xa", "https://shelf.xb", "https://shelf.xd"}},
		"the page's list replaces the one there is": {
			unnamed, had, "https://shelf.xc", page, []string{"https://shelf.xa", "https://shelf.xb", "https://shelf.xd"},
		},
		"the mirror that answered is kept, listed or not": {
			unnamed, had, "https://shelf.xe", page, []string{"https://shelf.xa", "https://shelf.xb", "https://shelf.xd", "https://shelf.xe"},
		},
		"a page that lists none leaves the list there is": {unnamed, had, "https://shelf.xc", nil, had},
		"a pass that probed nothing leaves it":            {unnamed, had, "", nil, had},
		"a spec that names its mirrors has none found": {
			indexv1alpha1.IndexerSpec{BaseURL: "https://shelf.xc", Libgen: &indexv1alpha1.LibgenSpec{Mirrors: []string{"https://shelf.xa"}}},
			had, "https://shelf.xc", page, nil,
		},
		"another source has none": {
			indexv1alpha1.IndexerSpec{BaseURL: "https://shelf.xc", Generic: &indexv1alpha1.GenericNewznab{}}, had, "", nil, nil,
		},
		"a base URL moved to another site keeps none of the old one's": {
			indexv1alpha1.IndexerSpec{BaseURL: "https://books.example", Libgen: &indexv1alpha1.LibgenSpec{}}, had, "", nil, nil,
		},
		"a base URL that is an address finds none": {
			indexv1alpha1.IndexerSpec{BaseURL: "http://127.0.0.1:8080", Libgen: &indexv1alpha1.LibgenSpec{}},
			nil, "http://127.0.0.1:8080", page, nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, idxclients.LibgenFoundMirrors(tc.spec, tc.had, tc.mirror, tc.alternatives))
		})
	}
	t.Run("no more than the status holds", func(t *testing.T) {
		var many []string
		for a := 'a'; a <= 'z'; a++ {
			many = append(many, "https://shelf.q"+string(a))
		}
		assert.Len(t, idxclients.LibgenFoundMirrors(unnamed, nil, "https://shelf.xc", many), libgen.MaxAlternatives)
	})
}

func TestLibgenManifestNamesTheFileAndEveryMirror(t *testing.T) {
	rels := libgenSearch(t, "search-weir.html", torznab.Query{
		Type: torznab.ModeSearch, Q: "Andy Weir Project Hail Mary", Categories: bookCategories,
	})
	rel := rss.ProjectRelease(rels[0], "libgen", string(commonv1.ProtocolDirect)).Info
	md5 := strings.TrimPrefix(rel.GUID, "md5:")
	spec := libgenSpec("https://shelf.xa", "https://shelf.xc")

	m, err := idxclients.LibgenManifest(spec, nil, rel.GUID, rel.DownloadURL)
	require.NoError(t, err)
	require.NoError(t, m.Validate())
	assert.Equal(t, "Andy Weir - Project Hail Mary (2021).epub", m.Name)
	assert.Equal(t, md5, m.MD5)
	assert.Zero(t, m.SizeBytes)
	assert.Equal(t, []manifest.Source{
		{URL: "https://shelf.xa/ads.php?md5=" + md5, Link: libgen.DownloadLinkPattern(md5)},
		{URL: "https://shelf.xc/ads.php?md5=" + md5, Link: libgen.DownloadLinkPattern(md5)},
	}, m.Sources)

	b, err := idxclients.EncodedLibgenManifest(&indexv1alpha1.Indexer{Spec: spec}, rel.GUID, rel.DownloadURL)
	require.NoError(t, err)
	back, err := manifest.Decode(b)
	require.NoError(t, err)
	assert.Equal(t, m, back)

	t.Run("an exact size rides in the link", func(t *testing.T) {
		link := idxclients.LibgenLink("https://shelf.xa", md5, "a book.epub", 1234567)
		m, err := idxclients.LibgenManifest(spec, nil, rel.GUID, link)
		require.NoError(t, err)
		assert.EqualValues(t, 1234567, m.SizeBytes)
		assert.Equal(t, "a book.epub", m.Name)
	})
	t.Run("a mirror the site named is a source too", func(t *testing.T) {
		idx := &indexv1alpha1.Indexer{
			Spec:   indexv1alpha1.IndexerSpec{BaseURL: "https://shelf.xc", Libgen: &indexv1alpha1.LibgenSpec{}},
			Status: indexv1alpha1.IndexerStatus{Mirrors: []string{"https://shelf.xa"}},
		}
		b, err := idxclients.EncodedLibgenManifest(idx, rel.GUID, idxclients.LibgenLink("https://shelf.xc", md5, "a book.epub", 0))
		require.NoError(t, err)
		m, err := manifest.Decode(b)
		require.NoError(t, err)
		assert.Equal(t, []manifest.Source{
			{URL: "https://shelf.xc/ads.php?md5=" + md5, Link: libgen.DownloadLinkPattern(md5)},
			{URL: "https://shelf.xa/ads.php?md5=" + md5, Link: libgen.DownloadLinkPattern(md5)},
		}, m.Sources, "the file can be fetched from it when the base URL does not answer")
	})
	t.Run("a release of another indexer", func(t *testing.T) {
		for _, c := range []struct{ guid, link string }{
			{"https://indexer.example/details/42", "https://indexer.example/get/42.nzb"},
			{rel.GUID, "https://shelf.xa/ads.php?md5=" + md5},                       // names no file
			{rel.GUID, "https://shelf.xa/ads.php?md5=" + md5 + "#name=..%2Fescape"}, // no path element
		} {
			_, err := idxclients.LibgenManifest(spec, nil, c.guid, c.link)
			require.ErrorIs(t, err, idxclients.ErrNotLibgenRelease, c.link)
		}
	})
}

func TestLibgenSourceResolution(t *testing.T) {
	spec := libgenSpec("https://shelf.xa")
	kind, err := idxclients.ResolveSource(spec)
	require.NoError(t, err)
	assert.Equal(t, idxclients.SourceLibgen, kind)
	assert.Equal(t, commonv1.ProtocolDirect, idxclients.ProtocolFor(kind, spec))
	assert.Equal(t, idxclients.PrivacyPublic, idxclients.PrivacyFor(kind, nil))
	assert.False(t, spec.PollsFeed(), "the library has no feed")

	both := spec
	both.Generic = &indexv1alpha1.GenericNewznab{Protocol: commonv1.ProtocolUsenet}
	_, err = idxclients.ResolveSource(both)
	require.Error(t, err)
}

// Every mirror is paced, not only the base URL's host: a mirror with no
// pace of its own would be asked at the limiter's default instead.
func TestApplyRateLimitPacesEveryLibgenMirror(t *testing.T) {
	lim := ratelimit.New(idxclients.DefaultLimiterConfig())
	spec := libgenSpec("https://shelf.xa", "https://shelf.xc")
	spec.RequestDelay = &metav1.Duration{} // 0s: do not pace
	idxclients.ApplyRateLimit(spec, nil, nil, lim, 0)
	for _, host := range []string{"shelf.xa", "shelf.xc"} {
		for i := range 3 {
			assert.True(t, lim.Allow(host), "%s, request %d", host, i)
		}
	}
	assert.True(t, lim.Allow("another.example"))
	assert.False(t, lim.Allow("another.example"), "a host with no pace of its own reads the default")

	// A mirror the site named is paced as one the spec names.
	found := indexv1alpha1.IndexerSpec{
		BaseURL: "https://shelf.xd", Libgen: &indexv1alpha1.LibgenSpec{}, RequestDelay: &metav1.Duration{},
	}
	assert.True(t, lim.Allow("shelf.xe"))
	assert.False(t, lim.Allow("shelf.xe"), "before the Indexer's pace is written")
	idxclients.ApplyRateLimit(found, []string{"https://shelf.xe"}, nil, lim, 0)
	for i := range 3 {
		assert.True(t, lim.Allow("shelf.xe"), "request %d", i)
	}
}
