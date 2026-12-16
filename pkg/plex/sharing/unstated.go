/*
Copyright (C) 2026 The Clustarr Authors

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

package sharing

import "strings"

// Unstated are the filters of the share, by plex.tv's key, that Settings
// cannot state whole: one that holds a key Filter has no field for, and the
// music filter when it holds content ratings (a share's music is held to
// labels alone). An update from Settings would drop what they hold, so a
// share with any is not one to declare from what plex.tv holds.
func (s *Share) Unstated() []string {
	var out []string
	for _, key := range []string{"filterMovies", "filterTelevision", "filterMusic"} {
		raw, _ := s.raw[key].(string)
		whole := true
		for part := range strings.SplitSeq(raw, "|") {
			k, val, ok := strings.Cut(part, "=")
			if strings.TrimSpace(part) == "" {
				continue
			}
			switch {
			case !ok:
				whole = false
			case val == "":
				// A key with no value holds nothing.
			case k == keyAllowRatings || k == keyExcludeRatings:
				whole = whole && key != "filterMusic"
			case k == keyAllowLabels || k == keyExcludeLabels:
			default:
				whole = false
			}
		}
		if !whole {
			out = append(out, key)
		}
	}
	return out
}
