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

package projection_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/projection"
)

// artworkEntry is a minimal, valid status.artwork entry for t, standing in
// for what the metadata gateway would have written (app/catalog/metadata/artwork).
func artworkEntry(t catalogv1.ImageType, digest string) catalogv1.ArtworkEntry {
	return catalogv1.ArtworkEntry{
		Type: t, Source: catalogv1.ArtworkSourceProvider,
		SourceURL: "https://img.example/" + digest, Digest: digest, SizeBytes: 1,
		UpdatedAt: metav1.Now(),
	}
}

// The library page's cards (spec 2026-09-23-library-page-design): every
// parent kind lands in one tab, carries the [projection.ArtURL] its
// status.artwork poster entry resolves to (and nothing when there is none,
// or no artwork yet), its year and its quality profile -- all read off the
// real API objects, never off a hand-shaped LibraryItem.
func TestLibraryProjectionPutsEveryParentInATabWithArtYearAndProfile(t *testing.T) {
	movie := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "arrival", Namespace: "default", UID: "arrival-uid"},
		Spec:       catalogv1.MovieSpec{TmdbID: 329865, QualityProfileRef: "hd-bluray-web", RootFolderRef: "movies"},
		Status: catalogv1.MovieStatus{
			Metadata: &catalogv1.MovieMetadata{Title: "Arrival", Year: 2016},
			Artwork: []catalogv1.ArtworkEntry{
				artworkEntry(catalogv1.ImageTypeFanart, "arrival-fanart"),
				artworkEntry(catalogv1.ImageTypePoster, "arrival-poster"),
			},
		},
	}
	series := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "andor", Namespace: "default", UID: "andor-uid"},
		Spec:       catalogv1.SeriesSpec{TvdbID: 393189, QualityProfileRef: "web-1080p", RootFolderRef: "tv"},
		Status: catalogv1.SeriesStatus{
			Metadata: &catalogv1.SeriesMetadata{Title: "Andor", Year: 2022},
			Artwork:  []catalogv1.ArtworkEntry{artworkEntry(catalogv1.ImageTypeFanart, "andor-fanart")},
		},
	}
	pending := &catalogv1.Series{ // no metadata yet: no poster, no year
		ObjectMeta: metav1.ObjectMeta{Name: "pending", Namespace: "default", UID: "pending-uid"},
		Spec:       catalogv1.SeriesSpec{TvdbID: 1, QualityProfileRef: "web-1080p", RootFolderRef: "tv"},
	}
	artist := &catalogv1.Artist{
		ObjectMeta: metav1.ObjectMeta{Name: "bjork", Namespace: "default", UID: "bjork-uid"},
		Spec:       catalogv1.ArtistSpec{QualityProfileRef: "music-lossless"},
		Status: catalogv1.ArtistStatus{
			Metadata: &catalogv1.ArtistMetadata{Name: "Björk"},
			Artwork:  []catalogv1.ArtworkEntry{artworkEntry(catalogv1.ImageTypePoster, "bjork-poster")},
		},
	}
	author := &catalogv1.Author{
		ObjectMeta: metav1.ObjectMeta{Name: "le-guin", Namespace: "default", UID: "le-guin-uid"},
		Spec:       catalogv1.AuthorSpec{QualityProfileRef: "ebook"},
		Status:     catalogv1.AuthorStatus{Metadata: &catalogv1.AuthorMetadata{Name: "Ursula K. Le Guin"}},
	}
	standalone := &catalogv1.Book{ // no authorRef: its own parent
		ObjectMeta: metav1.ObjectMeta{Name: "lone-book", Namespace: "default", UID: "lone-book-uid"},
		Spec:       catalogv1.BookSpec{QualityProfileRef: new("ebook")},
		Status:     catalogv1.BookStatus{Metadata: &catalogv1.BookMetadata{Title: "Lone Book"}},
	}
	owned := &catalogv1.Book{ // an author's child
		ObjectMeta: metav1.ObjectMeta{Name: "dispossessed", Namespace: "default", UID: "dispossessed-uid"},
		Spec:       catalogv1.BookSpec{AuthorRef: new("le-guin"), QualityProfileRef: ptr.To("ebook")},
		Status:     catalogv1.BookStatus{Metadata: &catalogv1.BookMetadata{Title: "The Dispossessed"}},
	}
	audiobook := &catalogv1.Audiobook{
		ObjectMeta: metav1.ObjectMeta{Name: "dune-audio", Namespace: "default", UID: "dune-audio-uid"},
		Spec:       catalogv1.AudiobookSpec{QualityProfileRef: "audiobook"},
		// Released half an hour into New Year's Day, UTC: the card's year is
		// 2021 wherever the replica runs (CLAUDE.md's metav1.Time gotcha).
		Status: catalogv1.AudiobookStatus{Metadata: &catalogv1.AudiobookMetadata{
			Title: "Dune", ReleaseDate: &metav1.Time{Time: time.Date(2021, 1, 1, 0, 30, 0, 0, time.UTC)},
		}},
	}
	comic := &catalogv1.Comic{
		ObjectMeta: metav1.ObjectMeta{Name: "saga", Namespace: "default", UID: "saga-uid"},
		Spec:       catalogv1.ComicSpec{QualityProfileRef: "comic"},
		Status:     catalogv1.ComicStatus{Metadata: &catalogv1.ComicMetadata{Title: "Saga", Year: 2012}},
	}
	episode := &catalogv1.Episode{
		ObjectMeta: metav1.ObjectMeta{Name: "andor-s01e01", Namespace: "default", UID: "andor-s01e01-uid"},
		Spec:       catalogv1.EpisodeSpec{SeriesRef: "andor", SeasonNumber: 1, EpisodeNumber: 1},
	}

	fakeClient := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(movie, series, pending, artist, author, standalone, owned, audiobook, comic, episode).Build()
	proj := projectionOver(t, fakeClient, "default", time.Hour)
	ctx := t.Context()
	go func() { _ = proj.Run(ctx) }()

	var items []projection.LibraryItem
	require.Eventually(t, func() bool {
		items = proj.Library(ctx)
		return len(items) == 8
	}, 2*time.Second, 10*time.Millisecond, "eight parents: the owned book and the episode are children")
	byName := map[string]projection.LibraryItem{}
	for _, it := range items {
		byName[it.Ref.Name] = it
	}

	m := byName["arrival"]
	require.Equal(t, projection.TabMovies, m.Tab)
	require.Equal(t, projection.ArtPath(string(mediakind.Movie), "arrival-uid", projection.ImagePoster, "arrival-poster"),
		m.Poster, "the poster entry, not the fanart one")
	require.NotContains(t, m.Poster, "http://")
	require.NotContains(t, m.Poster, "https://")
	require.EqualValues(t, 2016, m.Year)
	require.Equal(t, "hd-bluray-web", m.QualityProfileRef)

	s := byName["andor"]
	require.Equal(t, projection.TabTV, s.Tab)
	require.Empty(t, s.Poster, "fanart is not a poster")
	require.EqualValues(t, 2022, s.Year)
	require.Equal(t, "web-1080p", s.QualityProfileRef)
	require.Empty(t, byName["pending"].Poster)
	require.Zero(t, byName["pending"].Year)

	require.Equal(t, projection.TabMusic, byName["bjork"].Tab)
	require.Equal(t, projection.ArtPath(string(mediakind.Artist), "bjork-uid", projection.ImagePoster, "bjork-poster"),
		byName["bjork"].Poster)
	require.Equal(t, "music-lossless", byName["bjork"].QualityProfileRef)
	require.Zero(t, byName["bjork"].Year, "an artist's card reads no year (2026-11-10 design §9.1)")
	// The six tabs (design D1): an author and a standalone book on Books, a
	// comic on Comics, an audiobook on Audiobooks.
	for _, name := range []string{"le-guin", "lone-book"} {
		require.Equal(t, projection.TabBooks, byName[name].Tab, name)
	}
	require.Zero(t, byName["le-guin"].Year, "an author's card reads no year")
	require.Equal(t, projection.TabComics, byName["saga"].Tab)
	require.EqualValues(t, 2012, byName["saga"].Year, "a comic's card reads its start year")
	require.Equal(t, projection.TabAudiobooks, byName["dune-audio"].Tab)
	require.EqualValues(t, 2021, byName["dune-audio"].Year, "an audiobook's card reads its release year")

	tv := projection.ForTab(items, projection.TabTV)
	require.Len(t, tv, 2)
	for _, it := range tv {
		require.Equal(t, projection.TabTV, it.Tab)
	}
	require.Len(t, projection.ForTab(items, projection.TabBooks), 2)
	require.Len(t, projection.ForTab(items, projection.TabComics), 1)
	require.Len(t, projection.ForTab(items, projection.TabAudiobooks), 1)
}

