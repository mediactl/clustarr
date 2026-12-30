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
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	subtitlev1alpha1 "github.com/mediactl/clustarr/api/subtitle/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/itemstatus"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// recordedStart is a StartReader over what a test says the last manager
// left.
type recordedStart struct {
	cursors    map[string]StoredCursor
	owed       []Key
	due        []Key
	since      map[string]map[int64]types.NamespacedName // kind -> version -> row
	gone       map[string][]types.NamespacedName
	head       map[string]int64
	refs       map[string][]Key // kind/name
	known      map[Key]bool
	asked      map[string]int64                             // the floor RowsSince was last asked from, by kind
	dueOf      map[Key]time.Time                            // each key's due time on record
	hasDue     map[Key]bool                                 // the keys with a due time on record, whenever it falls
	handled    map[string]map[types.NamespacedName]string   // a resource's handled version, by kind
	passed     map[string]map[types.NamespacedName]struct{} // the resources a pass was recorded for, by kind
	mu         sync.Mutex
	dueUntil   time.Time                         // how far ahead the reckoning last asked for the due keys
	unrecorded map[string][]types.NamespacedName // rows no pass was recorded for, by kind
	fail       error                             // what the store answers the reckoning's last read of a kind with
}

func (s *recordedStart) Cursors(context.Context) (map[string]StoredCursor, error) {
	return s.cursors, nil
}
func (s *recordedStart) Owed(context.Context) ([]Key, error) { return s.owed, nil }
func (s *recordedStart) Due(_ context.Context, until time.Time) ([]Key, error) {
	s.mu.Lock()
	s.dueUntil = until
	s.mu.Unlock()
	return s.due, nil
}

func (s *recordedStart) RowsSince(_ context.Context, kind string, floor int64) ([]types.NamespacedName, []int64, error) {
	s.mu.Lock()
	if s.asked == nil {
		s.asked = map[string]int64{}
	}
	s.asked[kind] = floor
	s.mu.Unlock()
	var (
		rows     []types.NamespacedName
		versions []int64
	)
	for v, nn := range s.since[kind] {
		if v > floor {
			rows, versions = append(rows, nn), append(versions, v)
		}
	}
	return rows, versions, nil
}

// askedOf is the kinds RowsSince has been asked for.
func (s *recordedStart) askedOf() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Collect(maps.Keys(s.asked))
}

func (s *recordedStart) RowsReplaced(context.Context, string) ([]types.NamespacedName, error) {
	return nil, nil
}

func (s *recordedStart) Trim(context.Context, string) (int64, error) { return 0, nil }

func (s *recordedStart) AllKeys(context.Context, string) ([]types.NamespacedName, error) {
	return nil, nil
}

func (s *recordedStart) RowsGone(_ context.Context, kind string) ([]types.NamespacedName, error) {
	return s.gone[kind], nil
}

func (s *recordedStart) Head(_ context.Context, kind string) (int64, error) { return s.head[kind], nil }

func (s *recordedStart) Refs(_ context.Context, kind, _, name string) ([]Key, error) {
	return s.refs[kind+"/"+name], nil
}
func (s *recordedStart) Known(_ context.Context, k Key) (bool, error)  { return s.known[k], nil }
func (s *recordedStart) HasDue(_ context.Context, k Key) (bool, error) { return s.hasDue[k], nil }
func (s *recordedStart) DueOf(_ context.Context, k Key) (time.Time, error) {
	return s.dueOf[k], nil
}

func (s *recordedStart) Handled(_ context.Context, kind string) (map[types.NamespacedName]string, error) {
	return s.handled[kind], nil
}

func (s *recordedStart) Passed(_ context.Context, kind string) (map[types.NamespacedName]struct{}, error) {
	return s.passed[kind], nil
}

func (s *recordedStart) PassedAt(context.Context, Key) (time.Time, error) { return time.Time{}, nil }

func (s *recordedStart) Unrecorded(_ context.Context, kind string) ([]types.NamespacedName, error) {
	return s.unrecorded[kind], s.fail
}

func counted(t *testing.T, c *prometheus.CounterVec, labels ...string) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, c.WithLabelValues(labels...).Write(&m))
	return m.GetCounter().GetValue()
}

// shadowHarness is a wake table watching MediaFile through one pure source
// (a file wakes its movie) and one that is not declared (a hand-written
// handler that fails the test if a replay runs it), with a start to reckon
// from.
func shadowHarness(t *testing.T, start *recordedStart) (*wakeTable, *watches, *recordedProgress, func(ctx context.Context, m *watchMux, nn types.NamespacedName) (client.Object, error)) {
	t.Helper()
	w, ws, p, get := unstartedShadowHarness(t, start)
	// Each library kind's watch -- its change feed -- has begun, as a
	// started loop's has (kindWatch.startFeed): the reckoning reads past a
	// kind's floor only then (listedFirst).
	for _, typ := range ws.order {
		if m := ws.by[typ]; m.row {
			w.listedFeed(m.src)
		}
	}
	return w, ws, p, get
}

// unstartedShadowHarness is shadowHarness before any kind's feed has begun.
func unstartedShadowHarness(t *testing.T, start *recordedStart) (*wakeTable, *watches, *recordedProgress, func(ctx context.Context, m *watchMux, nn types.NamespacedName) (client.Object, error)) {
	t.Helper()
	w, ws, p, _ := floorHarness(t)
	ws.add("S1/items", &catalogv1alpha1.MediaFile{}, Pure(wakesFor(func(o client.Object) []Key {
		return []Key{{Kind: "Movie", Namespace: o.GetNamespace(), Name: o.GetName()}}
	})))
	ws.add("hand-written", &catalogv1alpha1.MediaFile{}, handler.TypedFuncs[client.Object, Key]{
		CreateFunc: func(ctx context.Context, _ event.TypedCreateEvent[client.Object], _ workqueue.TypedRateLimitingInterface[Key]) {
			if IsDry(ctx) {
				t.Error("a replay ran a source that is not declared pure")
			}
		},
	})
	w.shadow = &shadowStart{done: make(chan struct{}), reader: start, missed: map[string]int{}}
	get := func(_ context.Context, _ *watchMux, nn types.NamespacedName) (client.Object, error) {
		if nn.Name == "vanished" {
			return nil, apierrors.NewNotFound(schema.GroupResource{Resource: "mediafiles"}, nn.Name)
		}
		return &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: nn.Namespace, Name: nn.Name}}, nil
	}
	return w, ws, p, get
}

