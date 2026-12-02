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

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/trailerplan"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/fsops"
	"github.com/mediactl/clustarr/pkg/trailers"
	"github.com/mediactl/clustarr/pkg/ytfetch"
)

const (
	ns        = "media"
	moviePlex = "5f40de8fce2564003fabc407"
	showPlex  = "5d9c08ed46115600200ade5e"
	s4Plex    = "5d9c08ed46115600200ade64"
)

var (
	plexTrailerClip = json.RawMessage(`{"type":"clip","subtype":"trailer","extraType":1,"title":"Trailer"}`)
	plexOtherClip   = json.RawMessage(`{"type":"clip","subtype":"behindTheScenes","extraType":5,"title":"Making of"}`)
	official        = trailers.Video{Site: "YouTube", Key: "hnEwJKVWjFM", Name: "Official Trailer", Type: "Trailer", Official: true, Language: "en", Height: 1080, Provider: "tmdb"}
)

// rig is the exchange as production runs it, with no cluster: a library
// of Movies and Series, the manager's side of it (trailerplan, the planner
// the remediation loop's trailers stage decides with, and the messages it
// builds), the bus with its real topology, and the looker bound to its
// consumer, over an in-memory bucket and a media volume in a temporary
// directory. The gateway, the fetch and FFmpeg are what the test sets.
type rig struct {
	*Looker
	t       *testing.T
	api     client.Client
	bus     events.Bus
	clock   *clockwork.FakeClock
	root    string
	extras  map[string][]json.RawMessage
	videos  []trailers.Video
	fetched []string // pages fetched
	fetch   func(dir string) (ytfetch.Fetched, error)
	muxed   int

	mu      sync.Mutex
	handled map[string][]error // by Msg-Id, one for each delivery
}

func newRig(t *testing.T, objs ...client.Object) *rig {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	data := t.TempDir()
	root := filepath.Join(data, "media", "movies")
	require.NoError(t, os.MkdirAll(root, 0o755))
	objs = append(objs, &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "library", Namespace: ns},
		Spec:       catalogv1.RootFolderSpec{Path: root},
	})
	clock := clockwork.NewFakeClockAt(time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC))
	bus := membus.New(clock)
	t.Cleanup(func() { _ = bus.Close() })
	topo := events.Default().ForSingleNode()
	require.NoError(t, bus.Ensure(context.Background(), topo))

	r := &rig{
		t: t, bus: bus, clock: clock, root: root, extras: map[string][]json.RawMessage{}, handled: map[string][]error{},
		api: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build(),
	}
	r.fetch = func(dir string) (ytfetch.Fetched, error) {
		v, a := filepath.Join(dir, "137.mp4"), filepath.Join(dir, "140.m4a")
		require.NoError(t, os.WriteFile(v, []byte("picture"), 0o644))
		require.NoError(t, os.WriteFile(a, []byte("sound"), 0o644))
		return ytfetch.Fetched{Video: v, Audio: a}, nil
	}
	r.Looker = &Looker{
		KV: bus.KV(events.BucketTrailers), DataDir: data,
		PlexExtras: func(_ context.Context, plexID string) ([]json.RawMessage, error) {
			got, ok := r.extras[plexID]
			if !ok {
				return nil, errors.New("the gateway did not answer")
			}
			return got, nil
		},
		Videos: func(context.Context, commonv1.MediaKind, map[string]string) ([]trailers.Video, error) {
			return r.videos, nil
		},
		Fetch: func(_ context.Context, url, dir string) (ytfetch.Fetched, error) {
			r.fetched = append(r.fetched, url)
			return r.fetch(dir)
		},
		Mux: func(_ context.Context, video, audio, output string) error {
			r.muxed++
			return os.WriteFile(output, []byte("picture+sound"), 0o644)
		},
		Probe: func(_ context.Context, path string) (Facts, error) {
			fi, err := os.Stat(path)
			if err != nil {
				return Facts{}, err
			}
			return Facts{SizeBytes: fi.Size(), DurationMillis: 127000, Width: 1920, Height: 1080, VideoCodec: "h264", AudioCodec: "aac"}, nil
		},
		Place:      os.Rename,
		ScratchDir: t.TempDir(), Language: "en", Pace: time.Nanosecond, Clock: r.clock,
	}
	// The looker on its consumer, as Register binds it.
	spec, ok := topo.Consumer(events.ConsumerTrailers)
	require.True(t, ok, "the trailers domain's consumer is in the topology")
	stop, err := bus.Subscribe(t.Context(), spec.Subscription(), func(ctx context.Context, m events.Message) error {
		err := r.Handle(ctx, m)
		r.mu.Lock()
		r.handled[m.Envelope().ID] = append(r.handled[m.Envelope().ID], err)
		r.mu.Unlock()
		return err
	})
	require.NoError(t, err)
	t.Cleanup(stop)
	return r
}

