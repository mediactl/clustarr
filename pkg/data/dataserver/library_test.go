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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// The library page is a query of the items (the stateless ui design,
// 2026-12-03): the service applies the view -- the sort, the preset, the
// custom conditions -- pages the cards, and answers the manifest, the A-Z
// bar and the filter's choices, so the ui holds and computes nothing over
// the library.

func (r *rig) film(name, title string, year int32, monitored bool, phase catalogv1.MoviePhase, size int64, codec string) {
	r.t.Helper()
	m := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       catalogv1.MovieSpec{TmdbID: int64(year), Monitored: ptr.To(monitored), QualityProfileRef: "hd", RootFolderRef: "movies"},
	}
	require.NoError(r.t, r.api.Create(r.t.Context(), m))
	r.status(m, func() {
		m.Status = catalogv1.MovieStatus{
			Phase: phase, HasFile: size > 0, FileSizeBytes: size, FileVideoCodec: codec,
			Metadata: &catalogv1.MovieMetadata{Title: title, Year: year},
		}
	})
}

func (r *rig) query(req *pb.QueryLibraryRequest) *pb.QueryLibraryResponse {
	r.t.Helper()
	resp, err := r.c.Library.QueryLibrary(r.t.Context(), req)
	require.NoError(r.t, err)
	return resp
}

func cardNames(cs []*pb.LibraryCard) []string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.GetName())
	}
	return out
}

func manifestNames(m []*pb.LibraryManifestEntry) []string {
	out := []string{}
	for _, e := range m {
		out = append(out, e.GetName())
	}
	return out
}

