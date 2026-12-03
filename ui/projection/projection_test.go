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
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/mediakind"
	"github.com/mediactl/clustarr/ui/projection"
)

// testScheme registers every kind buildRelatedIndex and listItems list:
// corev1 is not needed here, unlike ui.NewReaderScheme, since projection
// never lists Pods, Nodes or anything outside the catalog API group, the
// one group it reads since the Download kind and the per-file transcode
// and subtitle kinds were folded into their owners (ADR-0016, ADR-0019).
func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(s))
	return s
}

// countedClient is c counting every List the data service makes of it, so
// a test can prove a shared projection lists once per round no matter how
// many subscribers are listening.
func countedClient(c client.WithWatch, calls *atomic.Int64) client.Client {
	return interceptor.NewClient(c, interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			calls.Add(1)
			return c.List(ctx, list, opts...)
		},
	})
}

// listCallsPerRound is one list of each kind the projection's mirror holds
// (each one page here), which an unwatched mirror makes every round: the
// ten kinds of item, files, library scans, import lists and root folders.
const listCallsPerRound = 10 + 1 + 1 + 1 + 1

// grabEntry is a minimal grab entry in phase on its owner's status.downloads.
func grabEntry(id string, phase commonv1.DownloadPhase) catalogv1.DownloadEntry {
	return catalogv1.DownloadEntry{
		ID: id, UID: id + "-uid", Phase: phase,
		Release:   catalogv1.DownloadRelease{Title: id, Protocol: commonv1.ProtocolTorrent},
		GrabbedAt: metav1.NewTime(time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)),
	}
}

// receiveRows waits up to timeout for a stream's first non-empty frame:
// a stream delivers the current (possibly empty) rows at once, then each
// round's.
func receiveRows[T any](t *testing.T, ch <-chan []T, timeout time.Duration) []T {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case got := <-ch:
			if len(got) > 0 {
				return got
			}
		case <-deadline:
			t.Fatal("timed out waiting for a non-empty frame")
			return nil
		}
	}
}

// TestSubscribersShareOneListRound is Task D3-1's central assertion (design
// plan, R4): two subscribers must see the same slice computed from a single
// list round, not one list round each. interval is an hour so exactly one
// tick -- Run's own immediate one -- happens during the test, making
// listCallsPerRound an exact, not just an upper, bound.
func TestSubscribersShareOneListRound(t *testing.T) {
	movie := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "shawshank-redemption", Namespace: "default", UID: "movie-uid"},
		Status:     catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{Title: "The Shawshank Redemption"}},
	}
	fakeClient := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(movie).Build()

	var calls atomic.Int64
	proj := projectionOver(t, countedClient(fakeClient, &calls), "default", time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = proj.Run(ctx) }()

	ch1, unsub1 := proj.SubscribeLibrary()
	defer unsub1()
	ch2, unsub2 := proj.SubscribeLibrary()
	defer unsub2()

	got1 := receiveRows(t, ch1, 2*time.Second)
	got2 := receiveRows(t, ch2, 2*time.Second)
	require.Equal(t, got1, got2, "both subscribers must see the identical slice from the same list round")
	require.Len(t, got1, 1)

	// Give any errant extra tick a moment to happen before asserting the
	// call count -- interval is an hour, so nothing should arrive, but a
	// bug that re-lists per-subscriber would show up as > listCallsPerRound
	// here rather than racing this assertion.
	time.Sleep(50 * time.Millisecond)
	require.EqualValues(t, listCallsPerRound, calls.Load(),
		"two subscribers must not cause more than one list round's worth of List calls")
}

// TestUnsubscribeStopsDelivery proves the func a stream's Subscribe* returns actually
// removes the caller from the broadcast set: after calling it, a fast ticker
// must not deliver anything further to the channel the test still holds.
func TestUnsubscribeStopsDelivery(t *testing.T) {
	movie := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "shawshank-redemption", Namespace: "default", UID: "movie-uid"},
		Status:     catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{Title: "The Shawshank Redemption"}},
	}
	fakeClient := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(movie).Build()

	proj := projectionOver(t, fakeClient, "default", 15*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = proj.Run(ctx) }()

	ch, unsubscribe := proj.SubscribeLibrary()
	receiveRows(t, ch, 2*time.Second)

	unsubscribe()

	// Drain whatever might already be buffered from before unsubscribe won
	// the race with the next tick, then confirm nothing further ever
	// arrives across several more tick intervals.
	select {
	case <-ch:
	default:
	}
	time.Sleep(150 * time.Millisecond) // ~10 more ticks at 15ms
	select {
	case v, ok := <-ch:
		t.Fatalf("received a value after unsubscribe (ok=%v, len=%d); unsubscribe did not remove the channel", ok, len(v))
	default:
	}
}