// pass is one pass of the manager over the library, and the agent's work
// of it: every Movie and Series is planned as the trailers stage plans it,
// the looks owed are published, and so is the removal of every record
// whose item is gone; it returns once the looker has handled each. The
// pace after a fetch is on the fake clock, which is moved meanwhile.
func (r *rig) pass() {
	r.t.Helper()
	ctx := context.Background()
	now := r.clock.Now()
	var folders catalogv1.RootFolderList
	require.NoError(r.t, r.api.List(ctx, &folders))
	paths := map[string]string{}
	var roots []string
	for _, f := range folders.Items {
		paths[f.Name] = f.Spec.Path
		roots = append(roots, f.Spec.Path)
	}
	var items []client.Object
	var movies catalogv1.MovieList
	require.NoError(r.t, r.api.List(ctx, &movies))
	for i := range movies.Items {
		items = append(items, &movies.Items[i])
	}
	var series catalogv1.SeriesList
	require.NoError(r.t, r.api.List(ctx, &series))
	for i := range series.Items {
		items = append(items, &series.Items[i])
	}

	var asked []string
	publish := func(subject, id string, env *events.Envelope, err error) {
		require.NoError(r.t, err)
		rcpt, err := r.bus.Publish(ctx, subject, env, events.WithMsgID(id), events.WithExpectStream(events.StreamWorkCatalog))
		require.NoError(r.t, err)
		if !rcpt.Duplicate {
			asked = append(asked, id)
		}
	}
	live := map[string]bool{}
	for _, obj := range items {
		kind, uid := trailerplan.Kind(obj), obj.GetUID()
		live[trailers.Key(kind, string(uid))] = true
		in := trailerplan.Input{Now: now}
		in.Wanted, _ = trailerplan.Wanted(obj)
		task, ready := trailerplan.Task(obj, paths[trailerplan.RootFolder(obj)])
		in.Ready = ready
		if in.Wanted && in.Ready {
			in.Entry, in.Has = r.entry(kind, uid)
		}
		if d := trailerplan.Plan(in); d.Look {
			subject, id, env, err := trailerplan.LookMessage(task, d.Epoch, now)
			publish(subject, id, env, err)
		}
	}
	keys, err := r.KV.Keys(ctx)
	require.NoError(r.t, err)
	for _, key := range trailerplan.Gone(keys, live) {
		subject, id, env, err := trailerplan.ForgetMessage(key, roots, now)
		publish(subject, id, env, err)
	}

	deadline := time.Now().Add(20 * time.Second)
	for {
		r.mu.Lock()
		left := 0
		for _, id := range asked {
			if len(r.handled[id]) == 0 {
				left++
			}
		}
		r.mu.Unlock()
		if left == 0 {
			return
		}
		require.True(r.t, time.Now().Before(deadline), "%d tasks were not handled", left)
		r.clock.Advance(time.Millisecond)
		time.Sleep(time.Millisecond)
	}
}