// The tab in a URL is untrusted input: the seven tabs parse (2026-11-10
// design D1; Anime since the 2026-11-25 anime library design), in the order
// the page lists them, and anything else is refused rather than treated as
// an empty tab.
func TestParseTabAcceptsTheSevenTabsOnly(t *testing.T) {
	require.Equal(t, []projection.Tab{
		projection.TabMovies, projection.TabTV, projection.TabAnime, projection.TabMusic,
		projection.TabBooks, projection.TabComics, projection.TabAudiobooks,
	}, projection.Tabs())
	for _, tab := range projection.Tabs() {
		got, ok := projection.ParseTab(string(tab))
		require.True(t, ok, tab)
		require.Equal(t, tab, got)
	}
	for _, bad := range []string{"", "series", "TV", "movies/", "comic", "audiobook"} {
		_, ok := projection.ParseTab(bad)
		require.False(t, ok, bad)
	}
}

// TestEveryRootFolderIsOnOneTab: every RootFolder belongs to exactly one
// tab, so the page's Rescan reaches every folder and no folder twice, and
// Add New offers each folder once. A kind's folders are its tab's (2026-11-10
// design D1), but a series folder is TV's or Anime's by whether it is an
// anime root (2026-11-25 anime library design §1, §5).
func TestEveryRootFolderIsOnOneTab(t *testing.T) {
	folder := func(kind catalogv1.RootFolderKind, typ catalogv1.SeriesType) *catalogv1.RootFolder {
		rf := &catalogv1.RootFolder{Spec: catalogv1.RootFolderSpec{Kind: kind}}
		rf.Spec.Defaults.SeriesType = typ
		return rf
	}
	for name, tc := range map[string]struct {
		rf   *catalogv1.RootFolder
		want projection.Tab
	}{
		"movies":            {folder(catalogv1.RootFolderKindMovie, ""), projection.TabMovies},
		"a TV root":         {folder(catalogv1.RootFolderKindSeries, catalogv1.SeriesTypeStandard), projection.TabTV},
		"a root unset":      {folder(catalogv1.RootFolderKindSeries, ""), projection.TabTV},
		"a daily root":      {folder(catalogv1.RootFolderKindSeries, catalogv1.SeriesTypeDaily), projection.TabTV},
		"an anime root":     {folder(catalogv1.RootFolderKindSeries, catalogv1.SeriesTypeAnime), projection.TabAnime},
		"music":             {folder(catalogv1.RootFolderKindMusic, ""), projection.TabMusic},
		"books":             {folder(catalogv1.RootFolderKindBook, ""), projection.TabBooks},
		"audiobooks":        {folder(catalogv1.RootFolderKindAudiobook, ""), projection.TabAudiobooks},
		"comics":            {folder(catalogv1.RootFolderKindComic, ""), projection.TabComics},
		"a film root typed": {folder(catalogv1.RootFolderKindMovie, catalogv1.SeriesTypeAnime), projection.TabMovies},
	} {
		var on []projection.Tab
		for _, tab := range projection.Tabs() {
			if projection.OnTab(mapping.RootFolders.Message(tc.rf), tab) {
				on = append(on, tab)
			}
		}
		require.Equal(t, []projection.Tab{tc.want}, on, name)
	}
}

