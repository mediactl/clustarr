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

package ratings

import "time"

// MovieLens32MName is the name of the MovieLens 32M dataset.
const MovieLens32MName = "movielens-32m"

// Dataset is one public ratings dataset the engine knows how to read
// (ADR-0034, design section 6.1).
type Dataset struct {
	// Name is how the dataset is asked for, and what a compact object
	// records. At most 32 bytes.
	Name string
	// URL is where the archive is fetched.
	URL string
	// SHA256 is the archive's digest, lower-case hex.
	SHA256 string
	// Size is the archive's length in bytes.
	Size int64
	// License is a summary of the terms; the archive's README is the text.
	License string
	// Acknowledgement is the citation the terms require.
	Acknowledgement string
	// IDs says how the dataset's title ids map to TMDB's.
	IDs string
	// LastDay is the last day (UTC) the ratings cover. The dataset's own
	// README may name a local date.
	LastDay time.Time
	// RatingsFile and LinksFile are the archive's members: the ratings
	// (userId,movieId,rating,timestamp, sorted by userId) and the id map
	// (movieId,imdbId,tmdbId).
	RatingsFile string
	LinksFile   string
}

// MovieLens32M is GroupLens's MovieLens 32M release.
func MovieLens32M() Dataset {
	return Dataset{
		Name:   MovieLens32MName,
		URL:    "https://files.grouplens.org/datasets/movielens/ml-32m.zip",
		SHA256: "e4a68655d7386b8f95f2f2424b2ff975dfdd15ffd59e0d864a14dca43e99d6ee",
		Size:   238950008,
		License: "Research use. No commercial or revenue-bearing use without GroupLens's permission. " +
			"Redistribution, transformed or not, only under the same terms. " +
			"Acknowledgement required. No claim of endorsement by the University of Minnesota or GroupLens.",
		Acknowledgement: "F. Maxwell Harper and Joseph A. Konstan. 2015. The MovieLens Datasets: History and Context. " +
			"ACM Transactions on Interactive Intelligent Systems (TiiS) 5, 4: 19:1-19:19. https://doi.org/10.1145/2827872",
		IDs:         "links.csv maps each movieId to a tmdbId, which may be empty; a film without one is left out.",
		LastDay:     time.Date(2023, time.October, 13, 0, 0, 0, 0, time.UTC),
		RatingsFile: "ml-32m/ratings.csv",
		LinksFile:   "ml-32m/links.csv",
	}
}

// Lookup finds a dataset by name.
func Lookup(name string) (Dataset, bool) {
	if name == MovieLens32MName {
		return MovieLens32M(), true
	}
	return Dataset{}, false
}