func TestTheLibraryPageIsAQueryOfItsItems(t *testing.T) {
	r := newRig(t, true, "", "")
	r.film("heat", "Heat", 1995, true, catalogv1.MoviePhaseTranscoded, 30_000_000_000, "hevc")
	r.film("alien", "Alien", 1979, true, catalogv1.MoviePhaseCutoffUnmet, 10_000_000_000, "h264")
	r.film("ronin", "Ronin", 1998, true, catalogv1.MoviePhaseWanted, 0, "")
	r.film("brazil", "Brazil", 1985, false, catalogv1.MoviePhaseUnmonitored, 0, "")

	// The default view: title order, a page at a time, the manifest of
	// every kept card and the A-Z bar.
	first := r.query(&pb.QueryLibraryRequest{Tab: "movies", PageSize: 2, IncludeManifest: true})
	assert.Equal(t, []string{"alien", "brazil"}, cardNames(first.GetCards()))
	assert.EqualValues(t, 4, first.GetTotal())
	assert.EqualValues(t, 4, first.GetKept())
	assert.Equal(t, []string{"alien", "brazil", "heat", "ronin"}, manifestNames(first.GetManifest()))
	var letters []string
	for _, j := range first.GetJumps() {
		letters = append(letters, j.GetLetter()+":"+j.GetName())
	}
	assert.Equal(t, []string{"A:alien", "B:brazil", "H:heat", "R:ronin"}, letters)
	require.NotEmpty(t, first.GetNextPageToken())
	second := r.query(&pb.QueryLibraryRequest{Tab: "movies", PageSize: 2, PageToken: first.GetNextPageToken()})
	assert.Equal(t, []string{"heat", "ronin"}, cardNames(second.GetCards()))
	assert.Empty(t, second.GetNextPageToken(), "the last page")

	// A card is what the page shows of it.
	heat := first.GetManifest()[2]
	assert.Equal(t, pb.MediaKind_MEDIA_KIND_MOVIE, heat.GetKind())
	alien := first.GetCards()[0]
	assert.Equal(t, "Alien", alien.GetTitle())
	assert.EqualValues(t, 1979, alien.GetYear())
	assert.Equal(t, "cutoff-unmet", alien.GetStatus())
	assert.Equal(t, "hd", alien.GetQualityProfile())
	assert.EqualValues(t, 1, alien.GetAvailability().GetHave())
	assert.True(t, alien.GetAvailability().GetCutoff())
	assert.Equal(t, first.GetManifest()[0].GetFingerprint(), alien.GetFingerprint())

	// A sort and a custom condition on the file's facts, which the movie's
	// status carries: no file is read.
	bySize := r.query(&pb.QueryLibraryRequest{
		Tab: "movies", Sort: "size", Descending: true, PageSize: 10,
		Conditions: []*pb.LibraryCondition{{Field: "videoCodec", Op: "in", Values: []string{"hevc", "h264"}}},
	})
	assert.Equal(t, []string{"heat", "alien"}, cardNames(bySize.GetCards()))
	assert.EqualValues(t, 2, bySize.GetKept())
	assert.Empty(t, bySize.GetJumps(), "no bar but in title order")

	// A preset: monitored, nothing on disk.
	missing := r.query(&pb.QueryLibraryRequest{Tab: "movies", Filter: "missing", IncludeManifest: true})
	assert.Equal(t, []string{"ronin"}, manifestNames(missing.GetManifest()))
	assert.Empty(t, missing.GetCards(), "a manifest alone asks for no page")

	// Named cards, in the order asked, whichever the view keeps.
	named := r.query(&pb.QueryLibraryRequest{Tab: "movies", Filter: "missing", Names: []string{"heat", "nope", "brazil"}})
	assert.Equal(t, []string{"heat", "brazil"}, cardNames(named.GetCards()))

	// The custom filter's choices: the values the tab's items carry, the
	// view's or not.
	facets := r.query(&pb.QueryLibraryRequest{Tab: "movies", Filter: "missing", Facets: []string{"videoCodec", "profile"}})
	require.Len(t, facets.GetFacets(), 2)
	assert.Equal(t, []string{"h264", "hevc"}, facets.GetFacets()[0].GetValues())
	assert.Equal(t, []string{"hd"}, facets.GetFacets()[1].GetValues())

	// A changed item's card changes; the others' fingerprints stand.
	var m catalogv1.Movie
	m.Name = "alien"
	r.status(&m, func() { m.Status.Metadata.Title = "Aliens" })
	after := r.query(&pb.QueryLibraryRequest{Tab: "movies", IncludeManifest: true})
	assert.Equal(t, []string{"alien", "brazil", "heat", "ronin"}, manifestNames(after.GetManifest()), "Aliens still files first")
	assert.NotEqual(t, first.GetManifest()[0].GetFingerprint(), after.GetManifest()[0].GetFingerprint(), "a changed title moves its card")
	for i := 1; i < 4; i++ {
		assert.Equal(t, first.GetManifest()[i].GetFingerprint(), after.GetManifest()[i].GetFingerprint())
	}

	// A word the tab does not know is refused.
	for _, req := range []*pb.QueryLibraryRequest{
		{Tab: "films"},
		{Tab: "movies", Sort: "network"},
		{Tab: "movies", Filter: "continuing"},
		{Tab: "movies", Conditions: []*pb.LibraryCondition{{Field: "network", Op: "contains", Values: []string{"x"}}}},
		{Tab: "movies", Facets: []string{"seriesType"}},
		{Tab: "movies", PageSize: 2, PageToken: "x"},
	} {
		_, err := r.c.Library.QueryLibrary(t.Context(), req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v: %v", req, err)
	}
}

// A series is carded on Anime while its root folder is an anime root, read
// at each query: a root folder made one moves its series though they do
// not change.
func TestASeriesIsCardedOnAnimeByItsRootFolder(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()
	root := func(name string, anime bool) *catalogv1.RootFolder {
		rf := &catalogv1.RootFolder{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Spec:       catalogv1.RootFolderSpec{Path: "/data/media/" + name, Kind: catalogv1.RootFolderKindSeries},
		}
		if anime {
			rf.Spec.Defaults.SeriesType = catalogv1.SeriesTypeAnime
		}
		require.NoError(t, r.api.Create(ctx, rf))
		return rf
	}
	tv := root("tv", false)
	root("anime", true)
	for _, s := range []struct{ name, title, root string }{{"wire", "The Wire", "tv"}, {"frieren", "Frieren", "anime"}} {
		series := &catalogv1.Series{
			ObjectMeta: metav1.ObjectMeta{Name: s.name, Namespace: ns},
			Spec:       catalogv1.SeriesSpec{TvdbID: 1, QualityProfileRef: "hd", RootFolderRef: s.root},
		}
		require.NoError(t, r.api.Create(ctx, series))
		r.status(series, func() { series.Status.Metadata = &catalogv1.SeriesMetadata{Title: s.title} })
	}
	tab := func(name string) []string {
		return manifestNames(r.query(&pb.QueryLibraryRequest{Tab: name, IncludeManifest: true}).GetManifest())
	}
	assert.Equal(t, []string{"wire"}, tab("tv"))
	assert.Equal(t, []string{"frieren"}, tab("anime"))

	r.get("tv", tv)
	tv.Spec.Defaults.SeriesType = catalogv1.SeriesTypeAnime
	require.NoError(t, r.api.Update(ctx, tv))
	assert.Empty(t, tab("tv"))
	assert.Equal(t, []string{"frieren", "wire"}, tab("anime"))
}

// The Books tab cards authors and the books no author holds: an author's
// book is carded under its author.
func TestTheBooksTabCardsAuthorsAndStandaloneBooks(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()
	author := &catalogv1.Author{
		ObjectMeta: metav1.ObjectMeta{Name: "le-guin", Namespace: ns},
		Spec:       catalogv1.AuthorSpec{OpenLibraryID: "OL1A", QualityProfileRef: "ebook", RootFolderRef: "books"},
	}
	require.NoError(t, r.api.Create(ctx, author))
	r.status(author, func() { author.Status.Metadata = &catalogv1.AuthorMetadata{Name: "Ursula K. Le Guin"} })
	book := func(name, title, owner string) {
		b := &catalogv1.Book{
			ObjectMeta: metav1.ObjectMeta{Name: strings.ToLower(name), Namespace: ns},
			Spec:       catalogv1.BookSpec{WorkID: name, QualityProfileRef: ptr.To("ebook"), RootFolderRef: ptr.To("books")},
		}
		if owner != "" {
			b.Spec.AuthorRef = ptr.To(owner)
		}
		require.NoError(t, r.api.Create(ctx, b))
		r.status(b, func() {
			b.Status.Metadata = &catalogv1.BookMetadata{Title: title}
			b.Status.HasFile = true
			b.Status.FileQuality = &commonv1.Quality{Name: "EPUB"}
		})
	}
	book("OL1W", "The Dispossessed", "le-guin")
	book("OL2W", "Dune", "")

	resp := r.query(&pb.QueryLibraryRequest{Tab: "books", PageSize: 10})
	assert.Equal(t, []string{"ol2w", "le-guin"}, cardNames(resp.GetCards()), "Dune, then Ursula K. Le Guin")
	assert.Equal(t, pb.MediaKind_MEDIA_KIND_BOOK, resp.GetCards()[0].GetKind())
	assert.Equal(t, pb.MediaKind_MEDIA_KIND_AUTHOR, resp.GetCards()[1].GetKind())
}

// An author is carded with the audiobooks while its root folder is an
// audiobook root (2026-12-13), read at each query as a series' anime root
// is: the author of an audiobook root is the audiobooks' artist, and an
// author of books stays on Books. Its page is read by name whichever tab
// it is on, and its audiobooks are the ones that name it: its card holds
// them, as an artist's holds its albums, so the tab shows the author and
// the audiobooks no author of the tab holds -- one naming none, and one
// naming an author of books. An audiobook under its author's card is
// still read by name, found by its title and known to be in the library.
func TestAnAuthorIsCardedWithTheAudiobooksByItsRootFolder(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()
	for name, kind := range map[string]catalogv1.RootFolderKind{"books": catalogv1.RootFolderKindBook, "audio": catalogv1.RootFolderKindAudiobook} {
		rf := &catalogv1.RootFolder{Spec: catalogv1.RootFolderSpec{Path: "/data/media/" + name, Kind: kind}}
		rf.Name, rf.Namespace = name, ns
		require.NoError(t, r.api.Create(ctx, rf))
	}
	author := func(name, display, root string, spec catalogv1.AuthorSpec) {
		spec.QualityProfileRef, spec.RootFolderRef = "any", root
		au := &catalogv1.Author{Spec: spec}
		au.Name, au.Namespace = name, ns
		require.NoError(t, r.api.Create(ctx, au))
		r.status(au, func() { au.Status.Metadata = &catalogv1.AuthorMetadata{Name: display} })
	}
	author("le-guin", "Ursula K. Le Guin", "books", catalogv1.AuthorSpec{OpenLibraryID: "OL1A"})
	author("rowling", "J.K. Rowling", "audio", catalogv1.AuthorSpec{ASIN: "B000AP9A6K"})
	audiobook := func(name, title, asin, owner string) {
		ab := &catalogv1.Audiobook{Spec: catalogv1.AudiobookSpec{ASIN: asin, QualityProfileRef: "any", RootFolderRef: "audio"}}
		ab.Name, ab.Namespace = name, ns
		if owner != "" {
			ab.Spec.AuthorRef = new(owner)
		}
		require.NoError(t, r.api.Create(ctx, ab))
		r.status(ab, func() { ab.Status.Metadata = &catalogv1.AudiobookMetadata{Title: title} })
	}
	audiobook("stone", "Harry Potter and the Sorcerer's Stone", "B0F14RPXHR", "rowling")
	audiobook("dune", "Dune", "B002V1OF70", "")
	audiobook("earthsea", "A Wizard of Earthsea", "B002V0QK4C", "le-guin")

	tab := func(name string) []string {
		return manifestNames(r.query(&pb.QueryLibraryRequest{Tab: name, IncludeManifest: true}).GetManifest())
	}
	assert.Equal(t, []string{"le-guin"}, tab("books"))
	assert.Equal(t, []string{"earthsea", "dune", "rowling"}, tab("audiobooks"),
		"A Wizard of Earthsea (its author is of books), Dune (no author), J.K. Rowling; Harry Potter is under her card")
	counts, err := r.c.Library.CountLibrary(ctx, &pb.CountLibraryRequest{})
	require.NoError(t, err)
	assert.EqualValues(t, 3, counts.GetTabs()["audiobooks"], "the tab counts its cards")

	audiobookRef := func(name string) *pb.LibraryItemRef {
		return &pb.LibraryItemRef{Kind: pb.MediaKind_MEDIA_KIND_AUDIOBOOK, Name: name}
	}
	filed, err := r.c.Library.GetLibraryItems(ctx, &pb.GetLibraryItemsRequest{Items: []*pb.LibraryItemRef{audiobookRef("stone")}, Neighbours: true})
	require.NoError(t, err)
	require.Len(t, filed.GetItems(), 1, "an audiobook under its author's card is read by name")
	assert.Equal(t, "rowling", filed.GetItems()[0].GetContainer())
	assert.Nil(t, filed.GetPrevious(), "it has no card, so no neighbours")
	assert.Nil(t, filed.GetNext())
	beside, err := r.c.Library.GetLibraryItems(ctx, &pb.GetLibraryItemsRequest{Items: []*pb.LibraryItemRef{audiobookRef("dune")}, Neighbours: true})
	require.NoError(t, err)
	assert.Equal(t, "earthsea", beside.GetPrevious().GetName())
	assert.Equal(t, "rowling", beside.GetNext().GetName(), "the card after Dune's is J.K. Rowling's, not Harry Potter's")
	held, err := r.c.Library.InLibrary(ctx, &pb.InLibraryRequest{Kind: pb.MediaKind_MEDIA_KIND_AUDIOBOOK, ProviderIds: []string{"asin:B0F14RPXHR"}})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"asin:B0F14RPXHR": "stone"}, held.GetItems(), "it is in the library")
	found, err := r.c.Library.FindLibrary(ctx, &pb.FindLibraryRequest{Tab: "audiobooks", Query: "sorcerer", Unmonitored: true})
	require.NoError(t, err)
	require.Len(t, found.GetItems(), 1, "it is found by its title")
	assert.Equal(t, "stone", found.GetItems()[0].GetName())

	got, err := r.c.Library.GetLibraryItems(ctx, &pb.GetLibraryItemsRequest{Items: []*pb.LibraryItemRef{
		{Kind: pb.MediaKind_MEDIA_KIND_AUTHOR, Name: "rowling"}, {Kind: pb.MediaKind_MEDIA_KIND_AUTHOR, Name: "le-guin"},
	}})
	require.NoError(t, err)
	require.Len(t, got.GetItems(), 2, "an author is read by name on whichever tab it is carded")
	assert.Equal(t, "audiobooks", got.GetItems()[0].GetTab())
	assert.Equal(t, "asin:B000AP9A6K", got.GetItems()[0].GetProviderId(), "known by the Audible id alone")
	assert.Equal(t, "books", got.GetItems()[1].GetTab())

	theirs, err := r.c.Audiobooks.ListAudiobooks(ctx, &pb.ListAudiobooksRequest{Author: "rowling"})
	require.NoError(t, err)
	require.Len(t, theirs.GetAudiobooks(), 1, "the audiobooks that name the author")
	assert.Equal(t, "stone", theirs.GetAudiobooks()[0].GetId())
	assert.Equal(t, "rowling", theirs.GetAudiobooks()[0].GetAuthor())
	every, err := r.c.Audiobooks.ListAudiobooks(ctx, &pb.ListAudiobooksRequest{})
	require.NoError(t, err)
	assert.Len(t, every.GetAudiobooks(), 3)

	read, err := r.c.Authors.GetAuthor(ctx, &pb.GetAuthorRequest{Id: "rowling"})
	require.NoError(t, err)
	assert.Equal(t, "B000AP9A6K", read.GetAsin())
	assert.Empty(t, read.GetOpenLibraryId())
}

