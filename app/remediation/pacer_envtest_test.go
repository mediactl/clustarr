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
	"database/sql"
	"errors"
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

// TestAPacerPassIsAnOrdinaryPass (the ADR-0025 batch, C3/C4; the architect's
// whole chain): in a loop wired as cmd/manager wires it, the pacer's audit
// lane releases a settled key; its pass runs under the trigger pacer,
// stamps the key's audited_at and its kind's planners version, sends no
// write for a key whose inputs did not change (the memo), and counts no
// drift. Written for the batch's final envtest suite (the owner, 2026-12-01).
func TestAPacerPassIsAnOrdinaryPass(t *testing.T) {
	e := remediationtest.Start(t)
	store := librarytest.For(t, e.Config)
	ctx := t.Context()
	const ns = "pacer-pass"
	nn := types.NamespacedName{Namespace: ns, Name: "steady"}
	e.File(t, ns, nn.Name, "/data/movies/Heat (1995)/steady.mkv")
	probe := remediationtest.ProbeFake(func(v *remediation.View, _ int, out *catalogv1alpha1.MediaFileStatus) (remediation.Result, error) {
		out.ProbeHash, out.MediaInfo = "h1", &commonv1.MediaInfo{Container: "mkv", VideoCodec: "h264", Audio: []commonv1.AudioStream{{Language: "eng"}}}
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
	r.AuditPeriod = 2 * time.Second // the audit lane visits the one key within seconds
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
	settled := e.Get(t, nn).ResourceVersion
	counter := func(c interface{ Write(*dto.Metric) error }) float64 {
		var m dto.Metric
		require.NoError(t, c.Write(&m))
		return m.GetCounter().GetValue()
	}
	drift0 := (counter(metrics.AuditDriftTotal.WithLabelValues("MediaFile", "status", "audit_wrote", "true")) + counter(metrics.AuditDriftTotal.WithLabelValues("MediaFile", "status", "audit_wrote", "false")) + counter(metrics.AuditDriftTotal.WithLabelValues("MediaFile", "status", "audit_wrote", "")))
	audits0 := counter(metrics.PacerPassesTotal.WithLabelValues("audit"))

	var audited sql.NullTime
	var version string
	require.Eventually(t, func() bool {
		err := store.DB().QueryRowContext(ctx, `SELECT audited_at, planners_version FROM library.progress WHERE kind = 'MediaFile' AND namespace = $1 AND name = $2`,
			nn.Namespace, nn.Name).Scan(&audited, &version)
		return err == nil && audited.Valid
	}, 90*time.Second, 50*time.Millisecond, "the pacer never audited the key") // past pacerStatsEvery: a start slower than the first tick is counted at the second
	assert.Greater(t, counter(metrics.PacerPassesTotal.WithLabelValues("audit")), audits0, "the audit lane released it")
	assert.Equal(t, remediation.PlannersVersionOf(remediation.KindMediaFile), version, "the pass stamped its kind's planners version")
	assert.Equal(t, settled, e.Get(t, nn).ResourceVersion, "a key whose inputs did not change sends no write")
	assert.Equal(t, drift0, (counter(metrics.AuditDriftTotal.WithLabelValues("MediaFile", "status", "audit_wrote", "true")) + counter(metrics.AuditDriftTotal.WithLabelValues("MediaFile", "status", "audit_wrote", "false")) + counter(metrics.AuditDriftTotal.WithLabelValues("MediaFile", "status", "audit_wrote", ""))), "no drift")
}
