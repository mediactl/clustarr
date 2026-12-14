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

package cards_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// A container's card -- an artist's, an author's, a comic's -- reads its
// status from the rollup of its children (2026-11-10 design §9.1), as a
// series' does from its episodes: Downloading while a child's grab is in
// flight, Missing while a monitored, released child has no file, Cutoff
// Unmet while a child's file is below the cutoff and nothing is missing,
// Downloaded once files are on disk and nothing is wanted, and Unmonitored
// with nothing on disk and nothing wanted. Before, the leaf rule read every
// monitored container as Missing, the way it read every series until
// 2026-09-30.
func TestContainerCardsReadTheirStatusFromTheirChildren(t *testing.T) {
	for _, kind := range []mediakind.Kind{mediakind.Artist, mediakind.Author, mediakind.Comic} {
		for _, tc := range []struct {
			name                              string
			hasFile                           bool
			missing, downloading, cutoffUnmet int32
			monitored                         bool
			want                              string
		}{
			{"complete", true, 0, 0, 0, true, "downloaded"},
			{"gaps", true, 3, 0, 0, true, "missing"},
			{"grabbing", true, 2, 1, 0, true, "downloading"},
			{"below cutoff", true, 0, 0, 2, true, "cutoff-unmet"},
			{"below cutoff but missing first", true, 1, 0, 2, true, "missing"},
			{"quiet", false, 0, 0, 0, true, "unmonitored"},
			{"nothing yet and unmonitored", false, 0, 0, 0, false, "unmonitored"},
			{"missing children of a monitored container", false, 4, 0, 0, true, "missing"},
		} {
			li := cards.LibraryItem{
				Ref: cards.Ref{Namespace: "media", Name: tc.name}, Kind: kind, Monitored: tc.monitored,
				Phase: "Ready", HasFile: tc.hasFile,
				MissingChildren: tc.missing, DownloadingChildren: tc.downloading, CutoffUnmetChildren: tc.cutoffUnmet,
			}
			require.Equal(t, tc.want, cards.LibraryStatus(li), "%s %s", kind, tc.name)
			// The presets read the same rollup, so Missing, Wanted,
			// Cutoff Unmet and Downloading match containers.
			require.Equal(t, tc.missing > 0 || tc.downloading > 0, cards.FilterMissing.Matches(li), "%s %s: Missing", kind, tc.name)
			require.Equal(t, tc.missing > 0 || tc.downloading > 0, cards.FilterWanted.Matches(li), "%s %s: Wanted", kind, tc.name)
			require.Equal(t, tc.want == "cutoff-unmet", cards.FilterCutoffUnmet.Matches(li), "%s %s: Cutoff Unmet", kind, tc.name)
			require.Equal(t, tc.want == "downloading", cards.FilterDownloading.Matches(li), "%s %s: Downloading", kind, tc.name)
		}
		// A pending delete still reads first.
		require.Equal(t, "deleting", cards.LibraryStatus(cards.LibraryItem{Kind: kind, DeleteMode: "files", MissingChildren: 1}))
	}
	// A leaf with the same counts set is not a container: its own rule holds.
	require.Equal(t, "downloaded", cards.LibraryStatus(cards.LibraryItem{Kind: mediakind.Movie, HasFile: true, Phase: "Imported", MissingChildren: 3}))
	for _, kind := range []mediakind.Kind{mediakind.Movie, mediakind.Series, mediakind.Book, mediakind.Audiobook, mediakind.Album} {
		require.False(t, cards.IsContainer(kind), kind)
	}
}

