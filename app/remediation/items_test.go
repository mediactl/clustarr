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

package remediation

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/comic"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/catalog/controller/series"
	cataloghistory "github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/app/catalog/searchplan"
	"github.com/mediactl/clustarr/app/dispatch"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

func heatFile(gen int64, labels map[string]string, st catalogv1alpha1.MediaFileStatus) *catalogv1alpha1.MediaFile {
	return &catalogv1alpha1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "heat-1080p", Generation: gen, Labels: labels},
		Spec: catalogv1alpha1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"},
			Path:     "/data/media/movies/Heat (1995)/Heat.mkv",
		},
		Status: st,
	}
}

func readyIs(s metav1.ConditionStatus) []metav1.Condition {
	return []metav1.Condition{{Type: catalogv1alpha1.MediaFileConditionReady, Status: s, Reason: "Probed"}}
}

// A status-only update wakes the file's items only when an input to their
// rollups moved (loop spec §3.3 S1', §2.14); a spec change always does.
func TestItemWakeKeys(t *testing.T) {
	heat := []Key{{Kind: KindMovie, Namespace: "media", Name: "heat"}}
	none := catalogv1alpha1.MediaFileStatus{}
	for _, tc := range []struct {
		name     string
		old, cur *catalogv1alpha1.MediaFile
		want     []Key
	}{
		{"a spec change", heatFile(1, nil, none), heatFile(2, nil, none), heat},
		{
			"the Transcoded verdict", heatFile(1, nil, none),
			heatFile(1, nil, catalogv1alpha1.MediaFileStatus{MediaInfo: &commonv1.MediaInfo{TranscodeProfile: "hevc@abc"}}), heat,
		},
		{
			"the probed audio languages", heatFile(1, nil, catalogv1alpha1.MediaFileStatus{MediaInfo: &commonv1.MediaInfo{
				Audio: []commonv1.AudioStream{{Language: "eng"}},
			}}),
			heatFile(1, nil, catalogv1alpha1.MediaFileStatus{MediaInfo: &commonv1.MediaInfo{
				Audio: []commonv1.AudioStream{{Language: "eng"}, {Language: "jpn"}},
			}}), heat,
		},
		{"probed at all", heatFile(1, nil, none), heatFile(1, nil, catalogv1alpha1.MediaFileStatus{ProbeHash: "p1"}), heat},
		{
			"a new probe hash alone", heatFile(1, nil, catalogv1alpha1.MediaFileStatus{ProbeHash: "p1"}),
			heatFile(1, nil, catalogv1alpha1.MediaFileStatus{ProbeHash: "p2"}), nil,
		},
		{
			"Ready", heatFile(1, nil, catalogv1alpha1.MediaFileStatus{Conditions: readyIs(metav1.ConditionTrue)}),
			heatFile(1, nil, catalogv1alpha1.MediaFileStatus{Conditions: readyIs(metav1.ConditionFalse)}), heat,
		},
		{
			"the transcode phase", heatFile(1, nil, catalogv1alpha1.MediaFileStatus{
				Transcode: &catalogv1alpha1.TranscodeState{Phase: catalogv1alpha1.TranscodePhaseQueued},
			}),
			heatFile(1, nil, catalogv1alpha1.MediaFileStatus{
				Transcode: &catalogv1alpha1.TranscodeState{Phase: catalogv1alpha1.TranscodePhaseRunning},
			}), heat,
		},
		{
			"the graft phase", heatFile(1, nil, catalogv1alpha1.MediaFileStatus{
				Graft: &catalogv1alpha1.GraftState{Phase: catalogv1alpha1.GraftPhaseWaiting},
			}),
			heatFile(1, nil, catalogv1alpha1.MediaFileStatus{
				Graft: &catalogv1alpha1.GraftState{Phase: catalogv1alpha1.GraftPhaseRunning},
			}), heat,
		},
		{
			"the graft block's tag", heatFile(1, nil, catalogv1alpha1.MediaFileStatus{
				Graft: &catalogv1alpha1.GraftState{Phase: catalogv1alpha1.GraftPhaseSucceeded},
			}),
			heatFile(1, nil, catalogv1alpha1.MediaFileStatus{
				Graft: &catalogv1alpha1.GraftState{Phase: catalogv1alpha1.GraftPhaseSucceeded, Tag: "graft@1"},
			}), heat,
		},
		{"the flat graftTag", heatFile(1, nil, none), heatFile(1, nil, catalogv1alpha1.MediaFileStatus{GraftTag: "graft@1"}), heat},
		{
			"probe metadata outside the rollups", heatFile(1, nil, catalogv1alpha1.MediaFileStatus{ProbeVersion: 1}),
			heatFile(1, nil, catalogv1alpha1.MediaFileStatus{ProbeVersion: 2}), nil,
		},
		{
			"the loop's own sequence", heatFile(1, nil, catalogv1alpha1.MediaFileStatus{LastSeq: 1}),
			heatFile(1, nil, catalogv1alpha1.MediaFileStatus{LastSeq: 2}), nil,
		},
		{"naming", heatFile(1, nil, none), heatFile(1, nil, catalogv1alpha1.MediaFileStatus{
			Naming: &catalogv1alpha1.NamingStatus{ExpectedPath: "/x.mkv"},
		}), nil},
		{"a label", heatFile(1, nil, none), heatFile(1, map[string]string{"tier": "hd"}, none), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, itemWakeKeys(tc.old, tc.cur))
		})
	}
	assert.Equal(t, heat, itemWakeKeys(nil, heatFile(1, nil, none)), "a missing old object reads as a create")
}