// results are what the deliveries of the look of a Movie came to.
func (r *rig) results(uid types.UID) []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []error
	for id, errs := range r.handled {
		if strings.HasPrefix(id, "trailers/movie."+string(uid)+"/") {
			out = append(out, errs...)
		}
	}
	return out
}

func (r *rig) entry(kind string, uid types.UID) (trailers.Entry, bool) {
	r.t.Helper()
	e, err := r.KV.Get(context.Background(), trailers.Key(kind, string(uid)))
	if errors.Is(err, events.ErrKeyNotFound) {
		return trailers.Entry{}, false
	}
	require.NoError(r.t, err)
	got, err := trailers.Decode(e.Value)
	require.NoError(r.t, err)
	return got, true
}

func movie(name string, uid types.UID, hasFile bool, ids map[string]string) *catalogv1.Movie {
	m := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: uid},
		Spec:       catalogv1.MovieSpec{RootFolderRef: "library"},
		Status:     catalogv1.MovieStatus{HasFile: hasFile},
	}
	if ids != nil {
		m.Status.Metadata = &catalogv1.MovieMetadata{ExternalIDs: ids}
	}
	return m
}

// An item Plex has no trailer for gets the provider's pick: fetched,
// joined, placed under its root folder where no library walk enters, and
// recorded with what the file holds. The next pass fetches nothing.
func TestAnItemPlexHasNoTrailerForGetsTheProvidersPick(t *testing.T) {
	r := newRig(t, movie("lamb", "uid-lamb", true, map[string]string{"tmdb": "788929", "plex": moviePlex}))
	r.extras[moviePlex] = []json.RawMessage{plexOtherClip}
	r.videos = []trailers.Video{{Site: "YouTube", Key: "teaser00001", Type: "Teaser", Official: true, Language: "en"}, official}

	r.pass()

	e, ok := r.entry(trailers.KindMovie, "uid-lamb")
	require.True(t, ok)
	assert.Equal(t, trailers.StateReady, e.State)
	assert.Equal(t, filepath.Join(r.root, ".clustarr", "trailers", "movie-uid-lamb.mp4"), e.Path)
	assert.Equal(t, official, *e.Video)
	assert.Equal(t, int64(127000), e.DurationMillis)
	assert.Equal(t, 1080, e.Height)
	assert.Equal(t, "h264", e.VideoCodec)
	assert.Equal(t, r.clock.Now().Truncate(time.Hour), e.CheckedAt.Truncate(time.Hour))
	body, err := os.ReadFile(e.Path)
	require.NoError(t, err)
	assert.Equal(t, "picture+sound", string(body))
	assert.Equal(t, []string{"https://www.youtube.com/watch?v=hnEwJKVWjFM"}, r.fetched)
	left, err := os.ReadDir(r.ScratchDir)
	require.NoError(t, err)
	assert.Empty(t, left, "the scratch directory of the fetch is removed")

	r.pass()
	assert.Len(t, r.fetched, 1)
	assert.Equal(t, 1, r.muxed)
}

// What Plex already has, what no provider names, and what is neither
// monitored nor held are each decided without a fetch; an item whose
// metadata has not come, and one the gateway cannot answer for, are left
// for the next pass with no record.
func TestOnlyAnItemThatNeedsATrailerIsFetchedFor(t *testing.T) {
	monitored := true
	wanted := movie("wanted", "uid-wanted", false, map[string]string{"tmdb": "1"})
	wanted.Spec.Monitored = &monitored
	r := newRig(t,
		movie("has-plex-trailer", "uid-plex", true, map[string]string{"tmdb": "2", "plex": moviePlex}),
		movie("unresolved", "uid-unresolved", true, nil),
		movie("unwanted", "uid-unwanted", false, map[string]string{"tmdb": "3"}),
		movie("unanswered", "uid-unanswered", true, map[string]string{"tmdb": "4", "plex": "5d776d1796b655001fe3f324"}),
		wanted,
	)
	r.extras[moviePlex] = []json.RawMessage{plexOtherClip, plexTrailerClip}

	r.pass()

	e, ok := r.entry(trailers.KindMovie, "uid-plex")
	require.True(t, ok)
	assert.Equal(t, trailers.StatePlex, e.State)
	e, ok = r.entry(trailers.KindMovie, "uid-wanted")
	require.True(t, ok, "a monitored item without a file is decided: its trailer is there before its file")
	assert.Equal(t, trailers.StateNone, e.State)
	for _, uid := range []types.UID{"uid-unresolved", "uid-unwanted", "uid-unanswered"} {
		_, ok := r.entry(trailers.KindMovie, uid)
		assert.False(t, ok, uid)
	}
	assert.Empty(t, r.fetched)

	// A decision stands until it lapses: nothing is asked again the next
	// day, and "none" is looked at again two weeks on.
	r.videos = []trailers.Video{official}
	r.clock.Advance(24 * time.Hour)
	r.pass()
	assert.Empty(t, r.fetched)
	r.clock.Advance(trailers.NoneRecheck)
	r.pass()
	assert.Len(t, r.fetched, 1)
}