// TestOwnershipIndexingPutsADownloadUnderTheRightMovie: a grab entry in
// Movie A's state (the owner holds it since ADR-0019; there is no Download
// object to resolve) is one row owned by Movie A, and Movie B, which has
// no grab, owns none.
func TestOwnershipIndexingPutsADownloadUnderTheRightMovie(t *testing.T) {
	movieA := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "movie-a", Namespace: "default", UID: "movie-a-uid"},
		Status:     catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{Title: "Movie A"}},
	}
	movieB := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "movie-b", Namespace: "default", UID: "movie-b-uid"},
		Status:     catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{Title: "Movie B"}},
	}
	movieA.Status.Downloads = []catalogv1.DownloadEntry{grabEntry("movie-a-download", commonv1.DownloadPhaseDownloading)}

	fakeClient := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(movieA, movieB).Build()

	proj := projectionOver(t, fakeClient, "default", time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = proj.Run(ctx) }()

	var rows []projection.DownloadRow
	require.Eventually(t, func() bool {
		rows = proj.Downloads(ctx)
		return len(rows) > 0
	}, 2*time.Second, 10*time.Millisecond, "projection never produced the grab")
	require.Len(t, rows, 1)
	require.Equal(t, "movie-a", rows[0].Owner.Name)
	require.Equal(t, "movie-a-uid", rows[0].Owner.UID)
	require.Equal(t, "Movie", rows[0].Owner.Kind)
	require.Equal(t, "movie-a-download", rows[0].Entry.GetId())
	require.Equal(t, pb.DownloadPhase_DOWNLOAD_PHASE_DOWNLOADING, rows[0].Entry.GetPhase())
}

