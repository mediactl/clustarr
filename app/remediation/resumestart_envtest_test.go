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

package remediation_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
	remediationmanager "github.com/mediactl/clustarr/app/remediation/manager"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/records"
	"github.com/mediactl/clustarr/test/librarytest"
)

// resumeRig runs the loop as cmd/manager wires it to the library store --
// its progress and start reader, the library kinds on their change feeds
// (Reconciler.Library) -- once per manager, one after another, each in the
// start mode it is given (the ADR-0025 batch, D10).
type resumeRig struct {
	t     *testing.T
	e     *remediationtest.Env
	store *library.Store
	ctx   context.Context

	mu     sync.Mutex
	passed map[string]int // file name: probe planner passes begun
	// done counts the passes that finished; seen is the upgradeable
	// annotation each pass read, in order; slow delays every pass.
	done map[string]int
	seen map[string][]string
	slow time.Duration
	// due is each pass's Result.Due by file name; block holds a file's
	// passes until its channel closes.
	due   func(name string) time.Time
	block map[string]chan struct{}
}

// markerLabel is the label a rig's test changes on a file, and each pass
// records as it read it: a person's label, which wakes the file's pass (S1's
// user labels), where an annotation outside S1's lists wakes nothing.
const markerLabel = "test.clustarr.io/marker"

func newResumeRig(t *testing.T) *resumeRig {
	e := remediationtest.Start(t)
	return &resumeRig{
		t: t, e: e, store: librarytest.For(t, e.Config), ctx: t.Context(), passed: map[string]int{},
		done: map[string]int{}, seen: map[string][]string{},
	}
}

// file is a MediaFile import made, in ns.
func (r *resumeRig) file(ns, name string) types.NamespacedName {
	r.t.Helper()
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	remediationtest.ImportCreatesMediaFileFor(r.t, r.ctx, r.e.Admin, ns, name, commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"},
		"/data/movies/Heat (1995)/"+name+".mkv", 1000, at, remediationtest.Bluray1080p)
	return types.NamespacedName{Namespace: ns, Name: name}
}

func (r *resumeRig) passes(name string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.passed[name]
}

// run starts a manager with the loop in mode and returns the loop and its
// stop, which flushes its progress.
func (r *resumeRig) run(mode remediation.StartMode) (*remediation.Reconciler, func()) {
	loopR, _, stop := r.runWith(runOpts{mode: mode, flushEvery: 20 * time.Millisecond, flushAtStop: true})
	return loopR, stop
}

// runOpts shape one manager of the rig: how often its progress is flushed
// and whether its stop flushes it (a crash does not), and how long its stop
// waits for passes in flight.
type runOpts struct {
	mode        remediation.StartMode
	flushEvery  time.Duration
	flushAtStop bool
	shutdown    time.Duration
	// start, when set, wraps the store's start reader.
	start func(remediation.StartReader) remediation.StartReader
}