// Marking a transcoded file upgradeable moves its Transcoded verdict, so it
// wakes the file's items, which then read it below the cutoff; an
// annotation otherwise wakes none.
func TestMarkingATranscodeUpgradeableWakesItsItems(t *testing.T) {
	final := heatFile(1, nil, catalogv1alpha1.MediaFileStatus{MediaInfo: &commonv1.MediaInfo{TranscodeProfile: "hevc@abc"}})
	marked := final.DeepCopy()
	marked.Annotations = map[string]string{catalogv1alpha1.AnnotationUpgradeable: "true"}
	assert.Equal(t, []Key{{Kind: KindMovie, Namespace: "media", Name: "heat"}}, itemWakeKeys(final, marked))
}

// TestFileSignatureMovesWithTheGraftBlock (loop spec §3.3 S1'): the item
// key wakes when its file's graft phase or tag changes, which is how
// status.audio.graft follows the graft; a graft message alone does not.
func TestFileSignatureMovesWithTheGraftBlock(t *testing.T) {
	mf := &catalogv1alpha1.MediaFile{Status: catalogv1alpha1.MediaFileStatus{ProbeHash: "h1"}}
	base := SignatureOf(mf)
	waiting := mf.DeepCopy()
	waiting.Status.Graft = &catalogv1alpha1.GraftState{Phase: catalogv1alpha1.GraftPhaseWaiting}
	assert.NotEqual(t, base, SignatureOf(waiting))
	failed := waiting.DeepCopy()
	failed.Status.Graft.Phase = catalogv1alpha1.GraftPhaseFailed
	assert.NotEqual(t, SignatureOf(waiting), SignatureOf(failed))
	tagged := mf.DeepCopy()
	tagged.Status.GraftTag = "tag-1"
	assert.NotEqual(t, base, SignatureOf(tagged))
	blockTag := waiting.DeepCopy()
	blockTag.Status.Graft.Tag = "tag-1"
	assert.NotEqual(t, SignatureOf(waiting), SignatureOf(blockTag))
	message := waiting.DeepCopy()
	message.Status.Graft.Message = "waiting for a graft slot"
	assert.Equal(t, SignatureOf(waiting), SignatureOf(message), "a graft message alone wakes no item")
}

// A probe that reads a file as ending before its own chapters do, or as
// whole again, wakes the file's items, which hold it against the cutoff
// (MediaFile.TruncatedBy, owner 2026-11-25); a length that moves within a
// whole file wakes none.
func TestAProbeThatReadsAFileCutShortWakesItsItems(t *testing.T) {
	probed := func(runtimeMillis int64) *catalogv1alpha1.MediaFile {
		return heatFile(1, nil, catalogv1alpha1.MediaFileStatus{ProbeHash: "h1", MediaInfo: &commonv1.MediaInfo{
			VideoCodec: "hevc", RuntimeMillis: runtimeMillis, ChapterList: []commonv1.Chapter{{EndMillis: 6_339_760}},
		}})
	}
	whole, short := probed(6_339_760), probed(1_689_392)
	heat := []Key{{Kind: KindMovie, Namespace: "media", Name: "heat"}}
	assert.Equal(t, heat, itemWakeKeys(whole, short))
	assert.Equal(t, heat, itemWakeKeys(short, whole))
	assert.Equal(t, heat, itemWakeKeys(short, probed(4_000_000)), "its length is what its item judges")
	assert.Empty(t, itemWakeKeys(whole, probed(6_339_000)), "a whole file's length alone wakes no item")
}