// TestLibraryProjectionDerivesMonitoredPhaseAndHasFilePerKind is Task G3-3's
// own per-kind coverage of describeLibraryItem, exercised the same way every
// other test in this file exercises unexported logic: through the exported
// surface ([Projection.Library]) over a fake client, never by importing an
// internal function directly (mirroring pkg/pipeline/project_test.go's own
// external-package convention).
//
// It covers every catalog kind the shared listItems call lists: the six with
// their own status.phase (Movie, Series, Episode, Album, Book, Audiobook),
// Issue (hasFile but no phase at all), and the three collection parents with
// neither (Artist, Author, Comic) -- whose hasFile instead reads their
// child-file count, per describeLibraryItem's own doc comment.
func TestLibraryProjectionDerivesMonitoredPhaseAndHasFilePerKind(t *testing.T) {
	unmonitored := false

	movie := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "movie-1", Namespace: "default", UID: "movie-1-uid"},
		Spec:       catalogv1.MovieSpec{Monitored: new(true)},
		Status: catalogv1.MovieStatus{
			Metadata: &catalogv1.MovieMetadata{Title: "Movie One"},
			Phase:    catalogv1.MoviePhase("Wanted"),
			HasFile:  true,
		},
	}
	series := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "series-1", Namespace: "default", UID: "series-1-uid"},
		Spec:       catalogv1.SeriesSpec{Monitored: &unmonitored},
		Status: catalogv1.SeriesStatus{
			Metadata: &catalogv1.SeriesMetadata{Title: "Series One"},
			Phase:    catalogv1.SeriesPhaseUnmonitored,
		},
	}
	episode := &catalogv1.Episode{
		ObjectMeta: metav1.ObjectMeta{Name: "episode-1", Namespace: "default", UID: "episode-1-uid"},
		Spec:       catalogv1.EpisodeSpec{Monitored: new(true)},
		Status:     catalogv1.EpisodeStatus{Title: "Episode One", Phase: catalogv1.EpisodePhase("Downloading"), HasFile: true},
	}
	album := &catalogv1.Album{
		ObjectMeta: metav1.ObjectMeta{Name: "album-1", Namespace: "default", UID: "album-1-uid"},
		Spec:       catalogv1.AlbumSpec{Monitored: new(true)},
		Status: catalogv1.AlbumStatus{
			Metadata:       &catalogv1.AlbumMetadata{Title: "Album One"},
			Phase:          catalogv1.AlbumPhaseDownloading,
			TrackFileCount: 3,
		},
	}
	artist := &catalogv1.Artist{
		ObjectMeta: metav1.ObjectMeta{Name: "artist-1", Namespace: "default", UID: "artist-1-uid"},
		Spec:       catalogv1.ArtistSpec{Monitored: new(true)},
		Status: catalogv1.ArtistStatus{
			Metadata:       &catalogv1.ArtistMetadata{Name: "Artist One"},
			AlbumFileCount: 2,
		},
	}
	author := &catalogv1.Author{
		ObjectMeta: metav1.ObjectMeta{Name: "author-1", Namespace: "default", UID: "author-1-uid"},
		Spec:       catalogv1.AuthorSpec{Monitored: nil},
		Status:     catalogv1.AuthorStatus{Metadata: &catalogv1.AuthorMetadata{Name: "Author One"}, BookFileCount: 0},
	}
	book := &catalogv1.Book{
		ObjectMeta: metav1.ObjectMeta{Name: "book-1", Namespace: "default", UID: "book-1-uid"},
		Spec:       catalogv1.BookSpec{Monitored: new(true)},
		Status: catalogv1.BookStatus{
			Metadata: &catalogv1.BookMetadata{Title: "Book One"},
			Phase:    catalogv1.BookPhaseCutoffUnmet,
			HasFile:  true,
		},
	}
	audiobook := &catalogv1.Audiobook{
		ObjectMeta: metav1.ObjectMeta{Name: "audiobook-1", Namespace: "default", UID: "audiobook-1-uid"},
		Spec:       catalogv1.AudiobookSpec{Monitored: &unmonitored},
		Status: catalogv1.AudiobookStatus{
			Metadata: &catalogv1.AudiobookMetadata{Title: "Audiobook One"},
			Phase:    catalogv1.AudiobookPhaseUnmonitored,
			HasFile:  false,
		},
	}
	comic := &catalogv1.Comic{
		ObjectMeta: metav1.ObjectMeta{Name: "comic-1", Namespace: "default", UID: "comic-1-uid"},
		Spec:       catalogv1.ComicSpec{Monitored: new(true)},
		Status: catalogv1.ComicStatus{
			Metadata:       &catalogv1.ComicMetadata{Title: "Comic One"},
			IssueFileCount: 1,
		},
	}
	issue := &catalogv1.Issue{
		ObjectMeta: metav1.ObjectMeta{Name: "issue-1", Namespace: "default", UID: "issue-1-uid"},
		Spec:       catalogv1.IssueSpec{Monitored: new(true)},
		Status:     catalogv1.IssueStatus{Title: "Issue One", HasFile: true},
	}

	fakeClient := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(movie, series, episode, album, artist, author, book, audiobook, comic, issue).Build()

	proj := projectionOver(t, fakeClient, "default", time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = proj.Run(ctx) }()

	// Seven parents: the episode, the album and the issue are children of a
	// series, an artist and a comic, and the library shows parents only;
	// the book has no authorRef, so it stands alone and is its own parent.
	var items []projection.LibraryItem
	require.Eventually(t, func() bool {
		items = proj.Library(ctx)
		return len(items) == 7
	}, 2*time.Second, 10*time.Millisecond, "projection never produced all seven library items")

	byName := map[string]projection.LibraryItem{}
	for _, it := range items {
		byName[it.Ref.Name] = it
	}

	m := byName["movie-1"]
	require.Equal(t, mediakind.Movie, m.Kind)
	require.Equal(t, "Movie One", m.Title)
	require.True(t, m.Monitored)
	require.Equal(t, "Wanted", m.Phase)
	require.True(t, m.HasFile)

	s := byName["series-1"]
	require.False(t, s.Monitored, "series-1 has spec.monitored=false")
	require.Equal(t, string(catalogv1.SeriesPhaseUnmonitored), s.Phase)
	require.False(t, s.HasFile, "Series has no hasFile concept of its own")

	require.NotContains(t, byName, "episode-1", "an episode is a series' child, not a library card")
	require.NotContains(t, byName, "album-1", "an album is an artist's child, not a library card")

	ar := byName["artist-1"]
	require.Empty(t, ar.Phase, "Artist is a collection parent with no phase concept")
	require.True(t, ar.HasFile, "albumFileCount > 0 must read as hasFile for a collection parent")

	au := byName["author-1"]
	require.True(t, au.Monitored, "a nil spec.monitored must default to true")
	require.Empty(t, au.Phase)
	require.False(t, au.HasFile, "bookFileCount == 0 must read as no file")

	bk := byName["book-1"]
	require.Equal(t, string(catalogv1.BookPhaseCutoffUnmet), bk.Phase)
	require.True(t, bk.HasFile)

	ab := byName["audiobook-1"]
	require.False(t, ab.Monitored)
	require.Equal(t, string(catalogv1.AudiobookPhaseUnmonitored), ab.Phase)
	require.False(t, ab.HasFile)

	cm := byName["comic-1"]
	require.Empty(t, cm.Phase, "Comic is a collection parent with no phase concept")
	require.True(t, cm.HasFile, "issueFileCount > 0 must read as hasFile for a collection parent")

	require.NotContains(t, byName, "issue-1", "an issue is a comic's child, not a library card")
}

