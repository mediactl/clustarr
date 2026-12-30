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

package plexlibrary_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/plexlibrary"
	seriesctl "github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

// plex stands in for cluster-plex: it records each post and answers as
// told.
type plex struct {
	mu         sync.Mutex
	files      []postedFile
	deleted    []string
	items      []plexpush.Item
	syncs      [][]plexpush.SyncFile
	needed     []string
	err        error
	syncWanted bool
}

type postedFile struct {
	id  string
	doc plexpush.File
}

func (p *plex) PutFile(_ context.Context, id string, f plexpush.File) (plexpush.FileResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		p.files = append(p.files, postedFile{id: "refused:" + id})
		return plexpush.FileResult{}, p.err
	}
	p.files = append(p.files, postedFile{id, f})
	wanted := p.syncWanted
	p.syncWanted = false
	return plexpush.FileResult{Applied: len(f.Items), SyncWanted: wanted}, nil
}

func (p *plex) DeleteFile(_ context.Context, id string) (int, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deleted = append(p.deleted, id)
	return 1, false, p.err
}

func (p *plex) PutItems(_ context.Context, items []plexpush.Item) (plexpush.ItemsResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return plexpush.ItemsResult{}, p.err
	}
	p.items = append(p.items, items...)
	return plexpush.ItemsResult{}, nil
}

func (p *plex) Sync(_ context.Context, files []plexpush.SyncFile, _ bool) (plexpush.SyncResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.syncs = append(p.syncs, files)
	return plexpush.SyncResult{Needed: p.needed}, p.err
}

func (p *plex) Files() []postedFile {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]postedFile(nil), p.files...)
}

func (p *plex) Items() []plexpush.Item {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]plexpush.Item(nil), p.items...)
}

func (p *plex) Syncs() [][]plexpush.SyncFile {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([][]plexpush.SyncFile(nil), p.syncs...)
}

func (p *plex) set(f func(*plex)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// running is a poster at work over objs, read as the manager's client
// reads them: through the indexes the loop and the poster register.
func running(t *testing.T, px *plex, objs ...client.Object) (*plexlibrary.Poster, client.Client, *clock) {
	t.Helper()
	return runningOver(t, px, func(c client.Client) client.Client { return c }, objs...)
}

// runningOver is running with the poster reading through wrap(client).
func runningOver(t *testing.T, px *plex, wrap func(client.Client) client.Client, objs ...client.Object) (*plexlibrary.Poster, client.Client, *clock) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, k8s.AddToScheme(scheme))
	// No status subresource: a test's update writes spec and status at once.
	b := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithIndex(&catalogv1.MediaFile{}, mfindex.Item, mfindex.Extract).
		WithIndex(&catalogv1.Episode{}, seriesctl.EpisodeBySeriesRefIndex, func(o client.Object) []string {
			return []string{o.(*catalogv1.Episode).Spec.SeriesRef}
		})
	for _, fi := range plexlibrary.Indexes() {
		b = b.WithIndex(fi.Object, fi.Name, fi.Extract)
	}
	c := b.Build()
	ck := &clock{now: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)}
	p := plexlibrary.NewPoster(wrap(c), px, "media", ck.Now)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = p.Start(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return p, c, ck
}

func eventually(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	require.Eventually(t, cond, 5*time.Second, 5*time.Millisecond, msg)
}

// settled waits for whatever is queued to have been worked.
func settled() { time.Sleep(150 * time.Millisecond) }

func update(t *testing.T, c client.Client, obj client.Object, edit func()) {
	t.Helper()
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(obj), obj))
	edit()
	require.NoError(t, c.Update(context.Background(), obj))
}

