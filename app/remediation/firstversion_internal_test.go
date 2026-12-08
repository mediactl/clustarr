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
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// listedWhen is a handler's registration with its informer whose initial
// list the test says is dealt with.
type listedWhen struct{ dealt atomic.Bool }

func (l *listedWhen) HasSynced() bool { return l.dealt.Load() }

// handledOf is the handled versions told since the last take, in order.
func handledOf(lines []string) []string {
	var out []string
	for _, l := range lines {
		if strings.HasPrefix(l, "handled ") {
			out = append(out, l)
		}
	}
	return out
}

// firstVersionHarness is resourceHarness as the loop sets a start up: it
// keeps each resource's first version and holds early handled versions,
// and every kind's watch says whether its initial list is dealt with.
func firstVersionHarness(t *testing.T, start *recordedStart) (*wakeTable, *watches, *recordedProgress, map[string][]client.Object, func(ctx context.Context, m *watchMux) ([]client.Object, error), *listedWhen) {
	t.Helper()
	w, ws, p, cached, list := resourceHarness(t, start)
	w.awaitResources()
	listed := &listedWhen{}
	for _, typ := range ws.order {
		ws.by[typ].watch = &kindWatch{reg: listed}
	}
	return w, ws, p, cached, list, listed
}

// TestAStartComparesAResourceAtTheVersionItsInitialListCarried is set 12's
// start on talos (2026-11-28). The manager's own RootFolder controller
// rewrote each RootFolder's free space ten seconds into the start, after
// the loop's watch had been handed its initial list and before the
// reckoning; the loop's handler was still busy with that list. The
// reckoning listed the resources again, found them at the new version
// against the old one in the store, and replayed four RootFolders to
// 35,510 files as changed while no manager ran.
//
// A start compares a resource at the version its kind's handler was
// handed in the initial list. It waits for every such handler to have
// dealt with its list. What a live event before the reckoning leaves as
// handled is held until the reckoning has read the store, and written
// then.
func TestAStartComparesAResourceAtTheVersionItsInitialListCarried(t *testing.T) {
	nn := func(name string) types.NamespacedName { return types.NamespacedName{Namespace: "media", Name: name} }
	ctx := context.Background()
	stored := func() *recordedStart {
		return &recordedStart{
			cursors: map[string]StoredCursor{resourcesSource: {Floor: 1}},
			handled: map[string]map[types.NamespacedName]string{"QualityProfile": {nn("heat"): "7", nn("quiet"): "4"}},
			passed:  map[string]map[types.NamespacedName]struct{}{"QualityProfile": {nn("heat"): {}, nn("quiet"): {}}},
			refs:    map[string][]Key{},
		}
	}
	movie := func(name, rv string) *catalogv1alpha1.QualityProfile {
		return &catalogv1alpha1.QualityProfile{ObjectMeta: at("media", name, rv)}
	}
	queue := func(t *testing.T) workqueue.TypedRateLimitingInterface[Key] {
		q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[Key]())
		t.Cleanup(q.ShutDown)
		return q
	}
	initial := func(mux *watchMux, q workqueue.TypedRateLimitingInterface[Key], objs ...client.Object) {
		for _, o := range objs {
			mux.Create(ctx, event.TypedCreateEvent[client.Object]{Object: o, IsInInitialList: true}, q)
		}
	}

	t.Run("a resource the manager itself wrote before the reckoning has not changed", func(t *testing.T) {
		w, ws, p, cached, list, listed := firstVersionHarness(t, stored())
		mux, q := ws.by[reflect.TypeOf(&catalogv1alpha1.QualityProfile{})], queue(t)
		done := make(chan error, 1)
		go func() { done <- w.reckon(ctx, ws, nil, list) }()
		select {
		case <-done:
			t.Fatal("the reckoning was made before the handlers had dealt with their initial lists")
		case <-time.After(150 * time.Millisecond):
		}

		// The initial list, as the store last knew both; then the manager's
		// own controller writes one of them.
		initial(mux, q, movie("heat", "7"), movie("quiet", "4"))
		p.take()
		mux.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: movie("quiet", "4"), ObjectNew: movie("quiet", "5")}, q)
		assert.Empty(t, handledOf(p.take()), "a live event before the reckoning wrote its handled version: the reckoning reads it as the stored one")
		// The cache holds the new version by the time the reckoning lists.
		cached["QualityProfile"] = []client.Object{movie("heat", "7"), movie("quiet", "5")}
		listed.dealt.Store(true)
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("the reckoning was never made")
		}

		sh := w.shadow
		assert.True(t, sh.armed)
		assert.Empty(t, sh.blind)
		assert.Empty(t, sh.wake, "a resource written after its initial list was replayed as changed while no manager ran")
		assert.Equal(t, []string{"handled QualityProfile/quiet 5"}, handledOf(p.take()), "the handled version held for the reckoning was not written once it had read the store")

		// From here a live event writes its own.
		mux.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: movie("quiet", "5"), ObjectNew: movie("quiet", "6")}, q)
		assert.Equal(t, []string{"handled QualityProfile/quiet 6"}, handledOf(p.take()))
		// And the settled start does not put the version it found back.
		w.settledResources()
		assert.Empty(t, handledOf(p.take()), "the settled start wrote an older handled version over a live event's")
	})

	t.Run("one that changed while no manager ran is still replayed, at the version its initial list carried", func(t *testing.T) {
		w, ws, p, cached, list, listed := firstVersionHarness(t, stored())
		mux, q := ws.by[reflect.TypeOf(&catalogv1alpha1.QualityProfile{})], queue(t)
		initial(mux, q, movie("heat", "8"), movie("quiet", "4")) // heat was edited while no manager ran
		cached["QualityProfile"] = []client.Object{movie("heat", "8"), movie("quiet", "4")}
		listed.dealt.Store(true)
		require.NoError(t, w.reckon(ctx, ws, nil, list))
		assert.Equal(t, map[Key]bool{media(KindMovie, "heat"): false}, w.shadow.wake)
		p.take()
		w.settledResources()
		assert.Contains(t, handledOf(p.take()), "handled QualityProfile/heat 8", "the settled start did not record the version it found")
	})

	t.Run("one that appeared after the initial list is its live event's, not the reckoning's", func(t *testing.T) {
		w, ws, p, cached, list, listed := firstVersionHarness(t, stored())
		mux, q := ws.by[reflect.TypeOf(&catalogv1alpha1.QualityProfile{})], queue(t)
		initial(mux, q, movie("heat", "7"), movie("quiet", "4"))
		mux.Create(ctx, event.TypedCreateEvent[client.Object]{Object: movie("added", "2")}, q)
		cached["QualityProfile"] = []client.Object{movie("heat", "7"), movie("quiet", "4"), movie("added", "2")}
		p.take()
		listed.dealt.Store(true)
		require.NoError(t, w.reckon(ctx, ws, nil, list))
		assert.Empty(t, w.shadow.wake)
		assert.Equal(t, []string{"handled QualityProfile/added 2"}, handledOf(p.take()))
	})

	t.Run("a kind whose initial list is not dealt with in time leaves the resources uncompared", func(t *testing.T) {
		w, ws, p, cached, list, _ := firstVersionHarness(t, stored())
		mux, q := ws.by[reflect.TypeOf(&catalogv1alpha1.QualityProfile{})], queue(t)
		w.shadow.listed = 50 * time.Millisecond
		initial(mux, q, movie("heat", "7"))
		mux.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: movie("heat", "7"), ObjectNew: movie("heat", "9")}, q)
		cached["QualityProfile"] = []client.Object{movie("heat", "9"), movie("quiet", "5")}
		p.take()
		require.NoError(t, w.reckon(ctx, ws, nil, list))
		assert.Equal(t, []string{resourcesSource}, w.shadow.blind, "a start that could not wait for the initial lists compared the resources all the same")
		assert.Empty(t, w.shadow.wake, "the version listed at the reckoning was compared")
		assert.Equal(t, []string{"handled QualityProfile/heat 9"}, handledOf(p.take()), "what was held is written whatever became of the comparison")
	})
}

