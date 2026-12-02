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

package remediation

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/itemread"
	"github.com/mediactl/clustarr/app/remediation/dlindex"
)

// In-flight keys (the ADR-0025 batch, D2): the work a dead manager left
// outstanding -- a transcode, a subtitle fetch, a graft, a download, a
// search -- whose answer may have come while no manager ran. A resumed
// start passes each, with the trigger inflight, so none waits for an event
// that already went by. The phases a key is in flight in are closed lists,
// held against the enums in api/ (TestEveryInFlightPhaseIsListed).

// sourceInFlight names the in-flight keys among a start's uncompared
// sources: an index they are read from was not built in time.
const sourceInFlight = "in-flight"

// ErrIndexNotReady is an index a start reads that the leader's indexer
// has not built yet (B2): the start waits for it, or falls back.
var ErrIndexNotReady = errors.New("the index is not built yet")

// InflightReader is what the start reads a library kind's in-flight keys
// through: the store's key reads (B1, B2), by kind name.
type InflightReader interface {
	// KeysWhere is the kind's keys whose selectable field equals value.
	KeysWhere(ctx context.Context, kind, field, value string) ([]types.NamespacedName, error)
	// IndexedKeys is the kind's keys indexed under ix with a value that
	// starts with prefix; ErrIndexNotReady while the index is being built.
	IndexedKeys(ctx context.Context, kind, ix, prefix string) ([]types.NamespacedName, error)
}

// The in-flight values of each phase. Every value of each enum is in
// exactly one of its in-flight and settled lists.
var (
	transcodeInFlight = []catalogv1alpha1.TranscodePhase{
		catalogv1alpha1.TranscodePhasePlanned, // admission's waiter
		catalogv1alpha1.TranscodePhaseQueued, catalogv1alpha1.TranscodePhaseRunning, catalogv1alpha1.TranscodePhaseSwapping,
	}
	transcodeSettled = []catalogv1alpha1.TranscodePhase{
		catalogv1alpha1.TranscodePhasePending, // waits on a probe or a graft, each in flight in its own right
		catalogv1alpha1.TranscodePhaseSucceeded, catalogv1alpha1.TranscodePhaseFailed, catalogv1alpha1.TranscodePhaseSkipped,
	}
	subtitlesInFlight = []catalogv1alpha1.SubtitlesPhase{catalogv1alpha1.SubtitlesPhaseSearching}
	subtitlesSettled  = []catalogv1alpha1.SubtitlesPhase{
		catalogv1alpha1.SubtitlesPhaseNotWanted,
		catalogv1alpha1.SubtitlesPhaseWanted, // waits for its next search: a due
		catalogv1alpha1.SubtitlesPhaseSatisfied, catalogv1alpha1.SubtitlesPhaseBlocked,
	}
	graftInFlight = []catalogv1alpha1.GraftPhase{
		catalogv1alpha1.GraftPhaseWaiting, catalogv1alpha1.GraftPhaseQueued, catalogv1alpha1.GraftPhaseRunning, catalogv1alpha1.GraftPhaseSwapping,
	}
	graftSettled     = []catalogv1alpha1.GraftPhase{catalogv1alpha1.GraftPhaseSucceeded, catalogv1alpha1.GraftPhaseFailed}
	downloadInFlight = []commonv1.DownloadPhase{
		commonv1.DownloadPhasePending, commonv1.DownloadPhaseAssigned, commonv1.DownloadPhaseQueued,
		commonv1.DownloadPhaseDownloading,
		commonv1.DownloadPhaseCompleted, // its import is outstanding
		commonv1.DownloadPhaseRemoving,
	}
	downloadSettled = []commonv1.DownloadPhase{
		commonv1.DownloadPhasePaused, // a person's or a health action's: its end is an event
		commonv1.DownloadPhaseSeeding, commonv1.DownloadPhaseImported, commonv1.DownloadPhaseFailed,
		commonv1.DownloadPhaseBlocklisted, // until status.blocklistedUntil: a due
	}
)

// inflightItemKinds are the library item kinds with a download phase and
// a search dispatch; inflightOwnerKinds those of them that own grab entries
// (dlindex: an Episode's and an Issue's are their container's).
var (
	inflightItemKinds  = []KeyKind{KindEpisode, KindAlbum, KindBook, KindAudiobook, KindIssue}
	inflightOwnerKinds = []KeyKind{KindAlbum, KindBook, KindAudiobook}
)

