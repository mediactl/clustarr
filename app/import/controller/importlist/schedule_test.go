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

package importlist

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestEffectiveRefreshIntervalIsTheListsOwn(t *testing.T) {
	tests := []struct {
		name string
		spec catalogImportListSpec
		want time.Duration
	}{
		{"trakt unset uses the floor", catalogImportListSpec{Trakt: true}, minRefreshTrakt},
		{"trakt below its default is honoured", catalogImportListSpec{Trakt: true, Requested: time.Hour}, time.Hour},
		{"trakt above the default is honoured", catalogImportListSpec{Trakt: true, Requested: 24 * time.Hour}, 24 * time.Hour},
		{"plex default is 6h", catalogImportListSpec{Plex: true}, minRefreshPlex},
		{"tmdb default is 12h", catalogImportListSpec{Tmdb: true}, minRefreshTmdb},
		{"mdblist default is 12h", catalogImportListSpec{Mdblist: true}, minRefreshMdblist},
		{"stevenLu default is 24h", catalogImportListSpec{StevenLu: true}, minRefreshStevenLu},
		{"letterboxd default is 24h", catalogImportListSpec{Letterboxd: true}, minRefreshLetterboxd},
		{"llm default is 6h", catalogImportListSpec{LLM: true}, minRefreshLLM},
		{"recommended default is 1h", catalogImportListSpec{Recommended: true}, minRefreshRecommended},
		{"imdbCSV default is 6h", catalogImportListSpec{ImdbCSV: true}, minRefreshImdbCSV},
		{"custom default is 6h", catalogImportListSpec{Custom: true}, minRefreshCustom},
		{"arr default is 15m, the shortest of all eight", catalogImportListSpec{Arr: true}, minRefreshArr},
		{"arr below its default is honoured", catalogImportListSpec{Arr: true, Requested: 30 * time.Second}, 30 * time.Second},
		{"15s is the least", catalogImportListSpec{Mdblist: true, Requested: time.Second}, 15 * time.Second},
		{"a plex list's full sync does not follow its poll", catalogImportListSpec{Plex: true, Requested: 15 * time.Second}, minRefreshPlex},
		{"nor a custom list's", catalogImportListSpec{Custom: true, Requested: 30 * time.Second}, minRefreshCustom},
		{"a plex list polled seldom is synced as seldom", catalogImportListSpec{Plex: true, Requested: 12 * time.Hour}, 12 * time.Hour},
		{"no provider set falls back to the default floor", catalogImportListSpec{}, defaultMinRefresh},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, effectiveRefreshInterval(tc.spec))
		})
	}
}

func TestRequeueForClampsToASleepAHumanCanReasonAbout(t *testing.T) {
	assert.Equal(t, time.Second, requeueFor(0))
	assert.Equal(t, time.Second, requeueFor(-time.Hour))
	assert.Equal(t, 5*time.Minute, requeueFor(5*time.Minute))
	assert.Equal(t, maxRequeue, requeueFor(365*24*time.Hour))
}

// A list whose spec changed since its last reconcile (a new URL, a filter,
// re-enabled) syncs now, not at the schedule the old spec set: on
// 2026-10-28 the-700-club-deep-cut-anime's URL was fixed at 09:25Z and the
// list would have waited for 15:12Z. A list reconciled at its own
// generation keeps its schedule; one never synced is due.
func TestAnEditedListIsDueAtOnce(t *testing.T) {
	now := time.Date(2026, 10, 28, 9, 25, 0, 0, time.UTC)
	later := metav1.NewTime(now.Add(6 * time.Hour))

	due, next := isDue(&later, 1, 2, now)
	assert.True(t, due, "generation 2 was never reconciled")
	assert.Equal(t, now, next)

	due, next = isDue(&later, 2, 2, now)
	assert.False(t, due)
	assert.Equal(t, later.Time, next)

	due, _ = isDue(nil, 0, 1, now)
	assert.True(t, due, "a list never synced")
	past := metav1.NewTime(now.Add(-time.Minute))
	due, _ = isDue(&past, 2, 2, now)
	assert.True(t, due, "a list whose time has come")
}