// A pass of the start that asks to be run again within the due horizon,
// for a key the reckoning neither named nor found due, is kept with what
// the store held for the key before it: the timer's pass it brings about
// is the start-up pass's doing, and if that writes it is a miss whose log
// says which pass asked, for when, and against what stored due time (the
// Series with downloads in flight at set 12's start on talos, 2026-11-28,
// which nothing explained).
func TestAMissOnATimerSaysWhichPassAskedForItAndWhatWasStored(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 22, 10, 0, 0, time.UTC)
	far := now.Add(20 * time.Hour)
	asked, named, due, idle, later := media(KindSeries, "asked"), media(KindSeries, "named"), media(KindSeries, "due"), media(KindSeries, "idle"), media(KindSeries, "later")
	start := &recordedStart{
		cursors: map[string]StoredCursor{kindSource("MediaFile"): {Floor: 10}},
		head:    map[string]int64{"MediaFile": 10},
		owed:    []Key{named},
		due:     []Key{due},
		dueOf:   map[Key]time.Time{asked: far},
	}
	w, ws, _, get := shadowHarness(t, start)
	require.NoError(t, w.reckon(ctx, ws, get, nil))
	end := func(k Key, after time.Duration) {
		w.ended(ctx, k, 0, &passInfo{}, reconcileResult{after: after, timed: true}, nil, now)
	}
	end(asked, time.Minute)
	end(named, time.Minute)                                         // the reckoning named it: its passes are explained
	end(due, time.Minute)                                           // due anyway
	end(later, 2*DueHorizon)                                        // asks for later than a resumable start would run it anyway
	w.ended(ctx, idle, 0, &passInfo{}, reconcileResult{}, nil, now) // asks for nothing

	sh := w.shadow
	sh.mu.Lock()
	given := sh.given
	sh.mu.Unlock()
	require.Len(t, given, 1, "only the key a resumable start would have left alone, brought forward by its pass, is kept")
	g := given[asked]
	assert.Equal(t, now.Add(time.Minute), g.at)
	assert.Equal(t, far, g.stored, "the due time the store held before the pass")
	assert.Equal(t, far.UTC().Format(time.RFC3339), g.storedText())
	assert.Equal(t, "none", givenDue{}.storedText())
	assert.Equal(t, "unread", givenDue{unread: true}.storedText())
	// A second pass of the key does not replace the first's word.
	w.ended(ctx, asked, 0, &passInfo{}, reconcileResult{after: 5 * time.Minute, timed: true}, nil, now.Add(time.Minute))
	sh.mu.Lock()
	assert.Equal(t, now.Add(time.Minute), sh.given[asked].at)
	sh.mu.Unlock()
}