// The case it is for: a file is transcoded, its tracks change, the loop's
// pass over the MediaFile ends, and Plex is posted the file once. A pass
// that changed nothing Plex is told posts nothing, and a file that is gone
// is deleted there by the id it was posted under.
func TestAPassOverAFilePostsItWhenWhatPlexIsToldMoved(t *testing.T) {
	px := &plex{}
	mf, movie := movieFile(), heat(moviePlexID)
	p, c, _ := running(t, px, mf, movie)

	p.Passed(plexlibrary.KindMediaFile, "media", "f1")
	eventually(t, func() bool { return len(px.Files()) == 1 }, "the first pass since the start posts it")
	first := px.Files()[0]
	assert.Equal(t, "uid-f1", first.id)
	assert.Equal(t, "plex://movie/"+moviePlexID, first.doc.Items[0].Chain[0].GUID)

	// A pass that wrote nothing Plex is told: the markers were fetched again.
	update(t, c, mf, func() { mf.Status.Markers.FetchedAt = metav1.NewTime(added.Add(time.Hour)) })
	p.Passed(plexlibrary.KindMediaFile, "media", "f1")
	p.Passed(plexlibrary.KindMediaFile, "other-namespace", "f1")
	p.Passed("Album", "media", "f1")
	settled()
	require.Len(t, px.Files(), 1)

	// The transcode.
	update(t, c, mf, func() {
		mf.Status.ProbeHash = "ph-after"
		mf.Status.MediaInfo.VideoCodec = "av1"
	})
	p.Passed(plexlibrary.KindMediaFile, "media", "f1")
	eventually(t, func() bool { return len(px.Files()) == 2 }, "the new tracks are posted")
	second := px.Files()[1]
	assert.Equal(t, "ph-after", second.doc.ProbeHash)
	assert.Equal(t, "av1", second.doc.MediaInfo.VideoCodec)
	assert.NotEqual(t, first.doc.Version, second.doc.Version)

	require.NoError(t, c.Delete(context.Background(), mf))
	p.Passed(plexlibrary.KindMediaFile, "media", "f1")
	eventually(t, func() bool { px.mu.Lock(); defer px.mu.Unlock(); return len(px.deleted) == 1 }, "gone: deleted there")
	assert.Equal(t, []string{"uid-f1"}, px.deleted)
	assert.Empty(t, px.Syncs())
}

// An item's pass posts what moved of it: its ratings (and at its first
// sight, which a start is for every item), a refresh when what Plex shows
// of it moved -- never at its first sight, and never for what every
// metadata refresh rewrites -- and the files of an item whose chain moved.
func TestAPassOverAnItemPostsItsRatingsARefreshAndItsFiles(t *testing.T) {
	px := &plex{}
	mf, movie := movieFile(), heat("")
	movie.Status.Metadata.Ratings = []catalogv1.Rating{{Source: catalogv1.RatingSourceIMDb, ValueCentis: 830}}
	p, c, _ := running(t, px, mf, movie)
	own := "tv.plex.agents.custom.clustarr.movies://movie/uid-heat"

	p.Passed(plexlibrary.KindMovie, "media", "heat")
	eventually(t, func() bool { return len(px.Items()) == 1 }, "its ratings, at first sight")
	audience, none := plexpush.Rating(83), plexpush.Rating(0)
	assert.Equal(t, plexpush.Item{Type: "movie", GUIDs: []string{own}, Rating: &none, AudienceRating: &audience}, px.Items()[0])
	settled()
	assert.Empty(t, px.Files(), "a first sight posts no file: each file's own pass does")

	// A routine metadata refresh: when it was fetched, the votes.
	update(t, c, movie, func() {
		movie.Status.Metadata.RefreshedAt = metav1.NewTime(added.Add(48 * time.Hour))
		movie.Status.Metadata.Ratings[0].Votes = 9000
	})
	p.Passed(plexlibrary.KindMovie, "media", "heat")
	settled()
	require.Len(t, px.Items(), 1, "nothing Plex shows or sorts by moved")

	// The rating drifts: posted, with no refresh.
	update(t, c, movie, func() { movie.Status.Metadata.Ratings[0].ValueCentis = 840 })
	p.Passed(plexlibrary.KindMovie, "media", "heat")
	eventually(t, func() bool { return len(px.Items()) == 2 }, "the new rating")
	assert.False(t, px.Items()[1].Refresh)
	assert.Equal(t, plexpush.Rating(84), *px.Items()[1].AudienceRating)

	// What Plex shows moved: a refresh, and no rating with it.
	update(t, c, movie, func() { movie.Status.Metadata.Overview = "A crew of thieves." })
	p.Passed(plexlibrary.KindMovie, "media", "heat")
	eventually(t, func() bool { return len(px.Items()) == 3 }, "a refresh")
	assert.Equal(t, plexpush.Item{Type: "movie", GUIDs: []string{own}, Refresh: true}, px.Items()[2])
	settled()
	assert.Empty(t, px.Files(), "an overview is the provider's to answer, not a file's")

	// Its Plex id arrives: its chain moved, so its file is posted, under
	// the guid the provider answers now.
	update(t, c, movie, func() { movie.Status.Metadata.ExternalIDs = map[string]string{"plex": moviePlexID} })
	p.Passed(plexlibrary.KindMovie, "media", "heat")
	eventually(t, func() bool { return len(px.Files()) == 1 }, "the movie's file")
	node := px.Files()[0].doc.Items[0].Chain[0]
	assert.Equal(t, "plex://movie/"+moviePlexID, node.GUID)
	assert.Equal(t, own, node.PriorGUID)
}

