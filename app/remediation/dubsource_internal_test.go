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

package remediation

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/catalog/itemread"
	"github.com/mediactl/clustarr/pkg/dubs"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// The MAL-Dubs source wakes the anime a list change moved -- a Series with
// its Episodes, an anime Movie -- and nothing else: the first list every
// anime (on talos no other change woke them, so 864 not-dubbed episodes kept
// wanting English after rev 177 loaded it), a later one only those whose
// MAL id moved; a K-drama and a film that is no anime never.
func TestTheMALDubsSourceWakesTheAnimeAChangeMoved(t *testing.T) {
	const ns = "media"
	sr := func(name string, typ catalogv1alpha1.SeriesType, mal string) *catalogv1alpha1.Series {
		s := &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}}
		s.Spec.SeriesType = typ
		if mal != "" {
			s.Status.Metadata = &catalogv1alpha1.SeriesMetadata{ExternalIDs: map[string]string{"mal": mal}}
		}
		return s
	}
	ep := func(name, seriesRef string) *catalogv1alpha1.Episode {
		e := &catalogv1alpha1.Episode{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}}
		e.Spec.SeriesRef = seriesRef
		return e
	}
	mv := func(name string, anime bool, mal string) *catalogv1alpha1.Movie {
		m := &catalogv1alpha1.Movie{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}}
		m.Status.Classification = &catalogv1alpha1.MovieClassification{Anime: anime}
		m.Status.Metadata = &catalogv1alpha1.MovieMetadata{ExternalIDs: map[string]string{"mal": mal}}
		return m
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).
		WithIndex(&catalogv1alpha1.Episode{}, series.EpisodeBySeriesRefIndex, func(o client.Object) []string {
			return []string{o.(*catalogv1alpha1.Episode).Spec.SeriesRef}
		}).
		WithIndex(&catalogv1alpha1.Series{}, itemread.AnimeIndex, itemread.AnimeValues).
		WithIndex(&catalogv1alpha1.Series{}, itemread.MALIndex, itemread.MALValues).
		WithIndex(&catalogv1alpha1.Movie{}, itemread.AnimeIndex, itemread.AnimeValues).
		WithIndex(&catalogv1alpha1.Movie{}, itemread.MALIndex, itemread.MALValues).
		WithObjects(
			sr("eighty-six", catalogv1alpha1.SeriesTypeAnime, "41457"), ep("eighty-six-s01e01", "eighty-six"),
			sr("seventh-loop", catalogv1alpha1.SeriesTypeAnime, "56352"), ep("seventh-loop-s01e01", "seventh-loop"),
			sr("no-mal", catalogv1alpha1.SeriesTypeAnime, ""), ep("no-mal-s01e01", "no-mal"),
			sr("crash-landing", catalogv1alpha1.SeriesTypeStandard, ""), ep("crash-landing-s01e01", "crash-landing"),
			mv("akira", true, "47"), mv("rushmore", false, ""),
		).Build()
	s := &dubSource{ix: dubs.NewIndex(), c: c}
	ctx := context.Background()

	assert.ElementsMatch(t, []Key{
		{Kind: KindSeries, Namespace: ns, Name: "eighty-six"},
		{Kind: KindEpisode, Namespace: ns, Name: "eighty-six-s01e01"},
		{Kind: KindSeries, Namespace: ns, Name: "seventh-loop"},
		{Kind: KindEpisode, Namespace: ns, Name: "seventh-loop-s01e01"},
		{Kind: KindSeries, Namespace: ns, Name: "no-mal"},
		{Kind: KindEpisode, Namespace: ns, Name: "no-mal-s01e01"},
		{Kind: KindMovie, Namespace: ns, Name: "akira"},
	}, s.keys(ctx, true, nil), "the first list wakes every anime")
	assert.ElementsMatch(t, []Key{
		{Kind: KindSeries, Namespace: ns, Name: "seventh-loop"}, {Kind: KindEpisode, Namespace: ns, Name: "seventh-loop-s01e01"},
	}, s.keys(ctx, false, map[int]struct{}{56352: {}}), "a later change wakes only what moved")
	assert.Empty(t, s.keys(ctx, false, map[int]struct{}{99: {}}))
}