type recordingItem struct {
	res  reconcile.Result
	seen []types.NamespacedName
}

func (r *recordingItem) ReconcileItem(_ context.Context, nn types.NamespacedName) (reconcile.Result, error) {
	r.seen = append(r.seen, nn)
	return r.res, nil
}

func (r *recordingItem) Watches() []rollup.Watch { return nil }

// An item key reaches its kind's path, and the timer it asks for is a Due
// requeue (loop spec §3.11); a file key never reaches the item path.
func TestItemReconcilerDispatchesByKind(t *testing.T) {
	movies := &recordingItem{res: reconcile.Result{RequeueAfter: time.Hour}}
	ir := &ItemReconciler{Items: map[KeyKind]rollup.Item{KindMovie: movies}}
	res, err := ir.Reconcile(context.Background(), Key{Kind: KindMovie, Namespace: "media", Name: "heat"})
	require.NoError(t, err)
	assert.Equal(t, []types.NamespacedName{{Namespace: "media", Name: "heat"}}, movies.seen)
	assert.Equal(t, time.Hour, res.RequeueAfter)
	require.NotNil(t, res.Priority)
	assert.Equal(t, PriorityTimed, *res.Priority)

	movies.res = reconcile.Result{}
	res, err = ir.Reconcile(context.Background(), Key{Kind: KindMovie, Namespace: "media", Name: "heat"})
	require.NoError(t, err)
	assert.Nil(t, res.Priority, "no timer, no priority")

	_, err = ir.Reconcile(context.Background(), Key{Kind: KindAlbum, Namespace: "media", Name: "x"})
	require.Error(t, err)
	assert.True(t, errors.Is(err, reconcile.TerminalError(nil)), "a kind with no path is not retried")

	r := &Reconciler{Items: *ir}
	_, err = r.Reconcile(context.Background(), Key{Kind: KindMovie, Namespace: "media", Name: "ridley"})
	require.NoError(t, err)
	assert.Equal(t, types.NamespacedName{Namespace: "media", Name: "ridley"}, movies.seen[len(movies.seen)-1], "the loop routes an item key to Items")
}

// TestEveryItemKindIsALoopKey (ADR-0019 A3.2; 2026-11-10 design D2): every
// catalog item kind is a loop key -- the six file-backed kinds, the owners
// of their episodes' and issues' grabs (Series, Comic) and the containers of
// their albums and books (Artist, Author). A MediaRef kind, a cached object,
// an ItemRef and a history target of each kind all map to a key, and the
// four containers say so.
func TestEveryItemKindIsALoopKey(t *testing.T) {
	kinds := map[commonv1.MediaKind]struct {
		key KeyKind
		obj client.Object
	}{
		commonv1.MediaKindMovie:     {KindMovie, &catalogv1alpha1.Movie{}},
		commonv1.MediaKindEpisode:   {KindEpisode, &catalogv1alpha1.Episode{}},
		commonv1.MediaKindAlbum:     {KindAlbum, &catalogv1alpha1.Album{}},
		commonv1.MediaKindBook:      {KindBook, &catalogv1alpha1.Book{}},
		commonv1.MediaKindAudiobook: {KindAudiobook, &catalogv1alpha1.Audiobook{}},
		commonv1.MediaKindIssue:     {KindIssue, &catalogv1alpha1.Issue{}},
		commonv1.MediaKindSeries:    {KindSeries, &catalogv1alpha1.Series{}},
		commonv1.MediaKindComic:     {KindComic, &catalogv1alpha1.Comic{}},
		commonv1.MediaKindArtist:    {KindArtist, &catalogv1alpha1.Artist{}},
		commonv1.MediaKindAuthor:    {KindAuthor, &catalogv1alpha1.Author{}},
	}
	for mk, want := range kinds {
		got, ok := ItemKind(mk)
		require.True(t, ok, mk)
		assert.Equal(t, want.key, got)
		assert.Equal(t, KeyKind(strings.ToUpper(string(mk[:1]))+string(mk[1:])), got, "the key kind is the object Kind's spelling")
		obj, ok := newItemObject(got)
		require.True(t, ok, got)
		assert.IsType(t, want.obj, obj)
		k, ok := itemRefKey(schema.ItemRef{Kind: string(want.key), Namespace: "media", Name: "x"})
		require.True(t, ok)
		assert.Equal(t, Key{Kind: want.key, Namespace: "media", Name: "x"}, k)
		k, ok = targetKey(cataloghistory.Target{Kind: string(want.key), Namespace: "media", Name: "x"})
		require.True(t, ok)
		assert.Equal(t, Key{Kind: want.key, Namespace: "media", Name: "x"}, k)
	}
	for _, k := range []KeyKind{KindSeries, KindComic, KindArtist, KindAuthor} {
		assert.True(t, k.Container(), "%s fans out and rolls up children", k)
	}
	for _, k := range []KeyKind{KindMovie, KindEpisode, KindAlbum, KindBook, KindAudiobook, KindIssue, KindMediaFile} {
		assert.False(t, k.Container(), "%s holds files, not children", k)
	}
	_, ok := ItemKind("")
	assert.False(t, ok, "no kind is no key")
	_, ok = itemRefKey(schema.ItemRef{Kind: "MediaFile", Namespace: "media", Name: "x"})
	assert.False(t, ok, "a file is not an item key")
	_, ok = itemRefKey(schema.ItemRef{Kind: string(KindSeries), Namespace: "media"})
	assert.False(t, ok, "a ref with no name names no item")
}

