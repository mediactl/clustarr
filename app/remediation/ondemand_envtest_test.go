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
	"sync/atomic"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// TestAnOnDemandAuditCountsAWriteAsAMiss (the ADR-0025 batch, C9): a
// settled file's input changes with no event to wake it (the probe's
// answer moves out of band); `manager library audit`'s request is read at
// the pacer's next minute, the on-demand lane passes the key under the
// trigger audit, its pass writes the new answer, and the write counts once
// as drift and once as the on-demand audit's miss; the remaining gauge
// falls to 0. Written for the batch's final envtest suite (the owner,
// 2026-12-01); it waits up to the pacer's minute.
func TestAnOnDemandAuditCountsAWriteAsAMiss(t *testing.T) {
	e := remediationtest.Start(t)
	store := librarytest.For(t, e.Config)
	ctx := t.Context()
	const ns = "ondemand-miss"
	nn := types.NamespacedName{Namespace: ns, Name: "drifting"}
	e.File(t, ns, nn.Name, "/data/movies/Heat (1995)/drifting.mkv")
	var answer atomic.Value
	answer.Store("h1")
	probe := remediationtest.ProbeFake(func(v *remediation.View, _ int, out *catalogv1alpha1.MediaFileStatus) (remediation.Result, error) {
		out.ProbeHash, out.MediaInfo = answer.Load().(string), &commonv1.MediaInfo{Container: "mkv", VideoCodec: "h264", Audio: []commonv1.AudioStream{{Language: "eng"}}}
		k8s.MarkTrue(v.File, &out.Conditions, catalogv1alpha1.MediaFileConditionProbed, "Probed", "probed")
		return remediation.Result{}, nil
	})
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
	r.AuditPeriod = 24 * time.Hour // the audit lane does not come for the one key in this test's time
	require.NoError(t, remediationtest.Feed(mgr, r))
	require.NoError(t, r.SetupWithManager(mgr))
	require.NoError(t, mgr.Add(manager.RunnableFunc(p.Run)))
	mctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(mctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("manager: %v", err)
		}
	})

	require.Eventually(t, func() bool { return e.Get(t, nn).Status.ProbeHash == "h1" }, 30*time.Second, 20*time.Millisecond, "the file was never passed")
	counter := func(c interface{ Write(*dto.Metric) error }) float64 {
		var m dto.Metric
		require.NoError(t, c.Write(&m))
		return m.GetCounter().GetValue()
	}
	misses0 := counter(metrics.AuditOnDemandMissesTotal.WithLabelValues("MediaFile", "status"))
	drift0 := (counter(metrics.AuditDriftTotal.WithLabelValues("MediaFile", "status", "ondemand_wrote", "true")) + counter(metrics.AuditDriftTotal.WithLabelValues("MediaFile", "status", "ondemand_wrote", "false")) + counter(metrics.AuditDriftTotal.WithLabelValues("MediaFile", "status", "ondemand_wrote", "")))

	answer.Store("h2") // the input moves; nothing wakes the key
	time.Sleep(2 * time.Second)
	require.Equal(t, "h1", e.Get(t, nn).Status.ProbeHash, "setup: no event wakes the key")

	require.NoError(t, p.RequestAudit(ctx))
	require.Eventually(t, func() bool { return e.Get(t, nn).Status.ProbeHash == "h2" }, 90*time.Second, 100*time.Millisecond,
		"the on-demand audit never passed the key (read at the pacer's next minute)")
	assert.Eventually(t, func() bool {
		return counter(metrics.AuditOnDemandMissesTotal.WithLabelValues("MediaFile", "status")) == misses0+1
	}, 5*time.Second, 20*time.Millisecond, "the write is the on-demand audit's miss, once")
	assert.Equal(t, drift0+1, (counter(metrics.AuditDriftTotal.WithLabelValues("MediaFile", "status", "ondemand_wrote", "true")) + counter(metrics.AuditDriftTotal.WithLabelValues("MediaFile", "status", "ondemand_wrote", "false")) + counter(metrics.AuditDriftTotal.WithLabelValues("MediaFile", "status", "ondemand_wrote", ""))), "and drift under its own reason, once")
	assert.Eventually(t, func() bool {
		var m dto.Metric
		require.NoError(t, metrics.AuditOnDemandRemaining.WithLabelValues().Write(&m))
		return m.GetGauge().GetValue() == 0
	}, 10*time.Second, 50*time.Millisecond, "every key released")
	assert.Eventually(t, func() bool {
		_, pending, err := p.AuditRequested(ctx)
		return err == nil && !pending
	}, 10*time.Second, 50*time.Millisecond, "the request is recorded as run")
}