func media(kind KeyKind, name string) Key { return Key{Kind: kind, Namespace: "media", Name: name} }

// The reckoning names what a start that passed only what changed would
// wake: the keys owed; for each row written since its kind's floor, what
// the kind's pure sources name for it now and what its events last woke;
// for a row that is gone, its own key and what its events last woke. It
// runs no source that is not declared pure, and holds each replayed row's
// keys at the row's version, so the kind's floor stays where the store had
// it until they are passed.
func TestTheStartsReckoningNamesWhatChanged(t *testing.T) {
	start := &recordedStart{
		cursors: map[string]StoredCursor{kindSource("MediaFile"): {Floor: 10}},
		head:    map[string]int64{"MediaFile": 15},
		since: map[string]map[int64]types.NamespacedName{"MediaFile": {
			9: {Namespace: "media", Name: "older"}, 12: {Namespace: "media", Name: "heat"},
			14: {Namespace: "media", Name: "vanished"}, 15: {Namespace: "media", Name: "ronin"},
		}},
		gone:  map[string][]types.NamespacedName{"MediaFile": {{Namespace: "media", Name: "deleted"}}},
		refs:  map[string][]Key{"MediaFile/heat": {media("Episode", "show-s01e01")}, "MediaFile/deleted": {media("Movie", "deleted")}},
		owed:  []Key{media("Series", "show")},
		due:   []Key{media("Movie", "due")},
		known: map[Key]bool{},
	}
	w, ws, p, get := shadowHarness(t, start)
	require.NoError(t, w.reckon(context.Background(), ws, get, nil))
	sh := w.shadow
	assert.True(t, sh.armed)
	want := map[Key]bool{}
	for _, k := range []Key{
		media("Series", "show"),                                 // owed
		media("Movie", "heat"), media("Episode", "show-s01e01"), // heat: named now, and by its last event
		media("Movie", "ronin"),                                  // ronin: named now
		media("MediaFile", "deleted"), media("Movie", "deleted"), // a row that is gone
	} {
		want[k] = false
	}
	assert.Equal(t, want, sh.wake)
	assert.Equal(t, map[Key]struct{}{media("Movie", "due"): {}}, sh.due)
	assert.WithinDuration(t, time.Now().Add(DueHorizon), start.dueUntil, time.Minute, "the due keys were not asked for as far ahead as the horizon")
	assert.Equal(t, int64(10), start.asked["MediaFile"], "the rows were not read from the stored floor")

	// The replayed keys hold their rows' versions: a watch event past them
	// does not move the floor until they are passed.
	src := kindSource("MediaFile")
	mux := ws.by[ws.order[0]]
	q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[Key]())
	t.Cleanup(q.ShutDown)
	mux.Update(context.Background(), event.TypedUpdateEvent[client.Object]{
		ObjectOld: &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "quiet", ResourceVersion: "1"}},
		ObjectNew: &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "quiet", ResourceVersion: "20"}},
	}, q)
	// The lowest replayed row is heat's, at 12: the floor may come to 11,
	// and no further, whatever the watch has delivered.
	assert.Equal(t, []string{"named MediaFile/quiet [quiet]", "floor " + src + " 11"}, p.take(), "a floor moved past rows a start is still to replay")
	for _, k := range []Key{media("Movie", "heat"), media("Episode", "show-s01e01"), media("Movie", "ronin"), media("Movie", "quiet")} {
		pass(w, p, k, reconcileResult{}, nil, false)
	}
	got := p.take()
	assert.Equal(t, "floor "+src+" 20", got[len(got)-1], "the floor did not follow once the replayed keys were passed")
	assert.Empty(t, w.seqs, "a replayed key still holds its row's version after its pass")

	// Every key that holds a floor is queued, whatever the start-up pass
	// makes of it: an item idle at a start is left out of that pass, and a
	// hold nothing passes would pin its kind's floor for good.
	select {
	case held := <-w.reckoned:
		assert.ElementsMatch(t, []Key{media("Movie", "heat"), media("Episode", "show-s01e01"), media("Movie", "ronin")}, held)
		lq := loggedQueue{PriorityQueue: priorityqueue.New[Key]("reckoned-test"), p: p}
		t.Cleanup(lq.ShutDown)
		w.reckoned <- held
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		require.NoError(t, w.tagSource(triggerReckon, reckonSource{keys: w.reckoned}).Start(ctx, lq))
		var added []string
		require.Eventually(t, func() bool { added = append(added, p.take()...); return len(added) == 3 }, 5*time.Second, 5*time.Millisecond, "the keys the reckoning holds were not queued")
		assert.ElementsMatch(t, []string{"add heat", "add show-s01e01", "add ronin"}, added)
		assert.Equal(t, []string{triggerReckon}, w.take(media("Movie", "ronin")))
	default:
		t.Fatal("the reckoning held keys and told no one to queue them")
	}
}

