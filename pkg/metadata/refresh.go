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

package metadata

import (
	"hash/fnv"
	"strconv"
	"time"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// Refresh states a caller derives from an entity's own fields before
// calling RefreshTTL. This package does not know about CRDs and does not
// compute state itself.
const (
	RefreshStateAnnounced      = "announced"
	RefreshStateInCinemas      = "inCinemas"
	RefreshStateReleasedRecent = "releasedRecent"
	RefreshStateReleasedOld    = "releasedOld"
	RefreshStateContinuing     = "continuing"
	RefreshStateEndedRecent    = "endedRecent"
	RefreshStateEndedOld       = "endedOld"
	RefreshStateActive         = "active"
	RefreshStateOngoing        = "ongoing"
	RefreshStateCompleted      = "completed"
	RefreshStateSearch         = "search"
	RefreshStateCrosswalk      = "crosswalk"
)

// hardRefreshAfter caps how long any cached record may go without a
// refresh, regardless of state, so a record that stops matching any bucket
// (a caller bug, a provider that stopped sending updates) still eventually
// refreshes rather than going stale forever. It caps the ttl: until
// 2026-11-28 RefreshTTL read the process's clock and answered 0 past it,
// which made a plan depend on when it ran rather than on what it read, and
// gave the gateway's fresh answer for such an item a cache entry of no ttl.
const hardRefreshAfter = 180 * 24 * time.Hour

// RefreshRetry is how long an item whose refresh is asked for and not yet
// answered waits before it asks again: past the work stream's one-hour
// duplicate window, inside which a second task under the item's Msg-Id is
// absorbed.
const RefreshRetry = 65 * time.Minute

// RefreshWake is how long from now an item whose document was refreshed at
// lastRefreshed should be looked at again, so that a document is refreshed
// when its ttl runs out and not at the item's next unrelated wake (owner,
// 2026-11-17: a continuing series was refreshed only at a manager start or
// its own next airing, so a new season of one with no airing listed was
// found at the next restart). The wake lands up to a sixteenth of the ttl
// after the document is due, by key, so items refreshed together -- a
// manager start's -- drift apart instead of coming due together for good.
// It is never less than a second.
func RefreshWake(ttl time.Duration, lastRefreshed, now time.Time, key string) time.Duration {
	return max(lastRefreshed.Add(ttl+RefreshSpread(ttl, key)).Sub(now), time.Second)
}

// RefreshDue reports whether the document under key, refreshed at
// lastRefreshed, is due a refresh at now: past its ttl and its spread, which
// is the moment RefreshWake wakes its item and never before it. An item
// that read its document as stale at the bare ttl was refreshed by whatever
// pass came first inside the spread -- a manager's start, most often -- so
// what a pass did depended on when it ran and not only on what it read
// (talos, 2026-11-28: two Movies and a Series at two starts). Album read it
// so first (2026-11-26), its items sharing one ttl by the thousand.
func RefreshDue(ttl time.Duration, lastRefreshed, now time.Time, key string) bool {
	return now.Sub(lastRefreshed) >= ttl+RefreshSpread(ttl, key)
}

// DocumentDue is RefreshDue with how long until the item's pass is owed
// again for the document's sake: until it comes due (RefreshWake), or,
// once it has, RefreshRetry -- a kind that has asked names the retry of
// its own ask in its place. Every kind with a document reads staleness
// and its wake here, so that none is refreshed by a pass that only
// happened to come (until 2026-11-28 five kinds had no wake at all: their
// documents were refreshed at a manager's start).
func DocumentDue(ttl time.Duration, lastRefreshed, now time.Time, key string) (due bool, in time.Duration) {
	if RefreshDue(ttl, lastRefreshed, now, key) {
		return true, RefreshRetry
	}
	return false, RefreshWake(ttl, lastRefreshed, now, key)
}

// DueAt is the moment the document under key, refreshed at lastRefreshed,
// comes due, for a kind whose refresh state is read from the clock (a film
// "released recently", a series "ended recently"). state gives the state
// at a moment and the moment it next changes, zero for never. The ttl is
// the one of the state that holds when the document comes due: a state
// that changes before then is read again where it changes.
//
// It is a function of the item alone, never of the moment it is asked at.
// Read from the state "now", the due time a pass named moved when a window
// closed: a series that ended 29 days ago named a wake a day on, and from
// the next day one a month on (the time test, 2026-11-28).
func DueAt(kind commonv1.MediaKind, lastRefreshed time.Time, key string, state func(at time.Time) (string, time.Time)) time.Time {
	at := lastRefreshed
	var due time.Time
	for range 8 { // a state changes a handful of times at most
		s, until := state(at)
		ttl := RefreshTTL(kind, s, lastRefreshed)
		due = lastRefreshed.Add(ttl + RefreshSpread(ttl, key))
		if until.IsZero() || !until.After(at) || due.Before(until) {
			return due
		}
		at = until
	}
	return due
}

// DocumentDueAt is DocumentDue for a document whose due moment is known
// (DueAt): due once now has reached it.
func DocumentDueAt(due, now time.Time) (bool, time.Duration) {
	if !now.Before(due) {
		return true, RefreshRetry
	}
	return false, max(due.Sub(now), time.Second)
}

// RefreshSpread is how long past its ttl the document under key is left
// before its refresh is due: up to a sixteenth of the ttl, the same for a
// key every time. RefreshWake wakes an item then; a kind whose items share
// one ttl by the thousand (Album) also reads its document as stale only
// then, so that a manager's start inside the spread does not ask for all of
// them at once.
func RefreshSpread(ttl time.Duration, key string) time.Duration {
	span := ttl / 16
	if span <= 0 {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	// The hash's upper 16 bits as a fraction of the span. Taken as
	// nanoseconds, as it was until 2026-11-26, a 32-bit hash is never more
	// than 4.3 s, so nothing was spread at all.
	return (span >> 16) * time.Duration(h.Sum32()>>16)
}

// RefreshTTL ports Radarr/Sonarr's ShouldRefresh heuristics: callers derive
// state from the entity's own fields (release status, air status,
// publication status) before calling RefreshTTL -- this package does not
// know about CRDs and does not compute state itself. lastRefreshed no
// longer moves the answer (hardRefreshAfter); it is kept for its callers.
func RefreshTTL(kind commonv1.MediaKind, state string, lastRefreshed time.Time) time.Duration {
	return min(stateTTL(kind, state), hardRefreshAfter)
}

// stateTTL is RefreshTTL's table, before the hard cap.
func stateTTL(kind commonv1.MediaKind, state string) time.Duration {
	switch state {
	case RefreshStateSearch:
		return time.Hour
	case RefreshStateCrosswalk:
		return 90 * 24 * time.Hour
	}
	switch kind {
	case commonv1.MediaKindMovie:
		switch state {
		case RefreshStateAnnounced, RefreshStateInCinemas:
			return 12 * time.Hour
		case RefreshStateReleasedRecent:
			return 24 * time.Hour
		default:
			return 7 * 24 * time.Hour
		}
	case commonv1.MediaKindSeries, commonv1.MediaKindEpisode:
		switch state {
		case RefreshStateContinuing:
			return 6 * time.Hour
		case RefreshStateEndedRecent:
			return 24 * time.Hour
		default:
			return 30 * 24 * time.Hour
		}
	case commonv1.MediaKindArtist, commonv1.MediaKindAlbum:
		return 7 * 24 * time.Hour
	case commonv1.MediaKindAuthor, commonv1.MediaKindBook, commonv1.MediaKindAudiobook:
		return 30 * 24 * time.Hour
	case commonv1.MediaKindComic, commonv1.MediaKindIssue:
		if state == RefreshStateCompleted {
			return 30 * 24 * time.Hour
		}
		return 24 * time.Hour
	default:
		return 24 * time.Hour
	}
}

// SchemaVersion is the version of kind's metadata document the gateway
// writes (status.metadata.schemaVersion; Movie's and Series' since
// 2026-09-30, the six non-video kinds' since the 2026-11-10 design D8:
// their documents carried none, so they read 0 and refreshed once under 8).
// Raise a kind's when the gateway learns a field of that kind: an item
// whose document is older is refreshed once, bypassing the L2 cache (whose
// key carries it), instead of lacking the new field until its RefreshTTL
// -- weeks for a released film -- the way mediainfo.ProbeVersion re-probes
// files.
//
// Each kind has its own (owner, 2026-11-27, of the Series change below
// refreshing every Album too: "Can we split this for each type?"). Through
// 9 the version was one number for every kind, so a field one kind learned
// refreshed all eight: the roughly 6,900 Albums on talos against
// MusicBrainz's one request a second, for a change to a Series. A kind with
// no entry in schemaVersions stands at sharedSchemaVersion, where they
// parted, and so does a cache key that is no item's kind (the artist's
// album list).
//
// The shared history:
//
//	1: the full Plex Metadata Response (2026-09-30): tagline, studios,
//	   countries, certifications, people, season posters, stills.
//	2: Movie and Series learn their Plex id (externalIDs["plex"]) and a
//	   Series its plexSeasons (2026-10-06, Plex-native GUIDs).
//	3: a Movie's collection learns its Plex id (collection.plexID) and its
//	   summary and artwork (the extended document), for the Plex
//	   provider's collections (2026-10-06).
//	4: a Series refresh files its episodes' guest cast and crew in each
//	   episode's extended document (2026-10-07), for the Plex provider's
//	   episode Role, Director and Writer.
//	5: a Series' logo and clear art are TheTVDB's ClearLogo and ClearArt,
//	   in the titles' language or none, no longer a season's poster and
//	   banner, and its seasons gain their own banners and posters
//	   (2026-10-21): every series' Plex clearLogo was a season poster.
//	6: a Series' seasons learn their own names (seasonTitles: TheTVDB's
//	   season name, translated into the titles' language), which the Plex
//	   provider shows instead of "Season N" (2026-10-21).
//	7: a Series learns TheTVDB's Sub-Genre tags (subGenres: Dark Comedy,
//	   Psychological Thriller), which the Plex provider lists after its
//	   genres so they fill Plex's categories, and a Movie and a Series
//	   their TMDB keywords (keywords), which cluster-plex writes into
//	   Plex as Labels (2026-10-27).
//	8: a Series' posters, backgrounds, banners and season images rank by
//	   TheTVDB's score instead of leading with the record's own image
//	   (2026-10-28): Cautious Hero's, a title card TheTVDB never scored,
//	   was its poster in Plex beside three scored key arts.
//	9: a Series' images gain its TMDB tv record's logos, posters and
//	   backdrops after TheTVDB's, and every TheTVDB image carries its
//	   language (2026-11-17): 171 of 750 series had no logo in the titles'
//	   language, so an anime among them no titled poster, and TheTVDB's
//	   posters, listed without their tags, all read as posters without text.
//
// And each kind's own since (schemaVersions):
//
//	Series 10: a Series' age ratings gain its TMDB tv record's for the
//	   countries TheTVDB has none for, and a series rated in neither its
//	   region, its own country nor the US is rated by another country's,
//	   translated to the US television scale (2026-11-27): 210 of 752
//	   series had no rating, 168 of them anime, where TMDB had a US one
//	   for 158 and another country's for 45 more.
//	Series 11, Movie 10: the titles TMDB recommends beside an item carry
//	   their posters into its extended document, which a recommendation
//	   card shows (2026-12-16, owner: "Continue with the posters"); a
//	   Series also gains TMDB's tv recommendations at once, which the
//	   recommendations draw a person's TV candidates from, instead of at a
//	   refresh up to 30 days away.
//	Artist 10, Author 10: an Artist's extended document gains the artists
//	   ListenBrainz lists as similar and an Author's the authors Audible
//	   lists as similar (Audnexus), which the recommendations draw a
//	   person's music and book candidates from (2026-12-16, owner:
//	   "Continue with ... music + books").
func SchemaVersion(kind commonv1.MediaKind) int32 {
	if v, ok := schemaVersions[kind]; ok {
		return v
	}
	return sharedSchemaVersion
}

// sharedSchemaVersion is the version every kind's document had when the
// kinds took versions of their own. A kind's own is never below it.
const sharedSchemaVersion int32 = 9

// schemaVersions is the version of each kind that has moved on from
// sharedSchemaVersion.
var schemaVersions = map[commonv1.MediaKind]int32{
	commonv1.MediaKindSeries: 11,
	commonv1.MediaKindMovie:  10,
	commonv1.MediaKindArtist: 10,
	commonv1.MediaKindAuthor: 10,
}

// RefreshPurpose is the events.MsgIDForObject purpose of a kind item's
// metadata task. The refresh an outdated document asks for has one of its
// own, per SchemaVersion: under the plain "metadata" id the bus would drop
// it as a duplicate of the generation's last refresh while that id is still
// in the stream's duplicate window.
func RefreshPurpose(kind commonv1.MediaKind, outdated bool) string {
	if outdated {
		return "metadata-schema" + strconv.Itoa(int(SchemaVersion(kind)))
	}
	return "metadata"
}
