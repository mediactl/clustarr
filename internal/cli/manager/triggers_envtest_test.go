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
package manager

import (
	"testing"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"

	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/dubs"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
	"github.com/mediactl/clustarr/test/starttest"
)

// passTriggers is every source the remediation loop registers, by the name
// a pass it wakes is counted under (clustarr_remediation_passes_total's
// trigger label, beside each with "@start" and timer, retry and error). A
// source added to the loop fails TestEveryPassTriggerIsListed until it is
// listed here: the dashboards and the audit's drift rule (the
// resumable-reconcile design §3.4) read a closed set.
var passTriggers = []string{
	"S1", "S1/items", "S10'/QualityProfile", "S11/RootFolder", "S12/Album", "S12/Artist", "S12/Audiobook", "S12/Author", "S12/Book", "S12/Comic",
	"S12/Issue", "S12/MediaFile", "S12/TranscodeProfile", "S13/SubtitleProfile", "S14/SubtitleProvider", "S15/graft-jobs", "S16/clustarr-probes",
	"S17/clustarr-transcodes", "S18/clustarr-grafts", "S19/clustarr-subtitles", "S2'/Movie", "S20/clustarr-markers", "S21/clustarr-segments",
	"S22/admission", "S24/Comic", "S24/Series", "S25/clustarr-item-metadata", "S26/clustarr-artwork", "S27/clustarr-image-sets",
	"S27/clustarr-transfers", "S28/clustarr-imports", "S29/clustarr-searches", "S3'/Episode", "S30", "S31/Search", "S32/Album", "S32/Audiobook",
	"S32/Book", "S32/Episode", "S32/Issue", "S32/Movie", "S33/Comic", "S33/MetadataProvider", "S4'/Series", "S40/clustarr-nfo", "S41/OverlayProfile",
	// catchup, change, fallback, gone, inflight, resource and unrecorded are
	// the start plan's reasons (clustarr_start_planned_keys{reason}), and
	// plan@start its source: every key a start plans passes through it at
	// the bulk rate (the ADR-0025 batch, D3 and its rev 344 follow-ups).
	"backlog", "catchup", "change", "delivery", "dubs", "due", "engines/clustarr-engines", "fallback", "gone", "inflight",
	"intent/Album", "intent/Audiobook", "intent/Book", "intent/Comic", "intent/Movie",
	"intent/Series", "invariant", "ledger", "owed", "own/Album", "own/Artist", "own/Audiobook", "own/Author", "own/Book", "own/Comic", "own/Episode", "own/Issue",
	"own/Movie", "own/QualityProfile", "own/RootFolder", "own/Series", "pacer", "plan@start", "reckon", "resource", "seed/clustarr-transfers", "slots/wake",
	"unrecorded", "version",
}

func TestEveryPassTriggerIsListed(t *testing.T) {
	env := starttest.StartEnv(t)
	o := testOptions()
	o.Autoscale = false
	withProgress(t, env.Config, &o)
	var got []string
	o.triggers = func(names []string) { got = names }
	mgr, err := newManager(t, env.Config, o)
	require.NoError(t, err)
	_, err = register(t.Context(), newRecordingManager(mgr), membus.New(clockwork.NewRealClock()), o, dubs.NewIndex())
	require.NoError(t, err)
	require.NotEmpty(t, got, "the loop reported no trigger names")
	assert.Equal(t, passTriggers, got, "the remediation loop's sources are not the listed ones: list a new source's name here, and in docs/observability.md if it is a new kind of wake")
}

// TestEveryRawSourceSaysHowARestartRecoversItsWakes: a raw source's adds
// are not events of a watched kind, which the loop replays from a floor or
// writes down as owed by itself; each declares how the wakes it made and
// the loop had not passed come back after a restart (a records waker's
// bucket from its floor, a consumer's by redelivery, keys with work in
// flight from the status phases a start enqueues) or is written down as
// owed. A new raw source fails this until it says which.
func TestEveryRawSourceSaysHowARestartRecoversItsWakes(t *testing.T) {
	env := starttest.StartEnv(t)
	o := testOptions()
	o.Autoscale = false
	withProgress(t, env.Config, &o)
	var raw []string
	o.rawSources = func(names []string) { raw = names }
	mgr, err := newManager(t, env.Config, o)
	require.NoError(t, err)
	_, err = register(t.Context(), newRecordingManager(mgr), membus.New(clockwork.NewRealClock()), o, dubs.NewIndex())
	require.NoError(t, err)
	require.NotEmpty(t, raw, "the loop reported no raw sources")
	var owed []string
	for _, name := range raw {
		how, ok := remediation.SourceRecovery(name)
		assert.True(t, ok, "raw source %q does not say how a restart recovers its wakes (app/remediation, rawRecovery)", name)
		if how == remediation.RecoverOwed {
			owed = append(owed, name)
		}
	}
	// The books nothing replays, and the slots' wake where it is registered.
	for _, name := range []string{"backlog", "dubs", "owed"} {
		assert.Contains(t, owed, name, "a book whose wakes nothing replays is not written down as owed")
	}
	for _, name := range owed {
		assert.Contains(t, []string{"backlog", "dubs", "slots/wake", "owed"}, name, "a raw source is owed that this test does not know: say here why nothing else recovers its wakes")
	}
}

// withProgress gives o the loop's progress writer and the library store
// run hands it, so that register builds the loop as the manager does: with
// what a start reads, and the sources that exist only then.
func withProgress(t testing.TB, cfg *rest.Config, o *Options) {
	t.Helper()
	store := librarytest.For(t, cfg)
	o.progress, o.libraryStore = &readwrite.Progress{DB: store.DB()}, store
}