// The start-up pass is held against the reckoning: a key it writes for,
// by a pass whose every trigger is the start's, that was neither named nor
// due is a miss when a pass of it was ever recorded, and unknown when none
// was; a named key whose pass writes nothing was named for nothing; a pass
// any live trigger explains is no miss; and nothing is compared once the
// start has settled, or when a watched kind had no cursor to reckon from.
func TestTheStartUpPassIsHeldAgainstTheReckoning(t *testing.T) {
	start := &recordedStart{
		cursors: map[string]StoredCursor{kindSource("MediaFile"): {Floor: 10}},
		head:    map[string]int64{"MediaFile": 12},
		since:   map[string]map[int64]types.NamespacedName{"MediaFile": {12: {Namespace: "media", Name: "heat"}}},
		due:     []Key{media("Movie", "due")},
		known: map[Key]bool{
			media("Movie", "missed"): true, media("Movie", "due"): true, media("Movie", "live"): true, media("Movie", "quiet"): true,
		},
	}
	w, ws, _, get := shadowHarness(t, start)
	ctx := context.Background()
	require.NoError(t, w.reckon(ctx, ws, get, nil))
	atStart, live := []string{"own/QualityProfile" + StartSuffix, TriggerTimer}, []string{"own/QualityProfile" + StartSuffix, "S27/clustarr-transfers"}
	wrote := &passInfo{wrote: true, by: "status"}
	missed := func() float64 { return counted(t, metrics.StartShadowMissedTotal, "Movie", "status") }
	over := func() float64 { return counted(t, metrics.StartShadowOverwokenTotal, "Movie") }
	unknown := func() float64 { return counted(t, metrics.StartShadowUnknownTotal, "Movie") }
	m0, o0, u0 := missed(), over(), unknown()

	w.judge(ctx, media("Movie", "heat"), atStart, &passInfo{}, time.Now()) // named, wrote nothing
	assert.Equal(t, o0+1, over())
	w.judge(ctx, media("Movie", "heat"), atStart, wrote, time.Now()) // a later pass of it: named, so explained
	assert.Equal(t, m0, missed(), "a named key's later pass was a miss")
	assert.Equal(t, u0, unknown(), "a named key's later pass was unknown")
	assert.Equal(t, o0+1, over(), "a named key was counted over-woken twice")

	w.judge(ctx, media("Movie", "missed"), atStart, wrote, time.Now())
	assert.Equal(t, m0+1, missed(), "a key the start-up pass wrote for, not named and not due, is not a miss")
	w.judge(ctx, media("Movie", "never-recorded"), atStart, wrote, time.Now())
	assert.Equal(t, u0+1, unknown())
	w.judge(ctx, media("Movie", "due"), atStart, wrote, time.Now())
	w.judge(ctx, media("Movie", "live"), live, wrote, time.Now())
	w.judge(ctx, media("Movie", "quiet"), atStart, &passInfo{}, time.Now())
	assert.Equal(t, m0+1, missed(), "a due key, a pass a live trigger explains, or a pass that wrote nothing was a miss")
	assert.Equal(t, u0+1, unknown())

	w.closeShadow()
	w.judge(ctx, media("Movie", "missed"), atStart, wrote, time.Now())
	assert.Equal(t, m0+1, missed(), "a pass after the start settled was held against the reckoning")

	// A watched kind with rows and no cursor: the first start that records
	// them.
	w2, ws2, _, get2 := shadowHarness(t, &recordedStart{head: map[string]int64{"MediaFile": 5}, known: map[Key]bool{media("Movie", "missed"): true}})
	require.NoError(t, w2.reckon(ctx, ws2, get2, nil))
	assert.Equal(t, []string{kindSource("MediaFile")}, w2.shadow.blind)
	assert.False(t, w2.shadow.armed)
	w2.judge(ctx, media("Movie", "missed"), atStart, wrote, time.Now())
	assert.Equal(t, m0+1, missed(), "a start with nothing to reckon from counted a miss")
}

// A kind whose sequence is behind its stored floor went backwards while no
// manager ran: it starts over under a new incarnation at 0, and every row
// of it is replayed.
func TestAKindWhoseVersionsWentBackwardsIsReplayedWhole(t *testing.T) {
	start := &recordedStart{
		cursors: map[string]StoredCursor{kindSource("MediaFile"): {Floor: 100}},
		head:    map[string]int64{"MediaFile": 7},
		since:   map[string]map[int64]types.NamespacedName{"MediaFile": {3: {Namespace: "media", Name: "heat"}, 7: {Namespace: "media", Name: "ronin"}}},
	}
	w, ws, p, get := shadowHarness(t, start)
	require.NoError(t, w.reckon(context.Background(), ws, get, nil))
	assert.Equal(t, int64(0), start.asked["MediaFile"], "the kind was not read from the beginning")
	assert.Contains(t, w.shadow.wake, media("Movie", "heat"))
	assert.Contains(t, w.shadow.wake, media("Movie", "ronin"))
	told := p.take()
	require.Len(t, told, 1)
	assert.Contains(t, told[0], "floor "+kindSource("MediaFile")+"@")
	assert.Contains(t, told[0], " 0")
}