// The MAL-Dubs list has a cursor: the name of the list whose wakes are
// durable, written after the adds its change caused. A first read of that
// same list, in a manager that has just started, wakes only the anime this
// process asked the index about before the read; a first read of another
// list, or with no cursor, wakes every anime as it always did. Until
// 2026-11-28 every start's first read woke them all: 16,937 passes.
func TestAFirstReadOfTheListTheLastManagerFinishedWithWakesOnlyWhatWasAsked(t *testing.T) {
	const ns = "media"
	anime := func(name, mal string) *catalogv1alpha1.Series {
		s := &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}}
		s.Spec.SeriesType = catalogv1alpha1.SeriesTypeAnime
		s.Status.Metadata = &catalogv1alpha1.SeriesMetadata{ExternalIDs: map[string]string{"mal": mal}}
		return s
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).
		WithIndex(&catalogv1alpha1.Episode{}, series.EpisodeBySeriesRefIndex, func(o client.Object) []string {
			return []string{o.(*catalogv1alpha1.Episode).Spec.SeriesRef}
		}).
		WithIndex(&catalogv1alpha1.Series{}, itemread.AnimeIndex, itemread.AnimeValues).
		WithIndex(&catalogv1alpha1.Series{}, itemread.MALIndex, itemread.MALValues).
		WithIndex(&catalogv1alpha1.Movie{}, itemread.AnimeIndex, itemread.AnimeValues).
		WithIndex(&catalogv1alpha1.Movie{}, itemread.MALIndex, itemread.MALValues).
		WithObjects(anime("eighty-six", "41457"), anime("seventh-loop", "56352")).Build()
	list := dubs.Record{Dubbed: []int{41457}, Incomplete: []int{56352}}
	named := dubs.NewIndex()
	named.Set(list)
	digest := named.Take().Digest

	run := func(t *testing.T, cursors map[string]StoredCursor, ask string) []string {
		w, _, p, q := floorHarness(t)
		w.shadow = &shadowStart{done: make(chan struct{}), reader: &recordedStart{cursors: cursors}, missed: map[string]int{}}
		ix := dubs.NewIndex()
		src := &dubSource{ix: ix, c: c, w: w}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		require.NoError(t, w.tagSource("dubs", src).Start(ctx, q))
		if ask != "" {
			ix.Lookup(ask) // a pass before the list is read
		}
		ix.Set(list)
		var got []string
		require.Eventually(t, func() bool {
			got = append(got, p.take()...)
			return len(got) > 0 && strings.HasPrefix(got[len(got)-1], "floor ")
		}, 5*time.Second, 5*time.Millisecond, "the source never recorded the list it had dealt with")
		return got
	}
	cursor := "floor " + dubsInput + "@" + digest + " 1"

	t.Run("the list the last manager finished with", func(t *testing.T) {
		got := run(t, map[string]StoredCursor{dubsInput: {Floor: 1, Created: digest}}, "")
		assert.Equal(t, []string{cursor}, got, "a first read of the same list woke an item at rest")
	})
	t.Run("the same list, and an anime asked about before it was read", func(t *testing.T) {
		got := run(t, map[string]StoredCursor{dubsInput: {Floor: 1, Created: digest}}, "56352")
		assert.Equal(t, []string{"owe dubs seventh-loop", "add seventh-loop", cursor}, got)
	})
	t.Run("another list", func(t *testing.T) {
		got := run(t, map[string]StoredCursor{dubsInput: {Floor: 1, Created: "another"}}, "")
		assert.ElementsMatch(t, []string{"owe dubs eighty-six", "add eighty-six", "owe dubs seventh-loop", "add seventh-loop", cursor}, got)
		assert.Equal(t, cursor, got[len(got)-1], "the cursor was written before the adds it stands for")
	})
	t.Run("no cursor", func(t *testing.T) {
		got := run(t, map[string]StoredCursor{}, "")
		assert.Len(t, got, 5)
	})
}