// update is an update event from o to n with distinct resourceVersions:
// TypedFuncs reads an update whose resourceVersion did not move as a resync
// and enqueues it at handler.LowPriority.
func update(o, n client.Object) event.TypedUpdateEvent[client.Object] {
	o, n = o.DeepCopyObject().(client.Object), n.DeepCopyObject().(client.Object)
	o.SetResourceVersion("1")
	n.SetResourceVersion("2")
	return event.TypedUpdateEvent[client.Object]{ObjectOld: o, ObjectNew: n}
}

// recordingQueue records what a handler enqueues and at which priority.
type recordingQueue struct {
	priorityqueue.PriorityQueue[Key]
	added map[Key]int
}

func newRecordingQueue() *recordingQueue { return &recordingQueue{added: map[Key]int{}} }

func (q *recordingQueue) Add(k Key) { q.added[k] = 0 }

func (q *recordingQueue) AddWithOpts(o priorityqueue.AddOpts, ks ...Key) {
	for _, k := range ks {
		p := 0
		if o.Priority != nil {
			p = *o.Priority
		}
		q.added[k] = p
	}
}

// indexBuilder hands each index RegisterIndexes-style functions register to
// a fake client builder: the extractors are the real ones.
type indexBuilder struct{ b *fake.ClientBuilder }

func (i indexBuilder) IndexField(_ context.Context, obj client.Object, field string, fn client.IndexerFunc) error {
	i.b.WithIndex(obj, field, fn)
	return nil
}

func episodeOf(name, series string, season, number int32) *catalogv1alpha1.Episode {
	return &catalogv1alpha1.Episode{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: name},
		Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: series, SeasonNumber: season, EpisodeNumber: number},
	}
}