// An Episode whose displayed metadata moved is refreshed under the guids
// its row may carry, and a Series whose chain moved has every Episode's
// file posted again.
func TestAnEpisodeIsRefreshedAndASeriesFilesFollowItsChain(t *testing.T) {
	px := &plex{}
	s := show()
	e1, e2 := episode("s01e01", "uid-e1", 1, 1, episodePlexID, "Pilot"), episode("s01e02", "uid-e2", 1, 2, "", "")
	p, c, _ := running(t, px, episodeFile(), s, e1, e2)

	for _, name := range []string{"s01e01", "s01e02"} {
		p.Passed(plexlibrary.KindEpisode, "media", name)
	}
	p.Passed(plexlibrary.KindSeries, "media", "show")
	eventually(t, func() bool { return len(px.Items()) == 1 }, "the show's ratings, at first sight")
	assert.Equal(t, "show", px.Items()[0].Type)
	settled()
	assert.Empty(t, px.Files())

	update(t, c, e1, func() { e1.Status.Overview = "It begins." })
	p.Passed(plexlibrary.KindEpisode, "media", "s01e01")
	eventually(t, func() bool { return len(px.Items()) == 2 }, "the episode's refresh")
	assert.Equal(t, plexpush.Item{
		Type: "episode", Refresh: true,
		GUIDs: []string{"plex://episode/" + episodePlexID, "tv.plex.agents.custom.clustarr.tv://episode/uid-e1"},
	}, px.Items()[1])

	// The show is tagged: a label, which every file's chain carries.
	update(t, c, s, func() { s.Spec.Tags = []string{"watchlist"} })
	p.Passed(plexlibrary.KindSeries, "media", "show")
	eventually(t, func() bool { return len(px.Files()) == 1 }, "the one file both episodes are on, once")
	doc := px.Files()[0].doc
	assert.Equal(t, []string{"anime", "watchlist"}, doc.Items[0].Chain[0].Labels)
	assert.Equal(t, []string{"s01e02"}, doc.Keys())
}

// A Plex id two items record names neither: both are told under the
// provider's own form, as the provider answers them, and a Movie that
// stops recording the id has the other's file posted again, under the id.
func TestAPlexIDTwoItemsRecordKeysNeither(t *testing.T) {
	px := &plex{}
	mf, movie := movieFile(), heat(moviePlexID)
	twin := heat(moviePlexID)
	twin.Name, twin.UID = "heat-again", "uid-twin"
	p, c, _ := running(t, px, mf, movie, twin)

	p.Passed(plexlibrary.KindMovie, "media", "heat-again")
	p.Passed(plexlibrary.KindMediaFile, "media", "f1")
	eventually(t, func() bool { return len(px.Files()) == 1 }, "the file")
	node := px.Files()[0].doc.Items[0].Chain[0]
	assert.Equal(t, "tv.plex.agents.custom.clustarr.movies://movie/uid-heat", node.GUID)
	assert.Equal(t, "plex://movie/"+moviePlexID, node.PriorGUID)

	update(t, c, twin, func() { twin.Status.Metadata.ExternalIDs = nil })
	p.Passed(plexlibrary.KindMovie, "media", "heat-again")
	eventually(t, func() bool { return len(px.Files()) == 2 }, "the other movie's file, whose guid changed with nothing of its own")
	assert.Equal(t, "plex://movie/"+moviePlexID, px.Files()[1].doc.Items[0].Chain[0].GUID)
}

// A receiver that is away costs one request a step of the pause, not one
// an object: everything told meanwhile waits, and is posted once it is
// back.
func TestAReceiverThatIsAwayIsWaitedOut(t *testing.T) {
	px := &plex{err: plexpush.ErrUnavailable}
	other := movieFile()
	other.Name, other.UID = "f2", "uid-f2"
	other.Spec.Path = "/data/media/movies/Heat (1995)/Heat.sample.mkv"
	p, _, ck := running(t, px, movieFile(), other, heat(moviePlexID))

	p.Passed(plexlibrary.KindMediaFile, "media", "f1")
	eventually(t, func() bool { return len(px.Files()) == 1 }, "the first try")
	p.Passed(plexlibrary.KindMediaFile, "media", "f2")
	p.Passed(plexlibrary.KindMovie, "media", "heat")
	settled()
	require.Len(t, px.Files(), 1, "nothing else is tried during the pause")
	require.Empty(t, px.Items())

	px.set(func(p *plex) { p.err = nil })
	ck.Add(6 * time.Second)
	p.Passed(plexlibrary.KindMediaFile, "media", "f1")
	p.Passed(plexlibrary.KindMediaFile, "media", "f2")
	eventually(t, func() bool {
		ids := map[string]bool{}
		for _, f := range px.Files() {
			ids[f.id] = true
		}
		return ids["uid-f1"] && ids["uid-f2"]
	}, "both, once the receiver is back")
}

