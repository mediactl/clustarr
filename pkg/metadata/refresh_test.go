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

package metadata_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/metadata"
)

func TestRefreshTTLPortsTheArrHeuristics(t *testing.T) {
	fresh := time.Now()
	tests := []struct {
		name  string
		kind  commonv1.MediaKind
		state string
		want  time.Duration
	}{
		{"movie announced", commonv1.MediaKindMovie, metadata.RefreshStateAnnounced, 12 * time.Hour},
		{"movie in cinemas", commonv1.MediaKindMovie, metadata.RefreshStateInCinemas, 12 * time.Hour},
		{"movie released recently", commonv1.MediaKindMovie, metadata.RefreshStateReleasedRecent, 24 * time.Hour},
		{"movie released long ago", commonv1.MediaKindMovie, metadata.RefreshStateReleasedOld, 7 * 24 * time.Hour},
		{"series continuing", commonv1.MediaKindSeries, metadata.RefreshStateContinuing, 6 * time.Hour},
		{"series ended recently", commonv1.MediaKindSeries, metadata.RefreshStateEndedRecent, 24 * time.Hour},
		{"series ended long ago", commonv1.MediaKindSeries, metadata.RefreshStateEndedOld, 30 * 24 * time.Hour},
		{"album", commonv1.MediaKindAlbum, metadata.RefreshStateActive, 7 * 24 * time.Hour},
		{"book", commonv1.MediaKindBook, metadata.RefreshStateActive, 30 * 24 * time.Hour},
		{"comic ongoing", commonv1.MediaKindComic, metadata.RefreshStateOngoing, 24 * time.Hour},
		{"comic completed", commonv1.MediaKindComic, metadata.RefreshStateCompleted, 30 * 24 * time.Hour},
		{"search results", commonv1.MediaKindMovie, metadata.RefreshStateSearch, time.Hour},
		{"id crosswalk", commonv1.MediaKindMovie, metadata.RefreshStateCrosswalk, 90 * 24 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, metadata.RefreshTTL(tt.kind, tt.state, fresh))
		})
	}
}

// A record untouched for longer than the hard cap is due whatever its
// bucket, and the ttl is a function of the record alone: the same answer at
// any moment it is asked (it read the process's clock until 2026-11-28).
func TestRefreshTTLForcesAnImmediateRefreshPastTheHardCap(t *testing.T) {
	refreshed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := refreshed.Add(200 * 24 * time.Hour) // past the 180-day hard cap
	for _, kind := range []commonv1.MediaKind{commonv1.MediaKindMovie, commonv1.MediaKindSeries, commonv1.MediaKindArtist, commonv1.MediaKindAuthor, commonv1.MediaKindComic} {
		for _, state := range []string{"", metadata.RefreshStateReleasedOld, metadata.RefreshStateEndedOld, metadata.RefreshStateCrosswalk, metadata.RefreshStateCompleted} {
			ttl := metadata.RefreshTTL(kind, state, refreshed)
			require.LessOrEqual(t, ttl, 180*24*time.Hour, "%s %q: a ttl past the hard cap", kind, state)
			require.True(t, metadata.RefreshDue(ttl, refreshed, now, "uid-a"), "%s %q: a record untouched for 200 days must refresh regardless of its bucket", kind, state)
			require.Equal(t, ttl, metadata.RefreshTTL(kind, state, time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)), "%s %q: the ttl depends on when the record was refreshed", kind, state)
		}
	}
}

// A document is looked at again once its ttl has run out, no more than a
// sixteenth of the ttl late, and two items refreshed together are not due
// together.
func TestRefreshWakeLandsJustAfterTheDocumentIsDue(t *testing.T) {
	refreshed := time.Date(2026, 11, 17, 5, 47, 0, 0, time.UTC)
	now := refreshed.Add(2 * time.Hour)
	ttl := 6 * time.Hour

	a := metadata.RefreshWake(ttl, refreshed, now, "uid-a")
	b := metadata.RefreshWake(ttl, refreshed, now, "uid-b")

	for _, d := range []time.Duration{a, b} {
		require.GreaterOrEqual(t, d, 4*time.Hour, "never before the document is due")
		require.Less(t, d, 4*time.Hour+ttl/16)
	}
	require.NotEqual(t, a, b, "two items refreshed together drift apart")
	require.Equal(t, a, metadata.RefreshWake(ttl, refreshed, now, "uid-a"), "the same item wakes at the same time")
}