// TestS24WakesOnlyTheCoveredEpisodes (ADR-0019 §6.11): a Series whose
// entries changed wakes the Episodes its old and new entries cover, through
// .spec.seriesRef -- never its other episodes, never another series' --
// and a Series status write that moves no entry wakes nothing. Comic does
// the same for its Issues.
func TestS24WakesOnlyTheCoveredEpisodes(t *testing.T) {
	b := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme())
	require.NoError(t, series.RegisterIndexes(context.Background(), indexBuilder{b}))
	require.NoError(t, comic.RegisterIndexes(context.Background(), indexBuilder{b}))
	issue := func(name, comicRef, number string) *catalogv1alpha1.Issue {
		return &catalogv1alpha1.Issue{
			ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: name},
			Spec:       catalogv1alpha1.IssueSpec{ComicRef: comicRef, Number: number},
		}
	}
	c := b.WithObjects(
		episodeOf("show-s01e01", "show", 1, 1), episodeOf("show-s01e02", "show", 1, 2), episodeOf("show-s01e03", "show", 1, 3),
		episodeOf("show-s02e01", "show", 2, 1), episodeOf("other-s01e01", "other", 1, 1),
		issue("saga-1", "saga", "1"), issue("saga-2", "saga", "2"), issue("x-men-1", "x-men", "1"),
	).Build()
	ep := func(s, n int32) catalogv1alpha1.EpisodeNumber {
		return catalogv1alpha1.EpisodeNumber{Season: s, Number: n}
	}
	show := func(entries ...catalogv1alpha1.DownloadEntry) *catalogv1alpha1.Series {
		s := &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "show"}}
		s.Status.Downloads = entries
		return s
	}
	key := func(kind KeyKind, name string) Key { return Key{Kind: kind, Namespace: "media", Name: name} }

	h := containerWakes(c, KindSeries)
	q := newRecordingQueue()
	old := show(catalogv1alpha1.DownloadEntry{ID: "a", Phase: commonv1.DownloadPhaseDownloading, Episodes: []catalogv1alpha1.EpisodeNumber{ep(1, 1)}})
	cur := show(catalogv1alpha1.DownloadEntry{ID: "a", Phase: commonv1.DownloadPhaseImported, Episodes: []catalogv1alpha1.EpisodeNumber{ep(1, 1)}},
		catalogv1alpha1.DownloadEntry{ID: "b", Phase: commonv1.DownloadPhaseQueued, Episodes: []catalogv1alpha1.EpisodeNumber{ep(1, 2), ep(2, 1)}})
	h.Update(context.Background(), update(old, cur), q)
	assert.Equal(t, map[Key]int{key(KindEpisode, "show-s01e01"): 0, key(KindEpisode, "show-s01e02"): 0, key(KindEpisode, "show-s02e01"): 0}, q.added)

	q = newRecordingQueue()
	gone := show()
	h.Update(context.Background(), update(cur, gone), q)
	assert.Equal(t, map[Key]int{key(KindEpisode, "show-s01e01"): 0, key(KindEpisode, "show-s01e02"): 0, key(KindEpisode, "show-s02e01"): 0}, q.added,
		"entries that went wake the episodes they covered")

	// A pack over a season and a single in another: the single's phase
	// moving wakes the single's episode and none of the pack's (talos,
	// 2026-11-28: every episode any entry covered was woken, 13,849 passes
	// in a settled half hour).
	q = newRecordingQueue()
	pack := catalogv1alpha1.DownloadEntry{ID: "pack", Phase: commonv1.DownloadPhaseDownloading, Episodes: []catalogv1alpha1.EpisodeNumber{ep(1, 1), ep(1, 2), ep(1, 3)}}
	h.Update(context.Background(), update(
		show(pack, catalogv1alpha1.DownloadEntry{ID: "single", Phase: commonv1.DownloadPhaseQueued, Episodes: []catalogv1alpha1.EpisodeNumber{ep(2, 1)}}),
		show(pack, catalogv1alpha1.DownloadEntry{ID: "single", Phase: commonv1.DownloadPhaseDownloading, Episodes: []catalogv1alpha1.EpisodeNumber{ep(2, 1)}}),
	), q)
	assert.Equal(t, map[Key]int{key(KindEpisode, "show-s02e01"): 0}, q.added, "an entry that moved woke episodes only another, unmoved entry covers")

	q = newRecordingQueue()
	same := cur.DeepCopy()
	same.Status.EpisodeCount = 9
	h.Update(context.Background(), update(cur, same), q)
	assert.Empty(t, q.added, "a write that moves no entry wakes nothing")

	hc := containerWakes(c, KindComic)
	q = newRecordingQueue()
	oc := &catalogv1alpha1.Comic{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "saga"}}
	nc := oc.DeepCopy()
	nc.Status.Downloads = []catalogv1alpha1.DownloadEntry{{ID: "c", Phase: commonv1.DownloadPhaseQueued, Issues: []string{"2"}}}
	hc.Update(context.Background(), update(oc, nc), q)
	assert.Equal(t, map[Key]int{key(KindIssue, "saga-2"): 0}, q.added)
}

// A watch's SkipInitial drops what it calls idle from the cache's initial
// list only (owner, 2026-10-28: a manager's start queued 39,296 keys, 74% of
// them Episodes): an initial-list object it does not call idle is enqueued at
// the initial list's LowPriority, and a later create of an idle one as before.
func TestTheInitialListLeavesOutWhatAWatchCallsIdle(t *testing.T) {
	quiet := map[string]bool{"show-s01e01": true}
	h := watchHandler(KindEpisode, rollup.Watch{Map: rollup.Self, SkipInitial: func(_ context.Context, o client.Object) bool {
		return quiet[o.GetName()]
	}})
	create := func(name string, initial bool) event.TypedCreateEvent[client.Object] {
		return event.TypedCreateEvent[client.Object]{Object: episodeOf(name, "show", 1, 1), IsInInitialList: initial}
	}
	key := func(name string) Key { return Key{Kind: KindEpisode, Namespace: "media", Name: name} }

	q := newRecordingQueue()
	h.Create(context.Background(), create("show-s01e01", true), q)
	h.Create(context.Background(), create("show-s01e02", true), q)
	assert.Equal(t, map[Key]int{key("show-s01e02"): handler.LowPriority}, q.added)

	q = newRecordingQueue()
	h.Create(context.Background(), create("show-s01e01", false), q)
	assert.Equal(t, map[Key]int{key("show-s01e01"): 0}, q.added, "only the initial list is pruned")

	q = newRecordingQueue()
	plain := watchHandler(KindEpisode, rollup.Watch{Map: rollup.Self})
	plain.Create(context.Background(), create("show-s01e01", true), q)
	assert.Equal(t, map[Key]int{key("show-s01e01"): handler.LowPriority}, q.added, "a watch without SkipInitial prunes nothing")
}