// A start-up pass's write confined to the block a leader-local ledger owns
// is held until the start settles, and is no miss if that ledger's own
// source wakes the key first or later in the start: the admission ledger
// is rebuilt at every start and rewords a waiting file's transcode block
// itself (set 14's start on talos). Only that source excuses, and only
// that block: a write that moved another block too, or one woken by a
// record bucket, is a miss.
func TestAWriteALedgersOwnWakeMakesIsNoMiss(t *testing.T) {
	ctx := context.Background()
	start := &recordedStart{
		cursors: map[string]StoredCursor{kindSource("MediaFile"): {Floor: 10}},
		head:    map[string]int64{"MediaFile": 10},
		known: map[Key]bool{
			media(KindMediaFile, "waiting"): true, media(KindMediaFile, "woken-first"): true, media(KindMediaFile, "unwoken"): true,
			media(KindMediaFile, "also-path"): true, media(KindMediaFile, "by-bucket"): true, media(KindMediaFile, "other-ledger"): true,
			media(KindMediaFile, "newly-planned"): true, media(KindMediaFile, "running"): true, media(KindMediaFile, "no-value"): true,
			media(KindMediaFile, "state-moved"): true,
		},
	}
	w, ws, _, get := shadowHarness(t, start)
	require.NoError(t, w.reckon(ctx, ws, get, nil))
	atStart := []string{"S1" + StartSuffix}
	wrote := func(fields ...string) *passInfo { return &passInfo{wrote: true, by: "status", fields: fields} }
	missed := func() float64 { return counted(t, metrics.StartShadowMissedTotal, "MediaFile", "status") }
	live := func() float64 { return counted(t, metrics.StartShadowLiveTotal, "MediaFile", "S22/admission") }
	m0, l0 := missed(), live()

	// Written first, woken by the ledger after.
	reworded := "transcode{phase:Planned,reason:WaitingForSlot>PoolDraining}"
	w.judge(ctx, media(KindMediaFile, "waiting"), atStart, wrote(reworded), time.Now())
	assert.Equal(t, m0, missed(), "a write the ledger's wake makes too was counted at once")
	w.noteAt(media(KindMediaFile, "waiting"), "S22/admission", wakeAt{}, false)
	assert.Equal(t, l0+1, live())
	// Woken by the ledger before the start-up pass wrote.
	w.noteAt(media(KindMediaFile, "woken-first"), "S22/admission", wakeAt{}, false)
	w.judge(ctx, media(KindMediaFile, "woken-first"), atStart, wrote(reworded), time.Now())
	assert.Equal(t, l0+2, live())
	// Never woken by the ledger: a miss, at the settle.
	w.judge(ctx, media(KindMediaFile, "unwoken"), atStart, wrote(reworded), time.Now())
	// Another block moved too: a miss at once.
	w.judge(ctx, media(KindMediaFile, "also-path"), atStart, wrote("path", reworded), time.Now())
	assert.Equal(t, m0+1, missed(), "a write beyond the ledger's block was held")
	// A record bucket's wake excuses nothing.
	w.judge(ctx, media(KindMediaFile, "by-bucket"), atStart, wrote(reworded), time.Now())
	w.noteAt(media(KindMediaFile, "by-bucket"), "S16/clustarr-probes", wakeAt{}, false)
	assert.Equal(t, m0+1, missed())
	// Nor does another ledger's: a dispatch block is the dispatch ledger's
	// to reword, not admission's.
	w.judge(ctx, media(KindMediaFile, "other-ledger"), atStart, wrote("searchDispatch{delivery.reason:Budget>Rebuilding,delivery.state:waiting}"), time.Now())
	w.noteAt(media(KindMediaFile, "other-ledger"), "S22/admission", wakeAt{}, false)
	assert.Equal(t, l0+2, live(), "a ledger excused a write to another ledger's block")

	// A file the start-up pass newly planned, then woken by the ledger
	// that pass told: a phase moved, so no wait was reworded -- never the
	// ledger's to excuse, however it answers. (A transcode-only write is
	// held all the same: the transcodes bucket's answer to a request made
	// before the start may yet excuse it, R1b; none comes here.)
	w.judge(ctx, media(KindMediaFile, "newly-planned"), atStart, wrote("transcode{phase:->Planned,reason:->WaitingForSlot}"), time.Now())
	w.noteAt(media(KindMediaFile, "newly-planned"), "S22/admission", wakeAt{}, false)
	assert.Equal(t, l0+2, live(), "a new plan was excused by the wake it caused")
	// Nor is a block whose wait was not the ledger's (a Running file), or
	// one whose change names no value.
	w.judge(ctx, media(KindMediaFile, "running"), atStart, wrote("transcode{phase:Running,reason:Encoding>Lost}"), time.Now())
	w.noteAt(media(KindMediaFile, "running"), "S22/admission", wakeAt{}, false)
	w.judge(ctx, media(KindMediaFile, "no-value"), atStart, wrote("transcode"), time.Now())
	w.noteAt(media(KindMediaFile, "no-value"), "S22/admission", wakeAt{}, false)
	// Nor one still Planned whose nested state moved: something beside
	// the wait's reason went on.
	w.judge(ctx, media(KindMediaFile, "state-moved"), atStart, wrote("transcode{dispatch.delivery.state:waiting>published,phase:Planned,reason:WaitingForSlot>NoSlot}"), time.Now())
	w.noteAt(media(KindMediaFile, "state-moved"), "S22/admission", wakeAt{}, false)
	assert.Equal(t, l0+2, live())
	assert.Equal(t, m0+1, missed())

	w.closeShadow()
	assert.Equal(t, m0+8, missed(), "the held misses no wake excused were not counted at the settle")
	assert.Equal(t, l0+2, live())
	// After the settle a wake excuses nothing.
	w.noteAt(media(KindMediaFile, "unwoken"), "S22/admission", wakeAt{}, false)
	assert.Equal(t, l0+2, live())
}

