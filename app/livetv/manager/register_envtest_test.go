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

package manager_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/app/livetv/executor"
	"github.com/mediactl/clustarr/app/livetv/manager"
	"github.com/mediactl/clustarr/app/livetv/tuner"
	"github.com/mediactl/clustarr/app/livetv/tunerconfig"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/records"
	"github.com/mediactl/clustarr/test/librarytest"
)

var cfg *rest.Config

func TestMain(m *testing.M) {
	var stop func()
	if os.Getenv("KUBEBUILDER_ASSETS") != "" {
		env := &envtest.Environment{CRDDirectoryPaths: []string{"../../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
		var err error
		if cfg, err = env.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "start envtest:", err)
			os.Exit(1)
		}
		stop = func() { _ = env.Stop() }
	}
	code := m.Run()
	if stop != nil {
		stop()
	}
	os.Exit(code)
}

// TestAProviderIsServedThroughItsPlanAndItsStatusRecord (ADR-0025 part 8)
// runs the manager's Live TV step as Register wires it, beside an executor
// wired as cmd/livetv wires one, with only the bus between them: the
// provider controller writes the provider's plan, the executor reads the
// account's Secret and gives its tuner the plan, the tuner fetches and
// renders, its status record is published, and the controllers write the
// provider's and the channel's status from that record -- the planned block
// reaching status.blocks with the hashes of the render of that plan. Falsify
// by any link of that chain: no plan written, no Secret read, no record
// published, no record read.
func TestAProviderIsServedThroughItsPlanAndItsStatusRecord(t *testing.T) {
	if cfg == nil {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	var fetched atomic.Int32
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/lists/viewer/hunter2.m3u" {
			http.Error(w, "who are you", http.StatusForbidden)
			return
		}
		fetched.Add(1)
		_, _ = fmt.Fprintf(w, "#EXTM3U\n#EXTINF:-1 tvg-id=\"news.uk\" group-title=\"News\",News One\nhttp://%s/live/viewer/hunter2/1.ts\n", r.Host)
	}))
	t.Cleanup(panel.Close)

	ctx, cancel := context.WithCancel(context.Background())
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(ctx, events.Default().ForSingleNode()))
	scheme := k8s.MustNewScheme()
	direct, err := librarytest.NewClient(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	ns := fmt.Sprintf("livetv-wiring-%d", time.Now().UnixNano())
	require.NoError(t, direct.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
	mgr, err := librarytest.NewManager(cfg, ctrl.Options{
		Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0", Controller: config.Controller{SkipNameValidation: ptr.To(true)},
	})
	require.NoError(t, err)
	// A port nobody holds: Register refuses a bind address that names none.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	bind := l.Addr().String()
	require.NoError(t, l.Close())
	require.NoError(t, manager.Register(mgr, bus, manager.Options{
		Options: k8s.Options{Namespace: ns}, BindAddress: bind, Service: "clustarr-livetv",
	}))
	// The Live TV executor, as cmd/livetv wires it, on the same bus: the
	// manager holds no tuner.
	run := &executor.Runner{
		Plans: bus.KV(events.BucketLiveTVPlans),
		Secrets: func(ctx context.Context, namespace, name string) (map[string][]byte, error) {
			var s corev1.Secret
			err := direct.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &s)
			switch {
			case apierrors.IsNotFound(err):
				return nil, tunerconfig.ErrSecretNotFound
			case err != nil:
				return nil, err
			}
			return s.Data, nil
		},
		Status: &livetvstatus.Publisher{W: records.NewWriter(bus.KV(events.BucketLiveTVStatus), livetvstatus.Spec(), "livetv-0", "v-test")},
	}
	tn := tuner.New(tuner.Options{
		BindAddress: bind, Store: bus.ObjectStore(events.BucketLiveTV), Now: time.Now, Debounce: 10 * time.Millisecond,
		Notify: run.Changed, NotifyTuners: run.Changed, OnAuthFailure: run.AuthFailed,
	})
	run.Tuner = tn
	executorDone := make(chan error, 2)
	go func() { executorDone <- tn.Start(ctx) }()
	go func() { executorDone <- run.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-executorDone)
		require.NoError(t, <-executorDone)
	})
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
		_ = bus.Close()
	})

	require.NoError(t, direct.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "account"},
		Data:       map[string][]byte{"username": []byte("viewer"), "password": []byte("hunter2")},
	}))
	p := &clustarrv1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "news"}, Spec: clustarrv1.IPTVProviderSpec{
		Type: clustarrv1.ProviderTypeM3U, PlaylistURL: panel.URL + "/lists/{username}/{password}.m3u",
		CredentialsRef: corev1.LocalObjectReference{Name: "account"},
		Filters:        []clustarrv1.ChannelFilter{{Name: "news", Type: clustarrv1.FilterGroupTitle, Match: "News"}},
	}}
	require.NoError(t, direct.Create(ctx, p))
	require.NoError(t, direct.Create(ctx, &clustarrv1.IPTVChannel{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "news-one"},
		Spec:       clustarrv1.IPTVChannelSpec{ProviderRef: "news", Key: "t:news.uk", Number: "1001", Active: true},
	}))
	key := types.NamespacedName{Namespace: ns, Name: "news"}

	// The plan is on record, with no credential in it.
	plans := records.NewReader(bus.KV(events.BucketLiveTVPlans), tunerconfig.PlanSpec())
	var plan *tunerconfig.Plan
	require.Eventually(t, func() bool {
		got, _, ok, err := plans.Get(ctx, tunerconfig.PlanKey(key))
		plan = got
		return err == nil && ok && !got.Removed
	}, 30*time.Second, 50*time.Millisecond, "the provider controller wrote no plan")
	c, err := plan.Decode()
	require.NoError(t, err)
	assert.Empty(t, c.Username+c.Password, "a credential is in the plan")
	require.NotNil(t, plan.Secrets.Account)
	assert.Equal(t, "account", plan.Secrets.Account.Name)

	// The provider's status carries the block once the render of the plan
	// on record serves it, with that render's hashes.
	var got clustarrv1.IPTVProvider
	require.Eventually(t, func() bool {
		if err := direct.Get(ctx, key, &got); err != nil || len(got.Status.Blocks) != 1 {
			return false
		}
		return got.Status.Blocks[0].LineupHash != "" && got.Status.Blocks[0].Channels == 1
	}, 60*time.Second, 100*time.Millisecond, "the provider's status never carried the served block")
	assert.Positive(t, fetched.Load(), "the tuner fetched nothing with the Secret's credentials")

	status := records.NewReader(bus.KV(events.BucketLiveTVStatus), livetvstatus.Spec())
	rec, ok, err := livetvstatus.Read(ctx, status, string(got.UID))
	require.NoError(t, err)
	require.True(t, ok, "the executor published no status record")
	assert.Empty(t, rec.PlanError)
	assert.True(t, rec.Snapshot.PlaylistFetched)
	require.Len(t, rec.Snapshot.Blocks, 1)
	assert.Equal(t, got.Status.Blocks[0].LineupHash, rec.Snapshot.Blocks[0].LineupHash, "the status is not the record's")
	latest, _, _, err := plans.Get(ctx, tunerconfig.PlanKey(key))
	require.NoError(t, err)
	assert.Eventually(t, func() bool {
		rec, _, _ := livetvstatus.Read(ctx, status, string(got.UID))
		return rec.Snapshot.Plan == latest.Digest
	}, 30*time.Second, 100*time.Millisecond, "the record never named the plan on record")

	// The channel's status is read from the same record.
	require.Eventually(t, func() bool {
		var ch clustarrv1.IPTVChannel
		if err := direct.Get(ctx, types.NamespacedName{Namespace: ns, Name: "news-one"}, &ch); err != nil {
			return false
		}
		for _, cond := range ch.Status.Conditions {
			if cond.Type == clustarrv1.ConditionReady {
				return cond.Status == metav1.ConditionTrue
			}
		}
		return false
	}, 30*time.Second, 100*time.Millisecond, "the channel never read as in the lineup")

	// The executor's endpoint behind the livetv Service: with none, and
	// inside the grace, the provider says nothing of the executor; a ready
	// one wakes the provider and reads ExecutorReporting=True.
	require.NoError(t, direct.Get(ctx, key, &got))
	assert.Nil(t, meta.FindStatusCondition(got.Status.Conditions, clustarrv1.ConditionExecutorReporting), "an executor inside its grace was reported on")
	require.NoError(t, direct.Create(ctx, &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "clustarr-livetv-test", Labels: map[string]string{
			discoveryv1.LabelServiceName: "clustarr-livetv", discoveryv1.LabelManagedBy: "endpointslice-controller.k8s.io",
		}},
		AddressType: discoveryv1.AddressTypeIPv4,
		Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{"10.0.0.7"}, Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(true)}}},
	}))
	require.Eventually(t, func() bool {
		if err := direct.Get(ctx, key, &got); err != nil {
			return false
		}
		c := meta.FindStatusCondition(got.Status.Conditions, clustarrv1.ConditionExecutorReporting)
		return c != nil && c.Status == metav1.ConditionTrue
	}, 30*time.Second, 100*time.Millisecond, "a ready executor endpoint was never reported")

	// Disabled, its plan is withdrawn: the executor stops serving it.
	require.NoError(t, direct.Get(ctx, key, &got))
	got.Spec.Enabled = ptr.To(false)
	require.NoError(t, direct.Update(ctx, &got))
	require.Eventually(t, func() bool {
		plan, _, ok, err := plans.Get(ctx, tunerconfig.PlanKey(key))
		return err == nil && ok && plan.Removed
	}, 30*time.Second, 50*time.Millisecond, "a disabled provider's plan was not withdrawn")
}
