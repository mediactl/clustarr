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

// Adapted from github.com/cyruzin/golang-tmdb v1.9.4 tv.go and results.go
// (MIT, Copyright (c) 2019 Cyro Dubeux; LICENSE in this directory): the
// TV details request and the one sub-resource the caller appends to it.

package rawtmdb

import "fmt"

// TVDetails is a TV show's primary information, with the keywords filled
// in beside it when append_to_response names them.
type TVDetails struct {
	BackdropPath        string              `json:"backdrop_path"`
	CreatedBy           []CreatedBy         `json:"created_by"`
	EpisodeRunTime      []int               `json:"episode_run_time"`
	FirstAirDate        string              `json:"first_air_date"`
	Genres              []Genre             `json:"genres"`
	Homepage            string              `json:"homepage"`
	ID                  int64               `json:"id"`
	InProduction        bool                `json:"in_production"`
	Languages           []string            `json:"languages"`
	LastAirDate         string              `json:"last_air_date"`
	Name                string              `json:"name"`
	LastEpisodeToAir    LastEpisodeToAir    `json:"last_episode_to_air"`
	NextEpisodeToAir    NextEpisodeToAir    `json:"next_episode_to_air"`
	Networks            []Network           `json:"networks"`
	NumberOfEpisodes    int                 `json:"number_of_episodes"`
	NumberOfSeasons     int                 `json:"number_of_seasons"`
	OriginCountry       []string            `json:"origin_country"`
	OriginalLanguage    string              `json:"original_language"`
	OriginalName        string              `json:"original_name"`
	Overview            string              `json:"overview"`
	Popularity          float32             `json:"popularity"`
	PosterPath          string              `json:"poster_path"`
	ProductionCompanies []ProductionCompany `json:"production_companies"`
	ProductionCountries []ProductionCountry `json:"production_countries"`
	Seasons             []Season            `json:"seasons"`
	Status              string              `json:"status"`
	Tagline             string              `json:"tagline"`
	Type                string              `json:"type"`
	VoteMetrics
	*TVKeywordsAppend
	// A tv record's images in append_to_response have a movie's shape.
	*MovieImagesAppend
	*TVContentRatingsAppend
	*TVRecommendationsAppend
}

// TVRecommendationsAppend is recommendations in append_to_response: the
// shows TMDB recommends beside this one, its first page.
type TVRecommendationsAppend struct {
	Recommendations *struct {
		Results []struct {
			ID           int64  `json:"id"`
			Name         string `json:"name"`
			FirstAirDate string `json:"first_air_date"`
			PosterPath   string `json:"poster_path"`
		} `json:"results"`
	} `json:"recommendations,omitempty"`
}

// TVContentRatingsAppend is content_ratings in append_to_response: the
// show's age rating in each country that has one.
type TVContentRatingsAppend struct {
	ContentRatings struct {
		Results []struct {
			Iso3166_1 string `json:"iso_3166_1"`
			Rating    string `json:"rating"`
		} `json:"results"`
	} `json:"content_ratings"`
}

// TVKeywordsAppend is keywords in append_to_response.
type TVKeywordsAppend struct {
	Keywords struct {
		*TVKeywords
	} `json:"keywords"`
}

// TVKeywords is the keywords added to a TV show.
type TVKeywords struct {
	ID int64 `json:"id,omitempty"`
	*TVKeywordsResults
}

// TVKeywordsResults is the body of TVKeywords.
type TVKeywordsResults struct {
	Results []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"results"`
}

// GetTVDetails gets the primary information about a TV show.
//
// https://developer.themoviedb.org/reference/tv-series-details
func (c *Client) GetTVDetails(id int, urlOptions map[string]string) (*TVDetails, error) {
	tmdbURL := fmt.Sprintf("%s%s%d?api_key=%s%s", baseURL, tvURL, id, c.apiKey, c.fmtOptions(urlOptions))
	tvDetails := TVDetails{}
	if err := c.get(tmdbURL, &tvDetails); err != nil {
		return nil, err
	}
	return &tvDetails, nil
}

// TVExternalIDs are the ids other services know a TV show by. TMDB answers
// more than these; a show another service does not list has null there,
// which reads as the zero value.
type TVExternalIDs struct {
	ID     int64  `json:"id"`
	IMDbID string `json:"imdb_id"`
	TVDBID int64  `json:"tvdb_id"`
}

// GetTVExternalIDs gets the external ids of a TV show.
//
// https://developer.themoviedb.org/reference/tv-series-external-ids
func (c *Client) GetTVExternalIDs(id int, urlOptions map[string]string) (*TVExternalIDs, error) {
	tmdbURL := fmt.Sprintf("%s%s%d/external_ids?api_key=%s%s", baseURL, tvURL, id, c.apiKey, c.fmtOptions(urlOptions))
	ids := TVExternalIDs{}
	if err := c.get(tmdbURL, &ids); err != nil {
		return nil, err
	}
	return &ids, nil
}

// Videos is the videos TMDB lists for a movie or a TV show.
type Videos struct {
	ID      int64 `json:"id"`
	Results []struct {
		Iso639_1    string `json:"iso_639_1"`
		Iso3166_1   string `json:"iso_3166_1"`
		Name        string `json:"name"`
		Key         string `json:"key"`
		Site        string `json:"site"`
		Size        int    `json:"size"`
		Type        string `json:"type"`
		Official    bool   `json:"official"`
		PublishedAt string `json:"published_at"`
		ID          string `json:"id"`
	} `json:"results"`
}

// GetMovieVideos gets the videos of a movie.
//
// https://developer.themoviedb.org/reference/movie-videos
func (c *Client) GetMovieVideos(id int, urlOptions map[string]string) (*Videos, error) {
	return c.getVideos(movieURL, id, urlOptions)
}

// GetTVVideos gets the videos of a TV show.
//
// https://developer.themoviedb.org/reference/tv-series-videos
func (c *Client) GetTVVideos(id int, urlOptions map[string]string) (*Videos, error) {
	return c.getVideos(tvURL, id, urlOptions)
}

func (c *Client) getVideos(kindURL string, id int, urlOptions map[string]string) (*Videos, error) {
	tmdbURL := fmt.Sprintf("%s%s%d/videos?api_key=%s%s", baseURL, kindURL, id, c.apiKey, c.fmtOptions(urlOptions))
	videos := Videos{}
	if err := c.get(tmdbURL, &videos); err != nil {
		return nil, err
	}
	return &videos, nil
}
