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

// Package watch says how often an import list's source is asked whether it
// changed. The import agent keeps to it and the ui's card says it.
package watch

import (
	"time"

	"github.com/mediactl/clustarr/pkg/importlist/custom"
)

const (
	// DefaultInterval is how often the watchlists of a Plex list, or a Plex
	// watchlist's feed, with no spec.refreshInterval are asked after (owner,
	// 2026-12-31: "every couple of minutes maybe"). An unchanged one costs a
	// request answered with no body.
	DefaultInterval = 2 * time.Minute
	// MinInterval is the shortest a spec.refreshInterval may be (owner,
	// 2026-12-31: "minimum poll should be 15s"). The CRD refuses a shorter
	// one; this holds for a list written before it did.
	MinInterval = 15 * time.Second
)

// PlexInterval is how often a plex list whose spec.refreshInterval is asked
// (0 for unset) is asked after.
func PlexInterval(asked time.Duration) time.Duration {
	if asked > 0 {
		return max(asked, MinInterval)
	}
	return DefaultInterval
}

// CustomInterval is PlexInterval for a custom list of feed: 0, not watched,
// for one with no interval whose feed is not a Plex watchlist's.
func CustomInterval(feed string, asked time.Duration) time.Duration {
	if asked <= 0 && !custom.IsPlexFeed(feed) {
		return 0
	}
	return PlexInterval(asked)
}