// A show is asked about by its own Plex id and then its seasons', as the
// provider's extras route answers them: a trailer on any is Plex's.
func TestAShowWithATrailerOnASeasonHasPlexs(t *testing.T) {
	show := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "succession", Namespace: ns, UID: "uid-show"},
		Spec:       catalogv1.SeriesSpec{RootFolderRef: "library"},
		Status: catalogv1.SeriesStatus{EpisodeFileCount: 39, Metadata: &catalogv1.SeriesMetadata{
			ExternalIDs: map[string]string{"tvdb": "338186", "plex": showPlex},
			PlexSeasons: []catalogv1.PlexSeasonRef{{Number: 4, ID: s4Plex}, {Number: 0, ID: "5d9c08ed46115600200ade60"}},
		}},
	}
	r := newRig(t, show)
	r.extras[showPlex] = []json.RawMessage{}
	r.extras[s4Plex] = []json.RawMessage{plexTrailerClip}
	r.videos = []trailers.Video{official}

	r.pass()

	e, ok := r.entry(trailers.KindSeries, "uid-show")
	require.True(t, ok)
	assert.Equal(t, trailers.StatePlex, e.State)
	assert.Empty(t, r.fetched)
}

// A failed fetch is recorded and tried again after its backoff, a page
// with no video is not tried again, and a site that refuses this client
// stops every fetch for an hour and records nothing.
func TestAFailedFetchBacksOffAndARefusalPausesEveryFetch(t *testing.T) {
	r := newRig(t,
		movie("a", "uid-a", true, map[string]string{"tmdb": "1"}),
		movie("b", "uid-b", true, map[string]string{"tmdb": "2"}),
	)
	r.videos = []trailers.Video{official}
	r.fetch = func(string) (ytfetch.Fetched, error) { return ytfetch.Fetched{}, errors.New("ytfetch: timed out") }

	r.pass()
	e, ok := r.entry(trailers.KindMovie, "uid-a")
	require.True(t, ok)
	assert.Equal(t, trailers.StateFailed, e.State)
	assert.Equal(t, 1, e.Attempts)
	assert.Contains(t, e.Error, "timed out")
	assert.Len(t, r.fetched, 2)

	r.pass()
	assert.Len(t, r.fetched, 2, "not before the backoff")
	r.clock.Advance(trailers.RetryAfter(1))
	r.fetch = func(string) (ytfetch.Fetched, error) { return ytfetch.Fetched{}, ytfetch.ErrUnavailable }
	r.pass()
	assert.Len(t, r.fetched, 4)
	e, _ = r.entry(trailers.KindMovie, "uid-a")
	assert.Equal(t, trailers.MaxAttempts, e.Attempts, "a page with no video is not tried again")
	r.clock.Advance(trailers.RetryAfter(trailers.MaxAttempts))
	r.pass()
	assert.Len(t, r.fetched, 4)

	// Two weeks on both are due again; the site refuses the first, and
	// the second is not asked for.
	r.clock.Advance(trailers.NoneRecheck)
	r.fetch = func(string) (ytfetch.Fetched, error) { return ytfetch.Fetched{}, ytfetch.ErrThrottled }
	r.pass()
	assert.Len(t, r.fetched, 5)
	e, _ = r.entry(trailers.KindMovie, "uid-a")
	assert.Equal(t, trailers.MaxAttempts, e.Attempts, "a refusal is not the video's failure")
	// The look that got no answer is asked for again once it has lapsed,
	// by when the pause is over.
	r.clock.Advance(trailerplan.Lapse)
	r.pass()
	assert.Len(t, r.fetched, 6)
}

