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

package recommend

import (
	"strconv"
	"time"
)

// TitleID is a title's one id in every record, resource, tool argument and
// answer of the recommender (the recommender design, 2026-12-16, §6.4): a
// letter for its kind and its TMDB id, "m603", "s1396". A series is keyed
// by TheTVDB in the library; the id here is still TMDB's, through the id
// the metadata gateway maps.
func TitleID(kind Kind, tmdb int64) string {
	if tmdb <= 0 {
		return ""
	}
	letter := "m"
	if kind == KindSeries {
		letter = "s"
	}
	return letter + strconv.FormatInt(tmdb, 10)
}

// ParseTitleID is TitleID's inverse; false for anything else.
func ParseTitleID(id string) (Kind, int64, bool) {
	if len(id) < 2 {
		return "", 0, false
	}
	var kind Kind
	switch id[0] {
	case 'm':
		kind = KindMovie
	case 's':
		kind = KindSeries
	default:
		return "", 0, false
	}
	n, err := strconv.ParseInt(id[1:], 10, 64)
	if err != nil || n <= 0 {
		return "", 0, false
	}
	return kind, n, true
}

// CatalogKey is a title's key in clustarr-recommend-catalog.
func CatalogKey(kind Kind, tmdb int64) string {
	return string(kind) + "." + strconv.FormatInt(tmdb, 10)
}

// Title is one title as the recommender knows it: an entry of
// clustarr-recommend-catalog, which the manager writes from the library
// and the item's extended document, or a provider's document for a title
// the server lacks, in the same shape (§6.2). It is everything likeness
// (§5.2), the rows and the model's item resource are built from.
type Title struct {
	ID     string `json:"id"`
	Kind   Kind   `json:"kind"`
	TmdbID int64  `json:"tmdbID"`
	TvdbID int64  `json:"tvdbID,omitempty"`
	ImdbID string `json:"imdbID,omitempty"`
	Title  string `json:"title"`
	Year   int32  `json:"year,omitempty"`

	Genres   []string `json:"genres,omitempty"`
	Keywords []string `json:"keywords,omitempty"`
	// Directors are a film's directors or a series' creators.
	Directors []string `json:"directors,omitempty"`
	// Cast is the leading cast, at most 8.
	Cast []string `json:"cast,omitempty"`
	// Franchise is the name of the collection the provider files it under
	// ("The Matrix Collection"), "" for none.
	Franchise string `json:"franchise,omitempty"`
	// Similar are the TitleIDs the provider lists beside it, in the
	// provider's order, on the server or not.
	Similar []string `json:"similar,omitempty"`
	// Runtime is in minutes: a film's, or a series' usual episode.
	Runtime       int32    `json:"runtime,omitempty"`
	Certification string   `json:"certification,omitempty"`
	Language      string   `json:"language,omitempty"`
	Countries     []string `json:"countries,omitempty"`
	// Rating is the community's, 0 to 10, with the votes behind it.
	Rating  float64 `json:"rating,omitempty"`
	Votes   int64   `json:"votes,omitempty"`
	Summary string  `json:"summary,omitempty"`
	Tagline string  `json:"tagline,omitempty"`
	Poster  string  `json:"poster,omitempty"`

	// OnServer and what follows describe the copy the library holds; they
	// are zero for a title the server lacks.
	OnServer bool `json:"onServer,omitempty"`
	// Name is the library item's name, which a PlexCollection's member
	// names it by.
	Name string `json:"name,omitempty"`
	// Section is the Plex library the title is in, as a PlexCollection's
	// spec.library names it.
	Section    string    `json:"section,omitempty"`
	AddedAt    time.Time `json:"addedAt,omitzero"`
	Resolution string    `json:"resolution,omitempty"`
	Audio      []string  `json:"audio,omitempty"`
	Subtitles  []string  `json:"subtitles,omitempty"`

	// Seasons and Episodes are what the library holds of a series, and
	// Status the provider's ("ended", "continuing").
	Seasons  int32  `json:"seasons,omitempty"`
	Episodes int32  `json:"episodes,omitempty"`
	Status   string `json:"status,omitempty"`
}
