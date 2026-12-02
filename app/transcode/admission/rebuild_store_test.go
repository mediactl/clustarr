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

package admission_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	transcodev1alpha1 "github.com/mediactl/clustarr/api/transcode/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/app/transcode/admission"
	"github.com/mediactl/clustarr/app/transcode/transcodeplan"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/bytecache"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/test/librarytest"
)

type noFieldIndexer struct{}

func (noFieldIndexer) IndexField(context.Context, client.Object, string, client.IndexerFunc) error {
	return nil
}

func counterOf(t *testing.T, c interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, c.Write(&m))
	return m.GetCounter().GetValue()
}

// TestAStartRebuildDecodesOnlyTheFilesInFlight (the ADR-0025 batch, E5; the
// architect, on C8): over the library store, a leader's start rebuild of
// the admission ledger reads the window's files through the quorum Lists
// and the backlog's open files through the transcodeOpen index, and no
// file a transcode settled: 10,000 settled files and 3 in flight decode 3
// bodies (the store's list rows and the Gets it served); 2 files waiting
// add their 2.
func TestAStartRebuildDecodesOnlyTheFilesInFlight(t *testing.T) {
	const settled = 10000
	ctx := t.Context()
	st := librarytest.Start(t).Store(t, nil)
	scheme := k8s.MustNewScheme()
	inner := fake.NewClientBuilder().WithScheme(scheme).Build()
	writer := readwrite.NewClient(inner, st, false, string(k8s.DefaultFieldOwner))
	const ns = "media"

	file := func(name string, status *catalogac.MediaFileStatusApplyConfiguration) error {
		if err := writer.Create(ctx, &catalogv1alpha1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "show-" + name},
				Path:     "/data/tv/Show/" + name + ".mp4",
			},
		}); err != nil {
			return err
		}
		if status == nil {
			return nil
		}
		_, err := k8s.PatchStatus(ctx, writer, k8s.ManagerCatalog, catalogac.MediaFile(name, ns).WithStatus(status))
		return err
	}
	done := catalogac.MediaFileStatus().
		WithTranscode(catalogac.TranscodeState().WithPhase(catalogv1alpha1.TranscodePhaseSucceeded)).
		WithMediaInfo(commonv1.MediaInfo{TranscodeProfile: "hevc"})
	var g errgroup.Group
	g.SetLimit(16)
	for i := range settled {
		g.Go(func() error { return file(fmt.Sprintf("settled-%05d", i), done) })
	}
	require.NoError(t, g.Wait())
	for _, p := range []catalogv1alpha1.TranscodePhase{catalogv1alpha1.TranscodePhaseQueued, catalogv1alpha1.TranscodePhaseRunning, catalogv1alpha1.TranscodePhasePlanned} {
		require.NoError(t, file("inflight-"+string(p), catalogac.MediaFileStatus().
			WithTranscode(catalogac.TranscodeState().WithPhase(p).WithProfile("hevc"))))
	}

	// The manager's registration of the index, its leader's indexer, and
	// its queried client.
	reg := &libindex.Registry{}
	schemas := st.Schemas()
	idx := libindex.Registering(noFieldIndexer{}, scheme, func(gvk schema.GroupVersionKind) bool { return schemas.For(gvk) != nil }, reg)
	require.NoError(t, mfindex.RegisterTranscodeOpen(ctx, idx))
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
	api := library.NewReader(inner, st, scheme)

	rebuild := func() (decoded float64, eligible []string) {
		t.Helper()
		rows := metrics.LibraryListRows.WithLabelValues("MediaFile")
		misses := metrics.LibraryCacheMisses.WithLabelValues("MediaFile")
		before := counterOf(t, rows) + counterOf(t, misses)
		profile := &transcodev1alpha1.TranscodeProfile{ObjectMeta: metav1.ObjectMeta{Name: "hevc"}}
		l := admission.NewLedger(admission.Options{Slots: map[string]int32{"cpu": 2}, Window: 32})
		require.NoError(t, l.Rebuild(ctx, admission.RebuildInputs{
			APIReader: api, Cache: c, Namespaces: []string{ns},
			Eligible: func(_ context.Context, mf *catalogv1alpha1.MediaFile) *transcodeplan.Eligibility {
				eligible = append(eligible, mf.Name)
				return &transcodeplan.Eligibility{Eligible: true, Profile: profile}
			},
		}))
		return counterOf(t, rows) + counterOf(t, misses) - before, eligible
	}

	decoded, eligible := rebuild()
	assert.Equal(t, float64(3), decoded, "the three in flight, read once by the quorum Lists; no settled file")
	assert.Empty(t, eligible, "a file the quorum Lists read is not read again for the backlog")

	require.NoError(t, file("waiting-1", nil))
	require.NoError(t, file("waiting-2", nil))
	require.Eventually(t, func() bool {
		keys, err := st.IndexKeys(ctx, schemas.For(catalogv1alpha1.GroupVersion.WithKind("MediaFile")), ns, mfindex.TranscodeOpen, "true")
		return err == nil && len(keys) == 5
	}, 10*time.Second, 20*time.Millisecond, "the indexer indexes the waiting files")
	decoded, eligible = rebuild()
	assert.Equal(t, float64(5), decoded, "and the two waiting files, each read on its own")
	assert.ElementsMatch(t, []string{"waiting-1", "waiting-2"}, eligible)
}