// A fetched file that is not a video with sound is a failed fetch, and
// nothing is placed.
func TestAFetchedFileThatIsNotAVideoWithSoundIsNotPlaced(t *testing.T) {
	r := newRig(t, movie("a", "uid-a", true, map[string]string{"tmdb": "1"}))
	r.videos = []trailers.Video{official}
	r.Probe = func(context.Context, string) (Facts, error) {
		return Facts{DurationMillis: 127000, VideoCodec: "h264"}, nil
	}
	r.pass()
	e, ok := r.entry(trailers.KindMovie, "uid-a")
	require.True(t, ok)
	assert.Equal(t, trailers.StateFailed, e.State)
	assert.NoFileExists(t, trailers.File(r.root, trailers.KindMovie, "uid-a"))
}

// A ready trailer's file is looked for every so often: found, the record
// says when; gone, it is fetched again. The record and file of an item
// that is gone are removed -- but never a file outside a root folder's
// trailers directory, and never anything when the library reads as empty.
func TestAGoneFileIsFetchedAgainAndAGoneItemsTrailerIsRemoved(t *testing.T) {
	a := movie("a", "uid-a", true, map[string]string{"tmdb": "1"})
	b := movie("b", "uid-b", true, map[string]string{"tmdb": "2"})
	r := newRig(t, a, b)
	r.videos = []trailers.Video{official}
	r.pass()
	fileA, fileB := trailers.File(r.root, trailers.KindMovie, "uid-a"), trailers.File(r.root, trailers.KindMovie, "uid-b")
	require.FileExists(t, fileA)
	require.FileExists(t, fileB)

	// Not looked for again until it is time; then found, and marked so.
	r.clock.Advance(trailers.VerifyEvery / 2)
	r.pass()
	e, _ := r.entry(trailers.KindMovie, "uid-a")
	assert.True(t, e.VerifiedAt.IsZero())
	r.clock.Advance(trailers.VerifyEvery / 2)
	r.pass()
	e, _ = r.entry(trailers.KindMovie, "uid-a")
	assert.WithinDuration(t, r.clock.Now(), e.VerifiedAt, time.Minute, "a file found where it lies is marked found")
	assert.Equal(t, trailers.StateReady, e.State)
	assert.Len(t, r.fetched, 2, "and nothing is fetched for it")

	require.NoError(t, os.Remove(fileA))
	r.clock.Advance(trailers.VerifyEvery)
	r.pass()
	require.FileExists(t, fileA)
	assert.Len(t, r.fetched, 3)

	// A record naming a file elsewhere, as a hand-edited one might.
	outside := filepath.Join(t.TempDir(), "keep.mp4")
	require.NoError(t, os.WriteFile(outside, []byte("x"), 0o644))
	stray, err := trailers.Encode(trailers.Entry{State: trailers.StateReady, Path: outside})
	require.NoError(t, err)
	_, err = r.KV.Put(context.Background(), trailers.Key(trailers.KindMovie, "uid-stray"), stray)
	require.NoError(t, err)

	require.NoError(t, r.api.Delete(context.Background(), b))
	r.pass()
	assert.NoFileExists(t, fileB)
	_, ok := r.entry(trailers.KindMovie, "uid-b")
	assert.False(t, ok)
	_, ok = r.entry(trailers.KindMovie, "uid-stray")
	assert.False(t, ok)
	assert.FileExists(t, outside, "a file outside a trailers directory is never removed")
	require.FileExists(t, fileA)

	require.NoError(t, r.api.Delete(context.Background(), a))
	r.pass()
	assert.FileExists(t, fileA, "a library that reads as empty removes nothing")
}

