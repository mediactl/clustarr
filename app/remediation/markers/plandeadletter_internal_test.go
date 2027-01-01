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

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/segmentplan"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/segments"
)

// A segment ask past its hour is published again only when its plan is
// lost: a plan the stream dead-lettered is held -- never published again
// every hour for good (the architect's review of set 17) -- as is a plan or
// an analysis task the stream still holds.
func TestASegmentPlanTheStreamGaveUpOnIsHeld(t *testing.T) {
	ctx := context.Background()
	asked := time.Date(2026, 11, 29, 4, 2, 0, 0, time.UTC)
	now := metav1.NewTime(asked.Add(2 * time.Hour))
	mf := &catalogv1alpha1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "heat", UID: "uid-heat"},
		Spec:       catalogv1alpha1.MediaFileSpec{MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"}},
		Status: catalogv1alpha1.MediaFileStatus{
			ProbeHash: "hash-1", MediaInfo: &commonv1.MediaInfo{RuntimeMillis: 7_000_000},
			Markers: &catalogv1alpha1.FileMarkers{PlanAsk: &catalogv1alpha1.SegmentPlanAsk{
				At: metav1.NewTime(asked), ForProbeHash: "hash-1", Version: segments.AnalyzerVersion,
			}},
		},
	}
	gather := func(bus *membus.Bus) *bool {
		t.Helper()
		a := New(Options{Bus: bus})
		in := Input{}
		v := &remediation.View{File: mf, Prev: &mf.Status, Now: now}
		require.NoError(t, a.gatherPlan(ctx, v, &in))
		require.NotNil(t, in.PlanStored, "past the ask's hour the stream is read")
		return in.PlanStored
	}
	newBus := func() *membus.Bus {
		// The bus keeps the test's time: on the wall clock the letter was past
		// the dead letters' 720 h from 2026-12-29 on, and the test failed.
		b := membus.New(clockwork.NewFakeClockAt(now.Time))
		require.NoError(t, b.Ensure(ctx, events.Default().ForSingleNode()))
		t.Cleanup(func() { _ = b.Close() })
		return b
	}
	assert.False(t, *gather(newBus()), "nothing stored and nothing dead-lettered: lost")

	subject, msgID, env, _, err := segmentplan.PlanMessage(mf, nil, asked)
	require.NoError(t, err)
	dead := newBus()
	dlq, letter := events.DeadLetterEnvelope(env, subject, 5, events.ConsumerCatalogSegmentsPlan, "MaxDeliveries")
	_, err = dead.Publish(ctx, dlq, letter)
	require.NoError(t, err)
	assert.True(t, *gather(dead), "a plan the stream gave up on (%s) is held, not published again", msgID)

	stored := newBus()
	_, err = stored.Publish(ctx, subject, env, events.WithMsgID(msgID))
	require.NoError(t, err)
	assert.True(t, *gather(stored), "a plan the stream holds is held")

	analysing := newBus()
	_, err = analysing.Publish(ctx, events.WorkSegmentsAnalyzeSubject(segmentplan.Key(mf, nil)), env)
	require.NoError(t, err)
	assert.True(t, *gather(analysing), "an analysis task the stream holds is held")
}
