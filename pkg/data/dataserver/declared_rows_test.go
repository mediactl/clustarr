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

package dataserver_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	libstore "github.com/mediactl/clustarr/pkg/library"
)

// ADR-0030 moves the declared item kinds -- Movie, Series, Artist, Author
// and Comic -- from custom resources into rows of the library store. Every
// read of a whole item kind goes through one helper (eachItem), which
// reads the manager's cache while a kind is a custom resource and the
// store's rows once it is one, so the service answers alike either way.
// Until the flip, the test makes the five rows itself: it adds their CRDs
// to the store's kinds, and the manager's client (readwrite) then keeps
// them as rows.

// declaredCRDs are the five kinds' CRD files, as make manifests writes them.
var declaredCRDs = []string{"movies", "series", "artists", "authors", "comics"}

// schemasWithTheDeclared are the build's library kinds and the five.
func schemasWithTheDeclared(t *testing.T) libstore.Schemas {
	t.Helper()
	out, err := libstore.Embedded()
	require.NoError(t, err)
	for _, plural := range declaredCRDs {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "config", "crd", "bases", "catalog.clustarr.io_"+plural+".yaml"))
		require.NoError(t, err)
		sch, err := libstore.NewSchema(raw)
		require.NoError(t, err, plural)
		out[sch.GVK.GroupKind()] = sch
	}
	return out
}

func TestTheDeclaredKindsReadAlikeAsRows(t *testing.T) {
	for _, mode := range []struct {
		name string
		rows bool
	}{{"custom resources", false}, {"rows", true}} {
		t.Run(mode.name, func(t *testing.T) {
			var schemas libstore.Schemas
			if mode.rows {
				schemas = schemasWithTheDeclared(t)
			}
			r := newRigOf(t, true, schemas, nil, "", "")
			ctx := t.Context()
			r.declaredLibrary()

			// The five are kept where the mode says.
			var movies catalogv1.MovieList
			require.NoError(t, r.kube.List(ctx, &movies))
			if mode.rows {
				assert.Empty(t, movies.Items, "a row is not on the apiserver")
			} else {
				assert.Len(t, movies.Items, 1)
			}

			// The library page: each kind carded on its tab.
			for tab, want := range map[string][]string{
				"movies": {"heat"}, "tv": {"wire"}, "music": {"miles"}, "books": {"austen"}, "comics": {"saga"},
			} {
				assert.Equal(t, want, cardNames(r.query(&pb.QueryLibraryRequest{Tab: tab, PageSize: 10}).GetCards()), tab)
			}

			// The posters: the movie's and the series', by their uids.
			var heat catalogv1.Movie
			var wire catalogv1.Series
			r.get("heat", &heat)
			r.get("wire", &wire)
			posters, err := r.c.Lookup.ListPosters(ctx, &pb.ListPostersRequest{})
			require.NoError(t, err)
			var uids []string
			for _, p := range posters.GetPosters() {
				uids = append(uids, p.GetUid())
			}
			want := []string{string(heat.UID), string(wire.UID)}
			slices.Sort(want)
			assert.Equal(t, want, uids)

			// The audiobooks no author holds: the one whose reference names
			// an author is held.
			unlinked, err := r.c.Lookup.ListUnlinkedAudiobooks(ctx, &pb.ListUnlinkedAudiobooksRequest{})
			require.NoError(t, err)
			var authors []string
			for _, a := range unlinked.GetAuthors() {
				authors = append(authors, a.GetName())
			}
			assert.Equal(t, []string{"Frank Herbert"}, authors)

			// The grabs: the movie's and the series'.
			active := r.activity(page(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_ACTIVE, 0, 10)).GetLists()[0].GetDownloads()
			var grabs []string
			for _, d := range active {
				grabs = append(grabs, d.GetDownload().GetId())
			}
			assert.Equal(t, []string{"wire-pack", "heat-new"}, grabs, "the oldest grab first")

			// What the scans could not attribute, less the artist's folder.
			unmatched, err := r.c.Activity.ListUnmatched(ctx, &pb.ListUnmatchedRequest{})
			require.NoError(t, err)
			var paths []string
			for _, e := range unmatched.GetEntries() {
				paths = append(paths, e.GetFile().GetPath())
			}
			assert.Equal(t, []string{"Coltrane"}, paths, "Miles Davis's folder is held")
		})
	}
}