// TestUnmatchedProjectionFlattensAndSortsAcrossScans proves [Projection.
// Unmatched] merges status.unmatched across every current LibraryScan
// (rather than only the most recent one) and re-sorts the merged result
// newest-first by SeenAt, since concatenating separate scans' already
// newest-first lists in List order would not itself be sorted.
func TestUnmatchedProjectionFlattensAndSortsAcrossScans(t *testing.T) {
	older := metav1.NewTime(time.Now().Add(-time.Hour))
	newer := metav1.NewTime(time.Now())

	scanA := &catalogv1.LibraryScan{
		ObjectMeta: metav1.ObjectMeta{Name: "scan-a", Namespace: "default", UID: "scan-a-uid"},
		Spec:       catalogv1.LibraryScanSpec{RootFolderRef: "movies"},
		Status: catalogv1.LibraryScanStatus{
			Unmatched: []catalogv1.UnmatchedFile{
				{Path: "old-file.mkv", Reason: "no embedded id", SeenAt: older},
			},
		},
	}
	scanB := &catalogv1.LibraryScan{
		ObjectMeta: metav1.ObjectMeta{Name: "scan-b", Namespace: "default", UID: "scan-b-uid"},
		Spec:       catalogv1.LibraryScanSpec{RootFolderRef: "tv"},
		Status: catalogv1.LibraryScanStatus{
			Unmatched: []catalogv1.UnmatchedFile{
				{Path: "new-file.mkv", Reason: "ambiguous title", Candidates: []string{"movie-a", "movie-b"}, SeenAt: newer},
			},
		},
	}

	fakeClient := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(scanA, scanB).Build()

	proj := projectionOver(t, fakeClient, "default", time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = proj.Run(ctx) }()

	var entries []projection.UnmatchedEntry
	require.Eventually(t, func() bool {
		entries = proj.Unmatched(ctx)
		return len(entries) == 2
	}, 2*time.Second, 10*time.Millisecond, "projection never produced both unmatched files")

	require.Equal(t, "new-file.mkv", entries[0].Path, "the newer file (scan-b) must sort first")
	require.Equal(t, "tv", entries[0].RootFolder)
	require.Equal(t, projection.Ref{Namespace: "default", Name: "scan-b"}, entries[0].ScanRef)
	require.Equal(t, []string{"movie-a", "movie-b"}, entries[0].Candidates)

	require.Equal(t, "old-file.mkv", entries[1].Path)
	require.Equal(t, "movies", entries[1].RootFolder)
	require.Equal(t, "no embedded id", entries[1].Reason)
}

