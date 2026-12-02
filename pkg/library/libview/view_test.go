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

package libview_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libview"
	"github.com/mediactl/clustarr/test/librarytest"
)

func episode(name, series string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Episode",
		"metadata": map[string]any{"name": name, "namespace": "media", "labels": map[string]any{"group": "a"}},
		"spec":     map[string]any{"seriesRef": series, "seasonNumber": int64(1), "episodeNumber": int64(1)},
	}}
}

// bySeries is the ui's Episode index (ui.EpisodeSeriesRefField).
var bySeries = libview.Index{Object: &catalogv1.Episode{}, Field: "spec.seriesRef", Extract: func(o client.Object) []string {
	return []string{o.(*catalogv1.Episode).Spec.SeriesRef}
}}

// byGroup indexes an Episode by its "group" label: a value a change moves
// (an Episode's spec references are immutable).
var byGroup = libview.Index{Object: &catalogv1.Episode{}, Field: "group", Extract: func(o client.Object) []string {
	if g := o.GetLabels()["group"]; g != "" {
		return []string{g}
	}
	return nil
}}

func grouped(t *testing.T, v *libview.View, n string) []string {
	t.Helper()
	var l catalogv1.EpisodeList
	require.NoError(t, v.List(t.Context(), &l, client.MatchingFields{"group": n}))
	names := make([]string, 0, len(l.Items))
	for _, e := range l.Items {
		names = append(names, e.Name)
	}
	return names
}

// startView runs a view of st until the test ends, its feed polled every
// 50 ms, and waits for its first snapshot.
func startView(t *testing.T, st *library.Store) (*libview.View, *atomic.Int64) {
	t.Helper()
	v, err := libview.New(libview.Options{Store: st, Scheme: k8s.MustNewScheme(), Indexes: []libview.Index{bySeries, byGroup}, Poll: 50 * time.Millisecond})
	require.NoError(t, err)
	var changes atomic.Int64
	v.OnChange(func() { changes.Add(1) })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = v.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	wait, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	require.True(t, v.WaitForSync(wait), "the view never took its first snapshot")
	return v, &changes
}

func seriesEpisodes(t *testing.T, v *libview.View, series string) []string {
	t.Helper()
	var l catalogv1.EpisodeList
	require.NoError(t, v.List(t.Context(), &l, client.InNamespace("media"), client.MatchingFields{"spec.seriesRef": series}))
	names := make([]string, 0, len(l.Items))
	for _, e := range l.Items {
		names = append(names, e.Name)
	}
	return names
}

// TestAViewHoldsWhatItsSnapshotAndItsFeedSay: rows written before the view
// starts are in its snapshot; a create, an update and a delete after it
// come by the feed, the index following each -- an Episode moved to
// another group leaves the first's list. Falsify by not applying a
// window, or not unindexing a replaced object.
func TestAViewHoldsWhatItsSnapshotAndItsFeedSay(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	_, err := st.Create(ctx, episode("show-s01e01", "show"), "test")
	require.NoError(t, err)
	v, _ := startView(t, st)
	assert.Equal(t, []string{"show-s01e01"}, seriesEpisodes(t, v, "show"), "the snapshot")

	_, err = st.Create(ctx, episode("show-s01e02", "show"), "test")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(seriesEpisodes(t, v, "show")) == 2 }, 10*time.Second, 20*time.Millisecond, "a create")

	sch := st.Schemas().For(catalogv1.GroupVersion.WithKind("Episode"))
	_, err = st.Patch(ctx, sch, "media", "show-s01e02", []byte(`{"metadata":{"labels":{"group":"b"}}}`), "test", false)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return assert.ObjectsAreEqual([]string{"show-s01e02"}, grouped(t, v, "b")) &&
			assert.ObjectsAreEqual([]string{"show-s01e01"}, grouped(t, v, "a"))
	}, 10*time.Second, 20*time.Millisecond, "an update moves the object between index values")

	require.NoError(t, st.Delete(ctx, sch, "media", "show-s01e01", library.Preconditions{}))
	require.Eventually(t, func() bool {
		var ep catalogv1.Episode
		return apierrors.IsNotFound(v.Get(ctx, client.ObjectKey{Namespace: "media", Name: "show-s01e01"}, &ep))
	}, 10*time.Second, 20*time.Millisecond, "a delete")
	assert.Equal(t, []string{"show-s01e02"}, seriesEpisodes(t, v, "show"))
}