// runWith is run as o says, with the progress writer.
func (r *resumeRig) runWith(o runOpts) (*remediation.Reconciler, *readwrite.Progress, func()) {
	t := r.t
	mode := o.mode
	probe := remediationtest.ProbeFake(func(v *remediation.View, _ int, out *catalogv1alpha1.MediaFileStatus) (remediation.Result, error) {
		r.mu.Lock()
		r.passed[v.File.Name]++
		r.seen[v.File.Name] = append(r.seen[v.File.Name], v.File.Labels[markerLabel])
		slow := r.slow
		r.mu.Unlock()
		time.Sleep(slow)
		defer func() {
			r.mu.Lock()
			r.done[v.File.Name]++
			r.mu.Unlock()
		}()
		out.ProbeHash, out.MediaInfo = "h1", &commonv1.MediaInfo{Container: "mkv", VideoCodec: "h264", Audio: []commonv1.AudioStream{{Language: "eng"}}}
		k8s.MarkTrue(v.File, &out.Conditions, catalogv1alpha1.MediaFileConditionProbed, "Probed", "probed")
		var res remediation.Result
		r.mu.Lock()
		if r.due != nil {
			res.Due = r.due(v.File.Name)
		}
		block := r.block[v.File.Name]
		r.mu.Unlock()
		if block != nil {
			<-block
		}
		return res, nil
	})
	opts := ctrl.Options{
		Scheme:                 k8s.MustNewScheme(),
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		Controller:             config.Controller{SkipNameValidation: new(true)},
		Cache:                  cache.Options{DefaultTransform: cache.TransformStripManagedFields()},
	}
	opts.Client.FieldOwner = k8s.DefaultFieldOwner
	if o.shutdown > 0 {
		opts.GracefulShutdownTimeout = &o.shutdown
	}
	mgr, err := librarytest.NewManager(r.e.Config, opts)
	require.NoError(t, err)
	require.NoError(t, remediation.RegisterIndexes(r.ctx, mgr.GetFieldIndexer()))
	loop := &remediation.Env{
		Reader: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Bus: r.e.Bus,
		IO: remediation.NewIOExecutor(2), Pacer: records.NewPacer(records.DefaultRates(), time.Now),
		StartMode: mode,
	}
	loopR, err := remediation.NewReconciler(mgr.GetClient(), loop, nil, remediation.Config{Concurrency: 2}, []remediation.Bound{remediation.Bind[int](probe)})
	require.NoError(t, err)
	p := &readwrite.Progress{DB: r.store.DB(), FlushEvery: o.flushEvery}
	if !o.flushAtStop {
		p.LastWrite = func() bool { return false } // a crash: nothing written at the stop
	}
	loopR.Progress, loopR.Start = remediationmanager.StoreProgress(p), remediationmanager.StoreStart(p, r.store)
	if o.start != nil {
		loopR.Start = o.start(loopR.Start)
	}
	loopR.Library = r.store
	require.NoError(t, loopR.SetupWithManager(mgr))
	require.NoError(t, mgr.Add(manager.RunnableFunc(p.Run)))
	mctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(mctx) }()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			// A crash (a short graceful wait) is a manager that did not
			// wait for its runnables: that is the point of it.
			crashed := o.shutdown > 0 && err != nil && strings.Contains(err.Error(), "grace period")
			if err != nil && !errors.Is(err, context.Canceled) && !crashed {
				t.Errorf("manager: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Errorf("manager did not stop")
		}
		if o.flushAtStop {
			require.NoError(t, p.Flush(context.Background()))
		}
	}
	t.Cleanup(stop)
	return loopR, p, stop
}

// settled waits for a start that began at began to settle.
func (r *resumeRig) settled(began time.Time) {
	r.t.Helper()
	require.Eventually(r.t, func() bool {
		var m dto.Metric
		require.NoError(r.t, metrics.RemediationStartSettledTimestamp.WithLabelValues().Write(&m))
		return m.GetGauge().GetValue() >= float64(began.Unix())
	}, 60*time.Second, 100*time.Millisecond, "the start never settled")
}

// passesOf sums clustarr_remediation_passes_total for kind over every
// outcome, by trigger.
func passesOf(t *testing.T, kind string) map[string]float64 {
	t.Helper()
	ch := make(chan prometheus.Metric, 256)
	go func() { metrics.RemediationPassesTotal.Collect(ch); close(ch) }()
	out := map[string]float64{}
	for m := range ch {
		var d dto.Metric
		require.NoError(t, m.Write(&d))
		labels := map[string]string{}
		for _, l := range d.GetLabel() {
			labels[l.GetName()] = l.GetValue()
		}
		if labels["kind"] == kind {
			out[labels["trigger"]] += d.GetCounter().GetValue()
		}
	}
	return out
}