// timedQueue records a handler's delayed adds.
type timedQueue struct {
	priorityqueue.PriorityQueue[Key]
	after map[Key]priorityqueue.AddOpts
}

func (q *timedQueue) AddWithOpts(o priorityqueue.AddOpts, ks ...Key) {
	for _, k := range ks {
		q.after[k] = o
	}
}

// An item its watch's SkipInitial leaves out of a manager's start is still
// woken when the watch's IdleWake says it is owed a pass, as its own pass's
// timed requeue would have woken it: on talos (2026-11-26) an idle Album's
// document was refreshed only at a manager start after it came due, so all
// 6,884 came due at one start. One IdleWake owes nothing is left alone, and
// an item that is not idle is enqueued as before.
func TestAnItemLeftOutOfTheInitialListIsWokenWhenItsWatchSaysSo(t *testing.T) {
	owed := map[string]time.Duration{"show-s01e01": 3 * time.Hour}
	h := watchHandler(KindEpisode, rollup.Watch{
		Map:         rollup.Self,
		SkipInitial: func(_ context.Context, o client.Object) bool { return o.GetName() != "show-s01e03" },
		IdleWake:    func(_ context.Context, o client.Object) time.Duration { return owed[o.GetName()] },
	})
	key := func(name string) Key { return Key{Kind: KindEpisode, Namespace: "media", Name: name} }
	q := &timedQueue{after: map[Key]priorityqueue.AddOpts{}}
	for _, name := range []string{"show-s01e01", "show-s01e02", "show-s01e03"} {
		h.Create(context.Background(), event.TypedCreateEvent[client.Object]{Object: episodeOf(name, "show", 1, 1), IsInInitialList: true}, q)
	}
	require.Contains(t, q.after, key("show-s01e01"), "the idle item owed a pass is enqueued for then")
	assert.Equal(t, 3*time.Hour, q.after[key("show-s01e01")].After)
	require.NotNil(t, q.after[key("show-s01e01")].Priority)
	assert.Equal(t, PriorityTimed, *q.after[key("show-s01e01")].Priority)
	assert.NotContains(t, q.after, key("show-s01e02"), "an idle item owed nothing is left out")
	require.Contains(t, q.after, key("show-s01e03"), "an item that is not idle is enqueued as before")
	assert.Zero(t, q.after[key("show-s01e03")].After)
}

// A file's initial-list create wakes none of its items: every item's own
// watch lists it at the same start, and that one decides whether it is idle.
func TestFileWakesLeaveTheInitialListToTheItems(t *testing.T) {
	ir := &ItemReconciler{Items: map[KeyKind]rollup.Item{KindMovie: &recordingItem{}}}
	h := ir.fileWakes()
	q := newRecordingQueue()
	h.Create(context.Background(), event.TypedCreateEvent[client.Object]{Object: heatFile(1, nil, catalogv1alpha1.MediaFileStatus{}), IsInInitialList: true}, q)
	assert.Empty(t, q.added)

	h.Create(context.Background(), event.TypedCreateEvent[client.Object]{Object: heatFile(1, nil, catalogv1alpha1.MediaFileStatus{})}, q)
	assert.Equal(t, map[Key]int{{Kind: KindMovie, Namespace: "media", Name: "heat"}: 0}, q.added, "a new file still wakes its items")
}