// A Series is carded on Anime when the root folder it is stored under is an
// anime root, and on TV otherwise -- whatever its own series type says, so
// the page divides the library where Plex's two show libraries, which are
// folders, do. Until the existing anime are moved they sit under the TV
// root with type anime, and show on TV, where the move finds them. A root
// folder of the same name in another namespace decides nothing here.
func TestASeriesIsCardedByItsRootFolder(t *testing.T) {
	root := func(ns, name string, typ catalogv1.SeriesType) *catalogv1.RootFolder {
		rf := &catalogv1.RootFolder{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Spec:       catalogv1.RootFolderSpec{Kind: catalogv1.RootFolderKindSeries, Path: "/data/media/" + name},
		}
		rf.Spec.Defaults.SeriesType = typ
		return rf
	}
	series := func(ns, name, rootFolder string, typ catalogv1.SeriesType) *catalogv1.Series {
		return &catalogv1.Series{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID(ns + "-" + name)},
			Spec:       catalogv1.SeriesSpec{TvdbID: 1, QualityProfileRef: "q", RootFolderRef: rootFolder, SeriesType: typ},
		}
	}
	fakeClient := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(
		root("default", "tv", catalogv1.SeriesTypeStandard),
		root("default", "anime", catalogv1.SeriesTypeAnime),
		root("other", "anime", catalogv1.SeriesTypeStandard),
		series("default", "frieren", "anime", catalogv1.SeriesTypeAnime),
		series("default", "andor", "tv", catalogv1.SeriesTypeStandard),
		series("default", "not-moved-yet", "tv", catalogv1.SeriesTypeAnime),
		series("other", "elsewhere", "anime", catalogv1.SeriesTypeStandard),
	).Build()
	proj := projectionOver(t, fakeClient, "default", time.Hour)
	ctx := t.Context()
	go func() { _ = proj.Run(ctx) }()
	var items []projection.LibraryItem
	require.Eventually(t, func() bool {
		items = proj.Library(ctx)
		return len(items) == 3
	}, 5*time.Second, 5*time.Millisecond)

	// The ui is one namespace's: another's series and its root folders are
	// on no page of it.
	tabOf := map[string]projection.Tab{}
	for _, it := range items {
		tabOf[it.Ref.Name] = it.Tab
	}
	require.Equal(t, map[string]projection.Tab{
		"frieren":       projection.TabAnime,
		"andor":         projection.TabTV,
		"not-moved-yet": projection.TabTV,
	}, tabOf)
	require.Len(t, projection.ForTab(items, projection.TabAnime), 1)
	require.Len(t, projection.ForTab(items, projection.TabTV), 2)
}

