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

package markers

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/segments"
)

// A failed analysis is asked again a day after it failed
// (segmentplan.DueAt), and the markers planner names that moment as its due
// time, asking nothing before it. Until set 17's kill start (2026-12-01)
// nothing named it: an episode whose analysis had failed ("has no video
// stream") was asked again only when the start-up pass happened by, hours
// past its day. Read through the adapter's own Gather and Plan, at every
// moment up to the due time it names.
func TestAFailedAnalysisNamesItsRetryAsItsDueTime(t *testing.T) {
	ctx := context.Background()
	failed := time.Date(2026, 11, 30, 19, 55, 15, 0, time.UTC)
	fetched := failed.Add(-time.Hour)
	mf := &catalogv1alpha1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "mr-osomatsu-s02e17", UID: "uid-osomatsu"},
		Spec:       catalogv1alpha1.MediaFileSpec{MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "mr-osomatsu-s02e17"}},
		Status: catalogv1alpha1.MediaFileStatus{
			ProbeHash: "hash-1", MediaInfo: &commonv1.MediaInfo{RuntimeMillis: 1_400_000},
			Markers: &catalogv1alpha1.FileMarkers{
				Result: catalogv1alpha1.MarkersFound, FetchedAt: metav1.NewTime(fetched), ForProbeHash: "hash-1",
				Analysis: &catalogv1alpha1.SegmentAnalysis{
					Result: catalogv1alpha1.MarkersError, Message: "decode: no video stream",
					ForProbeHash: "hash-1", Version: segments.AnalyzerVersion, AnalyzedAt: metav1.NewTime(failed),
				},
			},
		},
	}
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(ctx, events.Default().ForSingleNode()))
	t.Cleanup(func() { _ = bus.Close() })
	a := New(Options{Bus: bus})
	env := &remediation.Env{Bus: bus}
	plan := func(at time.Time) (bool, time.Time) {
		v := &remediation.View{File: mf, Prev: &mf.Status, Draft: &mf.Status, Now: metav1.NewTime(at)}
		in, err := a.Gather(ctx, env, v)
		require.NoError(t, err)
		res, err := a.Plan(v, in, mf.Status.DeepCopy())
		require.NoError(t, err)
		return len(res.Effects) > 0, res.Due
	}

	from := failed.Add(time.Hour)
	_, due := plan(from)
	assert.Equal(t, failed.Add(24*time.Hour), due, "the failed analysis's day")
	n, err := remediationtest.HoldsAcross(from, []time.Time{failed, fetched}, []time.Duration{24 * time.Hour}, plan)
	require.NoError(t, err)
	t.Logf("read at %d moments up to the retry", n)
}
