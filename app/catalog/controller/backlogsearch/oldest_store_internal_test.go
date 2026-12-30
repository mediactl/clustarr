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

package backlogsearch

import (
	"context"
	"fmt"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/backlog"
	"github.com/mediactl/clustarr/app/catalog/itemread"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/bytecache"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/test/librarytest"
)

func counterValue(t *testing.T, c interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, c.Write(&m))
	return m.GetCounter().GetValue()
}

// TestABacklogCycleDecodesOnlyItsPicks (the ADR-0025 batch, A1-20): over
// the library store, a cycle reads a library kind's backlog oldest first
// from the backlogOldest index, so a cycle of 5 over 500 wanted episodes
// decodes 5 (every Get the store or the byte cache answered, every row a
// list read), grants the 5 oldest, and counts the queue from the index
// rows: 500 candidates, 500 due.
func TestABacklogCycleDecodesOnlyItsPicks(t *testing.T) {
	const wanted = 500
	ctx := t.Context()
	st := librarytest.Start(t).Store(t, nil)
	scheme := k8s.MustNewScheme()
	inner := fake.NewClientBuilder().WithScheme(scheme).
		WithIndex(&catalogv1alpha1.Movie{}, itemread.BacklogIndex, itemread.BacklogValues).Build()
	writer := readwrite.NewClient(inner, st, false, string(k8s.DefaultFieldOwner))
	// The Series is a row beside its Episodes (ADR-0030).
	require.NoError(t, writer.Create(ctx, series("show", true)))
	for i := range wanted {
		name := fmt.Sprintf("show-%03d", i)
		require.NoError(t, writer.Create(ctx, &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
			Spec: catalogv1alpha1.EpisodeSpec{
				SeriesRef: "show", SeasonNumber: int32(1 + i/20), EpisodeNumber: int32(1 + i%20),
				Monitored: ptr.To(true),
			},
		}))
		// The oldest last live search is the highest-numbered episode's.
		_, err := k8s.PatchStatus(ctx, writer, k8s.ManagerCatalog, catalogac.Episode(name, ns).WithStatus(catalogac.EpisodeStatus().
			WithPhase(catalogv1alpha1.EpisodePhaseWanted).
			WithLastLiveSearchAt(*at(30*24*time.Hour + time.Duration(i)*time.Minute)).
			WithSearchAttempts(searched(24*time.Hour))))
		require.NoError(t, err)
	}

	reg := &libindex.Registry{}
	episodeGVK := catalogv1alpha1.GroupVersion.WithKind("Episode")
	reg.Register(episodeGVK, itemread.BacklogOldestIndex, 1, itemread.BacklogOldestValues)
	ix := &libindex.Indexer{Store: st, Scheme: scheme, Registry: reg, Poll: 50 * time.Millisecond}
	ixCtx, stop := context.WithCancel(ctx)
	stopped := make(chan error, 1)
	go func() { stopped <- ix.Start(ixCtx) }()
	t.Cleanup(func() { stop(); <-stopped })
	c := readwrite.NewClient(inner, st, true, string(k8s.DefaultFieldOwner))
	c.WithQuery(&library.Query{
		Bytes: bytecache.New(64 << 20),
		Index: func(gvk schema.GroupVersionKind, name string) (func(client.Object) []string, bool) {
			fn, ok := reg.Registered(gvk)[name]
			return fn, ok
		},
		Ready: func(gvk schema.GroupVersionKind) <-chan struct{} { return ix.Ready(gvk) },
	})
	select {
	case <-ix.Ready(episodeGVK):
	case <-time.After(30 * time.Second):
		t.Fatal("the index was never built")
	}

	r := &Reconciler{Client: c, Book: backlog.NewBook(), Clock: func() time.Time { return now }, Library: st}
	bs := &catalogv1alpha1.BacklogSearch{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "default", Generation: 1}}
	bs.Spec.Kinds = []commonv1.MediaKind{commonv1.MediaKindEpisode}
	bs.Spec.Missing.PerCycle = ptr.To[int32](5)
	bs.Spec.SeasonSearch = ptr.To(false)
	st2 := &catalogv1alpha1.BacklogSearchStatus{}

	decodes := func() float64 {
		return counterValue(t, metrics.LibraryListRows.WithLabelValues("Episode")) +
			counterValue(t, metrics.LibraryCacheMisses.WithLabelValues("Episode")) +
			counterValue(t, metrics.LibraryCacheHits.WithLabelValues("Episode"))
	}
	before := decodes()
	units, err := r.cycle(ctx, bs, st2, now)
	require.NoError(t, err)
	assert.Equal(t, float64(5), decodes()-before, "the cycle decodes its five picks, not the backlog")
	require.Len(t, units, 5)
	var picked []string
	for _, u := range units {
		picked = append(picked, u.Items[0].Item.Name)
	}
	assert.Equal(t, []string{"show-499", "show-498", "show-497", "show-496", "show-495"}, picked, "the oldest last live searches")
	require.NotNil(t, st2.Missing)
	assert.Equal(t, int32(wanted), st2.Missing.Candidates, "the queue counted from the index rows")
	assert.Equal(t, int32(wanted), st2.Missing.Due)
}