// The rollup's counts reach the card from the real objects: a container's
// ContainerRollup is what the card builders read (build.go), so an Artist with
// missing albums is Missing on the Music tab and a Comic with an issue
// downloading is Downloading on the Comics tab, while an Author whose every
// book is on disk is Downloaded.
func TestContainerRollupsReachTheLibraryCards(t *testing.T) {
	next := metav1.NewTime(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	objs := []client.Object{
		&catalogv1.Artist{
			ObjectMeta: metav1.ObjectMeta{Name: "rh", Namespace: "media", UID: "rh-uid"},
			Spec:       catalogv1.ArtistSpec{MusicBrainzID: "a74b1b7f-71a5-4011-9441-d0b5e4122711", QualityProfileRef: "music"},
			Status: catalogv1.ArtistStatus{
				ContainerRollup: catalogv1.ContainerRollup{Phase: catalogv1.ContainerPhaseReady, MissingChildCount: 2, NextReleaseDate: &next},
				AlbumFileCount:  5,
				Metadata:        &catalogv1.ArtistMetadata{Name: "Radiohead", Status: catalogv1.ArtistRunStatusContinuing, Genres: []string{"Rock"}},
			},
		},
		&catalogv1.Author{
			ObjectMeta: metav1.ObjectMeta{Name: "ja", Namespace: "media", UID: "ja-uid"},
			Spec:       catalogv1.AuthorSpec{OpenLibraryID: "OL21594A", QualityProfileRef: "ebook"},
			Status: catalogv1.AuthorStatus{
				ContainerRollup: catalogv1.ContainerRollup{Phase: catalogv1.ContainerPhaseReady},
				BookFileCount:   6,
				Metadata:        &catalogv1.AuthorMetadata{Name: "Jane Austen"},
			},
		},
		&catalogv1.Comic{
			ObjectMeta: metav1.ObjectMeta{Name: "saga", Namespace: "media", UID: "saga-uid"},
			Spec:       catalogv1.ComicSpec{Source: catalogv1.ComicSourceComicVine, SourceID: "4050-18166", QualityProfileRef: "comic"},
			Status: catalogv1.ComicStatus{
				ContainerRollup: catalogv1.ContainerRollup{Phase: catalogv1.ContainerPhaseReady, MissingChildCount: 1, DownloadingChildCount: 1, CutoffUnmetChildCount: 3},
				IssueFileCount:  60,
				Metadata:        &catalogv1.ComicMetadata{Title: "Saga", Year: 2012, Publisher: "Image", AgeRating: "Mature", Status: catalogv1.ComicRunStatusContinuing},
			},
		},
	}
	items := itemsOf(t, nil, objs...)
	require.Len(t, items, len(objs))
	byName := map[string]cards.LibraryItem{}
	for _, it := range items {
		byName[it.Ref.Name] = it
	}
	rh := byName["rh"]
	require.Equal(t, "missing", cards.LibraryStatus(rh))
	require.Equal(t, "Ready", rh.Phase)
	require.EqualValues(t, 2, rh.MissingChildren)
	require.True(t, rh.NextAiring.Equal(next.Time), "the rollup's next release stands where a series' next airing does: %s", rh.NextAiring)
	require.Equal(t, "continuing", rh.ReleaseStatus, "the Continuing Only preset reads an artist's run status")
	require.True(t, cards.FilterContinuing.Matches(rh))
	require.Equal(t, []string{"Rock"}, rh.Genres)
	require.Equal(t, "downloaded", cards.LibraryStatus(byName["ja"]))
	saga := byName["saga"]
	require.Equal(t, "downloading", cards.LibraryStatus(saga))
	require.EqualValues(t, 3, saga.CutoffUnmetChildren)
	require.Equal(t, []string{"Image"}, saga.Studios, "a publisher stands where a studio does")
	require.Equal(t, "Mature", saga.Certification, "an age rating stands where a certification does")
}

// The new tabs' menus (2026-11-10 design §9.1): each has the shared sorts
// and presets plus what its items carry -- a release date where the item
// has one, the rollup's next and previous release for a container, an
// audiobook's runtime, a run status for an artist or a comic -- and parses
// only its own.
func TestTheNonVideoTabsHaveTheirOwnSortsAndFilters(t *testing.T) {
	for tab, sorts := range map[cards.Tab][]cards.LibrarySort{
		cards.TabMusic:      {cards.SortNextRelease, cards.SortPreviousRelease, cards.SortRating},
		cards.TabBooks:      {cards.SortReleased, cards.SortNextRelease, cards.SortPreviousRelease, cards.SortRating},
		cards.TabComics:     {cards.SortNextRelease, cards.SortPreviousRelease, cards.SortRating},
		cards.TabAudiobooks: {cards.SortReleased, cards.SortNextRelease, cards.SortPreviousRelease, cards.SortRuntime, cards.SortRating},
	} {
		want := append([]cards.LibrarySort{
			cards.SortTitle, cards.SortYear, cards.SortProfile, cards.SortStatus, cards.SortAdded,
		}, sorts...)
		require.Equal(t, want, cards.LibrarySorts(tab), tab)
		for _, s := range sorts {
			got, ok := cards.ParseLibrarySort(tab, string(s))
			require.True(t, ok, "%s parses %s", tab, s)
			require.Equal(t, s, got)
		}
	}
	_, ok := cards.ParseLibrarySort(cards.TabMusic, string(cards.SortEpisodes))
	require.False(t, ok, "a music library has no episode progress")
	require.Equal(t, "Next Release", cards.SortNextRelease.Label())
	require.Equal(t, "Previous Release", cards.SortPreviousRelease.Label())

	for _, tab := range []cards.Tab{cards.TabMusic, cards.TabComics} {
		for _, f := range []cards.LibraryFilter{cards.FilterContinuing, cards.FilterEnded} {
			_, ok := cards.ParseLibraryFilter(tab, string(f))
			require.True(t, ok, "%s parses %s", tab, f)
		}
	}
	for _, tab := range []cards.Tab{cards.TabBooks, cards.TabAudiobooks} {
		_, ok := cards.ParseLibraryFilter(tab, string(cards.FilterEnded))
		require.False(t, ok, "%s has no run status", tab)
	}

	// A book's release date sorts as a movie's does, under the one key.
	released := time.Date(2020, 5, 1, 0, 0, 0, 0, time.UTC)
	books := []cards.LibraryItem{
		{Ref: cards.Ref{Name: "later"}, Kind: mediakind.Book, Tab: cards.TabBooks, Title: "Later", Released: released.AddDate(1, 0, 0)},
		{Ref: cards.Ref{Name: "undated"}, Kind: mediakind.Book, Tab: cards.TabBooks, Title: "Undated"},
		{Ref: cards.Ref{Name: "earlier"}, Kind: mediakind.Book, Tab: cards.TabBooks, Title: "Earlier", Released: released},
	}
	got := cards.Arrange(books, cards.LibraryQuery{Tab: cards.TabBooks, Sort: cards.SortReleased, Filter: cards.FilterAll})
	require.Equal(t, []string{"Earlier", "Later", "Undated"}, titles(got), "an unknown date sorts last")
}

// The custom filter's fields are scoped to the tabs whose items carry them
// (2026-11-10 design §9.1): no video-only field leaks onto a non-video tab,
// and each new tab offers what its items have.
func TestCustomFilterFieldsAreScopedToTheirTabs(t *testing.T) {
	keys := func(tab cards.Tab) map[string]bool {
		out := map[string]bool{}
		for _, f := range cards.LibraryFields(tab) {
			out[f.Key] = true
		}
		return out
	}
	for _, tab := range []cards.Tab{cards.TabMusic, cards.TabBooks, cards.TabComics, cards.TabAudiobooks} {
		k := keys(tab)
		for _, videoOnly := range []string{"size", "videoCodec", "hdr", "audioLanguages", "transcoded", "ratingTmdb", "ratingImdb", "studio", "network", "seasonCount", "episodeProgress", "inCinemas", "seriesType"} {
			require.False(t, k[videoOnly], "%s offers %s", tab, videoOnly)
		}
		for _, shared := range []string{"monitored", "status", "hasFile", "title", "year", "added", "profile", "rootFolder", "path", "tags", "genres"} {
			require.True(t, k[shared], "%s lacks %s", tab, shared)
		}
	}
	require.True(t, keys(cards.TabMusic)["runStatus"])
	require.True(t, keys(cards.TabMusic)["missingChildren"])
	require.True(t, keys(cards.TabMusic)["countries"])
	require.True(t, keys(cards.TabBooks)["released"])
	require.True(t, keys(cards.TabBooks)["publisher"])
	require.True(t, keys(cards.TabBooks)["keywords"], "a book's subjects are its keywords")
	require.True(t, keys(cards.TabComics)["certification"], "a comic's age rating")
	require.True(t, keys(cards.TabComics)["runStatus"])
	require.True(t, keys(cards.TabAudiobooks)["runtime"])
	require.True(t, keys(cards.TabAudiobooks)["originalLanguage"])
	require.True(t, keys(cards.TabAudiobooks)["released"])
	require.True(t, keys(cards.TabAudiobooks)["missingChildren"], "an author's card holds its audiobooks (2026-12-13)")
	require.False(t, keys(cards.TabMovies)["publisher"])
	require.True(t, keys(cards.TabMovies)["studio"])

	// A container's missing-items condition reads the rollup.
	c, ok := cards.NewCondition(cards.TabMusic, "missingChildren", cards.OpGt, []string{"0"})
	require.True(t, ok)
	require.True(t, c.Matches(cards.TabMusic, cards.LibraryItem{Kind: mediakind.Artist, MissingChildren: 2}, time.Now()))
	require.False(t, c.Matches(cards.TabMusic, cards.LibraryItem{Kind: mediakind.Artist}, time.Now()))
}

// An author's book is carded under its author, never on its own; a book no
// author holds has its own card.
func TestAnAuthorsBookHasNoCardOfItsOwn(t *testing.T) {
	owned := &catalogv1.Book{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "ol1w"}, Spec: catalogv1.BookSpec{WorkID: "OL1W", AuthorRef: ptr.To("le-guin")}}
	alone := &catalogv1.Book{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "ol2w"}, Spec: catalogv1.BookSpec{WorkID: "OL2W"}}
	items := itemsOf(t, nil, owned, alone)
	require.Len(t, items, 1)
	assert.Equal(t, "ol2w", items[0].Ref.Name)
	assert.Equal(t, cards.TabBooks, items[0].Tab)
}

