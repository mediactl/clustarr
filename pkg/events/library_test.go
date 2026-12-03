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

package events_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
)

// TestTheLibraryStreamTakesEveryKindsSubject: each library kind's subject
// lands in StreamLibrary, which keeps changes a day under limits retention
// with a duplicate window that absorbs a relay's republish.
func TestTheLibraryStreamTakesEveryKindsSubject(t *testing.T) {
	for _, top := range []events.Topology{events.Default(), events.Default().ForSingleNode()} {
		for _, kind := range []string{"MediaFile", "Episode", "Album", "Book", "Audiobook", "Issue"} {
			s, ok := top.StreamForSubject(events.LibrarySubject(kind))
			require.True(t, ok, kind)
			assert.Equal(t, events.StreamLibrary, s.Name)
		}
	}
	s, ok := events.Default().StreamForSubject(events.LibrarySubject("MediaFile"))
	require.True(t, ok)
	assert.Equal(t, events.RetentionLimits, s.Retention)
	assert.Equal(t, 24*time.Hour, s.MaxAge)
	assert.GreaterOrEqual(t, s.Duplicates, 10*time.Minute)
	assert.Equal(t, 3, s.Replicas)
	require.NoError(t, events.Default().Validate())
}

func TestLibrarySubjectsAndMsgIDs(t *testing.T) {
	assert.Equal(t, "clustarr.library.mediafile", events.LibrarySubject("MediaFile"))
	assert.Equal(t, "library/Episode/42", events.MsgIDForLibraryChange("Episode", 42))
	assert.Equal(t, "library/Episode/relist/42", events.MsgIDForLibraryRelist("Episode", 42))
	assert.NotEqual(t, events.MsgIDForLibraryChange("Episode", 42), events.MsgIDForLibraryChange("Album", 42))
}

// TestLibraryEventSubjectsAndMsgIDs: an event's subject has four tokens, so
// the notifier's filter takes it and never a kind's change subject, and the
// stream carries it.
func TestLibraryEventSubjectsAndMsgIDs(t *testing.T) {
	subject := events.LibraryEventSubject("MediaFile", "transcode-phase")
	assert.Equal(t, "clustarr.library.mediafile.transcode-phase", subject)
	assert.True(t, events.SubjectMatches(events.FilterLibraryEvents, subject))
	assert.False(t, events.SubjectMatches(events.FilterLibraryEvents, events.LibrarySubject("MediaFile")))
	s, ok := events.Default().StreamForSubject(subject)
	require.True(t, ok)
	assert.Equal(t, events.StreamLibrary, s.Name)
	assert.Equal(t, "library/Episode/event/42", events.MsgIDForLibraryEvent("Episode", 42))
	assert.NotEqual(t, events.MsgIDForLibraryChange("Episode", 42), events.MsgIDForLibraryEvent("Episode", 42))
	c, ok := events.Default().Consumer(events.ConsumerNotifyLibrary)
	require.True(t, ok)
	assert.Equal(t, events.StreamLibrary, c.Stream)
	assert.Equal(t, []string{events.FilterLibraryEvents}, c.Filters)
	require.NoError(t, events.Default().Validate())
}