// TestAStartWithNothingChangedPassesNothing (the ADR-0025 batch, D10; the
// resumable-reconcile design's step 2.4): a first manager passes every
// file and settles; a second, resumed, with nothing changed while no
// manager ran, passes no file -- its plan is empty, and the library kinds'
// feeds start at the recorded floors with no initial list. Falsify by
// letting the resumed start pass every key (StartResume.PassesAll true).
func TestAStartWithNothingChangedPassesNothing(t *testing.T) {
	r := newResumeRig(t)
	const ns = "resume-quiet"
	files := []types.NamespacedName{r.file(ns, "a"), r.file(ns, "b"), r.file(ns, "c")}

	began := time.Now()
	_, stop := r.run(remediation.StartFull)
	for _, nn := range files {
		require.Eventually(t, func() bool { return r.e.Get(t, nn).Status.ProbeHash == "h1" }, 30*time.Second, 20*time.Millisecond,
			"the first manager never passed %s", nn.Name)
	}
	r.settled(began)
	stop()

	before := map[string]int{}
	for _, nn := range files {
		before[nn.Name] = r.passes(nn.Name)
	}
	triggers := passesOf(t, string(remediation.KindMediaFile))
	began = time.Now()
	second, _ := r.run(remediation.StartResume)
	require.Eventually(t, func() bool { made, _, _ := second.Reckoned(); return made }, 30*time.Second, 20*time.Millisecond,
		"the resumed start made no plan")
	r.settled(began)
	time.Sleep(3 * time.Second) // what a start would pass, it passes at once
	for _, nn := range files {
		assert.Equal(t, before[nn.Name], r.passes(nn.Name), "a resumed start with nothing changed passed %s", nn.Name)
	}
	after := passesOf(t, string(remediation.KindMediaFile))
	for trigger, n := range after {
		assert.Equal(t, triggers[trigger], n, "a resumed start with nothing changed passed MediaFiles under %q", trigger)
	}
}

// TestAnObjectMadeAgainIsPassedAndIndexedAfresh (D10; Review Focus 5): a
// file deleted and made again under its name while no manager ran -- a
// new uid at a new version -- is passed by the resumed start as a new
// object, and its index rows are the new object's, none the old one's.
// Falsify by dropping the planner's rows-replaced reading (a key whose row
// was replaced reads as unchanged).
func TestAnObjectMadeAgainIsPassedAndIndexedAfresh(t *testing.T) {
	r := newResumeRig(t)
	const ns = "resume-again"
	nn := r.file(ns, "again")

	began := time.Now()
	_, stop := r.run(remediation.StartFull)
	require.Eventually(t, func() bool { return r.e.Get(t, nn).Status.ProbeHash == "h1" }, 30*time.Second, 20*time.Millisecond)
	oldUID := r.e.Get(t, nn).UID
	r.settled(began)
	stop()

	// While no manager runs: deleted and made again.
	mf := &catalogv1alpha1.MediaFile{}
	mf.Namespace, mf.Name = nn.Namespace, nn.Name
	require.NoError(t, r.e.Admin.Delete(r.ctx, mf))
	r.file(ns, "again")
	newUID := r.e.Get(t, nn).UID
	require.NotEqual(t, oldUID, newUID, "setup: the file made again has the old uid")
	require.Empty(t, r.e.Get(t, nn).Status.ProbeHash, "setup: the file made again carries the old status")
	passedBefore := r.passes(nn.Name)

	began = time.Now()
	_, _ = r.run(remediation.StartResume)
	require.Eventually(t, func() bool { return r.e.Get(t, nn).Status.ProbeHash == "h1" }, 30*time.Second, 20*time.Millisecond,
		"the resumed start never passed the file made again")
	assert.Greater(t, r.passes(nn.Name), passedBefore)
	r.settled(began)

	sch := r.store.Schemas().For(catalogv1alpha1.GroupVersion.WithKind("MediaFile"))
	require.Eventually(t, func() bool {
		keys, err := r.store.IndexKeys(r.ctx, sch, ns, mfindex.UID, string(newUID))
		return err == nil && len(keys) == 1
	}, 30*time.Second, 50*time.Millisecond, "the new object's uid is not indexed")
	keys, err := r.store.IndexKeys(r.ctx, sch, ns, mfindex.UID, string(oldUID))
	require.NoError(t, err)
	assert.Empty(t, keys, "the old object's uid is still indexed")
}