// An audiobook is filed under its author's card when that author is
// carded on the tab with it (2026-12-13), as an album is under its artist:
// the tab shows the author. One naming no author, or an author who is not
// among the tab's cards, keeps its own card; a tab with no author is
// answered as it is.
func TestAnAudiobookIsFiledUnderItsAuthorsCard(t *testing.T) {
	card := func(kind mediakind.Kind, name, container string) cards.LibraryItem {
		return cards.LibraryItem{Ref: cards.Ref{Namespace: "media", Name: name}, Kind: kind, Tab: cards.TabAudiobooks, Container: container}
	}
	names := func(items []cards.LibraryItem) []string {
		out := make([]string, 0, len(items))
		for _, li := range items {
			out = append(out, li.Ref.Name)
		}
		return out
	}
	tab := []cards.LibraryItem{
		card(mediakind.Audiobook, "earthsea", "le-guin"),
		card(mediakind.Audiobook, "dune", ""),
		card(mediakind.Audiobook, "stone", "rowling"),
		card(mediakind.Author, "rowling", ""),
		card(mediakind.Audiobook, "chamber", "rowling"),
	}
	assert.Equal(t, []string{"earthsea", "dune", "rowling"}, names(cards.Filed(tab)))
	assert.Len(t, tab, 5, "the tab's own list is left whole")

	alone := tab[:3]
	assert.Equal(t, []string{"earthsea", "dune", "stone"}, names(cards.Filed(alone)), "no author is carded: every audiobook has its card")

	// The audiobook's card names its author from spec.authorRef.
	linked := &catalogv1.Audiobook{Spec: catalogv1.AudiobookSpec{ASIN: "B0F14RPXHR", AuthorRef: new("rowling")}}
	linked.Namespace, linked.Name = "media", "stone"
	items := itemsOf(t, nil, linked)
	require.Len(t, items, 1)
	assert.Equal(t, "rowling", items[0].Container)
}