// A worker's answer to a request made before the start, taken in by the
// start-up pass ahead of its bucket's live wake, is no miss (the
// architect's R1b on set 15's start, where markers analyses of files
// probed before the roll were answered while the start-up pass ran): when
// the record's own stamp predates the lease, the entry was delivered live,
// and every moved field is in the block that bucket feeds. A request made
// in the start -- perhaps by the start-up pass itself -- a record with no
// stamp, a catch-up's entry, another bucket and a field beyond the block
// are misses.
func TestAWorkersAnswerToARequestBeforeTheStartIsNoMiss(t *testing.T) {
	ctx := context.Background()
	names := []string{
		"answered", "woken-first", "asked-in-start", "unstamped", "caught-up", "beyond-block", "other-bucket",
		"either-bucket", "probed", "probed-and-ready", "probed-ready-and-more", "ready-alone",
	}
	start := &recordedStart{
		cursors: map[string]StoredCursor{kindSource("MediaFile"): {Floor: 10}},
		head:    map[string]int64{"MediaFile": 10},
		known:   map[Key]bool{},
	}
	for _, n := range names {
		start.known[media(KindMediaFile, n)] = true
	}
	w, ws, _, get := shadowHarness(t, start)
	require.NoError(t, w.reckon(ctx, ws, get, nil))
	leased := w.shadow.leased
	require.False(t, leased.IsZero(), "the reckoning did not note when the lease was held")
	before, after := leased.Add(-time.Hour), leased.Add(time.Minute)
	live := func(requested time.Time) wakeAt { return wakeAt{hasSeq: true, seq: 42, requested: requested} }
	atStart := []string{"S1" + StartSuffix}
	wrote := func(fields ...string) *passInfo { return &passInfo{wrote: true, by: "status", fields: fields} }
	missed := func() float64 { return counted(t, metrics.StartShadowMissedTotal, "MediaFile", "status") }
	segments := func() float64 { return counted(t, metrics.StartShadowLiveTotal, "MediaFile", "S21/clustarr-segments") }
	m0, s0 := missed(), segments()
	segs := "S21/clustarr-segments"

	// Taken in first, its bucket's live wake after; and the wake first.
	w.judge(ctx, media(KindMediaFile, "answered"), atStart, wrote("markers"), time.Now())
	assert.Equal(t, m0, missed(), "a write a bucket's wake may yet excuse was counted at once")
	w.noteAt(media(KindMediaFile, "answered"), segs, live(before), false)
	assert.Equal(t, s0+1, segments())
	w.noteAt(media(KindMediaFile, "woken-first"), segs, live(before), false)
	w.judge(ctx, media(KindMediaFile, "woken-first"), atStart, wrote("markers"), time.Now())
	assert.Equal(t, s0+2, segments())
	// Asked for in this start, with no stamp, or delivered by the catch-up.
	w.judge(ctx, media(KindMediaFile, "asked-in-start"), atStart, wrote("markers"), time.Now())
	w.noteAt(media(KindMediaFile, "asked-in-start"), segs, live(after), false)
	w.judge(ctx, media(KindMediaFile, "unstamped"), atStart, wrote("markers"), time.Now())
	w.noteAt(media(KindMediaFile, "unstamped"), segs, wakeAt{hasSeq: true, seq: 43}, false)
	w.judge(ctx, media(KindMediaFile, "caught-up"), atStart, wrote("markers"), time.Now())
	w.noteAt(media(KindMediaFile, "caught-up"), triggerReckon, live(before), false)
	w.noteAt(media(KindMediaFile, "caught-up"), segs, wakeAt{requested: before}, false)
	assert.Equal(t, s0+2, segments())
	// Beyond the block the bucket feeds: a miss at once.
	w.judge(ctx, media(KindMediaFile, "beyond-block"), atStart, wrote("markers", "transcode{phase:->Planned}"), time.Now())
	assert.Equal(t, m0+1, missed(), "a write beyond the bucket's block was held")
	// Another bucket feeds another block; both markers buckets feed this one.
	w.judge(ctx, media(KindMediaFile, "other-bucket"), atStart, wrote("markers"), time.Now())
	w.noteAt(media(KindMediaFile, "other-bucket"), "S19/clustarr-subtitles", live(before), false)
	w.judge(ctx, media(KindMediaFile, "either-bucket"), atStart, wrote("markers"), time.Now())
	w.noteAt(media(KindMediaFile, "either-bucket"), "S20/clustarr-markers", live(before), false)
	assert.Equal(t, 1.0, counted(t, metrics.StartShadowLiveTotal, "MediaFile", "S20/clustarr-markers")-0)
	// A probe's answer: its fields and its condition, not Ready beside them.
	w.judge(ctx, media(KindMediaFile, "probed"), atStart, wrote("mediaInfo", "probeHash", "probedAt", "conditions[Probed]{status:False>True}"), time.Now())
	w.noteAt(media(KindMediaFile, "probed"), "S16/clustarr-probes", live(before), false)
	assert.Equal(t, 1.0, counted(t, metrics.StartShadowLiveTotal, "MediaFile", "S16/clustarr-probes"))
	// Ready, the rollup of what moved, rides along; nothing else does, and
	// it alone is no answer's.
	w.judge(ctx, media(KindMediaFile, "probed-and-ready"), atStart, wrote("mediaInfo", "conditions[Probed]{status:False>True}", "conditions[Ready]{status:False>True}"), time.Now())
	w.noteAt(media(KindMediaFile, "probed-and-ready"), "S16/clustarr-probes", live(before), false)
	assert.Equal(t, 2.0, counted(t, metrics.StartShadowLiveTotal, "MediaFile", "S16/clustarr-probes"))
	w.judge(ctx, media(KindMediaFile, "probed-ready-and-more"), atStart, wrote("mediaInfo", "conditions[Probed]{status:False>True}", "conditions[Ready]{status:False>True}", "conditions[Imported]{status:False>True}"), time.Now())
	w.noteAt(media(KindMediaFile, "probed-ready-and-more"), "S16/clustarr-probes", live(before), false)
	w.judge(ctx, media(KindMediaFile, "ready-alone"), atStart, wrote("conditions[Ready]{status:False>True}"), time.Now())
	w.noteAt(media(KindMediaFile, "ready-alone"), "S16/clustarr-probes", live(before), false)
	assert.Equal(t, m0+3, missed())

	w.closeShadow()
	assert.Equal(t, m0+7, missed(), "asked-in-start, unstamped, caught-up and other-bucket are misses at the settle")
}