// A trailer lies under the directory every library walk skips
// (fsops.ClustarrDir), so a root-folder scan never reports it as a file
// nobody owns.
func TestTrailersLieUnderTheDirectoryNoLibraryWalkEnters(t *testing.T) {
	assert.Equal(t, filepath.Join("/data/media/movies", fsops.ClustarrDir, "trailers"), trailers.Dir("/data/media/movies"))
}

// A page with no video to fetch -- removed, private, held for an age --
// gives way to the item's next best video; only when none of those tried
// has one is the item given up until its decision lapses.
func TestAnUnavailableVideoGivesWayToTheNextBest(t *testing.T) {
	second := trailers.Video{Site: "YouTube", Key: "secondbest0", Name: "Trailer 2", Type: "Trailer", Language: "en", Height: 1080, Provider: "tmdb"}
	r := newRig(t, movie("a", "uid-a", true, map[string]string{"tmdb": "1"}))
	r.videos = []trailers.Video{second, official}
	held := r.fetch
	r.fetch = func(dir string) (ytfetch.Fetched, error) {
		if len(r.fetched) == 1 {
			return ytfetch.Fetched{}, ytfetch.ErrUnavailable
		}
		return held(dir)
	}

	r.pass()

	assert.Equal(t, []string{official.URL(), second.URL()}, r.fetched)
	e, ok := r.entry(trailers.KindMovie, "uid-a")
	require.True(t, ok)
	assert.Equal(t, trailers.StateReady, e.State)
	assert.Equal(t, "secondbest0", e.Video.Key)

	// Every page tried unavailable: given up, the best video recorded last.
	r2 := newRig(t, movie("b", "uid-b", true, map[string]string{"tmdb": "2"}))
	r2.videos = []trailers.Video{official, second}
	r2.fetch = func(string) (ytfetch.Fetched, error) { return ytfetch.Fetched{}, ytfetch.ErrUnavailable }
	r2.pass()
	assert.Len(t, r2.fetched, 2)
	e, ok = r2.entry(trailers.KindMovie, "uid-b")
	require.True(t, ok)
	assert.Equal(t, trailers.StateFailed, e.State)
	assert.Equal(t, trailers.MaxAttempts, e.Attempts)

	// Any other failure is the same page's to try again, not the next's.
	r3 := newRig(t, movie("c", "uid-c", true, map[string]string{"tmdb": "3"}))
	r3.videos = []trailers.Video{official, second}
	r3.fetch = func(string) (ytfetch.Fetched, error) { return ytfetch.Fetched{}, errors.New("ytfetch: timed out") }
	r3.pass()
	assert.Equal(t, []string{official.URL()}, r3.fetched)
}

// A look that cannot be decided -- the gateway is not answering -- writes
// no record and is not acknowledged: the bus delivers it again on the
// consumer's backoff, and gives it up after the last (talos, 2026-11-17:
// the agent's first pass ran while the metadata agent was rolling).
func TestALookThatCannotBeDecidedIsDeliveredAgain(t *testing.T) {
	r := newRig(t, movie("m", "uid-m", true, map[string]string{"tmdb": "1", "plex": moviePlex}))
	asked := 0
	r.PlexExtras = func(context.Context, string) ([]json.RawMessage, error) {
		asked++
		if asked < 3 {
			return nil, errors.New("events: no responders")
		}
		return []json.RawMessage{plexTrailerClip}, nil
	}
	r.pass()
	got := r.results("uid-m")
	require.Len(t, got, 1)
	require.ErrorContains(t, got[0], "no responders")
	var discard *events.DiscardError
	assert.False(t, errors.As(got[0], &discard), "delivered again, not dead-lettered")
	_, ok := r.entry(trailers.KindMovie, "uid-m")
	assert.False(t, ok, "what could not be known is not recorded")

	// The consumer's backoff brings it back until the gateway answers.
	require.Eventually(t, func() bool {
		r.clock.Advance(time.Minute)
		_, ok := r.entry(trailers.KindMovie, "uid-m")
		return ok
	}, 20*time.Second, 2*time.Millisecond)
	e, _ := r.entry(trailers.KindMovie, "uid-m")
	assert.Equal(t, trailers.StatePlex, e.State)
	assert.Equal(t, 3, asked)
}

