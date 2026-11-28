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

package grab

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup/rolluptest"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// An Episode's pending grab is its Series' pending grab that covers it,
// and no other moves it: the property S24's wake rests on for pending
// grabs (rollup.MovedCoverage).
func TestAnEpisodesPendingGrabIsTheOneCoveringIt(t *testing.T) {
	ep := func(s, n int32) catalogv1alpha1.EpisodeNumber {
		return catalogv1alpha1.EpisodeNumber{Season: s, Number: n}
	}
	episode := func(name string, s, n int32) *catalogv1alpha1.Episode {
		return &catalogv1alpha1.Episode{
			ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: name},
			Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "show", SeasonNumber: s, EpisodeNumber: n},
		}
	}
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	show := func(other time.Time) *catalogv1alpha1.Series {
		s := &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "show"}}
		s.Status.PendingGrabs = []catalogv1alpha1.PendingGrab{
			{GrabAt: metav1.NewTime(at), Episodes: []catalogv1alpha1.EpisodeNumber{ep(1, 1), ep(1, 2)}},
			{GrabAt: metav1.NewTime(other), Episodes: []catalogv1alpha1.EpisodeNumber{ep(2, 1)}},
		}
		return s
	}
	view := func(s *catalogv1alpha1.Series, e *catalogv1alpha1.Episode) remediation.ItemResult {
		c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(s).Build()
		res, err := (&Stage{o: Options{Reader: c}}).view(context.Background(), &remediation.ItemView{Item: e})
		require.NoError(t, err)
		return res
	}
	covered, theOther := episode("show-s01e02", 1, 2), episode("show-s02e01", 2, 1)
	before, after := show(at.Add(time.Hour)), show(at.Add(2*time.Hour))

	assert.Equal(t, view(before, covered), view(after, covered), "a pending grab that does not cover the episode moved its view: S24 must then wake it for that grab too")
	require.NotNil(t, view(before, covered).Sets[0].Fields["pendingGrab"])
	assert.NotEqual(t, view(before, theOther), view(after, theOther), "the episode the pending grab covers did not see it move")
}

// What S24 compares of a pending grab is what an Episode's view reads of
// one: for each field of a pending grab, changed alone on the one covering
// the episode, a view that moved means rollup.MovedCoverage says the
// episode's coverage moved.
func TestS24ComparesEveryFieldAnEpisodesPendingGrabReads(t *testing.T) {
	number := catalogv1alpha1.EpisodeNumber{Season: 1, Number: 2}
	episode := &catalogv1alpha1.Episode{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "show-s01e02"},
		Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "show", SeasonNumber: 1, EpisodeNumber: 2},
	}
	base := catalogv1alpha1.PendingGrab{GrabAt: metav1.NewTime(time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)), Episodes: []catalogv1alpha1.EpisodeNumber{number}}
	render := func(pg catalogv1alpha1.PendingGrab) remediation.ItemResult {
		s := &catalogv1alpha1.Series{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "show"}}
		s.Status.PendingGrabs = []catalogv1alpha1.PendingGrab{pg}
		c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(s).Build()
		res, err := (&Stage{o: Options{Reader: c}}).view(context.Background(), &remediation.ItemView{Item: episode})
		require.NoError(t, err)
		return res
	}
	was := render(base)
	checked := 0
	for field, changed := range rolluptest.EachFieldChanged(base, func(p catalogv1alpha1.PendingGrab) catalogv1alpha1.PendingGrab { return *p.DeepCopy() }) {
		if reflect.DeepEqual(was, render(changed)) {
			continue
		}
		checked++
		moved, _ := rollup.MovedCoverage(nil, nil, []catalogv1alpha1.PendingGrab{base}, []catalogv1alpha1.PendingGrab{changed})
		assert.Contains(t, moved, number, "the episode's view reads a pending grab's %s, and S24 does not wake the episode when it alone changes", field)
	}
	assert.GreaterOrEqual(t, checked, 1, "the view moved for no field of a pending grab")
}
