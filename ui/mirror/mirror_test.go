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

package mirror_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache/informertest"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/mirror"
)

const ns = "media"

func movie(name, profile, version string) *catalogv1.Movie {
	return &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, ResourceVersion: version},
		Spec:       catalogv1.MovieSpec{TmdbID: 949, QualityProfileRef: profile, RootFolderRef: "movies"},
	}
}

func scheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(s))
	return s
}

func profiles(m *mirror.Mirror) map[string]string {
	out := map[string]string{}
	for _, mv := range mirror.All[*pb.Movie](m, mirror.Movies) {
		out[mv.GetId()] = mv.GetQualityProfile()
	}
	return out
}

// A mirror lists its kinds once its watch is in place and then holds each
// change the watch sends -- an addition, a change, a deletion -- telling
// its caller of each.
func TestAMirrorListsOnceAndFollowsTheWatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sch := scheme(t)
	c := fake.NewClientBuilder().WithScheme(sch).WithObjects(movie("heat", "hd", "")).Build()
	informers := &informertest.FakeInformers{Scheme: sch}
	served := datatest.Serve(t, c, datatest.Options{Namespace: ns, Layer: func(o *data.Options) { o.Informers = informers }})
	var changes atomic.Int32
	m := mirror.New(served, func() { changes.Add(1) }, mirror.Movies, mirror.RootFolders)
	go func() { _ = m.Run(ctx) }()
	require.Eventually(t, m.Watched, 5*time.Second, 10*time.Millisecond)
	assert.True(t, m.Listed())
	assert.Equal(t, map[string]string{"heat": "hd"}, profiles(m))
	listed := changes.Load()
	assert.Positive(t, listed, "the list is a change")

	inf, err := informers.FakeInformerFor(ctx, &catalogv1.Movie{})
	require.NoError(t, err)
	heat := movie("heat", "hd", "1")
	inf.Update(heat, movie("heat", "uhd", "2"))
	inf.Add(movie("ronin", "hd", "3"))
	require.Eventually(t, func() bool {
		return assert.ObjectsAreEqual(map[string]string{"heat": "uhd", "ronin": "hd"}, profiles(m))
	}, 5*time.Second, 10*time.Millisecond)
	got, ok := mirror.Get[*pb.Movie](m, mirror.Movies, "ronin")
	require.True(t, ok)
	assert.Equal(t, "hd", got.GetQualityProfile())
	_, ok = mirror.Get[*pb.RootFolder](m, mirror.Movies, "ronin")
	assert.False(t, ok, "a message of another type is none")

	inf.Delete(movie("ronin", "hd", "4"))
	require.Eventually(t, func() bool { _, ok := mirror.Get[*pb.Movie](m, mirror.Movies, "ronin"); return !ok }, 5*time.Second, 10*time.Millisecond)
	assert.Greater(t, changes.Load(), listed+2, "each event is a change")
	assert.Empty(t, mirror.All[*pb.RootFolder](m, mirror.RootFolders))
}

// All answers a kind by id however its changes arrive: the order a call
// keeps for an unchanged kind is put right by the kind's next change, an
// addition sorted in and a deletion taken out, and another kind's change
// leaves it as it was.
func TestAllKeepsIDOrderThroughChanges(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sch := scheme(t)
	c := fake.NewClientBuilder().WithScheme(sch).WithObjects(movie("heat", "hd", ""), movie("ronin", "hd", "")).Build()
	informers := &informertest.FakeInformers{Scheme: sch}
	served := datatest.Serve(t, c, datatest.Options{Namespace: ns, Layer: func(o *data.Options) { o.Informers = informers }})
	m := mirror.New(served, nil, mirror.Movies, mirror.RootFolders)
	go func() { _ = m.Run(ctx) }()
	require.Eventually(t, m.Watched, 5*time.Second, 10*time.Millisecond)
	ids := func() []string {
		var out []string
		for _, mv := range mirror.All[*pb.Movie](m, mirror.Movies) {
			out = append(out, mv.GetId()+"="+mv.GetQualityProfile())
		}
		return out
	}
	require.Equal(t, []string{"heat=hd", "ronin=hd"}, ids())
	require.Equal(t, ids(), ids(), "an unchanged kind is answered alike")

	movies, err := informers.FakeInformerFor(ctx, &catalogv1.Movie{})
	require.NoError(t, err)
	movies.Add(movie("alien", "hd", "1"))
	movies.Update(movie("ronin", "hd", "2"), movie("ronin", "uhd", "3"))
	require.Eventually(t, func() bool {
		return assert.ObjectsAreEqual([]string{"alien=hd", "heat=hd", "ronin=uhd"}, ids())
	}, 5*time.Second, 10*time.Millisecond, "an addition is sorted in and a change replaces")

	movies.Delete(movie("heat", "hd", "4"))
	require.Eventually(t, func() bool {
		return assert.ObjectsAreEqual([]string{"alien=hd", "ronin=uhd"}, ids())
	}, 5*time.Second, 10*time.Millisecond, "a deletion is taken out")
	assert.Empty(t, mirror.All[*pb.RootFolder](m, mirror.RootFolders))
}

// Where no watch can be had the mirror is not watched, and each refresh
// lists every kind again in place of what it held; with no client there is
// nothing to read.
func TestAMirrorWithNoWatchIsRefreshed(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := fake.NewClientBuilder().WithScheme(scheme(t)).WithObjects(movie("heat", "hd", ""), movie("ronin", "hd", "")).Build()
	m := mirror.New(datatest.Serve(t, c, datatest.Options{Namespace: ns}), nil, mirror.Movies)
	go func() { _ = m.Run(ctx) }()

	require.NoError(t, m.Refresh(ctx))
	assert.True(t, m.Listed())
	assert.Equal(t, map[string]string{"heat": "hd", "ronin": "hd"}, profiles(m))
	require.NoError(t, c.Delete(ctx, movie("ronin", "", "")))
	require.NoError(t, m.Refresh(ctx))
	assert.Equal(t, map[string]string{"heat": "hd"}, profiles(m), "a refresh replaces what the mirror held")
	assert.False(t, m.Watched(), "the service has no watch of movies to give")
	refreshes := 0
	listed := mirror.New(datatest.Serve(t, c, datatest.Options{Namespace: ns}), func() { refreshes++ }, mirror.Movies)
	followed, stopFollowing := context.WithCancel(ctx)
	go func() { _ = listed.Run(followed) }()
	time.Sleep(100 * time.Millisecond)
	stopFollowing()
	assert.Zero(t, refreshes, "a refused watch lists nothing")

	for _, name := range []string{"thief", "collateral", "manhunter", "ali"} {
		require.NoError(t, c.Create(ctx, movie(name, "hd", "")))
	}
	require.NoError(t, m.Refresh(ctx))
	var ids []string
	for _, mv := range mirror.All[*pb.Movie](m, mirror.Movies) {
		ids = append(ids, mv.GetId())
	}
	assert.Equal(t, []string{"ali", "collateral", "heat", "manhunter", "thief"}, ids, "by id")

	none := mirror.New(nil, nil, mirror.Movies)
	require.ErrorIs(t, none.Refresh(ctx), mirror.ErrNoClient)
	done := make(chan error, 1)
	stopped, stop := context.WithCancel(ctx)
	go func() { done <- none.Run(stopped) }()
	stop()
	require.NoError(t, <-done)
}
