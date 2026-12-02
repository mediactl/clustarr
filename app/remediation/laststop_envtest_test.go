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
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/app/remediation"
	remediationmanager "github.com/mediactl/clustarr/app/remediation/manager"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/records"
	"github.com/mediactl/clustarr/test/librarytest"
)

// lastWriteManager is a manager under a lease with the loop on it and the
// loop's progress writer wired as cmd/manager wires it: a runnable under
// the lease whose last write is LoopEnd's to allow.
type lastWriteManager struct {
	loop     *remediation.Reconciler
	progress *readwrite.Progress
	// stop asks the manager to stop, as a signal does; done is Start's
	// answer.
	stop func()
	done chan error
	// stopping is closed once the lease's runnables have been told to stop.
	// The manager releases the lease only after all of them have returned,
	// and one of them waits for release: until it is closed the lease is
	// this manager's, as far as the manager is concerned.
	stopping, release chan struct{}
	// written is closed when the progress writer has returned.
	written chan struct{}
	// inPass counts the passes the probe holds; pass lets them go on.
	inPass atomic.Int32
	hold   atomic.Bool
	pass   chan struct{}
}

func startLastWriteManager(t *testing.T, e *remediationtest.Env, lease string, wireLastWrite bool) *lastWriteManager {
	t.Helper()
	store := librarytest.For(t, e.Config)
	m := &lastWriteManager{
		done: make(chan error, 1), stopping: make(chan struct{}), release: make(chan struct{}),
		written: make(chan struct{}), pass: make(chan struct{}),
	}
	probe := remediationtest.ProbeFake(func(v *remediation.View, _ int, out *catalogv1alpha1.MediaFileStatus) (remediation.Result, error) {
		out.ProbeHash, out.MediaInfo = "h1", &commonv1.MediaInfo{Container: "mkv", VideoCodec: "h264", Audio: []commonv1.AudioStream{{Language: "eng"}}}
		k8s.MarkTrue(v.File, &out.Conditions, catalogv1alpha1.MediaFileConditionProbed, "Probed", "probed")
		if !m.hold.Load() {
			return remediation.Result{}, nil
		}
		m.inPass.Add(1)
		<-m.pass
		if strings.HasPrefix(v.File.Name, "failing") {
			return remediation.Result{}, errors.New("the probe failed as the manager stopped")
		}
		return remediation.Result{Due: time.Now().Add(time.Hour)}, nil
	})
	shutdown := 60 * time.Second
	opts := ctrl.Options{
		Scheme:                        k8s.MustNewScheme(),
		Metrics:                       metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress:        "0",
		Controller:                    config.Controller{SkipNameValidation: new(true)},
		Cache:                         cache.Options{DefaultTransform: cache.TransformStripManagedFields()},
		LeaderElection:                true,
		LeaderElectionID:              lease,
		LeaderElectionNamespace:       metav1.NamespaceDefault,
		LeaderElectionReleaseOnCancel: true,
		LeaseDuration:                 new(4 * time.Second),
		RenewDeadline:                 new(3 * time.Second),
		RetryPeriod:                   new(500 * time.Millisecond),
		GracefulShutdownTimeout:       &shutdown,
	}
	opts.Client.FieldOwner = k8s.DefaultFieldOwner
	mgr, err := librarytest.NewManager(e.Config, opts)
	require.NoError(t, err)
	require.NoError(t, remediation.RegisterIndexes(t.Context(), mgr.GetFieldIndexer()))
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

	process, stop := context.WithCancel(context.Background())
	if wireLastWrite {
		end := &remediationmanager.LoopEnd{
			Process: process,
			Leads:   k8s.HoldsLease(mgr.GetAPIReader(), metav1.NamespaceDefault, lease, time.Second),
		}
		end.Loop(r)
		p.LastWrite = end.LastWrite
	}
	require.NoError(t, mgr.Add(k8s.LeaderOnly(func(ctx context.Context) error {
		defer close(m.written)
		return p.Run(ctx)
	})))
	require.NoError(t, mgr.Add(k8s.LeaderOnly(func(ctx context.Context) error {
		<-ctx.Done()
		close(m.stopping)
		<-m.release
		return nil
	})))
	go func() { m.done <- mgr.Start(process) }()
	m.loop, m.progress, m.stop = r, p, stop
	t.Cleanup(func() {
		stop()
		m.hold.Store(false)
		for _, c := range []chan struct{}{m.pass, m.release} {
			select {
			case <-c:
			default:
				close(c)
			}
		}
	})
	return m
}