// TestAPassWokenByAChangeReadsTheChange (the architect's review of D1-E7,
// envtest 2; H1): with the loop on the library feeds and the manager's
// queried reads (the byte cache, the index tables, the feed barrier), the
// pass a file's change wakes reads the file as changed. Falsify by setting
// no feed barrier in queried.Add.
func TestAPassWokenByAChangeReadsTheChange(t *testing.T) {
	r := newResumeRig(t)
	const ns = "woken"
	nn := r.file(ns, "changed")
	began := time.Now()
	_, _ = r.run(remediation.StartFull)
	require.Eventually(t, func() bool { return r.e.Get(t, nn).Status.ProbeHash == "h1" }, 30*time.Second, 20*time.Millisecond)
	r.settled(began)

	for _, v := range []string{"true", "false", "true"} {
		before := r.passes(nn.Name)
		r.e.Label(t, nn, markerLabel, v)
		require.Eventually(t, func() bool { return r.passes(nn.Name) > before }, 30*time.Second, 20*time.Millisecond, "the change woke no pass")
		r.mu.Lock()
		got := r.seen[nn.Name][before]
		r.mu.Unlock()
		assert.Equal(t, v, got, "the pass the change woke read the file as it was before it")
	}
}

// TestAKilledResumedStartReplansItsUnpassedKeys (envtest 3): a resumed
// start killed after half its plan is passed leaves every key it did not
// pass to the next start's plan. Falsify by marking a released key passed
// at its release.
func TestAKilledResumedStartReplansItsUnpassedKeys(t *testing.T) {
	r := newResumeRig(t)
	const ns = "killed"
	var files []types.NamespacedName
	for i := range 6 {
		files = append(files, r.file(ns, fmt.Sprintf("f%d", i)))
	}
	began := time.Now()
	_, stop := r.run(remediation.StartFull)
	for _, nn := range files {
		require.Eventually(t, func() bool { return r.e.Get(t, nn).Status.ProbeHash == "h1" }, 30*time.Second, 20*time.Millisecond)
	}
	r.settled(began)
	stop()

	// While no manager runs, every file changes: the next start plans all six.
	for _, nn := range files {
		r.e.Label(t, nn, markerLabel, "true")
	}
	doneBefore := map[string]int{}
	r.mu.Lock()
	for _, nn := range files {
		doneBefore[nn.Name] = r.done[nn.Name]
	}
	r.slow = 2 * time.Second
	r.mu.Unlock()
	second, kill := r.run(remediation.StartResume)
	require.Eventually(t, func() bool { made, _, _ := second.Reckoned(); return made }, 30*time.Second, 20*time.Millisecond)
	require.Eventually(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		n := 0
		for _, nn := range files {
			if r.done[nn.Name] > doneBefore[nn.Name] {
				n++
			}
		}
		return n >= 1
	}, 30*time.Second, 20*time.Millisecond, "the resumed start passed nothing")
	kill()

	r.mu.Lock()
	r.slow = 0
	var unpassed []remediation.Key
	for _, nn := range files {
		if r.done[nn.Name] == doneBefore[nn.Name] {
			unpassed = append(unpassed, remediation.Key{Kind: remediation.KindMediaFile, Namespace: nn.Namespace, Name: nn.Name})
		}
	}
	r.mu.Unlock()
	require.NotEmpty(t, unpassed, "setup: the killed start passed its whole plan")
	third, _ := r.run(remediation.StartResume)
	require.Eventually(t, func() bool { made, _, _ := third.Reckoned(); return made }, 30*time.Second, 20*time.Millisecond)
	_, _, plan := third.Reckoned()
	assert.Subset(t, plan, unpassed, "the next start's plan lost keys the killed start never passed")
}

// TestASettledPeriodReadsNoList (envtest 5; A1-21's quiet floor): once a
// start has settled and nothing changes, the loop on the library feeds reads
// no list of a library kind. Falsify with a timed whole-kind List.
func TestASettledPeriodReadsNoList(t *testing.T) {
	r := newResumeRig(t)
	const ns = "quiet-period"
	for i := range 4 {
		r.file(ns, fmt.Sprintf("q%d", i))
	}
	began := time.Now()
	_, _ = r.run(remediation.StartFull)
	r.settled(began)
	time.Sleep(2 * time.Second)
	rows := func() float64 {
		var m dto.Metric
		require.NoError(t, metrics.LibraryListRows.WithLabelValues("MediaFile").Write(&m))
		return m.GetCounter().GetValue()
	}
	before := rows()
	time.Sleep(20 * time.Second)
	assert.Equal(t, before, rows(), "a settled loop read library rows by a list")
}