// A file that ends before its own chapters do wakes its items at a start
// too: a transcoded Episode is idle to its own watch, so no pass would hold
// its file against its listed runtime (MediaFile.CutShort) -- talos'
// transcodes cut short before 2026-11-25 would never be judged. A whole
// file's initial-list create still wakes none.
func TestAFileShortOfItsChaptersWakesItsItemsAtAStart(t *testing.T) {
	ir := &ItemReconciler{Items: map[KeyKind]rollup.Item{KindMovie: &recordingItem{}}}
	h := ir.fileWakes()
	probed := func(runtimeMillis int64) *catalogv1alpha1.MediaFile {
		return heatFile(1, nil, catalogv1alpha1.MediaFileStatus{ProbeHash: "h1", MediaInfo: &commonv1.MediaInfo{
			VideoCodec: "hevc", RuntimeMillis: runtimeMillis, ChapterList: []commonv1.Chapter{{EndMillis: 6_339_760}},
		}})
	}
	q := newRecordingQueue()
	h.Create(context.Background(), event.TypedCreateEvent[client.Object]{Object: probed(6_339_760), IsInInitialList: true}, q)
	assert.Empty(t, q.added, "a whole file")
	h.Create(context.Background(), event.TypedCreateEvent[client.Object]{Object: probed(1_689_392), IsInInitialList: true}, q)
	assert.Equal(t, map[Key]int{{Kind: KindMovie, Namespace: "media", Name: "heat"}: handler.LowPriority}, q.added,
		"at the initial list's priority")
}

// passSeconds is clustarr_remediation_pass_seconds' sample count for kind
// and phase, read through client_model as passes is.
func passSeconds(t *testing.T, kind KeyKind, phase string) uint64 {
	t.Helper()
	var m dto.Metric
	h, ok := metrics.RemediationPassSeconds.WithLabelValues(string(kind), phase).(prometheus.Metric)
	require.True(t, ok)
	require.NoError(t, h.Write(&m))
	return m.GetHistogram().GetSampleCount()
}

// Every item pass is timed by its kind (owner, 2026-10-28: about one pass in
// six took 6-10 s and nothing said which), so a slow kind shows in the
// manager's metrics without a profile.
func TestAnItemPassIsTimedByItsKind(t *testing.T) {
	before := passSeconds(t, KindMovie, PassPhaseTotal)
	ir := &ItemReconciler{Items: map[KeyKind]rollup.Item{KindMovie: &recordingItem{}}}
	_, err := ir.Reconcile(context.Background(), Key{Kind: KindMovie, Namespace: "media", Name: "heat"})
	require.NoError(t, err)
	assert.Equal(t, before+1, passSeconds(t, KindMovie, PassPhaseTotal))
}

// rebuildable is a dispatch.Source with nothing in flight.
type rebuildable struct{ durable string }

func (r rebuildable) Durable() string { return r.durable }

func (rebuildable) Rebuild(context.Context, client.Reader) ([]dispatch.Outstanding, error) {
	return nil, nil
}

// noopStage applies to every kind and plans nothing.
type noopStage struct{}

func (noopStage) Name() ItemStageName                                       { return StageSearch }
func (noopStage) Applies(KeyKind) bool                                      { return true }
func (noopStage) Plan(context.Context, *Env, *ItemView) (ItemResult, error) { return ItemResult{}, nil }

// A pass that finds its item gone forgets the item's slots on the
// rebuildable durables, whatever their sub: a search in flight for a deleted
// Episode held a slot that never lapses. Another durable's slot of it, which
// lapses on its own and carries an owner's teardown, stays.
func TestAnItemFoundGoneForgetsItsRebuildableSlots(t *testing.T) {
	ledger := dispatch.New(dispatch.Options{Topology: events.Default()})
	ledger.Register(rebuildable{durable: searchplan.Durable})
	gone := dispatch.Key{Kind: "Episode", Namespace: "media", Name: "deleted-s01e01", Sub: cataloghistory.DispatchSubSearch}
	kept := dispatch.Key{Kind: "Episode", Namespace: "media", Name: "other-s01e01", Sub: cataloghistory.DispatchSubSearch}
	engine := dispatch.Key{Kind: "Episode", Namespace: "media", Name: "deleted-s01e01", Sub: "entry-uid"}
	ledger.Published(searchplan.Durable, gone, 7)
	ledger.Published(searchplan.Durable, kept, 7)
	ledger.Published(events.ConsumerCatalogMetadata, engine, 7)

	ir := &ItemReconciler{
		Items:    map[KeyKind]rollup.Item{KindEpisode: &recordingItem{}},
		Stages:   []ItemStage{noopStage{}},
		Env:      &Env{Reader: fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).Build()},
		Dispatch: ledger,
	}
	_, err := ir.Reconcile(t.Context(), Key{Kind: KindEpisode, Namespace: "media", Name: "deleted-s01e01"})
	require.NoError(t, err)

	assert.False(t, ledger.Holds(searchplan.Durable, gone, 7), "the deleted item's search slot is forgotten")
	assert.True(t, ledger.Holds(searchplan.Durable, kept, 7), "another item's stays")
	assert.True(t, ledger.Holds(events.ConsumerCatalogMetadata, engine, 7), "a lapsing durable's slot stays")
}