func leaseHolder(t *testing.T, e *remediationtest.Env, name string) string {
	t.Helper()
	l := &coordinationv1.Lease{}
	require.NoError(t, e.Admin.Get(context.Background(), types.NamespacedName{Namespace: metav1.NamespaceDefault, Name: name}, l))
	if l.Spec.HolderIdentity == nil {
		return ""
	}
	return *l.Spec.HolderIdentity
}

// TestWhatThePassesRecordAsTheManagerStopsIsWrittenUnderTheLease stops a
// manager while two passes run and an event is being dealt with (the
// resumable-reconcile design §9, "the last write"). One pass ends with a
// due time, one with an error. Both end after the manager's runnables were
// told to stop, which is when the progress writer used to make its last
// write: the due time and the owed retry went with the process, and the
// next start missed them (talos, set 10's start, 2026-11-28).
//
// The writer now waits for the loop's passes. The test holds the manager's
// stop open with a runnable of its own, so the lease cannot be released,
// and reads the store there: the pass's due time and the failed pass's
// owed row are written while the lease is still this manager's, and the
// kind's stored cursor has not passed the event no pass answered.
func TestWhatThePassesRecordAsTheManagerStopsIsWrittenUnderTheLease(t *testing.T) {
	e := remediationtest.Start(t)
	ctx := context.Background()
	const ns, lease = "last-write", "last-write.clustarr.io"
	due := e.File(t, ns, "due", "/data/movies/Heat (1995)/due.mkv")
	failing := e.File(t, ns, "failing", "/data/movies/Heat (1995)/failing.mkv")
	late := e.File(t, ns, "late", "/data/movies/Heat (1995)/late.mkv")
	key := func(nn types.NamespacedName) readwrite.Key {
		return readwrite.Key{Kind: "MediaFile", Namespace: nn.Namespace, Name: nn.Name}
	}

	m := startLastWriteManager(t, e, lease, true)
	p := m.progress
	for _, nn := range []types.NamespacedName{due, failing, late} {
		require.Eventually(t, func() bool { return e.Get(t, nn).Status.ProbeHash == "h1" }, 60*time.Second, 20*time.Millisecond, "the manager never passed %s", nn.Name)
	}
	require.Eventually(t, func() bool {
		cs, err := p.Cursors(ctx)
		return err == nil && cs["kind/MediaFile"].Floor > 0
	}, 60*time.Second, 100*time.Millisecond, "the start never settled")
	has, err := p.HasDue(ctx, key(due))
	require.NoError(t, err)
	require.False(t, has, "setup: the file has a due time before the pass that asks for one")
	owed, err := p.Owed(ctx)
	require.NoError(t, err)
	require.Empty(t, owed, "setup: a key is owed a pass before any failed")
	host, err := os.Hostname()
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(leaseHolder(t, e, lease), host+"_"), "setup: the manager does not hold its lease")

	// Two passes begin and are held.
	m.hold.Store(true)
	e.Annotate(t, due, history.AnnotationReplay, "1")
	e.Annotate(t, failing, history.AnnotationReplay, "1")
	require.Eventually(t, func() bool { return m.inPass.Load() == 2 }, 30*time.Second, 10*time.Millisecond, "the two passes never began")

	// The manager is asked to stop. Its runnables are told so; the passes
	// are still running, and an event arrives that no pass will answer.
	m.stop()
	select {
	case <-m.stopping:
	case <-time.After(30 * time.Second):
		t.Fatal("the manager's runnables were never told to stop")
	}
	e.Annotate(t, late, history.AnnotationReplay, "1")
	// The kind's watch is its change feed, which stops with the loop's
	// controller (an informer kept delivering until the cache stopped,
	// last): the event may never reach the loop. Delivered or not, the
	// stored cursor must not pass it (below), so the next start replays it.
	time.Sleep(time.Second)
	lateVersion, err := strconv.ParseInt(e.Get(t, late).ResourceVersion, 10, 64)
	require.NoError(t, err)
	select {
	case <-m.written:
		t.Fatal("the progress writer made its last write while two passes still ran")
	case <-time.After(300 * time.Millisecond):
	}

	// The passes end. Their records are written, and the lease is still
	// held: the manager's stop is held open by the test's runnable.
	close(m.pass)
	select {
	case <-m.written:
	case <-time.After(30 * time.Second):
		t.Fatal("the progress writer never made its last write")
	}
	select {
	case <-m.done:
		t.Fatal("the manager stopped while the test held its stop open: the lease may have been released")
	default:
	}
	assert.True(t, strings.HasPrefix(leaseHolder(t, e, lease), host+"_"), "the lease was not this manager's when its last write was made")
	has, err = p.HasDue(ctx, key(due))
	require.NoError(t, err)
	assert.True(t, has, "the due time of the pass that ended as the manager stopped is not in the store")
	owed, err = p.Owed(ctx)
	require.NoError(t, err)
	var owedKeys []readwrite.Key
	for _, o := range owed {
		owedKeys = append(owedKeys, o.Key)
	}
	assert.Contains(t, owedKeys, key(failing), "the pass that failed as the manager stopped left no owed row")
	cs, err := p.Cursors(ctx)
	require.NoError(t, err)
	assert.Less(t, cs["kind/MediaFile"].Floor, lateVersion, "the stored cursor passed an event whose pass never ran: the next start would not replay it")

	// The stop goes on, and the lease is released.
	close(m.release)
	select {
	case err := <-m.done:
		require.NoError(t, err)
	case <-time.After(60 * time.Second):
		t.Fatal("the manager did not stop")
	}
	assert.Empty(t, leaseHolder(t, e, lease), "a manager asked to stop did not release its lease")
}