// A task is the manager's word, but not about where the media volume is:
// a look whose root folder lies off it, or of something that is no movie
// or series, is dead-lettered and nothing is fetched or written.
func TestATaskOffTheMediaVolumeIsRefused(t *testing.T) {
	r := newRig(t)
	item := schema.ItemRef{Kind: "Movie", Ref: schema.Ref{Namespace: ns, Name: "m", UID: "uid-m"}}
	for name, task := range map[string]schema.TrailerLookTask{
		"a root off the volume": {Item: item, Root: t.TempDir()},
		"a relative root":       {Item: item, Root: "media/movies"},
		"no root":               {Item: item},
		"no movie or series":    {Item: schema.ItemRef{Kind: "Album", Ref: item.Ref}, Root: r.root},
		"no uid":                {Item: schema.ItemRef{Kind: "Movie", Ref: schema.Ref{Name: "m"}}, Root: r.root},
	} {
		err := r.Look(context.Background(), task)
		var discard *events.DiscardError
		assert.True(t, errors.As(err, &discard), "%s: %v", name, err)
	}
	assert.Empty(t, r.fetched)
	_, ok := r.entry(trailers.KindMovie, "uid-m")
	assert.False(t, ok)

	// The record an answer is names its item, so the manager is woken by it.
	require.NoError(t, r.Look(context.Background(), schema.TrailerLookTask{Item: item, Root: r.root, IDs: map[string]string{"tmdb": "1"}}))
	e, ok := r.entry(trailers.KindMovie, "uid-m")
	require.True(t, ok)
	assert.Equal(t, &trailers.Item{Kind: "Movie", Namespace: ns, Name: "m", UID: "uid-m"}, e.Item)
}

// A look is asked for by the manager, but whether a decision still stands
// is the record's to say: a look delivered twice, or again after its
// answer, asks the gateway nothing and writes nothing -- which is what
// keeps a failed fetch's backoff. A look a moment early by this process's
// clock is one that is due.
func TestALookOfADecisionThatStillStandsDoesNothing(t *testing.T) {
	r := newRig(t)
	asked := 0
	r.Videos = func(context.Context, commonv1.MediaKind, map[string]string) ([]trailers.Video, error) {
		asked++
		return nil, nil
	}
	task := schema.TrailerLookTask{Item: schema.ItemRef{Kind: "Movie", Ref: schema.Ref{Namespace: ns, Name: "m", UID: "uid-m"}}, Root: r.root}
	require.NoError(t, r.Look(context.Background(), task))
	first, ok := r.entry(trailers.KindMovie, "uid-m")
	require.True(t, ok)
	assert.Equal(t, trailers.StateNone, first.State)
	assert.Equal(t, 1, asked)

	r.clock.Advance(time.Hour)
	require.NoError(t, r.Look(context.Background(), task))
	again, _ := r.entry(trailers.KindMovie, "uid-m")
	assert.Equal(t, first, again, "the decision stands: nothing is written")
	assert.Equal(t, 1, asked, "and nothing is asked")

	r.clock.Advance(trailers.NoneRecheck - time.Hour - 30*time.Second)
	require.NoError(t, r.Look(context.Background(), task))
	assert.Equal(t, 2, asked, "half a minute early by this clock is due")
	later, _ := r.entry(trailers.KindMovie, "uid-m")
	assert.True(t, later.CheckedAt.After(first.CheckedAt))
}
