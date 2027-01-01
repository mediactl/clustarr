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
	"strconv"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
	remediationmanager "github.com/mediactl/clustarr/app/remediation/manager"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/records"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestASecondStartReckonsFromWhatTheFirstRecorded runs the loop twice on
// one library store, as two managers one after the other, each recording
// through the store's own writer and reading its start through the store's
// own reader (the resumable-reconcile design §9). The first passes every
// file and, settled, leaves the kind's cursor and each file's progress.
// While no manager runs, one file's spec is changed, one is created and
// one is deleted. The second start's reckoning names those three and no
// other, counts the new one as never passed, and its start-up pass --
// which still passes every file -- writes for nothing the reckoning missed.
func TestASecondStartReckonsFromWhatTheFirstRecorded(t *testing.T) {
	e := remediationtest.Start(t)
	store := librarytest.For(t, e.Config)
	ctx := t.Context()
	const ns = "second-start"
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	file := func(name string) types.NamespacedName {
		remediationtest.ImportCreatesMediaFileFor(t, ctx, e.Admin, ns, name, commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"},
			"/data/movies/Heat (1995)/"+name+".mkv", 1000, at, remediationtest.Bluray1080p)
		return types.NamespacedName{Namespace: ns, Name: name}
	}
	changed := e.File(t, ns, "changed", "/data/movies/Heat (1995)/changed.mkv")
	gone, quiet := file("gone"), file("quiet")

	probe := remediationtest.ProbeFake(func(v *remediation.View, _ int, out *catalogv1alpha1.MediaFileStatus) (remediation.Result, error) {
		out.ProbeHash, out.MediaInfo = "h1", &commonv1.MediaInfo{Container: "mkv", VideoCodec: "h264", Audio: []commonv1.AudioStream{{Language: "eng"}}}
		k8s.MarkTrue(v.File, &out.Conditions, catalogv1alpha1.MediaFileConditionProbed, "Probed", "probed")
		return remediation.Result{}, nil
	})
	// run starts a manager with the loop on it, as cmd/manager wires the
	// loop to the store, and returns the loop, its writer and its stop.
	run := func() (*remediation.Reconciler, *readwrite.Progress, func()) {
		opts := ctrl.Options{
			Scheme:                 k8s.MustNewScheme(),
			Metrics:                metricsserver.Options{BindAddress: "0"},
			HealthProbeBindAddress: "0",
			Controller:             config.Controller{SkipNameValidation: new(true)},
			Cache:                  cache.Options{DefaultTransform: cache.TransformStripManagedFields()},
		}
		opts.Client.FieldOwner = k8s.DefaultFieldOwner
		mgr, err := librarytest.NewManager(e.Config, opts)
		require.NoError(t, err)
		require.NoError(t, remediation.RegisterIndexes(ctx, mgr.GetFieldIndexer()))
		loop := &remediation.Env{
			Reader: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Bus: e.Bus,
			IO: remediation.NewIOExecutor(2), Pacer: records.NewPacer(records.DefaultRates(), time.Now),
		}
		r, err := remediation.NewReconciler(mgr.GetClient(), loop, nil, remediation.Config{Concurrency: 2}, []remediation.Bound{remediation.Bind[int](probe)})
		require.NoError(t, err)
		p := &readwrite.Progress{DB: store.DB(), FlushEvery: 20 * time.Millisecond}
		r.Progress, r.Start = remediationmanager.StoreProgress(p), remediationmanager.StoreStart(p, store)
		require.NoError(t, remediationtest.Feed(mgr, r))
		require.NoError(t, r.SetupWithManager(mgr))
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
				if err != nil && !errors.Is(err, context.Canceled) {
					t.Errorf("manager: %v", err)
				}
			case <-time.After(30 * time.Second):
				t.Errorf("manager did not stop")
			}
			require.NoError(t, p.Flush(context.Background()))
		}
		t.Cleanup(stop)
		return r, p, stop
	}
	source := "kind/MediaFile"
	settled := func(p *readwrite.Progress, above int64) int64 {
		var floor int64
		require.Eventually(t, func() bool {
			cs, err := p.Cursors(ctx)
			floor = cs[source].Floor
			return err == nil && floor > above
		}, 60*time.Second, 100*time.Millisecond, "the settled start never wrote the kind's cursor above %d", above)
		return floor
	}
	// stands is the kind's cursor once it covers each file's last write: a
	// manager stopped before it has dealt with its own pass's write leaves
	// that file to the next start, rightly, and here it must leave none.
	stands := func(p *readwrite.Progress, files ...types.NamespacedName) int64 {
		var last int64
		for _, nn := range files {
			v, err := strconv.ParseInt(e.Get(t, nn).ResourceVersion, 10, 64)
			require.NoError(t, err)
			last = max(last, v)
		}
		return settled(p, last-1)
	}
	gauge := func(set string) float64 {
		var m dto.Metric
		require.NoError(t, metrics.StartShadowKeys.WithLabelValues(set).Write(&m))
		return m.GetGauge().GetValue()
	}
	settledAt := func() float64 {
		var m dto.Metric
		require.NoError(t, metrics.RemediationStartSettledTimestamp.WithLabelValues().Write(&m))
		return m.GetGauge().GetValue()
	}
	missed := func() float64 {
		var m dto.Metric
		require.NoError(t, metrics.StartShadowMissedTotal.WithLabelValues("MediaFile", "status").Write(&m))
		return m.GetCounter().GetValue()
	}

	// The first manager: every file is passed, and the settled start leaves
	// the kind's cursor.
	first, p1, stop := run()
	for _, nn := range []types.NamespacedName{changed, gone, quiet} {
		require.Eventually(t, func() bool { return e.Get(t, nn).Status.ProbeHash == "h1" }, 30*time.Second, 20*time.Millisecond, "the first manager never passed %s", nn.Name)
	}
	floor := stands(p1, changed, gone, quiet)
	made, armed, _ := first.Reckoned()
	assert.True(t, made)
	assert.False(t, armed, "a start with no stored cursor was compared")
	stop()

	// While no manager runs.
	e.Annotate(t, changed, catalogv1alpha1.AnnotationUpgradeable, "true")
	mf := &catalogv1alpha1.MediaFile{}
	mf.Namespace, mf.Name = gone.Namespace, gone.Name
	require.NoError(t, e.Admin.Delete(ctx, mf))
	require.True(t, apierrors.IsNotFound(e.Admin.Get(ctx, gone, &catalogv1alpha1.MediaFile{})), "setup: the deleted file's row is still there")
	created := file("created")
	missedBefore := missed()

	// The second manager.
	secondBegan := float64(time.Now().Unix())
	second, p2, stopSecond := run()
	require.Eventually(t, func() bool { made, _, _ := second.Reckoned(); return made }, 30*time.Second, 20*time.Millisecond, "the second start made no reckoning")
	_, armed, wake := second.Reckoned()
	assert.True(t, armed, "the second start had the first's cursor and was not compared")
	key := func(nn types.NamespacedName) remediation.Key {
		return remediation.Key{Kind: remediation.KindMediaFile, Namespace: nn.Namespace, Name: nn.Name}
	}
	assert.ElementsMatch(t, []remediation.Key{key(changed), key(gone), key(created)}, wake,
		"the reckoning is not the file changed, the file deleted and the file created while no manager ran (%s was left alone)", quiet.Name)
	assert.InDelta(t, 3, gauge("wake"), 0)
	assert.InDelta(t, 1, gauge("unknown"), 0, "the file created while no manager ran is the one no pass was recorded for")
	require.Eventually(t, func() bool { return e.Get(t, created).Status.ProbeHash == "h1" }, 30*time.Second, 20*time.Millisecond, "the second manager never passed the new file")
	assert.Greater(t, settled(p2, floor), floor, "the second start's settled cursor is not past the first's")
	assert.Zero(t, missed()-missedBefore, "the start-up pass wrote for a file the reckoning did not name")
	// Let it settle: a settled start forgets what it found gone.
	require.Eventually(t, func() bool { return settledAt() > secondBegan }, 60*time.Second, 100*time.Millisecond, "the second start never settled")
	// Every key the reckoning held a floor for has had its pass: a hold
	// left standing would pin its kind's floor for the life of the process.
	assert.Zero(t, second.Held(), "a key still holds a floor after the start settled")
	stands(p2, changed, quiet, created)
	stopSecond()

	// A third start, with nothing changed while no manager ran: its
	// reckoning names nothing -- the file that was deleted was forgotten
	// when the second start settled -- and no library row is unknown.
	startWakes := func() float64 {
		var m dto.Metric
		// A full start's start-up pass on the library feeds, which have no
		// initial list, is its plan's every key (E2): trigger plan@start.
		require.NoError(t, metrics.RemediationWakesTotal.WithLabelValues("MediaFile", "plan"+remediation.StartSuffix).Write(&m))
		return m.GetCounter().GetValue()
	}
	wakesBefore := startWakes()
	third, _, _ := run()
	require.Eventually(t, func() bool { made, _, _ := third.Reckoned(); return made }, 30*time.Second, 20*time.Millisecond, "the third start made no reckoning")
	_, armed, wake = third.Reckoned()
	assert.True(t, armed)
	assert.Empty(t, wake, "a start with nothing changed reckons that something is to be woken")
	assert.InDelta(t, 0, gauge("unknown"), 0)
	// The guard of step 2.4, which holds whichever way the start's mode
	// says (D1): under full the start's plan wakes every file whatever
	// changed; under resume a start with nothing changed makes no wake
	// whose trigger is the start's. run() builds its Env in the
	// default mode, full; D10 runs the resumed starts.
	if (remediation.Env{}).StartMode.PassesAll() {
		require.Eventually(t, func() bool { return startWakes() > wakesBefore }, 30*time.Second, 20*time.Millisecond,
			"a start with nothing changed made no start-up wake, yet the full start's mode says the start-up pass exists")
	} else {
		time.Sleep(3 * time.Second)
		assert.Zero(t, startWakes()-wakesBefore, "a start with nothing changed woke files for the start")
	}
}