// A document is due at the moment its item is woken for it, and at no
// moment before: a pass that comes inside the spread, for any other reason,
// reads the document as fresh, as the pass before it did. Read as stale at
// the bare ttl, a document was refreshed by whichever pass came first
// inside the spread, a manager's start most often.
func TestADocumentIsDueWhenItsWakeLandsAndNotBefore(t *testing.T) {
	refreshed := time.Date(2026, 11, 17, 5, 47, 0, 0, time.UTC)
	for _, ttl := range []time.Duration{6 * time.Hour, 24 * time.Hour, 7 * 24 * time.Hour} {
		for _, key := range []string{"uid-a", "uid-b", "b6d84cdd-98d2-423a-8b3c-bdf80deaab3e"} {
			spread := metadata.RefreshSpread(ttl, key)
			require.Positive(t, spread, "setup: the key has no spread, so the test shows nothing")
			for _, at := range []time.Duration{0, ttl / 2, ttl - time.Second, ttl, ttl + spread/2, ttl + spread - time.Nanosecond} {
				now := refreshed.Add(at)
				require.False(t, metadata.RefreshDue(ttl, refreshed, now, key), "due %s after the refresh, before the wake at %s", at, ttl+spread)
				wake := now.Add(metadata.RefreshWake(ttl, refreshed, now, key))
				require.True(t, metadata.RefreshDue(ttl, refreshed, wake, key), "not due when its wake lands (asked %s after the refresh)", at)
			}
			require.True(t, metadata.RefreshDue(ttl, refreshed, refreshed.Add(ttl+spread), key))
		}
	}
}

// The spread fills its sixteenth of the ttl: a library's items, refreshed
// together, come due across the whole of it. Until 2026-11-26 the 32-bit
// hash was taken as nanoseconds, so no two items were ever more than 4.3 s
// apart and a library came due at once (TestRefreshWake above passed: its
// two wakes differed, by nanoseconds).
func TestRefreshSpreadFillsASixteenthOfTheTTL(t *testing.T) {
	ttl := 7 * 24 * time.Hour
	lo, hi := ttl, time.Duration(0)
	for i := range 1000 {
		d := metadata.RefreshSpread(ttl, fmt.Sprintf("3f0c1a52-9f6e-4c9b-8a57-%012d", i))
		require.GreaterOrEqual(t, d, time.Duration(0))
		require.Less(t, d, ttl/16)
		lo, hi = min(lo, d), max(hi, d)
	}
	require.Less(t, lo, ttl/160, "some come due at the start of the spread")
	require.Greater(t, hi, ttl/16-ttl/160, "and some at its end")
	require.Zero(t, metadata.RefreshSpread(0, "uid"), "no ttl, no spread")
}

// An overdue document is looked at at once, never at a negative delay,
// which a requeue would read as "never".
func TestRefreshWakeIsNeverLessThanASecond(t *testing.T) {
	refreshed := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	require.Equal(t, time.Second, metadata.RefreshWake(6*time.Hour, refreshed, refreshed.Add(48*time.Hour), "uid"))
	require.Equal(t, time.Second, metadata.RefreshWake(0, refreshed, refreshed, "uid"))
}