// A kind's cursor stays where the store has it until the start accounts
// for what changed while no manager ran: the reckoning holds the changed
// rows' keys, or the start passes every key and settles. A live event
// lifts nothing before that; a reckoning that
// fails, or is made after the first passes stopped waiting, holds nothing
// and opens nothing; and a start that neither replayed a kind nor passed
// every key never lifts it (the architect's gate, 2026-11-28). The rows
// past a kind's floor are read only once its feed has begun.
func TestAKindsCursorStaysUntilTheStartAccountsForIt(t *testing.T) {
	src := kindSource("MediaFile")
	ctx := context.Background()
	stored := func() *recordedStart {
		return &recordedStart{
			cursors: map[string]StoredCursor{src: {Floor: 10}},
			head:    map[string]int64{"MediaFile": 15},
			since:   map[string]map[int64]types.NamespacedName{"MediaFile": {12: {Namespace: "media", Name: "heat"}}},
		}
	}
	// start is a table whose kind's feed has begun (heat changed at 12
	// while no manager ran) and whose reckoning ended as reckoned says;
	// live hands it a watch event of name at version rv.
	start := func(t *testing.T, r *recordedStart, late bool) (*wakeTable, *recordedProgress, func(name, rv string), error) {
		w, ws, p, get := shadowHarness(t, r)
		mux := ws.by[ws.order[0]]
		w.listedFeed(mux.src)
		q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[Key]())
		t.Cleanup(q.ShutDown)
		mux.Create(ctx, event.TypedCreateEvent[client.Object]{
			Object:          &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "heat", ResourceVersion: "12"}},
			IsInInitialList: true,
		}, q)
		if late {
			w.shadow.closed = true // the first passes stopped waiting
		}
		err := w.reckon(ctx, ws, get, nil)
		p.take()
		live := func(name, rv string) {
			mux.Update(ctx, event.TypedUpdateEvent[client.Object]{
				ObjectOld: &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: name, ResourceVersion: "1"}},
				ObjectNew: &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: name, ResourceVersion: rv}},
			}, q)
		}
		return w, p, live, err
	}
	floors := func(p *recordedProgress) []string {
		var out []string
		for _, l := range p.take() {
			if strings.HasPrefix(l, "floor ") {
				out = append(out, l)
			}
		}
		return out
	}

	t.Run("a failed reckoning, then a settled start that passed every key", func(t *testing.T) {
		r := stored()
		r.fail = errors.New("the store is away")
		w, p, live, err := start(t, r, false)
		require.Error(t, err)
		assert.Empty(t, w.seqs, "a failed reckoning held something")
		// heat's start-up pass has not run. A live event at 20 wakes quiet:
		// a floor told at 19 would pass heat's row at 12, unheld.
		live("quiet", "20")
		assert.Empty(t, floors(p), "a live event lifted the cursor of a kind whose changed rows nothing holds")
		for _, k := range []Key{media("Movie", "heat"), media("Movie", "quiet")} {
			pass(w, p, k, reconcileResult{}, nil, false)
		}
		assert.Empty(t, floors(p))
		w.settledFloors()
		assert.Equal(t, []string{"floor " + src + " 20"}, floors(p), "the settled start did not lift the cursor to what its watch delivered")
		live("quiet", "31")
		pass(w, p, media("Movie", "quiet"), reconcileResult{}, nil, false)
		assert.Equal(t, []string{"floor " + src + " 30", "floor " + src + " 31"}, floors(p),
			"the cursor does not follow the watch after the start settled: below the woken key, then past it once passed")
	})

	t.Run("what the watch delivered while the kind was closed", func(t *testing.T) {
		r := stored()
		r.fail = errors.New("the store is away")
		w, p, live, _ := start(t, r, false)
		live("quiet", "20")
		for _, k := range []Key{media("Movie", "heat"), media("Movie", "quiet")} {
			pass(w, p, k, reconcileResult{}, nil, false)
		}
		assert.Empty(t, floors(p))
		w.settledFloors()
		assert.Equal(t, []string{"floor " + src + " 20"}, floors(p), "the settled start left the cursor below an event the loop had dealt with: the next start replays its row for nothing")
	})

	t.Run("the rows past the floor are read after the kind's feed began", func(t *testing.T) {
		r := stored()
		w, ws, _, get := unstartedShadowHarness(t, r)
		reckoned := make(chan error, 1)
		go func() { reckoned <- w.reckon(ctx, ws, get, nil) }()
		select {
		case err := <-reckoned:
			t.Fatalf("the reckoning did not wait for the kind's feed to begin: %v", err)
		case <-time.After(150 * time.Millisecond):
		}
		assert.NotContains(t, r.askedOf(), "MediaFile", "the rows were read before the feed began")
		w.listedFeed(ws.by[ws.order[0]].src)
		select {
		case err := <-reckoned:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("the reckoning never ended after the feed began")
		}
		assert.Contains(t, r.askedOf(), "MediaFile")
	})

	t.Run("a reckoning made after the first passes began", func(t *testing.T) {
		w, p, live, err := start(t, stored(), true)
		require.ErrorIs(t, err, errReckonedLate)
		assert.Empty(t, w.seqs, "a late reckoning held keys no pass is left to release")
		assert.Nil(t, w.shadow.wake)
		live("quiet", "20")
		assert.Empty(t, floors(p), "a late reckoning opened the kind's cursor")
	})

	t.Run("a start that neither replayed nor passed every key", func(t *testing.T) {
		r := stored()
		r.fail = errors.New("the store is away")
		w, p, live, _ := start(t, r, false)
		w.passesAll = false
		w.settledFloors()
		live("quiet", "20")
		pass(w, p, media("Movie", "quiet"), reconcileResult{}, nil, false)
		assert.Empty(t, floors(p), "a start that accounts for nothing lifted a cursor")
	})

	t.Run("a reckoned start that did not pass every key", func(t *testing.T) {
		w, p, live, err := start(t, stored(), false)
		require.NoError(t, err)
		w.passesAll = false
		// The reckoning holds heat's movie at 12: the cursor follows the
		// watch, below it.
		live("quiet", "20")
		assert.Equal(t, []string{"floor " + src + " 11"}, floors(p))
		pass(w, p, media("Movie", "heat"), reconcileResult{}, nil, false)
		pass(w, p, media("Movie", "quiet"), reconcileResult{}, nil, false)
		assert.Equal(t, []string{"floor " + src + " 19", "floor " + src + " 20"}, floors(p))
		w.settledFloors()
		assert.Empty(t, floors(p), "nothing was left to lift")
	})
}

// S1 is declared pure as the loop builds it, with the subtitle profiles'
// wake behind it: a replay's dry run of a file names the file and never
// tells the wake, which is for a file's change and its deletion.
func TestS1sDryRunDoesNotTellTheProfileWake(t *testing.T) {
	w := newWakeTable()
	ws := newWatches(w)
	told := 0
	ws.add("S1", &catalogv1alpha1.MediaFile{}, Pure(mediaFileEvents(func() { told++ }, nil)))
	mux := ws.by[ws.order[0]]
	file := &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "heat"}}
	file.Status.Subtitles = &catalogv1alpha1.SubtitlesStatus{Profile: "english"}
	keys, skipped := mux.dry(context.Background(), file)
	assert.Equal(t, []Key{media(KindMediaFile, "heat")}, keys)
	assert.Empty(t, skipped)
	assert.Zero(t, told, "a dry run told the subtitle profiles' wake")
}

// A source with a replay function is answered by it at a replay, whatever
// its handler and its predicates say of a create, and never for a live
// event: its handler answers only updates, by comparing old with new, and a
// created object wakes through it what it always did -- nothing.
func TestASourcesReplayAnswersOnlyAReplay(t *testing.T) {
	w := newWakeTable()
	ws := newWatches(w)
	updates := 0
	ws.addSource(Source{
		Name: "S24/Series", Object: &catalogv1alpha1.Series{},
		Handler: handler.TypedFuncs[client.Object, Key]{
			UpdateFunc: func(_ context.Context, _ event.TypedUpdateEvent[client.Object], _ workqueue.TypedRateLimitingInterface[Key]) {
				updates++
			},
		},
		// A predicate that passes no create: the replay does not ask it.
		Predicates: []predicate.Predicate{predicate.Funcs{CreateFunc: func(event.CreateEvent) bool { return false }}},
		Replay: func(_ context.Context, o client.Object) []Key {
			return []Key{media(KindEpisode, o.GetName()+"-s01e01")}
		},
	})
	mux := ws.by[ws.order[0]]
	show := &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "show"}}
	keys, skipped := mux.dry(context.Background(), show)
	assert.Equal(t, []Key{media(KindEpisode, "show-s01e01")}, keys)
	assert.Empty(t, skipped)

	q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[Key]())
	t.Cleanup(q.ShutDown)
	mux.Create(context.Background(), event.TypedCreateEvent[client.Object]{Object: show}, q)
	assert.Zero(t, q.Len(), "a live create ran the source's replay")
	assert.Zero(t, updates)
}