// An item's pages, a bulk edit and a collection read items by name, with
// everything their cards know; the library root counts each tab; Add New
// asks which ids are held.
func TestItemsAreReadByNameCountedAndLookedUp(t *testing.T) {
	r := newRig(t, false, "", "")
	r.film("heat", "Heat", 1995, true, catalogv1.MoviePhaseTranscoded, 30_000_000_000, "hevc")
	r.film("alien", "Alien", 1979, true, catalogv1.MoviePhaseCutoffUnmet, 10_000_000_000, "h264")
	r.film("ronin", "Ronin", 1998, true, catalogv1.MoviePhaseWanted, 0, "")
	ctx := t.Context()
	movie := func(name string) *pb.LibraryItemRef {
		return &pb.LibraryItemRef{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, Name: name}
	}

	got, err := r.c.Library.GetLibraryItems(ctx, &pb.GetLibraryItemsRequest{Items: []*pb.LibraryItemRef{movie("ronin"), movie("nope"), movie("heat")}})
	require.NoError(t, err)
	require.Len(t, got.GetItems(), 2, "a name the library does not hold is left out")
	assert.Equal(t, "ronin", got.GetItems()[0].GetName())
	heat := got.GetItems()[1]
	assert.Equal(t, "Heat", heat.GetTitle())
	assert.EqualValues(t, 30_000_000_000, heat.GetSizeBytes())
	assert.Equal(t, "hevc", heat.GetVideoCodec())
	assert.Equal(t, "1995", heat.GetProviderId())
	assert.Nil(t, got.GetPrevious(), "neighbours only when asked")

	one, err := r.c.Library.GetLibraryItems(ctx, &pb.GetLibraryItemsRequest{Items: []*pb.LibraryItemRef{movie("heat")}, Neighbours: true})
	require.NoError(t, err)
	assert.Equal(t, "alien", one.GetPrevious().GetName(), "the title before it on its tab")
	assert.Equal(t, "ronin", one.GetNext().GetName())
	first, err := r.c.Library.GetLibraryItems(ctx, &pb.GetLibraryItemsRequest{Items: []*pb.LibraryItemRef{movie("alien")}, Neighbours: true})
	require.NoError(t, err)
	assert.Nil(t, first.GetPrevious(), "the first has none before it")
	_, err = r.c.Library.GetLibraryItems(ctx, &pb.GetLibraryItemsRequest{Items: []*pb.LibraryItemRef{movie("alien"), movie("heat")}, Neighbours: true})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	counts, err := r.c.Library.CountLibrary(ctx, &pb.CountLibraryRequest{})
	require.NoError(t, err)
	assert.EqualValues(t, 3, counts.GetTabs()["movies"])
	assert.EqualValues(t, 0, counts.GetTabs()["tv"])

	held, err := r.c.Library.InLibrary(ctx, &pb.InLibraryRequest{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, ProviderIds: []string{"1995", "603"}})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"1995": "heat"}, held.GetItems())
}