// A file the start-up pass newly planned on a window place admission
// granted it after the lease is no miss (the architect's R1c on set 15's
// start, where transcodes finished in the start and admission granted the
// places they freed): a resumable start rebuilds admission from status and
// would make the same grant and the same plan. Without the grant, with a
// grant made before the lease, for a move past Planned, or with another
// field moved beside it, it is a miss.
func TestAPlanOnAdmissionsOwnWindowGrantIsNoMiss(t *testing.T) {
	ctx := context.Background()
	names := []string{"granted", "granted-first", "ungranted", "granted-early", "running", "also-path"}
	start := &recordedStart{
		cursors: map[string]StoredCursor{kindSource("MediaFile"): {Floor: 10}},
		head:    map[string]int64{"MediaFile": 10},
		known:   map[Key]bool{},
	}
	for _, n := range names {
		start.known[media(KindMediaFile, n)] = true
	}
	w, ws, _, get := shadowHarness(t, start)
	grant := wakeAt{windowGrant: true}
	// Granted before this manager held the lease: no admission of its own.
	w.noteAt(media(KindMediaFile, "granted-early"), "S22/admission", grant, false)
	require.NoError(t, w.reckon(ctx, ws, get, nil))
	atStart := []string{"S1" + StartSuffix}
	wrote := func(fields ...string) *passInfo { return &passInfo{wrote: true, by: "status", fields: fields} }
	missed := func() float64 { return counted(t, metrics.StartShadowMissedTotal, "MediaFile", "status") }
	window := func() float64 { return counted(t, metrics.StartShadowLiveTotal, "MediaFile", sourceWindowGrant) }
	m0, g0 := missed(), window()
	planned := "transcode{phase:->Planned,reason:->WaitingForSlot}"

	w.judge(ctx, media(KindMediaFile, "granted"), atStart, wrote(planned), time.Now())
	w.noteAt(media(KindMediaFile, "granted"), "S22/admission", grant, false)
	assert.Equal(t, g0+1, window(), "a plan on admission's own window grant was not excused")
	w.noteAt(media(KindMediaFile, "granted-first"), "S22/admission", grant, false)
	w.judge(ctx, media(KindMediaFile, "granted-first"), atStart, wrote(planned), time.Now())
	assert.Equal(t, g0+2, window())
	// Admission's wake with no window grant, a grant before the lease, a
	// move past Planned, another field beside the plan.
	w.judge(ctx, media(KindMediaFile, "ungranted"), atStart, wrote(planned), time.Now())
	w.noteAt(media(KindMediaFile, "ungranted"), "S22/admission", wakeAt{}, false)
	w.judge(ctx, media(KindMediaFile, "granted-early"), atStart, wrote(planned), time.Now())
	w.judge(ctx, media(KindMediaFile, "running"), atStart, wrote("transcode{phase:Planned>Running,reason:WaitingForSlot>-}"), time.Now())
	w.noteAt(media(KindMediaFile, "running"), "S22/admission", grant, false)
	w.judge(ctx, media(KindMediaFile, "also-path"), atStart, wrote("path", planned), time.Now())
	w.noteAt(media(KindMediaFile, "also-path"), "S22/admission", grant, false)
	assert.Equal(t, g0+2, window())

	w.closeShadow()
	assert.Equal(t, m0+4, missed(), "ungranted, granted-early, running and also-path are misses")
}

