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

import "strings"

// SeriesAnimeGenre is TheTVDB's genre for anime (19 of 150 series on the
// owner's library, 2026-10-06).
const SeriesAnimeGenre = "Anime"

// SeriesIsAnime reports whether a series' genres name it anime: TheTVDB's
// genre "Anime", case aside. It is the one rule the catalog's anime
// classification (app/catalog/controller/series.Classify) and an import
// list sorting series into its libraries (ImportList spec.libraries) both
// apply, so a series the list put in TV Shows is not found anime later.
func SeriesIsAnime(genres []string) bool {
	for _, g := range genres {
		if strings.EqualFold(strings.TrimSpace(g), SeriesAnimeGenre) {
			return true
		}
	}
	return false
}