// TestImportListProjectionDerivesScheduleCountsAndDeviceAuth proves
// [buildImportListEntries] (via [Projection.ImportLists]) reads an
// ImportList's schedule, sync counts and in-flight Trakt device-code
// authorization exactly as the Import Lists page needs them (§A3.4: "each
// list, its schedule, last sync, item counts, and the Trakt device-code flow
// when authorization is pending"), and that a nil status.auth reads as no
// pending flow rather than a zero-valued one.
func TestImportListProjectionDerivesScheduleCountsAndDeviceAuth(t *testing.T) {
	lastSync := metav1.NewTime(time.Now().Add(-time.Hour))
	nextSync := metav1.NewTime(time.Now().Add(time.Hour))
	expiresAt := metav1.NewTime(time.Now().Add(10 * time.Minute))

	pending := &catalogv1.ImportList{
		ObjectMeta: metav1.ObjectMeta{Name: "trakt-watchlist", Namespace: "default"},
		Spec: catalogv1.ImportListSpec{
			Kinds:   []string{"movie", "series"},
			Enabled: new(true),
			Trakt:   &catalogv1.TraktList{ListType: catalogv1.TraktListTypeWatchlist},
			Defaults: catalogv1.ListDefaults{
				QualityProfileRef: "hd-1080p", RootFolderRef: "movies",
			},
			SyncLevel: catalogv1.SyncLevelLogOnly,
		},
		Status: catalogv1.ImportListStatus{
			LastSyncAt: &lastSync, NextSyncAt: &nextSync,
			ItemCount: 42, AddedCount: 3, ExcludedCount: 1, RemovedCount: 0,
			Auth: &catalogv1.DeviceAuth{
				State: catalogv1.DeviceAuthStatePending, UserCode: "AB12-CD34",
				VerificationURL: "https://trakt.tv/activate", ExpiresAt: &expiresAt,
			},
		},
	}
	noAuth := &catalogv1.ImportList{
		ObjectMeta: metav1.ObjectMeta{Name: "plex-watchlist", Namespace: "default"},
		Spec: catalogv1.ImportListSpec{
			Kinds: []string{"movie"}, Enabled: new(false),
			Plex: &catalogv1.PlexWatchlist{},
			Defaults: catalogv1.ListDefaults{
				QualityProfileRef: "hd-1080p", RootFolderRef: "movies",
			},
		},
	}

	fakeClient := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(pending, noAuth).Build()
	proj := projectionOver(t, fakeClient, "default", time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = proj.Run(ctx) }()

	var entries []projection.ImportListEntry
	require.Eventually(t, func() bool {
		entries = proj.ImportLists(ctx)
		return len(entries) == 2
	}, 2*time.Second, 10*time.Millisecond, "projection never produced both import lists")

	byName := map[string]projection.ImportListEntry{}
	for _, e := range entries {
		byName[e.Ref.Name] = e
	}

	tw := byName["trakt-watchlist"]
	require.True(t, tw.Enabled)
	require.Equal(t, "trakt", tw.SourceType)
	require.Equal(t, string(catalogv1.SyncLevelLogOnly), tw.SyncLevel)
	require.Equal(t, []string{"movie", "series"}, tw.Kinds)
	require.NotNil(t, tw.LastSyncAt)
	require.NotNil(t, tw.NextSyncAt)
	require.EqualValues(t, 42, tw.ItemCount)
	require.EqualValues(t, 3, tw.AddedCount)
	require.EqualValues(t, 1, tw.ExcludedCount)
	require.NotNil(t, tw.Auth, "a pending device-code flow must project through")
	require.Equal(t, "AB12-CD34", tw.Auth.UserCode)
	require.Equal(t, "https://trakt.tv/activate", tw.Auth.VerificationURL)
	require.NotNil(t, tw.Auth.ExpiresAt)

	pw := byName["plex-watchlist"]
	require.False(t, pw.Enabled)
	require.Equal(t, "plex", pw.SourceType)
	require.Nil(t, pw.Auth, "no status.auth must project as no pending flow, not a zero-valued one")
}

