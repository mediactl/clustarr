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
	"strconv"
	"sync"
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
	"github.com/mediactl/clustarr/pkg/library"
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
		if err := remediationtest.Feed(mgr, r); err != nil {
			return err
		}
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

// TestTheLoopKnowsTheLibraryKinds: the loop treats a watched kind's events
// as an ordered source when the kind is a row of the library store, whose
// version is its kind's sequence. The kinds it believes are rows are the
// store's schemas, no more and no fewer.
func TestTheLoopKnowsTheLibraryKinds(t *testing.T) {
	schemas, err := library.Embedded()
	require.NoError(t, err)
	var want []string
	for gk := range schemas {
		want = append(want, gk.Kind)
	}
	assert.ElementsMatch(t, want, remediation.LibraryKinds())
}

// seenProgress is a ProgressWriter that remembers what it was told.
type seenProgress struct {
	mu      sync.Mutex
	passed  map[remediation.Key]string // uid
	named   map[string][]remediation.Key
	floors  map[string]int64
	owed    []string
	handled map[string]string
}

func newSeenProgress() *seenProgress {
	return &seenProgress{passed: map[remediation.Key]string{}, named: map[string][]remediation.Key{}, floors: map[string]int64{}, handled: map[string]string{}}
}

func (p *seenProgress) Begin(remediation.Key) uint64 { return 0 }
func (p *seenProgress) Passed(k remediation.Key, _ uint64, pass remediation.Pass) {
	p.mu.Lock()
	p.passed[k] = pass.UID
	p.mu.Unlock()
}

func (p *seenProgress) Owe(trigger string, keys ...remediation.Key) {
	p.mu.Lock()
	for _, k := range keys {
		p.owed = append(p.owed, trigger+" "+k.Name)
	}
	p.mu.Unlock()
}

func (p *seenProgress) Handled(kind, _, name, rv string) {
	p.mu.Lock()
	p.handled[kind+"/"+name] = rv
	p.mu.Unlock()
}

func (p *seenProgress) Named(kind, _, name string, keys []remediation.Key) {
	p.mu.Lock()
	p.named[kind+"/"+name] = keys
	p.mu.Unlock()
}

func (p *seenProgress) Floor(source, _ string, floor int64) {
	p.mu.Lock()
	p.floors[source] = max(p.floors[source], floor)
	p.mu.Unlock()
}
func (p *seenProgress) Forget(string, string, string) {}

func (p *seenProgress) read(fn func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fn()
}

// TestTheLoopRecordsWhatAStartNeeds runs the loop as the manager registers
// it, with a writer: a new file's pass is recorded with the file's uid, the
// keys its events wake are named, and once the loop is at rest the
// MediaFile floor has reached the file's own version -- every event of the
// kind has had its wakes passed.
func TestTheLoopRecordsWhatAStartNeeds(t *testing.T) {
	episodes := newCountingItem()
	progress := newSeenProgress()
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
		r.Progress = progress
		if err := remediationtest.Feed(mgr, r); err != nil {
			return err
		}
		return r.SetupWithManager(mgr)
	})
	ctx := t.Context()
	remediationtest.MustNamespace(t, ctx, e.Admin, "rec")
	pack := mediaFile("rec", "show-s01e01e02", commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "show-s01e01", Keys: []string{"show-s01e01", "show-s01e02"}})
	require.NoError(t, e.Admin.Create(ctx, pack))
	nn := types.NamespacedName{Namespace: "rec", Name: pack.Name}
	require.Eventually(t, func() bool { return e.Get(t, nn).Status.ProbeHash == "h1" }, 10*time.Second, 20*time.Millisecond, "the loop's probe never landed")

	fileKey := remediation.Key{Kind: remediation.KindMediaFile, Namespace: "rec", Name: pack.Name}
	require.Eventually(t, func() bool {
		file := e.Get(t, nn)
		version, err := strconv.ParseInt(file.ResourceVersion, 10, 64)
		require.NoError(t, err)
		ok := false
		progress.read(func() {
			ok = progress.passed[fileKey] == string(file.UID) &&
				len(progress.named["MediaFile/"+pack.Name]) == 2 &&
				progress.floors["kind/MediaFile"] >= version
		})
		return ok
	}, 15*time.Second, 50*time.Millisecond, "the file's pass, the keys its events wake and the kind's floor were not all recorded")
	progress.read(func() {
		assert.ElementsMatch(t, []remediation.Key{
			{Kind: remediation.KindEpisode, Namespace: "rec", Name: "show-s01e01"}, {Kind: remediation.KindEpisode, Namespace: "rec", Name: "show-s01e02"},
		}, progress.named["MediaFile/"+pack.Name])
		assert.Contains(t, progress.passed, remediation.Key{Kind: remediation.KindEpisode, Namespace: "rec", Name: "show-s01e01"})
	})
}
