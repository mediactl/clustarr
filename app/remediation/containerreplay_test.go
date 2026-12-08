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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/comic"
	"github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/bytecache"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

type noIndexer struct{}

func (noIndexer) IndexField(context.Context, client.Object, string, client.IndexerFunc) error {
	return nil
}

// TestAContainersReplayReadsItsChildrenFromTheStore (ADR-0030, plan task
// 7): a start replays a Series or a Comic that changed while no manager ran
// through S24, which names every Episode or Issue of it. The container is a
// row and so are its children, so the replay reads them from the store's
// index tables through the manager's client: no informer is asked.
func TestAContainersReplayReadsItsChildrenFromTheStore(t *testing.T) {
	scheme := k8s.MustNewScheme()
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()

	reg := &libindex.Registry{}
	schemas := st.Schemas()
	idx := libindex.Registering(noIndexer{}, scheme, func(gvk schema.GroupVersionKind) bool { return schemas.For(gvk) != nil }, reg)
	require.NoError(t, series.RegisterIndexes(ctx, idx))
	require.NoError(t, comic.RegisterIndexes(ctx, idx))
	ix := &libindex.Indexer{Store: st, Scheme: scheme, Registry: reg, Poll: 50 * time.Millisecond}
	query := &library.Query{
		Bytes: bytecache.New(1 << 20),
		Index: func(gvk schema.GroupVersionKind, name string) (func(client.Object) []string, bool) {
			fn, ok := reg.Registered(gvk)[name]
			return fn, ok
		},
		Ready: ix.Ready,
	}
	c := readwrite.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), st, false, "clustarr")
	c.WithQuery(query)

	meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Namespace: "media", Name: name} }
	wire := &catalogv1alpha1.Series{ObjectMeta: meta("wire"), Spec: catalogv1alpha1.SeriesSpec{TvdbID: 79126, QualityProfileRef: "hd", RootFolderRef: "tv"}}
	saga := &catalogv1alpha1.Comic{ObjectMeta: meta("saga"), Spec: catalogv1alpha1.ComicSpec{Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "49901", QualityProfileRef: "c", RootFolderRef: "comics"}}
	require.NoError(t, c.Create(ctx, wire))
	require.NoError(t, c.Create(ctx, saga))
	for _, n := range []string{"wire-s01e01", "wire-s01e02"} {
		require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{ObjectMeta: meta(n), Spec: catalogv1alpha1.EpisodeSpec{SeriesRef: "wire", SeasonNumber: 1, EpisodeNumber: 1}}))
	}
	require.NoError(t, c.Create(ctx, &catalogv1alpha1.Episode{ObjectMeta: meta("oz-s01e01"), Spec: catalogv1alpha1.EpisodeSpec{SeriesRef: "oz", SeasonNumber: 1, EpisodeNumber: 1}}))
	require.NoError(t, c.Create(ctx, &catalogv1alpha1.Issue{ObjectMeta: meta("saga-1"), Spec: catalogv1alpha1.IssueSpec{ComicRef: "saga", Number: "1"}}))

	ictx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- ix.Start(ictx) }()
	t.Cleanup(func() { stop(); <-done })
	for _, kind := range []string{"Episode", "Issue"} {
		select {
		case <-ix.Ready(catalogv1alpha1.GroupVersion.WithKind(kind)):
		case <-time.After(60 * time.Second):
			t.Fatalf("the %s index was never built", kind)
		}
	}

	got := remediation.ContainerChildren(c, remediation.KindSeries)(ctx, wire)
	assert.ElementsMatch(t, []remediation.Key{
		{Kind: remediation.KindEpisode, Namespace: "media", Name: "wire-s01e01"},
		{Kind: remediation.KindEpisode, Namespace: "media", Name: "wire-s01e02"},
	}, got, "every Episode of the Series, and no other's")
	got = remediation.ContainerChildren(c, remediation.KindComic)(ctx, saga)
	assert.Equal(t, []remediation.Key{{Kind: remediation.KindIssue, Namespace: "media", Name: "saga-1"}}, got)
}