// TestLibraryItemsCarryTheirProviderID: Add New marks a search hit already
// in the library by this id (2026-09-29), and the typeahead's prefixed
// queries match it (2026-11-10 design §9.1): a comic's is its source and
// source id, an audiobook's its ASIN under "asin:", a standalone book's
// its Open Library work under "olid:", and an item with no id yet carries
// none, never a bare prefix.
func TestLibraryItemsCarryTheirProviderID(t *testing.T) {
	objs := []client.Object{
		&catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: "media", UID: "heat-uid"}, Spec: catalogv1.MovieSpec{TmdbID: 949}},
		&catalogv1.Series{ObjectMeta: metav1.ObjectMeta{Name: "bb", Namespace: "media", UID: "bb-uid"}, Spec: catalogv1.SeriesSpec{TvdbID: 81189}},
		&catalogv1.Artist{ObjectMeta: metav1.ObjectMeta{Name: "rh", Namespace: "media", UID: "rh-uid"}, Spec: catalogv1.ArtistSpec{MusicBrainzID: "a74b1b7f-71a5-4011-9441-d0b5e4122711"}},
		&catalogv1.Author{ObjectMeta: metav1.ObjectMeta{Name: "ja", Namespace: "media", UID: "ja-uid"}, Spec: catalogv1.AuthorSpec{OpenLibraryID: "OL21594A"}},
		&catalogv1.Comic{
			ObjectMeta: metav1.ObjectMeta{Name: "saga", Namespace: "media", UID: "saga-uid"},
			Spec:       catalogv1.ComicSpec{Source: catalogv1.ComicSourceComicVine, SourceID: "4050-18166"},
		},
		&catalogv1.Comic{ObjectMeta: metav1.ObjectMeta{Name: "blank", Namespace: "media", UID: "blank-uid"}},
		&catalogv1.Audiobook{ObjectMeta: metav1.ObjectMeta{Name: "dune-audio", Namespace: "media", UID: "dune-audio-uid"}, Spec: catalogv1.AudiobookSpec{ASIN: "B0036I54I6"}},
		&catalogv1.Book{ObjectMeta: metav1.ObjectMeta{Name: "lone", Namespace: "media", UID: "lone-uid"}, Spec: catalogv1.BookSpec{WorkID: "OL45883W"}},
	}
	fakeClient := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(objs...).Build()
	proj := projectionOver(t, fakeClient, "media", time.Hour)
	ctx := t.Context()
	go func() { _ = proj.Run(ctx) }()

	var items []projection.LibraryItem
	require.Eventually(t, func() bool {
		items = proj.Library(ctx)
		return len(items) == len(objs)
	}, 2*time.Second, 10*time.Millisecond)
	got := map[string]string{}
	for _, it := range items {
		got[it.Ref.Name] = it.ProviderID
	}
	require.Equal(t, map[string]string{
		"heat": "949", "bb": "81189", "rh": "a74b1b7f-71a5-4011-9441-d0b5e4122711", "ja": "OL21594A",
		"saga": "comicvine:4050-18166", "blank": "", "dune-audio": "asin:B0036I54I6", "lone": "olid:OL45883W",
	}, got)
}