// TestADueLostBeforeItsFlushIsPassedAgain (D10, moved from C2; Review
// Focus 2): a timer-only pass writes status and the process stops before
// its progress is flushed; the next, resumed, start's due loader wakes the
// key from its old, overdue next_due -- the pass carries the trigger due
// and the start's plan did not name the key. Falsify by turning the loader
// off.
func TestADueLostBeforeItsFlushIsPassedAgain(t *testing.T) {
	r := newResumeRig(t)
	const ns = "due-lost"
	nn := r.file(ns, "timed")
	r.mu.Lock()
	r.due = func(name string) time.Time { return time.Now().Add(3 * time.Second) }
	r.mu.Unlock()
	_, p, crash := r.runWith(runOpts{mode: remediation.StartFull, flushEvery: time.Hour, shutdown: time.Second})
	// The start's own passes -- the paced start-up pass and the file's
	// event -- come together; the timer-only pass is the one after them
	// (since c244b818 there are two at once, and a wait for the second
	// pass took the event's for the timer's and flushed after it).
	require.Eventually(t, func() bool {
		n := r.passes(nn.Name)
		time.Sleep(500 * time.Millisecond)
		return n >= 1 && r.passes(nn.Name) == n
	}, 30*time.Second, 20*time.Millisecond, "the start's passes never settled")
	require.NoError(t, p.Flush(r.ctx)) // the last start pass's due, +3 s, is written
	flushed := r.passes(nn.Name)
	require.Eventually(t, func() bool { return r.passes(nn.Name) > flushed }, 30*time.Second, 20*time.Millisecond,
		"the timer-only pass never ran")
	crash() // its new due is never flushed

	r.mu.Lock()
	r.due = func(string) time.Time { return time.Now().Add(time.Hour) }
	r.mu.Unlock()
	before := r.passes(nn.Name)
	dues := passesOf(t, string(remediation.KindMediaFile))[remediation.TriggerDue]
	second, _ := r.run(remediation.StartResume)
	require.Eventually(t, func() bool { return r.passes(nn.Name) > before }, 30*time.Second, 20*time.Millisecond,
		"the resumed start never passed the key whose due was lost")
	// Counted as the pass ends; the rig's own count is made inside it.
	assert.Eventually(t, func() bool {
		return passesOf(t, string(remediation.KindMediaFile))[remediation.TriggerDue] > dues
	}, 30*time.Second, 20*time.Millisecond, "the pass was not the due loader's")
	_, _, plan := second.Reckoned()
	assert.NotContains(t, plan, remediation.Key{Kind: remediation.KindMediaFile, Namespace: ns, Name: nn.Name},
		"the start's plan named the key: the loader proved nothing")
}

// TestAWakeLostToACrashIsReplayed (D10): a manager that stops between a
// file's change and the pass it wakes -- the pass never finishes and the
// stop writes nothing -- leaves the source's floor below the change, so the
// next, resumed, start replays it. Falsify by persisting the floor at the
// head.
func TestAWakeLostToACrashIsReplayed(t *testing.T) {
	r := newResumeRig(t)
	const ns = "crash-replay"
	nn := r.file(ns, "x")
	r.file(ns, "y")
	began := time.Now()
	_, _, crash := r.runWith(runOpts{mode: remediation.StartFull, flushEvery: 20 * time.Millisecond, shutdown: time.Second})
	r.settled(began)

	hold := make(chan struct{})
	r.mu.Lock()
	r.block = map[string]chan struct{}{nn.Name: hold}
	r.mu.Unlock()
	before := r.passes(nn.Name)
	r.e.Label(t, nn, markerLabel, "true")
	require.Eventually(t, func() bool { return r.passes(nn.Name) > before }, 30*time.Second, 20*time.Millisecond, "the change woke no pass")
	time.Sleep(500 * time.Millisecond) // the floors are flushed meanwhile
	crash()
	r.mu.Lock()
	r.block = nil
	r.mu.Unlock()
	close(hold)

	second, _ := r.run(remediation.StartResume)
	require.Eventually(t, func() bool { made, _, _ := second.Reckoned(); return made }, 30*time.Second, 20*time.Millisecond)
	_, _, plan := second.Reckoned()
	assert.Contains(t, plan, remediation.Key{Kind: remediation.KindMediaFile, Namespace: ns, Name: nn.Name},
		"the change whose pass the crash lost was not replayed")
}