// TestAChangeIsInTheViewBeforeItsHookRuns: the hook a change runs reads
// the change (the architect's rule 1). Falsify by running the hooks before
// the swap.
func TestAChangeIsInTheViewBeforeItsHookRuns(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	v, _ := startView(t, st)
	saw := make(chan bool, 16)
	v.OnChange(func() {
		var ep catalogv1.Episode
		saw <- v.Get(context.Background(), client.ObjectKey{Namespace: "media", Name: "pilot"}, &ep) == nil
	})
	_, err := st.Create(t.Context(), episode("pilot", "show"), "test")
	require.NoError(t, err)
	select {
	case ok := <-saw:
		assert.True(t, ok, "the hook ran before the view held the change")
	case <-time.After(10 * time.Second):
		t.Fatal("the change ran no hook")
	}
}

// TestAHandedOutObjectNeverChanges: an object a List handed out without a
// copy stays as it was when the row changes (rule 2). Falsify by updating
// the held object in place.
func TestAHandedOutObjectNeverChanges(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	_, err := st.Create(t.Context(), episode("pilot", "show"), "test")
	require.NoError(t, err)
	v, _ := startView(t, st)
	var shared catalogv1.EpisodeList
	require.NoError(t, v.List(t.Context(), &shared, client.UnsafeDisableDeepCopy))
	require.Len(t, shared.Items, 1)
	before := shared.Items[0].DeepCopy()

	sch := st.Schemas().For(catalogv1.GroupVersion.WithKind("Episode"))
	_, err = st.Patch(t.Context(), sch, "media", "pilot", []byte(`{"metadata":{"labels":{"group":"b"}}}`), "test", false)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(grouped(t, v, "b")) == 1 }, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, before.Labels, shared.Items[0].Labels, "an object handed out changed in place")
}

// TestAPersonsOwnWriteIsReadAtOnceAndNotUndone: Wrote puts this process's
// write in the view before the feed brings it, and an older version -- a
// feed window or snapshot behind it -- never replaces it (rules 3 and 4).
// Falsify by dropping the version guard.
func TestAPersonsOwnWriteIsReadAtOnceAndNotUndone(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	_, err := st.Create(t.Context(), episode("pilot", "show"), "test")
	require.NoError(t, err)
	v, _ := startView(t, st)

	var ep catalogv1.Episode
	require.NoError(t, v.Get(t.Context(), client.ObjectKey{Namespace: "media", Name: "pilot"}, &ep))
	newer := ep.DeepCopy()
	newer.Labels = map[string]string{"group": "mine"}
	newer.ResourceVersion = "999999999"
	v.Wrote(newer)
	assert.Equal(t, []string{"pilot"}, grouped(t, v, "mine"), "the write is read at once")

	// A later change arrives by the feed at a lower
	// version than the one written: it is older, and is dropped.
	sch := st.Schemas().For(catalogv1.GroupVersion.WithKind("Episode"))
	_, err = st.Patch(t.Context(), sch, "media", "pilot", []byte(`{"metadata":{"labels":{"group":"theirs"}}}`), "test", false)
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)
	assert.Equal(t, []string{"pilot"}, grouped(t, v, "mine"), "an older version undid the write")
}

// TestAFieldNoIndexAnswersIsRefused: a List by a field that is neither an
// index nor the object's name or namespace is refused, as the cache
// refused it, never answered by reading every object.
func TestAFieldNoIndexAnswersIsRefused(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	v, _ := startView(t, st)
	var l catalogv1.EpisodeList
	assert.Error(t, v.List(t.Context(), &l, client.MatchingFields{"spec.seasonNumber": "1"}))
	assert.NoError(t, v.List(t.Context(), &l, client.MatchingFields{"metadata.name": "x"}))
}