// resourceHarness is a wake table watching four custom resources, each
// through a source of the shape the manager has: a Search names the series
// that planned it, from its spec; a SubtitleProvider wakes the files with
// subtitles, behind a predicate that reads its type; a SubtitleProfile
// wakes every video file, whatever it is; a Movie wakes itself.
func resourceHarness(t *testing.T, start *recordedStart) (*wakeTable, *watches, *recordedProgress, map[string][]client.Object, func(ctx context.Context, m *watchMux) ([]client.Object, error)) {
	t.Helper()
	w, ws, p, _ := floorHarness(t)
	ws.add("S31/Search", &catalogv1alpha1.Search{}, Pure(wakesFor(func(o client.Object) []Key {
		if ref := o.(*catalogv1alpha1.Search).Spec.MediaRef.Name; ref != "" {
			return []Key{media(KindSeries, ref)}
		}
		return nil
	})))
	ws.add("S14/SubtitleProvider", &subtitlev1alpha1.SubtitleProvider{}, Pure(wakesFor(func(client.Object) []Key {
		return []Key{media(KindMediaFile, "subbed-1"), media(KindMediaFile, "subbed-2")}
	})), predicate.NewPredicateFuncs(func(o client.Object) bool { return o.GetLabels()["local"] == "true" }))
	ws.add("S13/SubtitleProfile", &subtitlev1alpha1.SubtitleProfile{}, Pure(wakesFor(func(client.Object) []Key {
		keys := make([]Key, 0, refsCap+44)
		for i := range refsCap + 44 {
			keys = append(keys, media(KindMediaFile, fmt.Sprintf("video-%03d", i)))
		}
		return keys
	})))
	ws.add("own/QualityProfile", &catalogv1alpha1.QualityProfile{}, Pure(wakesFor(func(o client.Object) []Key {
		return []Key{media(KindMovie, o.GetName())}
	})))
	w.shadow = &shadowStart{done: make(chan struct{}), reader: start, missed: map[string]int{}}
	cached := map[string][]client.Object{}
	list := func(_ context.Context, m *watchMux) ([]client.Object, error) { return cached[m.kind], nil }
	return w, ws, p, cached, list
}

func at(ns, name, rv string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: ns, Name: name, ResourceVersion: rv}
}

// A start compares each custom resource the cache holds with the version
// the store has as handled for it. One at another version, or with none
// recorded, changed or appeared while no manager ran and is run through
// its kind's sources; one recorded and no longer there was deleted, and
// wakes the keys its events last woke -- or, where its last event woke more
// than refs hold, what its kind's sources name for a stub of it. A settled
// start that passed every key records the versions it found, unless a
// watch event has since written a later one, forgets what is gone, and
// leaves the cursor that says the resources are recorded; before any start
// has, nothing is compared.
func TestAStartComparesTheCustomResources(t *testing.T) {
	nn := func(name string) types.NamespacedName { return types.NamespacedName{Namespace: "media", Name: name} }
	ctx := context.Background()
	stored := func() *recordedStart {
		return &recordedStart{
			cursors: map[string]StoredCursor{resourcesSource: {Floor: 1}},
			handled: map[string]map[types.NamespacedName]string{
				"QualityProfile":   {nn("heat"): "7", nn("quiet"): "4"},
				"Search":           {nn("season-two"): "5"},
				"SubtitleProvider": {nn("embedded"): "3"},
				"SubtitleProfile":  {nn("english"): "9"},
			},
			passed: map[string]map[types.NamespacedName]struct{}{"QualityProfile": {nn("heat"): {}, nn("quiet"): {}}},
			refs: map[string][]Key{
				"QualityProfile/heat":       {media(KindMediaFile, "heat-old-file")},
				"Search/season-two":         {media(KindSeries, "show")},
				"SubtitleProvider/embedded": {media(KindMediaFile, "subbed-1"), media(KindMediaFile, "subbed-2")},
				"SubtitleProfile/english":   {{Kind: fanOutRef}},
			},
		}
	}
	movies := func() []client.Object {
		return []client.Object{
			&catalogv1alpha1.QualityProfile{ObjectMeta: at("media", "heat", "8")},  // changed
			&catalogv1alpha1.QualityProfile{ObjectMeta: at("media", "quiet", "4")}, // as it was
			&catalogv1alpha1.QualityProfile{ObjectMeta: at("media", "new", "2")},   // appeared
		}
	}

	t.Run("compared", func(t *testing.T) {
		w, ws, p, cached, list := resourceHarness(t, stored())
		cached["QualityProfile"] = movies()
		require.NoError(t, w.reckon(ctx, ws, nil, list))
		sh := w.shadow
		assert.True(t, sh.armed)
		want := map[Key]bool{
			media(KindMovie, "heat"): false, media(KindMediaFile, "heat-old-file"): false, // changed: named now, and by its last event
			media(KindMovie, "new"):          false,                                          // appeared
			media(KindSeries, "show"):        false,                                          // a deleted Search: its refs (a stub has no spec)
			media(KindMediaFile, "subbed-1"): false, media(KindMediaFile, "subbed-2"): false, // a deleted provider: its refs (a stub fails the predicate)
		}
		for i := range refsCap + 44 { // a deleted profile: the marker runs its sources on a stub
			want[media(KindMediaFile, fmt.Sprintf("video-%03d", i))] = false
		}
		assert.Equal(t, want, sh.wake)
		assert.NotContains(t, sh.wake, media(KindMovie, "quiet"))
		assert.Equal(t, []string{"SubtitleProfile/media/english (deleted)"}, sh.wide, "a replay that reached the library is not named")

		// The movie that changed is written again while the start runs:
		// that event's version is its handled one.
		mux := ws.by[reflect.TypeOf(&catalogv1alpha1.QualityProfile{})]
		q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[Key]())
		t.Cleanup(q.ShutDown)
		p.take()
		mux.Update(ctx, event.TypedUpdateEvent[client.Object]{
			ObjectOld: &catalogv1alpha1.QualityProfile{ObjectMeta: at("media", "heat", "8")},
			ObjectNew: &catalogv1alpha1.QualityProfile{ObjectMeta: at("media", "heat", "11")},
		}, q)
		assert.Equal(t, []string{"owe own/QualityProfile heat", "named QualityProfile/heat [heat]", "handled QualityProfile/heat 11"}, p.take())
		w.settledResources()
		got := p.take()
		assert.ElementsMatch(t, []string{
			"handled QualityProfile/new 2", // found, and never recorded
			"forget Search/season-two", "forget SubtitleProvider/embedded", "forget SubtitleProfile/english",
			"floor " + resourcesSource + " 1",
		}, got, "the settled start did not record what it found (heat's is its live event's; quiet's stands)")
	})

	t.Run("before any start has recorded them", func(t *testing.T) {
		r := stored()
		r.cursors = map[string]StoredCursor{}
		w, ws, p, cached, list := resourceHarness(t, r)
		cached["QualityProfile"] = movies()
		require.NoError(t, w.reckon(ctx, ws, nil, list))
		assert.Equal(t, []string{resourcesSource}, w.shadow.blind, "a start that cannot answer for the resources does not say so")
		assert.True(t, w.shadow.armed, "the rows and buckets are compared all the same")
		assert.Empty(t, w.shadow.wake, "resources no start has recorded were compared")
		p.take()
		w.settledResources()
		assert.Contains(t, p.take(), "floor "+resourcesSource+" 1", "the settled start left no cursor for the next to compare from")
	})

	t.Run("a start that did not pass every key records no version at its settle, and forgets the gone", func(t *testing.T) {
		w, ws, p, cached, list := resourceHarness(t, stored())
		cached["QualityProfile"] = movies()
		require.NoError(t, w.reckon(ctx, ws, nil, list))
		w.passesAll = false
		p.take()
		w.settledResources()
		// Its replay records each version as it goes; the objects found
		// recorded and gone are forgotten once the plan's keys have passed
		// (the ADR-0025 batch, D8).
		for _, line := range p.take() {
			assert.Regexp(t, `^forget `, line, "only the gone are written at a resumed start's settle")
		}
	})
}