// T1 (the architect, on set 18's kill start, 2026-12-01): a pass the timer
// alone brought about is explained when the timer was asked for by an
// explained pass of the same key in this start -- woken live, named or
// due -- since a resumable start makes that pass and that timer too. The
// Blade Runner 2099 shape: a season grabbed during the start woke its
// Episodes live (own/Episode, S24/Series); each asked for a retry, and the
// retry, triggered by the timer alone, wrote downloadPhase{Assigned>
// Downloading} and was judged a miss. A timer the start-up pass alone asked
// for stays judged; the timer that fires is the key's earliest that has
// come (the queue keeps the earliest), late under a start's backlog but
// never early; a timer explained so explains the next it asks for; one
// asked for before the start explains nothing.
func TestATimerAnExplainedPassAskedForIsExplained(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 22, 11, 30, 0, time.UTC)
	ep := func(n string) Key { return media(KindEpisode, n) }
	keys := []Key{ep("live-asked"), ep("start-asked"), ep("chained"), ep("before-start"), ep("early-fire")}
	known := map[Key]bool{}
	for _, k := range keys {
		known[k] = true
	}
	start := &recordedStart{
		cursors: map[string]StoredCursor{kindSource("MediaFile"): {Floor: 10}},
		head:    map[string]int64{"MediaFile": 10},
		known:   known,
	}
	w, ws, _, get := shadowHarness(t, start)
	require.NoError(t, w.reckon(ctx, ws, get, nil))
	missed := func() float64 { return counted(t, metrics.StartShadowMissedTotal, "Episode", "apply") }
	wrote := func() *passInfo {
		return &passInfo{wrote: true, by: "apply", fields: []string{"downloadPhase{Assigned>Downloading}"}}
	}
	pass := func(k Key, triggers []string, info *passInfo, at time.Time, asks time.Duration) {
		res := reconcileResult{}
		if asks > 0 {
			res = reconcileResult{after: asks, timed: true}
		}
		w.ended(withTriggers(ctx, triggers), k, 0, info, res, nil, at)
	}
	timer, live, atStart := []string{TriggerTimer}, []string{"own/Episode", "S24/Series"}, []string{"S1" + StartSuffix}
	m0 := missed()

	// A live wake asks for a retry ten seconds on; the retry runs late (as
	// under the start's backlog) and writes: explained.
	pass(ep("live-asked"), live, &passInfo{}, now, 10*time.Second)
	pass(ep("live-asked"), timer, wrote(), now.Add(20*time.Second), 0)
	assert.Equal(t, m0, missed(), "the retry a live wake asked for was judged the start-up pass's")

	// The start-up pass alone asked for the timer: still judged.
	pass(ep("start-asked"), atStart, &passInfo{}, now, 10*time.Second)
	pass(ep("start-asked"), timer, wrote(), now.Add(10*time.Second), 0)
	assert.Equal(t, m0+1, missed(), "a timer the start-up pass asked for was explained")

	// A chain: the live wake's timer is explained, and so is the timer that
	// pass asks for in its turn.
	pass(ep("chained"), live, &passInfo{}, now, 10*time.Second)
	pass(ep("chained"), timer, &passInfo{}, now.Add(10*time.Second), 30*time.Second)
	pass(ep("chained"), timer, wrote(), now.Add(40*time.Second), 0)
	assert.Equal(t, m0+1, missed(), "a chained timer was judged")

	// A timer asked for before the start (no pass of this start asked for
	// it): explains nothing.
	pass(ep("before-start"), timer, wrote(), now, 0)
	assert.Equal(t, m0+2, missed(), "a timer of unknown origin was explained")

	// The timer that fires before the one a live wake asked for is another
	// timer -- the queue's earliest, asked for before -- and explains nothing;
	// the live wake's own fires later and is explained.
	pass(ep("early-fire"), live, &passInfo{}, now, time.Minute)
	pass(ep("early-fire"), timer, wrote(), now.Add(10*time.Second), 0)
	assert.Equal(t, m0+3, missed(), "a timer firing before the one asked for was taken for it")
	pass(ep("early-fire"), timer, wrote(), now.Add(time.Minute), 0)
	assert.Equal(t, m0+3, missed(), "the live wake's own timer was judged")
}