// The find box finds by title, or by a provider's id, on a tab or across
// them; an unmonitored item only when asked, and answered as it is.
func TestTheFindBoxIsTheServices(t *testing.T) {
	r := newRig(t, false, "", "")
	r.film("heat", "Heat", 1995, true, catalogv1.MoviePhaseTranscoded, 1, "hevc")
	r.film("heathers", "Heathers", 1988, false, catalogv1.MoviePhaseUnmonitored, 0, "")
	r.film("alien", "Alien", 1979, true, catalogv1.MoviePhaseWanted, 0, "")
	ctx := t.Context()
	find := func(req *pb.FindLibraryRequest) []string {
		t.Helper()
		resp, err := r.c.Library.FindLibrary(ctx, req)
		require.NoError(t, err)
		var out []string
		for _, it := range resp.GetItems() {
			out = append(out, it.GetName())
		}
		return out
	}
	assert.Equal(t, []string{"heat"}, find(&pb.FindLibraryRequest{Query: "hea"}), "an unmonitored item is not found")
	assert.Equal(t, []string{"heat", "heathers"}, find(&pb.FindLibraryRequest{Tab: "movies", Query: "hea", Unmonitored: true}))
	assert.Equal(t, []string{"alien"}, find(&pb.FindLibraryRequest{Query: "tmdb:1979"}))
	assert.Empty(t, find(&pb.FindLibraryRequest{Tab: "tv", Query: "hea"}))
	assert.Empty(t, find(&pb.FindLibraryRequest{Query: "hea", Kinds: []pb.MediaKind{pb.MediaKind_MEDIA_KIND_SERIES}}))
	resp, err := r.c.Library.FindLibrary(ctx, &pb.FindLibraryRequest{Query: "heathers", Unmonitored: true})
	require.NoError(t, err)
	require.Len(t, resp.GetItems(), 1)
	assert.False(t, resp.GetItems()[0].GetMonitored(), "found as if monitored, answered as it is")
}