// TestLibraryAndUnmatchedSubscribersShareThePipelineListRound is Task
// G3-3's own generalisation of TestDownloadsSubscribersShareThePipelineListRound
// (ruling R4), extended by Task G3-4 to cover SubscribeImportLists too: none
// of SubscribeLibrary, SubscribeUnmatched or SubscribeImportLists may add a
// List call of its own beyond the one shared round listCallsPerRound already
// accounts for -- Library reuses listItems' ten List calls, Unmatched adds
// exactly one LibraryScan List call, and ImportLists adds exactly one
// ImportList List call, both folded into listCallsPerRound above.
func TestLibraryAndUnmatchedSubscribersShareThePipelineListRound(t *testing.T) {
	movie := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "shawshank-redemption", Namespace: "default", UID: "movie-uid"},
		Status:     catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{Title: "The Shawshank Redemption"}},
	}
	scan := &catalogv1.LibraryScan{
		ObjectMeta: metav1.ObjectMeta{Name: "scan-a", Namespace: "default", UID: "scan-a-uid"},
		Spec:       catalogv1.LibraryScanSpec{RootFolderRef: "movies"},
		Status: catalogv1.LibraryScanStatus{
			Unmatched: []catalogv1.UnmatchedFile{{Path: "x.mkv", Reason: "no id", SeenAt: metav1.Now()}},
		},
	}
	list := &catalogv1.ImportList{
		ObjectMeta: metav1.ObjectMeta{Name: "trakt-watchlist", Namespace: "default"},
		Spec: catalogv1.ImportListSpec{
			Kinds: []string{"movie"}, Trakt: &catalogv1.TraktList{ListType: catalogv1.TraktListTypeWatchlist},
			Defaults: catalogv1.ListDefaults{QualityProfileRef: "hd-1080p", RootFolderRef: "movies"},
		},
	}
	fakeClient := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(movie, scan, list).Build()

	var calls atomic.Int64
	proj := projectionOver(t, countedClient(fakeClient, &calls), "default", time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = proj.Run(ctx) }()

	libraryCh, unsubLibrary := proj.SubscribeLibrary()
	defer unsubLibrary()
	unmatchedCh, unsubUnmatched := proj.SubscribeUnmatched()
	defer unsubUnmatched()
	importListsCh, unsubImportLists := proj.SubscribeImportLists()
	defer unsubImportLists()

	deadline := time.After(2 * time.Second)
	var gotLibrary []projection.LibraryItem
	for len(gotLibrary) == 0 {
		select {
		case gotLibrary = <-libraryCh:
		case <-deadline:
			t.Fatal("timed out waiting for a non-empty library projection")
		}
	}
	require.Len(t, gotLibrary, 1)
	require.Equal(t, "shawshank-redemption", gotLibrary[0].Ref.Name)

	deadline = time.After(2 * time.Second)
	var gotUnmatched []projection.UnmatchedEntry
	for len(gotUnmatched) == 0 {
		select {
		case gotUnmatched = <-unmatchedCh:
		case <-deadline:
			t.Fatal("timed out waiting for a non-empty unmatched projection")
		}
	}
	require.Len(t, gotUnmatched, 1)
	require.Equal(t, "x.mkv", gotUnmatched[0].Path)

	deadline = time.After(2 * time.Second)
	var gotImportLists []projection.ImportListEntry
	for len(gotImportLists) == 0 {
		select {
		case gotImportLists = <-importListsCh:
		case <-deadline:
			t.Fatal("timed out waiting for a non-empty import-lists projection")
		}
	}
	require.Len(t, gotImportLists, 1)
	require.Equal(t, "trakt-watchlist", gotImportLists[0].Ref.Name)

	// Give any errant extra tick or extra List a moment to happen before
	// asserting the call count, exactly as TestSubscribersShareOneListRound
	// does: interval is an hour, so nothing further should arrive.
	time.Sleep(50 * time.Millisecond)
	require.EqualValues(t, listCallsPerRound, calls.Load(),
		"library, unmatched and import-list subscribers must add no List call beyond the one shared round")
}

// failingClient fails every List until ok is set, standing in for a data
// service whose first rounds cannot list anything.
func failingClient(c client.WithWatch, ok *atomic.Bool) client.Client {
	return interceptor.NewClient(c, interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if !ok.Load() {
				return context.DeadlineExceeded
			}
			return c.List(ctx, list, opts...)
		},
	})
}

// TestProjectedTurnsTrueOnTheFirstCompletedRound is the projection half of
// ui's /readyz gate (X14): Projected stays false until a round has
// completed, a failed round does not count, and the first round that
// completes -- with no rows, or with a nil reader -- flips it. ui's
// TestReadyzGatesOnTheFirstProjectionRound holds the other half.
func TestProjectedTurnsTrueOnTheFirstCompletedRound(t *testing.T) {
	t.Run("a failing reader keeps it false until a round completes", func(t *testing.T) {
		var ok atomic.Bool
		p := projectionOver(t, failingClient(fake.NewClientBuilder().WithScheme(testScheme(t)).Build(), &ok), "default", 20*time.Millisecond)
		require.False(t, p.Projected(), "Projected before Run")

		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		go func() { _ = p.Run(ctx) }()

		time.Sleep(100 * time.Millisecond)
		require.False(t, p.Projected(), "a round that failed to list counted as projected")

		ok.Store(true)
		require.Eventually(t, p.Projected, 5*time.Second, 10*time.Millisecond,
			"Projected stayed false after a round completed")
	})

	t.Run("no data service projects at once", func(t *testing.T) {
		p := projection.New(nil, "default", time.Hour)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		go func() { _ = p.Run(ctx) }()
		require.Eventually(t, p.Projected, 5*time.Second, 10*time.Millisecond,
			"a ui with no cluster never becomes Ready")
	})
}
