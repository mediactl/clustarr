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

package segments_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/segments"
)

// S21's stamp is when the loop asked for the analysis a v2 record answers;
// a record a worker wrote before records carried it, and a v1 record, have
// none, and excuse nothing at a manager's start.
func TestAWakeStampIsTheRequestARecordAnswers(t *testing.T) {
	asked := time.Date(2026, 11, 29, 2, 26, 0, 0, time.UTC)
	encode := func(r segments.Record) []byte {
		b, err := json.Marshal(r)
		require.NoError(t, err)
		return b
	}
	file := schema.Ref{Namespace: "media", Name: "one-piece-s13e55", UID: "u"}
	at, ok := segments.WakeStamp(encode(segments.Record{Schema: segments.RecordSchema, File: file, RequestedAt: asked}))
	require.True(t, ok)
	assert.Equal(t, asked, at)
	_, ok = segments.WakeStamp(encode(segments.Record{Schema: segments.RecordSchema, File: file}))
	assert.False(t, ok, "a record with no request time")
	_, ok = segments.WakeStamp(encode(segments.Record{ProbeHash: "h", RequestedAt: asked}))
	assert.False(t, ok, "a v1 record")
	_, ok = segments.WakeStamp([]byte("{not json"))
	assert.False(t, ok)
}
