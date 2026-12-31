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

// The recommendation engine's movies (test/e2e/recommend_list_test.go and
// recommend_leads_test.go): fixture-owned ids CrowdFirst to CrowdLast,
// answered from no file. Each is unalike every other movie of the stub, so
// that only what invented people like together ties one to another, and the
// votes, rating and year are what a scenario needs of it. CrowdNewer alone is
// alike a family's: it is a late film of the first. The quiet ones are alike
// one another.
const (
	CrowdFirst = 900300

	// Leads of one taste: films no scenario's library holds. The first is
	// rated under the bar a wanted film must reach and the second has too
	// few votes for its rating to be read; the others are good.
	CrowdPoor     = CrowdFirst
	CrowdUnvoted  = CrowdFirst + 1
	CrowdGood     = CrowdFirst + 2
	CrowdAlsoGood = CrowdFirst + 3
	CrowdFaint    = CrowdFirst + 4

	// CrowdManyFirst and the CrowdMany-1 after it are the leads of a second
	// taste, all good.
	CrowdManyFirst = CrowdFirst + 5
	CrowdMany      = 8

	// CrowdQuietFirst and the CrowdQuiet-1 after it are films a library
	// holds that no public rating names, with hardly a vote. They are alike
	// one another.
	CrowdQuietFirst = CrowdManyFirst + CrowdMany
	CrowdQuiet      = 5

	// CrowdNewer is a film of CrowdNewerYear, after the ratings dataset's
	// last day, with hardly a vote.
	CrowdNewer     = CrowdQuietFirst + CrowdQuiet
	CrowdNewerYear = 2025

	CrowdLast = CrowdNewer
)

// crowdFacts are a movie's year, rating and votes.
func crowdFacts(id int64) (year int, rating float64, votes int) {
	switch {
	case id == CrowdPoor:
		return 2001, 5.9, 5000
	case id == CrowdUnvoted:
		return 2002, 9.5, 40
	case id == CrowdNewer:
		return CrowdNewerYear, 7, 3
	case id >= CrowdQuietFirst:
		return 2010 + int(id-CrowdQuietFirst), 7, 5
	default:
		return 2003 + int(id-CrowdFirst), 8, 5000
	}
}

// CrowdTitle is the title of the movie id, "" for an id outside CrowdFirst to
// CrowdLast.
func CrowdTitle(id int64) string {
	if id < CrowdFirst || id > CrowdLast {
		return ""
	}
	return fmt.Sprintf("Crowd Fixture %02d", id-CrowdFirst+1)
}

// CrowdYear is the year of the movie id, 0 for an id outside the range.
func CrowdYear(id int64) int {
	if CrowdTitle(id) == "" {
		return 0
	}
	year, _, _ := crowdFacts(id)
	return year
}

// serveCrowd answers GET /movie/{id} for a movie of the range in the shape
// serveFamily answers in.
func serveCrowd(fallback http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || CrowdTitle(id) == "" {
			fallback(w, r)
			return
		}
		n := int(id - CrowdFirst)
		title := CrowdTitle(id)
		year, rating, votes := crowdFacts(id)
		date := fmt.Sprintf("%d-03-01", year)
		type named struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		}
		type role struct {
			ID        int    `json:"id"`
			Name      string `json:"name"`
			Character string `json:"character"`
			Order     int    `json:"order"`
		}
		genres := []genre{{99, "Documentary"}}
		keywords := []named{{ID: 9000 + n, Name: fmt.Sprintf("fixture subject %d", n)}}
		cast := []role{{ID: 9100 + n, Name: fmt.Sprintf("Subject Fixture %02d", n), Character: "Self"}}
		director := named{ID: 9200 + n, Name: fmt.Sprintf("Director Fixture %02d", n)}
		if id >= CrowdQuietFirst && id < CrowdQuietFirst+CrowdQuiet {
			// Alike one another and nothing else: who liked some of them has
			// a reason for the rest, which is what a title needs to be picked
			// for a person the crowd says nothing for.
			for k, name := range []string{"field recording", "oral history", "archive footage"} {
				keywords = append(keywords, named{ID: 9300 + k, Name: name})
			}
			director = named{ID: 9310, Name: "Quiet Fixture"}
		}
		if id == CrowdNewer {
			f := families[0]
			genres, keywords, cast = f.genres, nil, nil
			for k, name := range f.keywords {
				keywords = append(keywords, named{ID: 7000 + k, Name: name})
			}
			for k, name := range f.cast {
				cast = append(cast, role{ID: 5000 + k, Name: name, Character: "Lead", Order: k})
			}
			director = named{ID: 4000, Name: f.director}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"recommendations": map[string]any{"page": 1, "results": []any{}, "total_pages": 1, "total_results": 0},
			"id":              id, "title": title, "original_title": title, "original_language": "en",
			"overview":     "A fixture-owned movie which exists only inside the Clustarr end-to-end suite.",
			"release_date": date, "runtime": 90 + n, "status": "Released",
			"vote_average": rating, "vote_count": votes,
			"genres": genres, "belongs_to_collection": nil,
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
				"crew": []any{map[string]any{"id": director.ID, "name": director.Name, "job": "Director", "department": "Directing"}},
			},
		})
	}
}
