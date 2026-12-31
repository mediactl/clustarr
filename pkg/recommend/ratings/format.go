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

// Package ratings is the public-dataset half of the recommendation engine
// (ADR-0034, design section 6.1): the datasets it knows, their download,
// and the compact object a trainer streams.
//
// # The compact object
//
// For each person, their titles as TMDB ids with the rating and the day,
// in time order. Fixed integers are little-endian; "uvarint" is
// encoding/binary's.
//
//	header, 64 bytes
//	    magic      4 bytes    "CRRT"
//	    version    uint32     1
//	    dataset    32 bytes   the dataset's name, zero-padded
//	    people     uint32     person records in the body
//	    lastDay    int32      the latest day of any rating, days since 1970-01-01 UTC
//	    ratings    uint64     ratings in the body
//	    bodyBytes  uint64     length of the body
//	body: people records, in ascending id order
//	    id         uvarint    less the previous person's id (the first: less 0); never 0
//	    count      uvarint    ratings that follow; never 0
//	    then count ratings, in time order (the same second: by TMDB id)
//	        tmdb   uvarint    the title's TMDB id
//	        byte              high 4 bits: half stars, 1 to 10;
//	                          low 4 bits: days since this person's previous
//	                          rating (the first: since 1970-01-01), 0 to 14,
//	                          or 15 to say the rest follows
//	        rest   uvarint    only after 15: the days less 15
//
// Only the day is kept, but the order within a day is the order the person
// rated in. Nothing is compressed.
package ratings

const (
	magic      = "CRRT"
	version    = 1
	headerSize = 64
	nameSize   = 32

	// deltaEscape is the low nibble that says a uvarint holds the rest of
	// the day delta.
	deltaEscape = 15
	// maxStars is five stars in half stars.
	maxStars = 10
	// maxPersonRatings bounds what one person may hold, so that a damaged
	// count or a hostile file cannot ask for any amount of memory.
	maxPersonRatings = 1 << 20

	secondsPerDay = 86400
)

// Rating is one person's rating of one title.
type Rating struct {
	// TMDB is the title's TMDB id.
	TMDB int32
	// Day is the day of the rating, days since 1970-01-01 UTC.
	Day int32
	// Stars is the rating in half stars, 1 (half a star) to 10 (five).
	Stars uint8
}