// TestADueWakeIsExplainedByTheDueSet (the ADR-0025 batch, C2): with C2's
// truncation a due beyond the window returns through the loader with the
// trigger due, not timer, and the judge reads it as it reads the timer: a
// pass the due alone brought about is explained when its key was in the
// start's due set, or when an explained pass of this start asked for that
// due (T1's rule); a due pass of a key neither covers is a miss.
func TestADueWakeIsExplainedByTheDueSet(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	ep := func(n string) Key { return media(KindEpisode, n) }
	known := map[Key]bool{ep("in-due-set"): true, ep("asked"): true, ep("neither"): true}
	start := &recordedStart{
		cursors: map[string]StoredCursor{kindSource("MediaFile"): {Floor: 10}},
		head:    map[string]int64{"MediaFile": 10},
		known:   known,
		due:     []Key{ep("in-due-set")},
	}
	w, ws, _, get := shadowHarness(t, start)
	require.NoError(t, w.reckon(ctx, ws, get, nil))
	missed := func() float64 { return counted(t, metrics.StartShadowMissedTotal, "Episode", "apply") }
	wrote := func() *passInfo {
		return &passInfo{wrote: true, by: "apply", fields: []string{"downloadPhase{Assigned>Downloading}"}}
	}
	pass := func(k Key, triggers []string, info *passInfo, at time.Time, asks time.Duration) {
		res := reconcileResult{}
		if asks > 0 {
			res = reconcileResult{after: asks, timed: true}
		}
		w.ended(withTriggers(ctx, triggers), k, 0, info, res, nil, at)
	}
	due, live := []string{TriggerDue}, []string{"own/Episode"}
	m0 := missed()

	pass(ep("in-due-set"), due, wrote(), now, 0)
	assert.Equal(t, m0, missed(), "a key in the start's due set was judged")

	// A live wake asks for a due ten minutes on, beyond the window: the
	// loader brings it back with the trigger due.
	pass(ep("asked"), live, &passInfo{}, now, 10*time.Minute)
	pass(ep("asked"), due, wrote(), now.Add(10*time.Minute), 0)
	assert.Equal(t, m0, missed(), "a due an explained pass asked for was judged")

	pass(ep("neither"), due, wrote(), now, 0)
	assert.Equal(t, m0+1, missed(), "a due pass of a key nothing explains is a miss")
}
