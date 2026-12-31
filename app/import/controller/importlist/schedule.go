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

import "time"

// Provider refresh-interval floors, from ImportListSpec.RefreshInterval's
// own doc comment ("clamped up to the provider minimum") and the base
// design spec's ImportList table, which names the same six: "trakt/tmdb/
// mdblist 12h, plex 6h, arr 15m, stevenlu 24h, custom 6h". Neither source
// states a floor for imdbCSV, so it is grouped with plex and custom's 6h:
// like them, it is a poll of a resource the user is expected to update by
// hand (a ConfigMap edit, rather than an upstream API refreshing its own
// data), so there is no provider-side rate limit forcing a longer floor,
// and 6h is a reasonable default poll cadence for a resource nothing
// notifies this controller about changing.
//
// They are what a list with no interval of its own waits: one it sets is
// kept to (owner, 2026-12-31: "The CRD should let us control the polling
// interval *and* respect it - minimum poll should be 15s", and of the lists
// that are not Plex's, "Yes"). A plex and a custom list's stay floors, of
// the full sync alone: the import agent's watch asks their source at
// spec.refreshInterval and syncs what changed
// (app/import/worker/importlist/watch.go).
const (
	minRefreshTrakt    = 12 * time.Hour
	minRefreshTmdb     = 12 * time.Hour
	minRefreshMdblist  = 12 * time.Hour
	minRefreshPlex     = 6 * time.Hour
	minRefreshCustom   = 6 * time.Hour
	minRefreshImdbCSV  = 6 * time.Hour
	minRefreshArr      = 15 * time.Minute
	minRefreshStevenLu = 24 * time.Hour
	// A Letterboxd list is read from its pages, not an API: once a day
	// is gentle, and its official lists change about monthly.
	minRefreshLetterboxd = 24 * time.Hour
	// An llm list asks a model, which on llama-swap may first load it: the
	// history it is shown changes every 6h with the manager's pass.
	minRefreshLLM = 6 * time.Hour
	// A recommended list reads a record the recommend agent rewrites when
	// a person's signals change: an hour is as often as it is worth asking.
	minRefreshRecommended = time.Hour

	// defaultMinRefresh applies if somehow no provider field is set (the
	// CRD's CEL rule forbids this state from ever being admitted, so this
	// is a defensive floor, not a reachable path).
	defaultMinRefresh = 6 * time.Hour

	// minRefresh is the shortest spec.refreshInterval, which the CRD holds
	// too.
	minRefresh = 15 * time.Second

	// maxRequeue caps how far ahead the controller will sleep in one
	// reconcile, mirroring rootfolderschedule's own cap: a sleep longer
	// than this is not something a human troubleshooting a stuck sync can
	// reason about, and periodically re-checking Enabled and the Trakt auth
	// state is cheap.
	maxRequeue = 12 * time.Hour

	// idleRecheck is how often a disabled ImportList is looked at again, so
	// re-enabling it is noticed without a spec edit forcing the issue.
	idleRecheck = time.Hour
)

// providerMinRefresh returns spec's provider-specific floor for
// spec.refreshInterval. Exactly one provider field is set (the CRD's CEL
// rule and pkg/importlist.Config.Validate both enforce this upstream); the
// switch checks every field defensively rather than assuming that always
// holds, falling back to defaultMinRefresh if somehow none do.
func providerMinRefresh(spec catalogImportListSpec) time.Duration {
	switch {
	case spec.Trakt:
		return minRefreshTrakt
	case spec.Tmdb:
		return minRefreshTmdb
	case spec.Mdblist:
		return minRefreshMdblist
	case spec.Plex:
		return minRefreshPlex
	case spec.Custom:
		return minRefreshCustom
	case spec.ImdbCSV:
		return minRefreshImdbCSV
	case spec.Arr:
		return minRefreshArr
	case spec.StevenLu:
		return minRefreshStevenLu
	case spec.Letterboxd:
		return minRefreshLetterboxd
	case spec.LLM:
		return minRefreshLLM
	case spec.Recommended:
		return minRefreshRecommended
	default:
		return defaultMinRefresh
	}
}

// catalogImportListSpec is the subset of ImportListSpec providerMinRefresh
// needs: which provider field is set, and the requested interval. It exists
// so this file -- and its test -- has no dependency on api/catalog/v1alpha1
// or its applyconfigurations, making the clamp and due-time arithmetic
// testable as plain Go.
type catalogImportListSpec struct {
	Trakt, Plex, Tmdb, Mdblist, StevenLu, ImdbCSV, Custom, Arr, Letterboxd, LLM, Recommended bool
	Requested                                                                                time.Duration
}

// effectiveRefreshInterval is how often the controller has the whole list
// synced: spec.refreshInterval, or the provider's own when the field is
// unset. A plex and a custom list are polled by the import agent's watch, so
// here a short interval does not bring their full sync forward.
func effectiveRefreshInterval(spec catalogImportListSpec) time.Duration {
	own := providerMinRefresh(spec)
	switch {
	case spec.Requested <= 0:
		return own
	case spec.Plex || spec.Custom:
		return max(spec.Requested, own)
	default:
		return max(spec.Requested, minRefresh)
	}
}

// requeueFor clamps a sleep to something a human can reason about and keeps
// it strictly positive, mirroring rootfolderschedule's own helper.
func requeueFor(d time.Duration) time.Duration {
	switch {
	case d > maxRequeue:
		return maxRequeue
	case d < time.Second:
		return time.Second
	default:
		return d
	}
}
