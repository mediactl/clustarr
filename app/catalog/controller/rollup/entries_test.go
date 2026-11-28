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

package rollup

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// TestEntryNonTerminalAfterImport: a torrent entry stays Seeding after its
// import (app/grab/lifecycle's afterImport), and an imported entry is no
// longer the owner's active download -- before the smoke test (2026-10-07)
// a transcoded movie read Downloading for its torrent's whole seeding period.
func TestEntryNonTerminalAfterImport(t *testing.T) {
	entry := func(phase commonv1.DownloadPhase, imp catalogv1alpha1.ImportPhase) *catalogv1alpha1.DownloadEntry {
		e := &catalogv1alpha1.DownloadEntry{ID: "e", Phase: phase}
		if imp != "" {
			e.Import = &catalogv1alpha1.DownloadImportSummary{Phase: imp}
		}
		return e
	}
	for _, tc := range []struct {
		name string
		e    *catalogv1alpha1.DownloadEntry
		want bool
	}{
		{"downloading", entry(commonv1.DownloadPhaseDownloading, ""), true},
		{"completed, import pending", entry(commonv1.DownloadPhaseCompleted, catalogv1alpha1.ImportPhasePending), true},
		{"seeding before its import", entry(commonv1.DownloadPhaseSeeding, ""), true},
		{"seeding after its import", entry(commonv1.DownloadPhaseSeeding, catalogv1alpha1.ImportPhaseImported), false},
		{"held import", entry(commonv1.DownloadPhaseSeeding, catalogv1alpha1.ImportPhaseHeld), false},
		{"imported", entry(commonv1.DownloadPhaseImported, catalogv1alpha1.ImportPhaseImported), false},
		{"blocklisted", entry(commonv1.DownloadPhaseBlocklisted, ""), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, EntryNonTerminal(tc.e))
			_, active := EntryOverlay(tc.e)
			assert.Equal(t, tc.want, active)
		})
	}
	assert.Nil(t, ActiveEntry([]catalogv1alpha1.DownloadEntry{*entry(commonv1.DownloadPhaseSeeding, catalogv1alpha1.ImportPhaseImported)}, nil),
		"an imported, seeding entry is no activeDownloadRef")
}

// MovedCoverage names what the entries and pending grabs that moved cover,
// in either reading, and nothing an unmoved entry covers alone: an entry
// added, removed, or changed in what a child's view reads of it (phase,
// purpose, import phase, the numbers it covers); a pending grab said on one
// side and not the other. The order entries are listed in, and an entry's
// other fields, move nothing.
func TestMovedCoverageIsWhatTheMovedEntriesCover(t *testing.T) {
	ep := func(s, n int32) catalogv1alpha1.EpisodeNumber {
		return catalogv1alpha1.EpisodeNumber{Season: s, Number: n}
	}
	pack := catalogv1alpha1.DownloadEntry{ID: "pack", Phase: commonv1.DownloadPhaseDownloading, Episodes: []catalogv1alpha1.EpisodeNumber{ep(1, 1), ep(1, 2), ep(1, 3)}}
	single := catalogv1alpha1.DownloadEntry{ID: "single", Phase: commonv1.DownloadPhaseQueued, Episodes: []catalogv1alpha1.EpisodeNumber{ep(2, 1)}}
	with := func(e catalogv1alpha1.DownloadEntry, f func(*catalogv1alpha1.DownloadEntry)) catalogv1alpha1.DownloadEntry {
		c := *e.DeepCopy()
		f(&c)
		return c
	}
	at := metav1.NewTime(time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	grab := catalogv1alpha1.PendingGrab{GrabAt: at, Episodes: []catalogv1alpha1.EpisodeNumber{ep(3, 1)}}
	type entries = []catalogv1alpha1.DownloadEntry
	type pending = []catalogv1alpha1.PendingGrab
	for name, tc := range map[string]struct {
		oldE, newE entries
		oldP, newP pending
		want       []catalogv1alpha1.EpisodeNumber
	}{
		"nothing moved":            {oldE: entries{pack, single}, newE: entries{pack, single}},
		"listed in another order":  {oldE: entries{pack, single}, newE: entries{single, pack}},
		"the single changed phase": {oldE: entries{pack, single}, newE: entries{pack, with(single, func(e *catalogv1alpha1.DownloadEntry) { e.Phase = commonv1.DownloadPhaseDownloading })}, want: []catalogv1alpha1.EpisodeNumber{ep(2, 1)}},
		"the pack changed phase":   {oldE: entries{pack, single}, newE: entries{with(pack, func(e *catalogv1alpha1.DownloadEntry) { e.Phase = commonv1.DownloadPhaseImported }), single}, want: []catalogv1alpha1.EpisodeNumber{ep(1, 1), ep(1, 2), ep(1, 3)}},
		"an entry's import began": {oldE: entries{single}, newE: entries{with(single, func(e *catalogv1alpha1.DownloadEntry) {
			e.Import = &catalogv1alpha1.DownloadImportSummary{Phase: catalogv1alpha1.ImportPhaseImported}
		})}, want: []catalogv1alpha1.EpisodeNumber{ep(2, 1)}},
		"an entry came":             {oldE: entries{pack}, newE: entries{pack, single}, want: []catalogv1alpha1.EpisodeNumber{ep(2, 1)}},
		"an entry went":             {oldE: entries{pack, single}, newE: entries{single}, want: []catalogv1alpha1.EpisodeNumber{ep(1, 1), ep(1, 2), ep(1, 3)}},
		"an entry covers another":   {oldE: entries{single}, newE: entries{with(single, func(e *catalogv1alpha1.DownloadEntry) { e.Episodes = []catalogv1alpha1.EpisodeNumber{ep(2, 2)} })}, want: []catalogv1alpha1.EpisodeNumber{ep(2, 1), ep(2, 2)}},
		"another field of an entry": {oldE: entries{single}, newE: entries{with(single, func(e *catalogv1alpha1.DownloadEntry) { e.Release.Title = "another" })}},
		"a pending grab came":       {oldE: entries{pack}, newE: entries{pack}, newP: pending{grab}, want: []catalogv1alpha1.EpisodeNumber{ep(3, 1)}},
		"a pending grab went":       {oldE: entries{pack}, newE: entries{pack}, oldP: pending{grab}, want: []catalogv1alpha1.EpisodeNumber{ep(3, 1)}},
		"a pending grab stands":     {oldP: pending{grab}, newP: pending{grab}},
	} {
		t.Run(name, func(t *testing.T) {
			got, issues := MovedCoverage(tc.oldE, tc.newE, tc.oldP, tc.newP)
			assert.ElementsMatch(t, tc.want, got)
			assert.Empty(t, issues)
		})
	}
	_, issues := MovedCoverage(
		entries{{ID: "a", Phase: commonv1.DownloadPhaseQueued, Issues: []string{"1"}}, {ID: "b", Phase: commonv1.DownloadPhaseQueued, Issues: []string{"2"}}},
		entries{{ID: "a", Phase: commonv1.DownloadPhaseQueued, Issues: []string{"1"}}, {ID: "b", Phase: commonv1.DownloadPhaseDownloading, Issues: []string{"2"}}}, nil, nil)
	assert.Equal(t, []string{"2"}, issues)
}