// InflightKeys is every key with work in flight: the library kinds' through
// st, the custom resources' (Movie, Series, Comic: few) through the
// manager's cache, judged by the extractors their indexes use.
func InflightKeys(ctx context.Context, st InflightReader, cache client.Reader) ([]Key, error) {
	set := map[Key]struct{}{}
	add := func(kind KeyKind, nns []types.NamespacedName) {
		for _, nn := range nns {
			set[Key{Kind: kind, Namespace: nn.Namespace, Name: nn.Name}] = struct{}{}
		}
	}
	where := func(kind KeyKind, field string, values []string) error {
		for _, v := range values {
			nns, err := st.KeysWhere(ctx, string(kind), field, v)
			if err != nil {
				return fmt.Errorf("remediation: the %s keys with %s %s: %w", kind, field, v, err)
			}
			add(kind, nns)
		}
		return nil
	}
	indexed := func(kind KeyKind, ix, prefix string) error {
		nns, err := st.IndexedKeys(ctx, string(kind), ix, prefix)
		if err != nil {
			return fmt.Errorf("remediation: the %s keys indexed %s %s: %w", kind, ix, prefix, err)
		}
		add(kind, nns)
		return nil
	}
	for field, values := range map[string][]string{
		"status.transcode.phase": strs(transcodeInFlight),
		"status.subtitles.phase": strs(subtitlesInFlight),
		"status.graft.phase":     strs(graftInFlight),
	} {
		if err := where(KindMediaFile, field, values); err != nil {
			return nil, err
		}
	}
	for _, kind := range inflightItemKinds {
		if err := where(kind, "status.downloadPhase", strs(downloadInFlight)); err != nil {
			return nil, err
		}
		if err := indexed(kind, itemread.SearchInFlightIndex, itemread.IndexTrue); err != nil {
			return nil, err
		}
	}
	for _, kind := range inflightOwnerKinds {
		if err := indexed(kind, dlindex.Item, dlindex.SlotWaitValue("")); err != nil {
			return nil, err
		}
	}
	if cache != nil {
		if err := inflightResources(ctx, cache, set); err != nil {
			return nil, err
		}
	}
	out := make([]Key, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.SortFunc(out, compareKeys)
	return out, nil
}

// inflightResources adds the custom resources with work in flight: a
// Movie's search, a Series' or a Comic's season or volume search, and an
// owner's grab entry in flight or waiting for a slot.
func inflightResources(ctx context.Context, cache client.Reader, set map[Key]struct{}) error {
	var movies catalogv1alpha1.MovieList
	if err := cache.List(ctx, &movies, client.UnsafeDisableDeepCopy); err != nil {
		return fmt.Errorf("remediation: list the Movies: %w", err)
	}
	for i := range movies.Items {
		m := &movies.Items[i]
		if len(itemread.SearchInFlightValues(m)) > 0 || entriesInFlight(m.Status.Downloads) {
			set[Key{Kind: KindMovie, Namespace: m.Namespace, Name: m.Name}] = struct{}{}
		}
	}
	var series catalogv1alpha1.SeriesList
	if err := cache.List(ctx, &series, client.UnsafeDisableDeepCopy); err != nil {
		return fmt.Errorf("remediation: list the Series: %w", err)
	}
	for i := range series.Items {
		s := &series.Items[i]
		if len(itemread.SeasonSearchInFlightValues(s)) > 0 || entriesInFlight(s.Status.Downloads) {
			set[Key{Kind: KindSeries, Namespace: s.Namespace, Name: s.Name}] = struct{}{}
		}
	}
	var comics catalogv1alpha1.ComicList
	if err := cache.List(ctx, &comics, client.UnsafeDisableDeepCopy); err != nil {
		return fmt.Errorf("remediation: list the Comics: %w", err)
	}
	for i := range comics.Items {
		c := &comics.Items[i]
		if len(itemread.SeasonSearchInFlightValues(c)) > 0 || entriesInFlight(c.Status.Downloads) {
			set[Key{Kind: KindComic, Namespace: c.Namespace, Name: c.Name}] = struct{}{}
		}
	}
	return nil
}

// entriesInFlight reports a grab entry in an in-flight phase, or waiting for
// a transfer slot.
func entriesInFlight(entries []catalogv1alpha1.DownloadEntry) bool {
	for i := range entries {
		if slices.Contains(downloadInFlight, entries[i].Phase) || dlindex.WaitsForSlot(&entries[i]) {
			return true
		}
	}
	return false
}

func strs[T ~string](in []T) []string {
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = string(v)
	}
	return out
}

func compareKeys(a, b Key) int {
	switch {
	case a.Kind != b.Kind:
		return compareStrings(string(a.Kind), string(b.Kind))
	case a.Namespace != b.Namespace:
		return compareStrings(a.Namespace, b.Namespace)
	}
	return compareStrings(a.Name, b.Name)
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
