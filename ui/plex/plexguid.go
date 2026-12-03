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

package plex

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/projection"
)

// plexScheme is the scheme of Plex's own GUIDs, and the externalIDs key
// the metadata gateway records an item's Plex id under.
const plexScheme = "plex"

// plexIDPattern is a Plex metadata id: 24 lowercase hex digits. It can
// never be a clustarr ratingKey, a 36-character UUID ([ratingKeyPattern]).
var plexIDPattern = regexp.MustCompile(`^[0-9a-f]{24}$`)

// guid is the guid an item is answered with: plex://<type>/<plexID> when
// the provider answers with Plex's GUIDs and plexID is a well-formed Plex
// id that resolves back to this very item, else clustarr's own [GUID].
// Plex Web offers Watchlist only for an item whose own guid is plex://,
// and PMS 1.43.4 accepts one from a custom provider while still reading
// the item from it -- by the GUID's id
// (docs/superpowers/specs/2026-10-06-plex-native-guids-design.md §2) --
// so an id that does not resolve back (two items claim it) is never
// published: PMS could fetch neither item by it.
func (u urls) guid(identifier, metadataType, ratingKey, plexID string) string {
	if u.plexGUIDs && plexIDPattern.MatchString(plexID) && u.resolvesTo(plexID, ratingKey) {
		return plexScheme + "://" + metadataType + "/" + plexID
	}
	return GUID(identifier, metadataType, ratingKey)
}

// resolvesTo reports whether the index resolves plexID to the item
// ratingKey names, season included.
func (u urls) resolvesTo(plexID, ratingKey string) bool {
	if u.idx == nil {
		return false
	}
	uid, season, isSeason, ok := u.idx.ByPlexID(plexID)
	want, wantSeason, wantIsSeason, wantOK := ParseRatingKey(ratingKey)
	return ok && wantOK && uid == want && season == wantSeason && isSeason == wantIsSeason
}

func moviePlexID(m *pb.Movie) string {
	if md := m.GetMetadata(); md != nil {
		return md.ExternalIds[plexScheme]
	}
	return ""
}

func seriesPlexID(s *pb.Series) string {
	if md := s.GetMetadata(); md != nil {
		return md.ExternalIds[plexScheme]
	}
	return ""
}

func seasonPlexID(s *pb.Series, number int32) string {
	if md := s.GetMetadata(); md != nil {
		for _, p := range md.PlexSeasons {
			if p.Number == number {
				return p.GetId()
			}
		}
	}
	return ""
}

// seasonPlexIDs are the Plex ids of a series' seasons in season order,
// specials (season 0) left out.
func seasonPlexIDs(s *pb.Series) []string {
	md := s.GetMetadata()
	if md == nil {
		return nil
	}
	seasons := make([]*pb.PlexSeasonRef, 0, len(md.PlexSeasons))
	for _, p := range md.PlexSeasons {
		if p.Number > 0 && p.GetId() != "" {
			seasons = append(seasons, p)
		}
	}
	slices.SortStableFunc(seasons, func(a, b *pb.PlexSeasonRef) int { return cmp.Compare(a.Number, b.Number) })
	ids := make([]string, 0, len(seasons))
	for _, p := range seasons {
		ids = append(ids, p.GetId())
	}
	return ids
}

func episodePlexID(e *pb.Episode) string { return e.GetPlexId() }

// resolveKey parses a ratingKey route's path value: clustarr's own
// ratingKey first ([ParseKey], every grammar), then a Plex id, which PMS
// sends in place of the ratingKey once it holds an item under its plex://
// GUID (it takes the id from the GUID; spec §2). It resolves with
// --plex-guids off too, so items PMS already holds that way keep
// refreshing. A Plex id names a movie, show, season or episode only: the
// music roots publish no plex:// GUIDs (design §7.2, Q5).
func resolveKey(idx *projection.Index, key string) (Key, bool) {
	if k, ok := ParseKey(key); ok {
		return k, true
	}
	if !plexIDPattern.MatchString(key) {
		return Key{}, false
	}
	uid, season, isSeason, ok := idx.ByPlexID(key)
	if !ok {
		return Key{}, false
	}
	return Key{UID: uid, Season: season, IsSeason: isSeason}, true
}

// byPlexGUID resolves a plex://<metadataType>/<id> match hint's id part
// ("movie/<id>", as splitGuid leaves it) to a UID, false for another type.
func byPlexGUID(idx *projection.Index, metadataType, rest string) (string, bool) {
	id, ok := strings.CutPrefix(rest, metadataType+"/")
	if !ok || !plexIDPattern.MatchString(id) {
		return "", false
	}
	uid, _, isSeason, ok := idx.ByPlexID(id)
	return uid, ok && !isSeason
}
