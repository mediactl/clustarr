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
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/records"
)

// passesBy sums clustarr_remediation_passes_total over outcomes for one
// kind and trigger.
func passesBy(kind remediation.KeyKind, trigger string) float64 {
	n := 0.0
	for _, outcome := range []string{"applied", "unchanged", "conflict", "stale", "paced", "error"} {
		var m dto.Metric
		if err := metrics.RemediationPassesTotal.WithLabelValues(string(kind), outcome, trigger).Write(&m); err != nil {
			panic(err)
		}
		n += m.GetCounter().GetValue()
	}
	return n
}

// TestAPassIsCountedUnderWhatWokeIt runs the loop's one controller as the
// manager registers it: a new file's pass is counted under S1, its
// Episodes' under the item arm of S1, and no pass of either under the
// timer, which is what a pass with no source behind it reads (ADR-0025,
// part 11: nothing said why a pass ran).
func TestAPassIsCountedUnderWhatWokeIt(t *testing.T) {
	episodes := newCountingItem()
	probe := remediationtest.ProbeFake(func(v *remediation.View, _ int, out *catalogv1alpha1.MediaFileStatus) (remediation.Result, error) {
		out.ProbeHash, out.MediaInfo = "h1", &commonv1.MediaInfo{Container: "mkv", VideoCodec: "h264", Audio: []commonv1.AudioStream{{Language: "eng"}}}
		k8s.MarkTrue(v.File, &out.Conditions, catalogv1alpha1.MediaFileConditionProbed, "Probed", "probed")
		return remediation.Result{}, nil
	})
	e := remediationtest.StartManager(t, func(mgr ctrl.Manager, bus events.Bus) error {
		if err := remediation.RegisterIndexes(context.Background(), mgr.GetFieldIndexer()); err != nil {
			return err
		}
		loop := &remediation.Env{
			Reader: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Bus: bus,
			IO: remediation.NewIOExecutor(2), Pacer: records.NewPacer(records.DefaultRates(), time.Now),
		}
		r, err := remediation.NewReconciler(mgr.GetClient(), loop, nil, remediation.Config{Concurrency: 2}, []remediation.Bound{remediation.Bind[int](probe)})
		if err != nil {
			return err
		}
		r.Items = remediation.ItemReconciler{Items: map[remediation.KeyKind]rollup.Item{remediation.KindEpisode: episodes}}
		return r.SetupWithManager(mgr)
	})
	ctx := t.Context()
	file, item := passesBy(remediation.KindMediaFile, "S1"), passesBy(remediation.KindEpisode, "S1/items")
	fileTimer, itemTimer := passesBy(remediation.KindMediaFile, remediation.TriggerTimer), passesBy(remediation.KindEpisode, remediation.TriggerTimer)

	remediationtest.MustNamespace(t, ctx, e.Admin, "why")
	pack := mediaFile("pack", "show-s01e01e02", commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "show-s01e01", Keys: []string{"show-s01e01", "show-s01e02"}})
	pack.Namespace = "why"
	require.NoError(t, e.Admin.Create(ctx, pack))
	nn := types.NamespacedName{Namespace: "why", Name: pack.Name}
	require.Eventually(t, func() bool { return e.Get(t, nn).Status.ProbeHash == "h1" }, 10*time.Second, 20*time.Millisecond, "the loop's probe never landed")
	require.Eventually(t, func() bool {
		return episodes.count("why", "show-s01e01") >= 2 && episodes.count("why", "show-s01e02") >= 2
	}, 10*time.Second, 20*time.Millisecond, "the file's episodes were not woken by it and by its probe")

	assert.GreaterOrEqual(t, passesBy(remediation.KindMediaFile, "S1")-file, 1.0, "the new file's pass is not counted under S1")
	assert.GreaterOrEqual(t, passesBy(remediation.KindEpisode, "S1/items")-item, 4.0, "the episodes' passes are not counted under the item arm of S1")
	assert.Zero(t, passesBy(remediation.KindMediaFile, remediation.TriggerTimer)-fileTimer, "a file pass a source asked for reads as the timer's")
	assert.Zero(t, passesBy(remediation.KindEpisode, remediation.TriggerTimer)-itemTimer, "an item pass a source asked for reads as the timer's")
}
