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

package markers_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/markers"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/records"
)

// A requested, unclaimed record's task is published again only on evidence
// the stream lost it, and a deferral's reset resumes only a task the
// stream holds no more -- never on every pass (the architect's ruling on
// set 16b's start, whose start-up pass republished markers tasks).
func TestATaskIsPublishedAgainOnlyOnceTheStreamLostIt(t *testing.T) {
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	in := probedInput(commonv1.MediaKindEpisode, now)
	in.RecordRead = true // read, and none there
	first := markers.Plan(in)
	require.NotNil(t, first.Request, "setup: a first ask")

	in.Record, in.RecordOK, in.RecordRead = first.Request, true, true
	in.Now = now.Add(5 * time.Minute)
	for name, stored := range map[string]*bool{"not read": nil, "held by the stream": new(true)} {
		in.TaskStored = stored
		d := markers.Plan(in)
		assert.Nil(t, d.Republish, "%s: not published again", name)
		assert.Nil(t, d.Request, name)
	}
	in.TaskStored = new(false)
	assert.NotNil(t, markers.Plan(in).Republish, "the stream lost it: published again under its Msg-Id")

	until := now.Add(time.Hour)
	deferred := *first.Request
	deferred.State, deferred.DeferredUntil = records.StateDeferred, &until
	in.Record = &deferred
	in.Now = until.Add(time.Minute)
	in.TaskStored = new(true)
	assert.Nil(t, markers.Plan(in).Resume, "a resumed task the stream holds is not published again")
	in.TaskStored = new(false)
	d := markers.Plan(in)
	require.NotNil(t, d.Resume, "the reset has come and the deferred task is gone: resumed")
	assert.Equal(t, schema.MarkersRecordSchema, d.Resume.Schema)
}

// The markers request's time test: a request in flight that the stream
// holds plans the same, publishing nothing, at every moment up to the due
// time it named.
func TestAMarkersRequestInFlightPlansTheSameUntilItsDueTime(t *testing.T) {
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	in := probedInput(commonv1.MediaKindEpisode, now)
	in.RecordRead = true
	first := markers.Plan(in)
	require.NotNil(t, first.Request, "setup: a first ask")
	from := now.Add(time.Second)
	plan := func(at time.Time) (bool, time.Time) {
		in := in
		in.Record, in.RecordOK, in.Now, in.TaskStored = first.Request, true, at, new(true)
		d := markers.Plan(in)
		return d.Republish != nil || d.Resume != nil || d.Request != nil, d.Due
	}
	n, err := remediationtest.HoldsAcross(from, []time.Time{now}, []time.Duration{records.RepublishWindow}, plan)
	require.NoError(t, err)
	t.Logf("read %d times", n)
}