// An object's refs hold at most refsCap keys: an event that woke more is
// recorded as the one key that says so, for a resource as for a row.
func TestRefsAreCapped(t *testing.T) {
	w, ws, p, _, _ := resourceHarness(t, &recordedStart{})
	_ = w
	q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[Key]())
	t.Cleanup(q.ShutDown)
	mux := ws.by[reflect.TypeOf(&subtitlev1alpha1.SubtitleProfile{})]
	mux.Update(context.Background(), event.TypedUpdateEvent[client.Object]{
		ObjectOld: &subtitlev1alpha1.SubtitleProfile{ObjectMeta: at("media", "english", "1")},
		ObjectNew: &subtitlev1alpha1.SubtitleProfile{ObjectMeta: at("media", "english", "2")},
	}, q)
	var named []string
	for _, l := range p.take() {
		if strings.HasPrefix(l, "named ") || strings.HasPrefix(l, "handled ") {
			named = append(named, l)
		}
	}
	assert.Equal(t, []string{"named SubtitleProfile/english []", "handled SubtitleProfile/english 2"}, named, "a fan-out's refs are not the one marker (whose key has no name)")
	assert.Equal(t, []Key{{Kind: fanOutRef}}, cappedRefs(make([]Key, refsCap+1)))
	assert.Len(t, cappedRefs(make([]Key, refsCap)), refsCap)
}

// A bucket's waker opens where the store's floor says, when the floor is of
// the bucket's own incarnation and below its end: the entries between were
// written while no manager ran. Their keys are named in the reckoning --
// made before or after the waker caught up -- and are not queued; each
// holds its entry's revision, so the floor does not pass what the start-up
// pass has not reached. A bucket with no cursor, or another incarnation's,
// opens at its end and leaves the start uncompared.
func TestABucketsWakerCatchesUpFromTheStoredFloor(t *testing.T) {
	ctx := context.Background()
	show, film := media(KindSeries, "show"), media(KindMovie, "heat")
	src := "bucket/clustarr-transfers"
	begin := func(t *testing.T, cursors map[string]StoredCursor) (*wakeTable, *recordedProgress, *bucketWaker, *bucketWaker, loggedQueue) {
		w, _, p, q := floorHarness(t)
		w.shadow = &shadowStart{done: make(chan struct{}), reader: &recordedStart{cursors: cursors}, missed: map[string]int{}}
		transfers, searches := &bucketWaker{bucket: "clustarr-transfers"}, &bucketWaker{bucket: "clustarr-searches"}
		require.NoError(t, w.tagSource("S27/clustarr-transfers", transfers).Start(ctx, q))
		require.NoError(t, w.tagSource("S29/clustarr-searches", searches).Start(ctx, q))
		return w, p, transfers, searches, q
	}

	t.Run("behind its floor", func(t *testing.T) {
		w, p, transfers, _, _ := begin(t, map[string]StoredCursor{src: {Floor: 5, Created: "a"}})
		assert.Equal(t, uint64(6), transfers.resume("a", 1, 9), "the watch does not open just past the stored floor")
		// The waker catches up before the reckoning is made.
		transfers.behind("a", 6)
		transfers.behind("a", 7, show)
		transfers.behind("a", 9, film)
		// Each is queued, holding its entry's revision: an item the
		// start-up pass leaves out as idle is passed all the same.
		assert.Equal(t, []string{"floor " + src + "@a 6", "add show", "add heat"}, p.take(), "the floor is not held below the first entry whose key is still to pass, or a key that holds it was not queued")
		assert.Equal(t, []string{triggerReckon}, w.take(show), "the pass is not counted under the reckoning")
		w.done()
		require.NoError(t, w.reckon(ctx, newWatches(w), nil, nil))
		assert.Equal(t, map[Key]bool{show: false, film: false}, w.shadow.wake, "the keys of what was written while no manager ran are not in the reckoning")
		assert.True(t, w.shadow.armed)
		// The start-up pass reaches them: the floor follows.
		pass(w, p, show, reconcileResult{}, nil, false)
		assert.Contains(t, p.take(), "floor "+src+"@a 8")
		pass(w, p, film, reconcileResult{}, nil, false)
		assert.Contains(t, p.take(), "floor "+src+"@a 9")
		// A waker that catches up after the reckoning names its keys too.
		late := media(KindMovie, "late")
		transfers.behind("a", 10, late)
		assert.Contains(t, w.shadow.wake, late)
		gauge := func(g *prometheus.GaugeVec) float64 {
			var m dto.Metric
			require.NoError(t, g.WithLabelValues(src).Write(&m))
			return m.GetGauge().GetValue()
		}
		assert.InDelta(t, 1, gauge(metrics.FloorHeldKeys), 0, "the key still to pass is not counted as holding the bucket's floor")
		assert.InDelta(t, 1, gauge(metrics.FloorLag), 0, "the floor's lag behind what the bucket delivered is not exported")
		pass(w, p, late, reconcileResult{}, nil, false)
		assert.Empty(t, w.seqs, "a key the catch-up named still holds a floor after its pass")
		assert.Zero(t, gauge(metrics.FloorHeldKeys))
		assert.Zero(t, gauge(metrics.FloorLag))
	})

	t.Run("level with its floor, no cursor, another incarnation", func(t *testing.T) {
		w, p, transfers, searches, _ := begin(t, map[string]StoredCursor{src: {Floor: 9, Created: "a"}})
		assert.Zero(t, transfers.resume("a", 1, 9), "nothing was written while no manager ran: the bucket's end")
		assert.Empty(t, w.shadow.blind)
		assert.Zero(t, searches.resume("a", 1, 4), "a bucket with no cursor opens at its end")
		assert.Equal(t, []string{"bucket/clustarr-searches"}, w.shadow.blind)
		// Its first cursor is where its watch opened, once a start that
		// passed every key has settled: nothing need be written to the
		// bucket for it to have one.
		p.take()
		w.settledFloors()
		assert.Contains(t, p.take(), "floor bucket/clustarr-searches@a 4", "a bucket nothing was written to while the manager ran was left with no cursor")

		w2, _, transfers2, _, _ := begin(t, map[string]StoredCursor{src: {Floor: 5, Created: "a"}})
		assert.Zero(t, transfers2.resume("b", 1, 9), "a bucket made again is not resumed from the old one's floor")
		assert.Equal(t, []string{"bucket/clustarr-transfers"}, w2.shadow.blind, "a start that cannot answer for a bucket does not say so")
	})
}