// TestAResumedStartDuringAnIndexRebuildWaits (the architect's review,
// envtest 4): a resumed start whose MediaFile indexes are being rebuilt --
// a rebuild left unfinished, which the next indexer starts again -- plans
// from the rebuilt index, not an emptied one: a file in flight is in the
// plan. Falsify by answering IndexUsable without the leader's Ready.
func TestAResumedStartDuringAnIndexRebuildWaits(t *testing.T) {
	r := newResumeRig(t)
	const ns = "rebuild"
	for i := range 60 {
		r.file(ns, fmt.Sprintf("r%02d", i))
	}
	inflight := r.file(ns, "inflight")
	began := time.Now()
	_, stop := r.run(remediation.StartFull)
	r.settled(began)
	stop()

	_, err := k8s.PatchStatus(r.ctx, r.e.Admin, k8s.ManagerCatalog, catalogac.MediaFile(inflight.Name, ns).WithStatus(
		catalogac.MediaFileStatus().WithTranscode(catalogac.TranscodeState().WithPhase(catalogv1alpha1.TranscodePhaseRunning))))
	require.NoError(t, err)
	_, err = r.store.DB().ExecContext(r.ctx, `UPDATE library.ix_version SET rebuilding = true WHERE kind = 'MediaFile'`)
	require.NoError(t, err)

	second, _ := r.run(remediation.StartResume)
	require.Eventually(t, func() bool { made, _, _ := second.Reckoned(); return made }, 60*time.Second, 50*time.Millisecond)
	_, _, plan := second.Reckoned()
	assert.Contains(t, plan, remediation.Key{Kind: remediation.KindMediaFile, Namespace: ns, Name: inflight.Name},
		"the plan read the in-flight index while it was being rebuilt")
}

// counted sums a counter vector's series whose labels hold match's.
func counted(t *testing.T, c prometheus.Collector, match map[string]string) float64 {
	t.Helper()
	ch := make(chan prometheus.Metric, 512)
	go func() { c.Collect(ch); close(ch) }()
	total := 0.0
	for m := range ch {
		var d dto.Metric
		require.NoError(t, m.Write(&d))
		labels := map[string]string{}
		for _, l := range d.GetLabel() {
			labels[l.GetName()] = l.GetValue()
		}
		ok := true
		for k, v := range match {
			ok = ok && labels[k] == v
		}
		if ok {
			total += d.GetCounter().GetValue()
		}
	}
	return total
}

// slowStart is a start reader whose cursors are read late or not at all.
type slowStart struct {
	remediation.StartReader
	delay time.Duration
	fail  bool
}

func (s slowStart) Cursors(ctx context.Context) (map[string]remediation.StoredCursor, error) {
	if s.fail {
		return nil, errors.New("the progress tables could not be read")
	}
	return s.StartReader.Cursors(ctx)
}

// DueAt is the due loader's read, passed through: a slowStart that is not
// a DueReader leaves the start with no due loader at all.
func (s slowStart) DueAt(ctx context.Context, until time.Time, limit int) ([]remediation.Key, []time.Time, error) {
	return s.StartReader.(remediation.DueReader).DueAt(ctx, until, limit)
}

// Due is the reckoning's own read, held for delay: the floors (Cursors)
// are read by the rest of the start too, and holding them held the whole
// start rather than making the reckoning late.
func (s slowStart) Due(ctx context.Context, until time.Time) ([]remediation.Key, error) {
	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s.StartReader.Due(ctx, until)
}