// The receiver asks for a sync when someone asked Plex to scan a library:
// the whole library goes by id, version and keys, and what the receiver
// says it lacks is posted, whatever this process believes it posted. A
// file found gone that this process never posted asks for one too, since
// its id is not known to delete it by.
func TestASyncComparesTheWholeLibraryAndPostsWhatIsNeeded(t *testing.T) {
	px := &plex{syncWanted: true, needed: []string{"uid-f2"}}
	s := show()
	e1, e2 := episode("s01e01", "uid-e1", 1, 1, episodePlexID, "Pilot"), episode("s01e02", "uid-e2", 1, 2, "", "")
	orphan := movieFile()
	orphan.Name, orphan.UID = "f9", "uid-f9"
	orphan.Spec.MediaRef.Name = "a-movie-that-is-gone"
	p, _, ck := running(t, px, movieFile(), episodeFile(), orphan, heat(moviePlexID), s, e1, e2)

	p.Passed(plexlibrary.KindMediaFile, "media", "f1")
	eventually(t, func() bool { return len(px.Syncs()) == 1 }, "the answer asked for a sync")
	byID := map[string]plexpush.SyncFile{}
	for _, f := range px.Syncs()[0] {
		byID[f.ID] = f
	}
	require.Len(t, byID, 2, "every file of an item there is: %v", byID)
	assert.NotEmpty(t, byID["uid-f1"].Version)
	assert.Equal(t, []string{"s01e02"}, byID["uid-f2"].Keys)
	eventually(t, func() bool {
		for _, f := range px.Files() {
			if f.id == "uid-f2" {
				return f.doc.Version == byID["uid-f2"].Version
			}
		}
		return false
	}, "the file the receiver lacks is posted, at the version the sync named")

	// A file that is gone and was never posted: only a sync removes its rows,
	// and not before the last one is some minutes old.
	p.Passed(plexlibrary.KindMediaFile, "media", "never-seen")
	settled()
	require.Len(t, px.Syncs(), 1)
	ck.Add(11 * time.Minute)
	p.Passed(plexlibrary.KindMediaFile, "media", "never-seen-either")
	eventually(t, func() bool { return len(px.Syncs()) == 2 }, "a second sync, once they are apart")
}

// getCounter counts the reads of one MediaFile, to tell a pass that was
// queued (the worker reads the file again) from one that was not.
type getCounter struct {
	client.Client
	name string
	n    atomic.Int64
}

func (g *getCounter) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*catalogv1.MediaFile); ok && key.Name == g.name {
		g.n.Add(1)
	}
	return g.Client.Get(ctx, key, obj, opts...)
}

// A pass that moved nothing is not queued -- after a start the loop passes
// every key -- but one that follows a change of the file, or of anything
// its document reads, is: a Movie's title, an Episode a file names that
// did not exist yet.
func TestAPassThatChangedNothingIsNotQueued(t *testing.T) {
	px := &plex{}
	mf, movie := movieFile(), heat(moviePlexID)
	var g *getCounter
	p, c, _ := runningOver(t, px, func(c client.Client) client.Client {
		g = &getCounter{Client: c, name: "f1"}
		return g
	}, mf, movie)

	p.Passed(plexlibrary.KindMediaFile, "media", "f1")
	eventually(t, func() bool { return len(px.Files()) == 1 }, "the first pass is worked")
	settled()

	before := g.n.Load()
	for range 20 {
		p.Passed(plexlibrary.KindMediaFile, "media", "f1")
	}
	settled()
	// One read each, the pass's own check; a worked pass reads it twice more.
	assert.Equal(t, before+20, g.n.Load(), "no pass was queued")

	update(t, c, movie, func() { movie.Status.Metadata.Title = "Heat (Director's Cut)" })
	before = g.n.Load()
	p.Passed(plexlibrary.KindMediaFile, "media", "f1")
	eventually(t, func() bool { return len(px.Files()) == 2 }, "a changed Movie is posted through the file's pass")
	assert.Greater(t, g.n.Load(), before+1)
	assert.Equal(t, "Heat (Director's Cut)", px.Files()[1].doc.Items[0].Chain[0].Title)

	update(t, c, mf, func() { mf.Status.ProbeHash = "ph-after" })
	p.Passed(plexlibrary.KindMediaFile, "media", "f1")
	eventually(t, func() bool { return len(px.Files()) == 3 }, "a changed file is posted")
}