// A start queues the keys the store holds as owed: the start-up pass does
// not reach every key (an item idle at a start is left to its watches), so
// a key owed when the last manager stopped would wait on nothing. Queued,
// each is owed again until its pass.
func TestAStartQueuesTheOwedKeys(t *testing.T) {
	w, _, p, q := floorHarness(t)
	show, film := media(KindSeries, "show"), media(KindMovie, "heat")
	require.NoError(t, w.tagSource(triggerOwed, owedSource{reader: &recordedStart{owed: []Key{show, film}}}).Start(context.Background(), q))
	assert.Equal(t, []string{"owe owed show", "add show", "owe owed heat", "add heat"}, p.take())
	assert.Equal(t, []string{triggerOwed}, w.take(show), "the pass is not counted under what queued it")
	how, ok := SourceRecovery(triggerOwed)
	assert.True(t, ok)
	assert.Equal(t, RecoverOwed, how)
}

// A library kind nothing has ever been written to has no cursor to find,
// and needs none to be compared: its sequence is at the beginning, so
// nothing changed in it. Talos has two (no audiobook, no issue); until
// 2026-11-28 each left every start uncompared.
func TestAKindNeverWrittenToIsCompared(t *testing.T) {
	start := &recordedStart{head: map[string]int64{"MediaFile": 0}}
	w, ws, _, get := shadowHarness(t, start)
	require.NoError(t, w.reckon(context.Background(), ws, get, nil))
	assert.True(t, w.shadow.armed, "a kind with no row ever written left the start uncompared")
	assert.Empty(t, w.shadow.blind)
	assert.Equal(t, int64(0), start.asked["MediaFile"])
}

// A loop that records no progress (one built with no library store, as the
// planners' own harnesses build it) settles like any other and tells no
// one: set 8's first tree wrote a never-written kind's cursor at 0 to a
// writer that was not there.
func TestALoopWithNoProgressWriterSettles(t *testing.T) {
	w := newWakeTable()
	ws := newWatches(w)
	ws.add("S1", &catalogv1alpha1.MediaFile{}, Pure(mediaFileEvents(nil, nil)))
	require.Nil(t, w.progress)
	assert.NotPanics(t, func() {
		w.settledFloors()
		w.settledResources()
		w.closeShadow()
	})
}

// A pass wrote when it changed something outside the process. An effect
// that only tells a leader-local book or a metric is no write: a start
// rebuilds those books, and the start-up pass's telling them again is not
// work a resumable start would miss.
func TestOnlyAnEffectThatLeavesTheProcessIsAWrite(t *testing.T) {
	// Each effect that is no write names the book it tells, and that book
	// is one a start rebuilds from status. An effect added on a book
	// nothing rebuilds (the backlog's grants, the grab counts, the record
	// pacer, the donor budget) names none of these, and is a write.
	for e, book := range map[any]string{
		DispatchAnswered{}: bookDispatch, LedgerConfirm{}: bookAdmission, LedgerRelease{}: bookAdmission,
	} {
		assert.Equal(t, book, toldBook(e), "%T", e)
		assert.True(t, rebuiltBooks[book], "%s is told by %T and is not a book a start rebuilds", book, e)
		assert.False(t, leavesProcess(e), "%T tells a book a start rebuilds and was counted as a write", e)
	}
	assert.Equal(t, bookMetrics, toldBook(Observation{}))
	assert.False(t, leavesProcess(Observation{}))
	assert.Equal(t, map[string]bool{bookDispatch: true, bookAdmission: true, bookMetrics: true}, rebuiltBooks,
		"a book was added to those a start rebuilds: say here where its rebuild is, and that it reads only status")
	assert.Empty(t, toldBook(GrantSearch{}), "the backlog's grants are rebuilt by nothing: telling them is a write")
	assert.Empty(t, toldBook(CountGrab{}), "the grab counts are rebuilt by nothing: telling them is a write")
	for _, e := range []any{
		RecordWrite{},
		Publish{},
		Withdraw{},
		History{},
		CreateGraftJob{},
		DeleteGraftJob{},
		EnsureFinalizer{},
		RemoveFinalizer{},
		DispatchPublish{},
		RPC{},
		SafeRemove{},
		ApplyMediaFileSpec{},
		DeleteObject{},
		SettleCandidate{},
		GrantSearch{},
		CountGrab{},
		ApplyObject{},
	} {
		assert.True(t, leavesProcess(e), "%T changes something outside the process and was not counted as a write", e)
	}
	assert.False(t, anyLeavesProcess([]any{DispatchAnswered{}, Observation{}}))
	assert.True(t, anyLeavesProcess([]any{DispatchAnswered{}, Publish{}}))
}