// A ledger wake names its item by kind: an item kind maps to its key, any
// other kind to none.
func TestALedgerWakeMapsToItsItemKey(t *testing.T) {
	k, ok := ledgerKey(dispatch.Key{Kind: "Episode", Namespace: "media", Name: "kingdom-s02e05", Sub: cataloghistory.DispatchSubSearch})
	require.True(t, ok)
	assert.Equal(t, Key{Kind: KindEpisode, Namespace: "media", Name: "kingdom-s02e05"}, k)
	k, ok = ledgerKey(dispatch.Key{Kind: "Series", Namespace: "media", Name: "kingdom", Sub: cataloghistory.DispatchSubSeasonSearch})
	require.True(t, ok)
	assert.Equal(t, KindSeries, k.Kind)
	_, ok = ledgerKey(dispatch.Key{Kind: "MediaFile", Namespace: "media", Name: "heat-1080p"})
	assert.False(t, ok)
}

// The item key wakes when a probe first reads its file's shape, or the
// shape changes class: a file probed before ProbeVersion 5 gains its
// display aspect ratio with nothing else moving, and its Episode is then
// held against the shape its series is kept in (owner, 2026-11-17). A
// ratio moving within one shape wakes no item.
func TestFileSignatureMovesWithThePicturesShape(t *testing.T) {
	mf := &catalogv1alpha1.MediaFile{Status: catalogv1alpha1.MediaFileStatus{
		ProbeHash: "h1", MediaInfo: &commonv1.MediaInfo{Width: 720, Height: 480},
	}}
	base := SignatureOf(mf)
	wide := mf.DeepCopy()
	wide.Status.MediaInfo.DisplayAspectMilli = 1778
	assert.NotEqual(t, base, SignatureOf(wide), "the shape is read")
	full := mf.DeepCopy()
	full.Status.MediaInfo.DisplayAspectMilli = 1333
	assert.NotEqual(t, SignatureOf(wide), SignatureOf(full), "the other shape")
	scope := mf.DeepCopy()
	scope.Status.MediaInfo.DisplayAspectMilli = 2400
	assert.Equal(t, SignatureOf(wide), SignatureOf(scope), "a wider widescreen is the same shape")
}

// memoItem records whether its pass's context keeps the library's lists.
type memoItem struct {
	active bool
	ctx    context.Context
}

func (m *memoItem) ReconcileItem(ctx context.Context, _ types.NamespacedName) (reconcile.Result, error) {
	m.active, m.ctx = library.ListMemoActive(ctx), ctx
	return reconcile.Result{}, nil
}

func (m *memoItem) Watches() []rollup.Watch { return nil }

// TestAPassKeepsItsListsUntilItEnds (the architect, 2026-12-02): every
// pass's context keeps the library's lists (library.WithListMemo), so its
// stages and its kind's own pass read one list once; once the pass ends
// the memo is done, and a goroutine that outlives the pass on its context
// reads afresh. Falsify by not installing the memo in Reconcile, or not
// ending it.
func TestAPassKeepsItsListsUntilItEnds(t *testing.T) {
	item := &memoItem{}
	r := &Reconciler{Items: ItemReconciler{Items: map[KeyKind]rollup.Item{KindMovie: item}}}
	_, err := r.Reconcile(context.Background(), Key{Kind: KindMovie, Namespace: "media", Name: "heat"})
	require.NoError(t, err)
	assert.True(t, item.active, "the pass's lists were not kept")
	assert.False(t, library.ListMemoActive(item.ctx), "the pass's memo outlived it")
}

// TestAPassThatSentAndChangedNothingIsANoop (the architect, 2026-12-02): a
// pass's outcome says whether it changed anything, not whether it sent an
// apply. 5,300 never-passed Episodes on talos read as "applied" though the
// store wrote none of them. Falsify by counting sends.
func TestAPassThatSentAndChangedNothingIsANoop(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		err                    error
		unchanged, sent, wrote bool
		want                   string
	}{
		{name: "an apply sent that changed the item", sent: true, wrote: true, want: passApplied},
		{name: "an apply sent that changed nothing", sent: true, want: passNoop},
		{name: "an apply kept back as the item is", unchanged: true, want: passUnchanged},
		{name: "no apply, an effect that wrote", wrote: true, want: passApplied},
		{name: "a pass that failed", err: errors.New("x"), sent: true, want: passError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, itemOutcome(tc.err, tc.unchanged, tc.sent, tc.wrote))
		})
	}
}