// A series' card reads its status from its episodes, as Sonarr's does: a
// series with every monitored, aired episode on disk is Downloaded, one
// with a gap Missing, one with a grab in flight Downloading, and one with
// nothing on disk and nothing wanted Unmonitored. Before, every monitored
// series read Missing: a Series has no hasFile and its phase is only
// Ready, so the movie rule fell through (147 of 147 on kind-cluster-plex,
// 35 of them complete).
func TestSeriesCardsReadTheirStatusFromTheirEpisodes(t *testing.T) {
	series := func(name string, files, missing, downloading int32) *catalogv1.Series {
		return &catalogv1.Series{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "media", UID: types.UID(name + "-uid")},
			Spec:       catalogv1.SeriesSpec{TvdbID: 1},
			Status: catalogv1.SeriesStatus{
				Phase: catalogv1.SeriesPhaseReady, EpisodeCount: 10, EpisodeFileCount: files,
				MissingEpisodeCount: missing, DownloadingEpisodeCount: downloading,
			},
		}
	}
	objs := []client.Object{
		series("complete", 10, 0, 0),
		series("gaps", 7, 3, 0),
		series("grabbing", 7, 2, 1),
		series("quiet", 0, 0, 0),
	}
	fakeClient := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(objs...).Build()
	proj := projectionOver(t, fakeClient, "media", time.Hour)
	ctx := t.Context()
	go func() { _ = proj.Run(ctx) }()

	var items []projection.LibraryItem
	require.Eventually(t, func() bool {
		items = proj.Library(ctx)
		return len(items) == len(objs)
	}, 2*time.Second, 10*time.Millisecond)
	status := map[string]string{}
	missing := map[string]bool{}
	for _, it := range items {
		status[it.Ref.Name] = projection.LibraryStatus(it)
		missing[it.Ref.Name] = projection.FilterMissing.Matches(it)
	}
	require.Equal(t, map[string]string{
		"complete": "downloaded", "gaps": "missing", "grabbing": "downloading", "quiet": "unmonitored",
	}, status)
	require.Equal(t, map[string]bool{"complete": false, "gaps": true, "grabbing": true, "quiet": false}, missing)
}