// Each kind's document has a version of its own (owner, 2026-11-27: "Can we
// split this for each type?"): a Series that learned its TMDB ratings is
// refreshed once and no Movie, Album or Book is. No kind is ever below the
// version they shared, or every item of it would read as newer than the
// gateway and one written today as outdated.
func TestSchemaVersionIsEachKindsOwn(t *testing.T) {
	const shared = 9
	require.EqualValues(t, 11, metadata.SchemaVersion(commonv1.MediaKindSeries))
	require.EqualValues(t, 10, metadata.SchemaVersion(commonv1.MediaKindMovie))
	require.EqualValues(t, 10, metadata.SchemaVersion(commonv1.MediaKindArtist), "similar artists")
	require.EqualValues(t, 10, metadata.SchemaVersion(commonv1.MediaKindAuthor), "similar authors")
	for _, kind := range []commonv1.MediaKind{
		commonv1.MediaKindAlbum,
		commonv1.MediaKindBook, commonv1.MediaKindAudiobook, commonv1.MediaKindComic,
	} {
		require.EqualValues(t, shared, metadata.SchemaVersion(kind), "%s has learned nothing since the kinds parted", kind)
	}
	require.EqualValues(t, shared, metadata.SchemaVersion("albumlist"), "a cache key that is no item's kind keeps the shared version")
	for _, kind := range []commonv1.MediaKind{
		commonv1.MediaKindMovie, commonv1.MediaKindSeries, commonv1.MediaKindArtist, commonv1.MediaKindAlbum,
		commonv1.MediaKindAuthor, commonv1.MediaKindBook, commonv1.MediaKindAudiobook, commonv1.MediaKindComic,
	} {
		require.GreaterOrEqual(t, metadata.SchemaVersion(kind), int32(shared), "%s", kind)
	}
	require.Equal(t, "metadata-schema11", metadata.RefreshPurpose(commonv1.MediaKindSeries, true))
	require.Equal(t, "metadata-schema9", metadata.RefreshPurpose(commonv1.MediaKindAlbum, true))
	require.Equal(t, "metadata", metadata.RefreshPurpose(commonv1.MediaKindSeries, false))
}

// A document whose refresh state is read from the clock comes due at one
// moment, whatever moment it is asked at (DueAt): its state is read where
// it changes. A series whose "ended recently" window closes before its day
// ttl has run is due a month on, as an old series, from the first pass;
// one whose window outlasts the day is due a day on, and every pass before
// that names that moment. Read from the state at the asking moment, a
// series that ended 29 days ago named a wake a day on and, once the window
// had closed, one a month on (the time test, 2026-11-28).
func TestADocumentsDueMomentDoesNotMoveWhenAWindowCloses(t *testing.T) {
	refreshed := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	windowEnds := refreshed.Add(12 * time.Hour)
	state := func(at time.Time) (string, time.Time) {
		if at.Before(windowEnds) {
			return metadata.RefreshStateEndedRecent, windowEnds
		}
		return metadata.RefreshStateEndedOld, time.Time{}
	}
	const key = "uid-a"
	due := metadata.DueAt(commonv1.MediaKindSeries, refreshed, key, state)
	day := 24 * time.Hour
	// The recent ttl runs past the window's end: the state at the due
	// moment is "old", whose ttl is a month.
	require.Equal(t, refreshed.Add(30*day+metadata.RefreshSpread(30*day, key)), due)

	// A window that closes after the recent ttl's end: due at the recent
	// one.
	windowEnds = refreshed.Add(3 * day)
	due = metadata.DueAt(commonv1.MediaKindSeries, refreshed, key, state)
	require.Equal(t, refreshed.Add(day+metadata.RefreshSpread(day, key)), due)
	for _, at := range []time.Duration{time.Hour, 20 * time.Hour, day - time.Second} {
		dueNow, in := metadata.DocumentDueAt(due, refreshed.Add(at))
		require.False(t, dueNow, "%s on", at)
		require.Equal(t, due, refreshed.Add(at).Add(in), "read %s on, another due moment", at)
	}
	dueNow, in := metadata.DocumentDueAt(due, refreshed.Add(2*day))
	require.True(t, dueNow, "past its due moment and the window, not due")
	require.Equal(t, metadata.RefreshRetry, in)

	// A state that never changes is read once.
	calls := 0
	never := func(time.Time) (string, time.Time) { calls++; return metadata.RefreshStateContinuing, time.Time{} }
	require.Equal(t, refreshed.Add(6*time.Hour+metadata.RefreshSpread(6*time.Hour, key)), metadata.DueAt(commonv1.MediaKindSeries, refreshed, key, never))
	require.Equal(t, 1, calls)
}
