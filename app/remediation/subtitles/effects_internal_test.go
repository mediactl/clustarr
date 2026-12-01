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

package subtitles

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/caption/subtitleplan"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/events/schema"
)

// A new search through the pacer is one paced request, its record and its
// task (remediation.Publish.Paced; the architect's paced rule on set 17's
// kill start, 2026-12-01). A forced search took no pacer slot, and a
// republish is no new request: neither is paced.
func TestANewSearchsRecordAndTaskArePaced(t *testing.T) {
	task := func(forced bool) schema.FetchTask {
		return schema.FetchTask{MediaFile: schema.Ref{Namespace: "media", Name: "heat", UID: "u1"}, Forced: forced}
	}
	effects := func(x subtitleplan.Dispatch) (*remediation.RecordWrite, remediation.Publish) {
		x.LangKey, x.Seq, x.Priority = "en", 7, subtitleplan.PriorityNormal
		out := effectsOf(subtitleplan.Decision{FileUID: "u1", Dispatches: []subtitleplan.Dispatch{x}}, time.Now())
		var rw *remediation.RecordWrite
		if w, ok := out[0].(remediation.RecordWrite); ok {
			rw, out = &w, out[1:]
		}
		require.Len(t, out, 1)
		pub, ok := out[0].(remediation.Publish)
		require.True(t, ok)
		return rw, pub
	}

	rw, pub := effects(subtitleplan.Dispatch{Record: true, New: true, Task: task(false)})
	require.NotNil(t, rw)
	assert.NotEmpty(t, rw.Pace)
	assert.True(t, pub.Paced, "the paced request's task")

	rw, pub = effects(subtitleplan.Dispatch{Record: true, New: true, Task: task(true)})
	require.NotNil(t, rw)
	assert.Empty(t, rw.Pace, "a forced search took no pacer slot")
	assert.False(t, pub.Paced)

	rw, pub = effects(subtitleplan.Dispatch{Republish: true, Task: task(false)})
	assert.Nil(t, rw, "a republish writes no record")
	assert.False(t, pub.Paced, "a republish is no new request")
}
