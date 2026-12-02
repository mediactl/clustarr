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

package plexitems

import "regexp"

// The identifiers of clustarr's two video metadata providers: the scheme
// of the guid PMS stores for an item it matched through one, until the
// item's Plex id is known. ui/plex serves the providers under them.
const (
	MoviesIdentifier = "tv.plex.agents.custom.clustarr.movies"
	TVIdentifier     = "tv.plex.agents.custom.clustarr.tv"
)

// plexID is a Plex metadata id: 24 lowercase hex digits.
var plexID = regexp.MustCompile(`^[0-9a-f]{24}$`)

// GUIDs are the guids a Plex row of an item may carry: plex://<type>/<id>
// when the item records a well-formed Plex id, which is what the provider
// answers for it and PMS stores, then the provider's own form,
// <identifier>://<type>/<ratingKey>, which a row holds until the id is
// known and keeps when two items record one id (the provider then
// publishes it for neither). The receiver gives a guid two items name to
// one of them, so naming the Plex id here needs no check that it is
// unique.
func GUIDs(identifier, itemType, ratingKey, id string) []string {
	own := identifier + "://" + itemType + "/" + ratingKey
	if plexID.MatchString(id) {
		return []string{"plex://" + itemType + "/" + id, own}
	}
	return []string{own}
}
