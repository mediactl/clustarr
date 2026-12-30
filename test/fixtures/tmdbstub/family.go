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

package tmdbstub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
)

// The recommender's movies (test/e2e/recommend_test.go): fixture-owned ids
// FamilyFirst to FamilyLast, answered from no file. A recommendation is
// chosen from titles alike to what a person watched, and a row beside Top
// picks needs six of them (rows.PanelMinNew), so the scenario needs more
// movies than anything recorded gives it, and they must be alike in what
// likeness reads: keywords, genres, people, era. The first FamilySize ids
// are one family (space films of one director and company of actors), the
// next FamilySize another (westerns of another).
const (
	FamilyFirst = 900200
	FamilySize  = 20
	FamilyLast  = FamilyFirst + 2*FamilySize - 1
	// FamilyTraits is how many keywords the members of a family have
	// between them beside the family's own: each has one (FamilyTrait).
	FamilyTraits = 4
)

// family is what the members of one family share.
type family struct {
	name     string
	genres   []genre
	keywords []string
	director string
	cast     []string
	// year is the family's first film's.
	year int
}

type genre struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

var families = []family{
	{
		name:     "Orbit",
		genres:   []genre{{878, "Science Fiction"}, {53, "Thriller"}},
		keywords: []string{"space station", "first contact", "orbital mechanics", "isolation"},
		director: "Ada Fixture",
		cast:     []string{"Mira Fixture", "Tomas Fixture", "Ines Fixture"},
		year:     2001,
	},
	{
		name:     "Valley",
		genres:   []genre{{37, "Western"}, {18, "Drama"}},
		keywords: []string{"frontier town", "cattle drive", "railroad", "revenge"},
		director: "Bo Fixture",
		cast:     []string{"Nell Fixture", "Sam Fixture", "Otis Fixture"},
		year:     1961,
	},
}

// FamilyTitle is the title of the family movie id, "" for an id outside
// FamilyFirst to FamilyLast.
func FamilyTitle(id int64) string {
	if id < FamilyFirst || id > FamilyLast {
		return ""
	}
	n := int(id - FamilyFirst)
	return fmt.Sprintf("%s Fixture %02d", families[n/FamilySize].name, n%FamilySize+1)
}

// FamilyTrait is the keyword the family movie id shares with a few of its
// family, "" for an id outside the families.
func FamilyTrait(id int64) string {
	if FamilyTitle(id) == "" {
		return ""
	}
	return fmt.Sprintf("fixture trait %d", int(id-FamilyFirst)%FamilySize%FamilyTraits)
}

// FamilyListed are the movies the provider lists beside the family movie id
// (TMDB's recommendations): the family's last two for its first, and none
// for any other. A person's wants are found among what is listed beside
// what they watched and no library row holds (the recommender's leads), and
// the scenario's library stops short of a family's last two. One movie
// alone has a list, so no two share one and the likeness of the library's
// own movies to one another is what it was without it.
func FamilyListed(id int64) []int64 {
	if FamilyTitle(id) == "" || int(id-FamilyFirst)%FamilySize != 0 {
		return nil
	}
	return []int64{id + FamilySize - 2, id + FamilySize - 1}
}

// FamilyYear is the year of the family movie id, 0 for an id outside the
// families.
func FamilyYear(id int64) int {
	if FamilyTitle(id) == "" {
		return 0
	}
	n := int(id - FamilyFirst)
	return families[n/FamilySize].year + n%FamilySize
}

// serveFamily answers GET /movie/{id} for a family movie in the shape of
// testdata/movie_900100.json, with the keywords and credits the client asks
// for in the same call (append_to_response).
func serveFamily(fallback http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || FamilyTitle(id) == "" {
			fallback(w, r)
			return
		}
		n := int(id - FamilyFirst)
		f, i := families[n/FamilySize], n%FamilySize
		title := FamilyTitle(id)
		date := fmt.Sprintf("%d-03-01", FamilyYear(id))
		type named struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		}
		keywords := make([]named, 0, len(f.keywords)+1)
		for k, name := range f.keywords {
			keywords = append(keywords, named{ID: 7000 + 100*(n/FamilySize) + k, Name: name})
		}
		// One a few members share, so some are closer than others. A
		// keyword of a member's own would count for most of it: in a
		// library this small what the whole family shares is common.
		keywords = append(keywords, named{ID: 8000 + i%FamilyTraits, Name: FamilyTrait(id)})
		type role struct {
			ID        int    `json:"id"`
			Name      string `json:"name"`
			Character string `json:"character"`
			Order     int    `json:"order"`
		}
		cast := make([]role, 0, len(f.cast)+1)
		for k, name := range f.cast {
			cast = append(cast, role{ID: 5000 + 100*(n/FamilySize) + k, Name: name, Character: "Lead", Order: k})
		}
		cast = append(cast, role{ID: 6000 + n, Name: fmt.Sprintf("Guest Fixture %02d", n), Character: "Guest", Order: len(f.cast)})
		listed := []any{}
		for _, other := range FamilyListed(id) {
			name := FamilyTitle(other)
			listed = append(listed, map[string]any{
				"id": other, "title": name, "original_title": name, "original_language": "en",
				"release_date": fmt.Sprintf("%d-03-01", FamilyYear(other)), "adult": false, "video": false,
				"vote_average": 7.0 + float64(int(other-FamilyFirst)%FamilySize%10)/10, "vote_count": 1000,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"recommendations": map[string]any{
				"page": 1, "results": listed, "total_pages": 1, "total_results": len(listed),
			},
			"id": id, "title": title, "original_title": title, "original_language": "en",
			"overview": "A fixture-owned movie of the " + f.name + " family, which exists only inside the Clustarr " +
				"end-to-end suite so that the recommender has titles alike to one another to choose from.",
			"tagline":      "One of the " + f.name + " family.",
			"release_date": date, "runtime": 100 + i, "status": "Released",
			"vote_average": 7.0 + float64(i%10)/10, "vote_count": 1000 + 10*i,
			"genres": f.genres, "belongs_to_collection": nil,
			"release_dates": map[string]any{"results": []any{map[string]any{
				"iso_3166_1": "US",
				"release_dates": []any{map[string]any{
					"type": 3, "release_date": date + "T00:00:00.000Z", "certification": "PG-13", "note": "", "iso_639_1": "en",
				}},
			}}},
			"external_ids": map[string]any{"imdb_id": fmt.Sprintf("tt9%06d", id)},
			"keywords":     map[string]any{"keywords": keywords},
			"credits": map[string]any{
				"cast": cast,
				"crew": []any{map[string]any{
					"id": 4000 + n/FamilySize, "name": f.director, "job": "Director", "department": "Directing",
				}},
			},
		})
	}
}