// TestAManagerThatLostItsLeaseWritesNothingMore takes the lease from a
// manager while a pass runs. controller-runtime ends the manager's
// runnables, as it does at a stop that was asked for: the progress writer
// tells the two apart and makes no last write, since the lease's new
// holder may be writing the same rows.
func TestAManagerThatLostItsLeaseWritesNothingMore(t *testing.T) {
	e := remediationtest.Start(t)
	ctx := context.Background()
	const ns, lease = "lost-lease", "lost-lease.clustarr.io"
	due := e.File(t, ns, "due", "/data/movies/Heat (1995)/due.mkv")
	key := readwrite.Key{Kind: "MediaFile", Namespace: due.Namespace, Name: due.Name}

	m := startLastWriteManager(t, e, lease, true)
	p := m.progress
	require.Eventually(t, func() bool { return e.Get(t, due).Status.ProbeHash == "h1" }, 60*time.Second, 20*time.Millisecond, "the manager never passed the file")
	require.Eventually(t, func() bool {
		cs, err := p.Cursors(ctx)
		return err == nil && cs["kind/MediaFile"].Floor > 0
	}, 60*time.Second, 100*time.Millisecond, "the start never settled")
	m.hold.Store(true)
	e.Annotate(t, due, history.AnnotationReplay, "1")
	require.Eventually(t, func() bool { return m.inPass.Load() == 1 }, 30*time.Second, 10*time.Millisecond, "the pass never began")

	// Another holder takes the lease.
	require.Eventually(t, func() bool {
		l := &coordinationv1.Lease{}
		if err := e.Admin.Get(ctx, types.NamespacedName{Namespace: metav1.NamespaceDefault, Name: lease}, l); err != nil {
			return false
		}
		l.Spec.HolderIdentity = new("another-manager_1")
		l.Spec.RenewTime = &metav1.MicroTime{Time: time.Now()}
		l.Spec.LeaseDurationSeconds = new(int32(3600))
		return e.Admin.Update(ctx, l) == nil
	}, 30*time.Second, 50*time.Millisecond, "the lease could not be taken")
	select {
	case err := <-m.done:
		require.Error(t, err, "a manager that lost its lease stopped as if asked to")
	case <-time.After(60 * time.Second):
		t.Fatal("the manager kept running without its lease")
	}

	// The pass ends; the writer returns without its last write.
	close(m.pass)
	select {
	case <-m.written:
	case <-time.After(30 * time.Second):
		t.Fatal("the progress writer never returned")
	}
	has, err := p.HasDue(ctx, key)
	require.NoError(t, err)
	assert.False(t, has, "a manager that had lost its lease wrote the due time of its last pass")
	assert.Equal(t, "another-manager_1", leaseHolder(t, e, lease))
}