// declaredLibrary plants one of each declared kind, with what the pages
// read of it, an audiobook held by the author and one held by none, and a
// scan of the music root with a folder the artist holds.
func (r *rig) declaredLibrary() {
	r.t.Helper()
	ctx := r.t.Context()
	downloading := func(id string, minute int) catalogv1.DownloadEntry {
		g := grab(id, id, commonv1.DownloadPhaseDownloading)
		g.GrabbedAt = *at(minute)
		return g
	}
	for _, rf := range []struct {
		name string
		kind catalogv1.RootFolderKind
	}{{"movies", catalogv1.RootFolderKindMovie}, {"tv", catalogv1.RootFolderKindSeries}, {"music", catalogv1.RootFolderKindMusic}, {"books", catalogv1.RootFolderKindBook}, {"comics", catalogv1.RootFolderKindComic}, {"audiobooks", catalogv1.RootFolderKindAudiobook}} {
		require.NoError(r.t, r.api.Create(ctx, &catalogv1.RootFolder{
			Name: rf.name, Namespace: ns,
			Spec: catalogv1.RootFolderSpec{Path: "/data/media/" + rf.name, Kind: rf.kind},
		}))
	}

	movie := &catalogv1.Movie{
		Name: "heat", Namespace: ns,
		Spec: catalogv1.MovieSpec{TmdbID: 949, Monitored: new(true), QualityProfileRef: "hd", RootFolderRef: "movies"},
	}
	require.NoError(r.t, r.api.Create(ctx, movie))
	r.status(movie, func() {
		movie.Status.Metadata = &catalogv1.MovieMetadata{Title: "Heat", Year: 1995}
		movie.Status.Downloads = []catalogv1.DownloadEntry{downloading("heat-new", 7)}
	})

	series := &catalogv1.Series{
		Name: "wire", Namespace: ns,
		Spec: catalogv1.SeriesSpec{TvdbID: 79126, Monitored: new(true), QualityProfileRef: "hd", RootFolderRef: "tv"},
	}
	require.NoError(r.t, r.api.Create(ctx, series))
	r.status(series, func() {
		series.Status.Metadata = &catalogv1.SeriesMetadata{Title: "The Wire"}
		series.Status.Downloads = []catalogv1.DownloadEntry{downloading("wire-pack", 2)}
	})

	artist := &catalogv1.Artist{
		Name: "miles", Namespace: ns,
		Spec: catalogv1.ArtistSpec{MusicBrainzID: "561d854a-6a28-4aa7-8c99-323e6ce46c2a", QualityProfileRef: "lossless", RootFolderRef: "music", Folder: new("Miles Davis")},
	}
	require.NoError(r.t, r.api.Create(ctx, artist))
	r.status(artist, func() {
		artist.Status.Metadata = &catalogv1.ArtistMetadata{Name: "Miles Davis", SortName: "Davis, Miles"}
	})

	author := &catalogv1.Author{
		Name: "austen", Namespace: ns,
		Spec: catalogv1.AuthorSpec{OpenLibraryID: "OL21594A", QualityProfileRef: "ebook", RootFolderRef: "books"},
	}
	require.NoError(r.t, r.api.Create(ctx, author))
	r.status(author, func() { author.Status.Metadata = &catalogv1.AuthorMetadata{Name: "Jane Austen"} })

	comic := &catalogv1.Comic{
		Name: "saga", Namespace: ns,
		Spec: catalogv1.ComicSpec{Source: catalogv1.ComicSourceComicVine, SourceID: "49901", QualityProfileRef: "comics", RootFolderRef: "comics"},
	}
	require.NoError(r.t, r.api.Create(ctx, comic))
	r.status(comic, func() { comic.Status.Metadata = &catalogv1.ComicMetadata{Title: "Saga", Year: 2012} })

	for _, b := range []struct {
		asin, title, author string
		ref                 *string
	}{
		{"B0000001", "Dune", "Frank Herbert", nil},
		{"B0000002", "Emma", "Jane Austen", new("austen")},
	} {
		ab := &catalogv1.Audiobook{
			Name: b.asin, Namespace: ns,
			Spec: catalogv1.AudiobookSpec{ASIN: b.asin, AuthorRef: b.ref, QualityProfileRef: "audio", RootFolderRef: "audiobooks"},
		}
		require.NoError(r.t, r.api.Create(ctx, ab))
		r.status(ab, func() {
			ab.Status.Metadata = &catalogv1.AudiobookMetadata{Title: b.title, Authors: []catalogv1.NamedRef{{Name: b.author}}}
		})
	}

	scan := &catalogv1.LibraryScan{
		Name: "music-scan", Namespace: ns,
		Spec: catalogv1.LibraryScanSpec{RootFolderRef: "music"},
	}
	require.NoError(r.t, r.api.Create(ctx, scan))
	r.status(scan, func() {
		scan.Status.Unmatched = []catalogv1.UnmatchedFile{
			{Path: "Miles Davis", Reason: "unidentified", Folder: true, SeenAt: *at(9)},
			{Path: "Coltrane", Reason: "unidentified", Folder: true, SeenAt: *at(5)},
		}
	})
}

// TestNoWholeItemKindIsReadFromTheCacheButByEachItem holds the flip's
// precondition for the service: Cached, which refuses a row, is called
// only by eachItem (which asks InStore first) and for the settings kinds
// that stay custom resources.
func TestNoWholeItemKindIsReadFromTheCacheButByEachItem(t *testing.T) {
	settings := []string{"rootFolderKind", "libraryScanKind"}
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	fset := token.NewFileSet()
	var calls int
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		require.NoError(t, err)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Cached" || len(call.Args) < 2 {
					return true
				}
				calls++
				if fn.Name.Name == "eachItem" {
					return true
				}
				kind, _ := call.Args[1].(*ast.Ident)
				if kind == nil || !slices.Contains(settings, kind.Name) {
					t.Errorf("%s: %s reads a kind from the cache directly (%s): an item kind is read by eachItem, which reads a row from the store",
						fset.Position(call.Pos()), fn.Name.Name, written(call.Args[1]))
				}
				return true
			})
		}
	}
	assert.Positive(t, calls, "the scan found the cache's reads")
}

// written names an argument as written, for a message.
func written(e ast.Expr) string {
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	if sel, ok := e.(*ast.SelectorExpr); ok {
		return written(sel.X) + "." + sel.Sel.Name
	}
	return "an expression"
}