// TestAStartWhoseReckoningFailsPassesEveryKey (D5): a resumed start whose
// reckoning cannot be read, or is read only after the first passes stopped
// waiting for it, passes every key of the kind -- a whole pass, the one a
// start without its records owes -- and counts the reason.
func TestAStartWhoseReckoningFailsPassesEveryKey(t *testing.T) {
	for _, tc := range []struct {
		reason string
		start  slowStart
	}{
		{"reckon_failed", slowStart{fail: true}},
		{"reckon_late", slowStart{delay: 70 * time.Second}},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			r := newResumeRig(t)
			ns := "fallback-" + strings.ReplaceAll(tc.reason, "_", "-")
			files := []types.NamespacedName{r.file(ns, "a"), r.file(ns, "b"), r.file(ns, "c")}
			began := time.Now()
			_, stop := r.run(remediation.StartFull)
			r.settled(began)
			stop()

			before := map[string]int{}
			for _, nn := range files {
				before[nn.Name] = r.passes(nn.Name)
			}
			fallbacks := counted(t, metrics.StartFallbackTotal, map[string]string{"reason": tc.reason})
			if tc.start.delay > 0 {
				// A reckoning is late only when a pass waited for it and
				// stopped waiting (shadowWait, a minute). On the change feeds a
				// library kind's events are held until the reckoning opens the
				// kind, so the pass comes from the due loader, which reads at
				// once: a key overdue when the manager starts. Under the
				// informers the cache's initial list gave every start such a
				// pass (the architect, 2026-12-02).
				_, err := r.store.DB().ExecContext(r.ctx, `UPDATE library.progress SET next_due = now() - interval '1 minute'
					WHERE kind = 'MediaFile' AND namespace = $1 AND name = $2`, ns, files[0].Name)
				require.NoError(t, err)
			}
			_, _, _ = r.runWith(runOpts{
				mode: remediation.StartResume, flushEvery: 20 * time.Millisecond, flushAtStop: true,
				start: func(s remediation.StartReader) remediation.StartReader { tc.start.StartReader = s; return tc.start },
			})
			for _, nn := range files {
				require.Eventually(t, func() bool { return r.passes(nn.Name) > before[nn.Name] }, 3*time.Minute, 100*time.Millisecond,
					"the fallen-back start never passed %s", nn.Name)
			}
			assert.Greater(t, counted(t, metrics.StartFallbackTotal, map[string]string{"reason": tc.reason}), fallbacks,
				"the fallback's reason was not counted")
		})
	}
}

// TestALostCursorCatchesUpWithoutAWholePass (D10's lost-cursor case; A1-2):
// a floor behind the feed's trim, with a change and a delete made past it,
// catches up -- the change by version, the delete by the anti-join -- and
// is counted, with no pass of the whole kind.
func TestALostCursorCatchesUpWithoutAWholePass(t *testing.T) {
	r := newResumeRig(t)
	const ns = "lost-cursor"
	changed, gone, quiet := r.file(ns, "changed"), r.file(ns, "gone"), r.file(ns, "quiet")
	began := time.Now()
	_, stop := r.run(remediation.StartFull)
	r.settled(began)
	stop()

	r.e.Label(t, changed, markerLabel, "true")
	mf := &catalogv1alpha1.MediaFile{}
	mf.Namespace, mf.Name = gone.Namespace, gone.Name
	require.NoError(t, r.e.Admin.Delete(r.ctx, mf))
	require.NoError(t, r.store.Trim(r.ctx, 0)) // the floor is now behind the trim

	catchups := counted(t, metrics.LibraryFeedCatchups, map[string]string{"kind": "MediaFile"})
	fallbacks := counted(t, metrics.StartFallbackTotal, nil)
	quietBefore := r.passes(quiet.Name)
	second, _ := r.run(remediation.StartResume)
	require.Eventually(t, func() bool { made, _, _ := second.Reckoned(); return made }, 30*time.Second, 20*time.Millisecond)
	_, _, plan := second.Reckoned()
	key := func(nn types.NamespacedName) remediation.Key {
		return remediation.Key{Kind: remediation.KindMediaFile, Namespace: nn.Namespace, Name: nn.Name}
	}
	assert.Contains(t, plan, key(changed), "the change behind the trim was not caught up")
	assert.Contains(t, plan, key(gone), "the delete behind the trim was not found by the anti-join")
	assert.NotContains(t, plan, key(quiet))
	// Counted by the feed's own follower, which the reckoning does not wait for.
	assert.Eventually(t, func() bool {
		return counted(t, metrics.LibraryFeedCatchups, map[string]string{"kind": "MediaFile"}) > catchups
	}, 30*time.Second, 20*time.Millisecond, "the catch-up was not counted")
	assert.Equal(t, fallbacks, counted(t, metrics.StartFallbackTotal, nil), "the lost cursor fell back to a whole pass")
	time.Sleep(3 * time.Second)
	assert.Equal(t, quietBefore, r.passes(quiet.Name), "the quiet file was passed: a whole pass of the kind")
}