// A paced request is its record and its task: the subtitles, probe and
// markers adapters mark both, and the status the request moves -- its
// planner's block and the dispatch's lastSeq -- is the request's too. Set
// 17's kill start (2026-12-01) read three such subtitle dispatches as
// misses: the task's publish was counted unpaced, and the status apply,
// noted first, hid the pacing (the architect's paced rule). The fields are
// MovedFields' own, over the two statuses the subtitle planner moves
// between.
func TestAPacedRequestAndTheStatusItMovesAreNoMiss(t *testing.T) {
	record, task := RecordWrite{Bucket: "clustarr-subtitles", Pace: "subtitles"}, Publish{Subject: "clustarr.work.caption.fetch", Paced: true}
	left, all := pacedEffects([]any{record, task, DispatchAnswered{}})
	assert.True(t, left && all, "the paced request's record and task")
	left, all = pacedEffects([]any{record, Publish{Subject: "clustarr.work.caption.fetch"}})
	assert.True(t, left)
	assert.False(t, all, "a task published apart from a paced record is a write")

	wanted := &catalogv1alpha1.MediaFileStatus{LastSeq: 1796021108000, Subtitles: &catalogv1alpha1.SubtitlesStatus{Phase: catalogv1alpha1.SubtitlesPhaseWanted}}
	searching := wanted.DeepCopy()
	searching.LastSeq, searching.Subtitles.Phase = 1796154705000, catalogv1alpha1.SubtitlesPhaseSearching
	dispatched := itemstatus.MovedFields(statusOf{wanted}, statusOf{searching})
	require.Equal(t, []string{"lastSeq{1796021108000>1796154705000}", "subtitles{phase:Wanted>Searching}"}, dispatched)
	withTranscode := searching.DeepCopy()
	withTranscode.Transcode = &catalogv1alpha1.TranscodeState{Phase: catalogv1alpha1.TranscodePhasePlanned}
	beside := itemstatus.MovedFields(statusOf{wanted}, statusOf{withTranscode})

	pass := func(fields []string, effects map[PlannerName][]any) passInfo {
		info := &passInfo{}
		ctx := context.WithValue(context.Background(), passInfoKey{}, info)
		notePassWrote(ctx, "status") // the reconciler's order: the status apply, then the effects
		notePassFields(ctx, fields)
		var paced []PlannerName
		unpaced := false
		for _, name := range []PlannerName{PlannerProbe, PlannerTranscode, PlannerSubtitles, PlannerMarkers} {
			effs, ok := effects[name]
			if !ok {
				continue
			}
			noteEffects(ctx, string(name), effs)
			if left, all := pacedEffects(effs); left && all {
				paced = append(paced, name)
			} else if left {
				unpaced = true
			}
		}
		notePacedStatus(ctx, paced, unpaced)
		return *info
	}
	got := pass(dispatched, map[PlannerName][]any{PlannerSubtitles: {record, task}})
	assert.True(t, got.pacedOnly, "a subtitle dispatch through the pacer")
	assert.Equal(t, "subtitles", got.by)
	assert.False(t, pass(beside, map[PlannerName][]any{PlannerSubtitles: {record, task}}).pacedOnly, "the transcode block moved beside it")
	assert.False(t, pass(dispatched, map[PlannerName][]any{PlannerSubtitles: {record, Publish{}}}).pacedOnly, "its task unpaced: a republish")
	assert.False(t, pass(dispatched, map[PlannerName][]any{PlannerSubtitles: {record, task}, PlannerTranscode: {Publish{}}}).pacedOnly, "another planner published")
	assert.False(t, pass(dispatched, nil).pacedOnly, "a status write with no paced request")
	assert.False(t, pass(dispatched, map[PlannerName][]any{PlannerMarkers: {RecordWrite{Pace: "markers"}, Publish{Paced: true}}}).pacedOnly, "the subtitles block is no markers request's")
}

// A pass that wrote only requests through the record pacer did work that
// was waiting for its slot: the pacer starts empty, so the start-up pass
// brings it forward, and a start that left the key alone writes it at the
// key's stored due time. It is counted apart, never as a miss; anything
// else the pass wrote makes it one. A miss names the status fields its
// apply moved.
func TestAPassThatWroteOnlyPacedRequestsIsNoMiss(t *testing.T) {
	paced, plain := RecordWrite{Bucket: "clustarr-markers", Pace: "markers"}, RecordWrite{Bucket: "clustarr-markers"}
	assert.True(t, pacedWrite(paced))
	assert.False(t, pacedWrite(plain))
	assert.False(t, pacedWrite(Publish{}))
	note := func(effects ...any) *passInfo {
		info := &passInfo{}
		noteEffects(context.WithValue(context.Background(), passInfoKey{}, info), "markers", effects)
		return info
	}
	assert.False(t, note(Observation{}, DispatchAnswered{}).wrote, "effects that leave nothing were a write")
	assert.Equal(t, passInfo{wrote: true, by: "markers", pacedOnly: true}, *note(paced, Observation{}))
	assert.False(t, note(paced, plain).pacedOnly, "a request written outside the pacer was taken for a paced one")
	assert.False(t, note(Publish{}).pacedOnly)
	// A paced request first, then the status: the status is what wrote.
	info := &passInfo{}
	ctx := context.WithValue(context.Background(), passInfoKey{}, info)
	noteEffects(ctx, "markers", []any{paced})
	notePassWrote(ctx, "status")
	assert.Equal(t, passInfo{wrote: true, by: "status", writers: []string{"status"}}, *info)

	start := &recordedStart{
		cursors: map[string]StoredCursor{kindSource("MediaFile"): {Floor: 10}},
		head:    map[string]int64{"MediaFile": 10},
		known:   map[Key]bool{media(KindMediaFile, "analysed"): true, media(KindMediaFile, "moved"): true, media(KindMediaFile, "stranded"): true},
		hasDue:  map[Key]bool{media(KindMediaFile, "analysed"): true, media(KindMediaFile, "moved"): true},
	}
	w, ws, _, get := shadowHarness(t, start)
	require.NoError(t, w.reckon(context.Background(), ws, get, nil))
	atStart := []string{"S1" + StartSuffix}
	missed := func() float64 { return counted(t, metrics.StartShadowMissedTotal, "MediaFile", "markers") }
	early := func() float64 { return counted(t, metrics.StartShadowPacedTotal, "MediaFile", "markers") }
	m0, e0 := missed(), early()
	w.judge(context.Background(), media(KindMediaFile, "analysed"), atStart, note(paced), time.Now())
	assert.Equal(t, m0, missed(), "a pass that wrote only a paced request was a miss")
	assert.Equal(t, e0+1, early())
	w.judge(context.Background(), media(KindMediaFile, "moved"), atStart, note(paced, plain), time.Now())
	assert.Equal(t, m0+1, missed())
	assert.Equal(t, e0+1, early())
	// A paced request for a key with no due time on record: nothing would
	// pass that key once a start leaves it alone. That is the stranded
	// case, and it shows as a miss.
	w.judge(context.Background(), media(KindMediaFile, "stranded"), atStart, note(paced), time.Now())
	assert.Equal(t, m0+2, missed(), "a paced request with no stored due time to be written at was not a miss")
	assert.Equal(t, e0+1, early())
}
