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

package plexpush

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// ActivityPath is the route that answers what each account played, marked
// and rated, out of Plex's own tables (the recommender design, 2026-12-16,
// §8): GET, ?after=<cursor>&account=<id on the server>&limit=<rows of each
// kind>. It is the one thing read from the receiver, and it is Plex's
// data, never the library's.
const ActivityPath = "/api/v1/activity"

// ActivityMaxLimit is the most rows of each kind a page answers.
const ActivityMaxLimit = 5000

// The item types an activity row names.
const (
	ActivityTypeMovie   = "movie"
	ActivityTypeShow    = "show"
	ActivityTypeSeason  = "season"
	ActivityTypeEpisode = "episode"
)

// ActivityView is one play or mark.
type ActivityView struct {
	ID int64 `json:"id"`
	// Account is the account's id on the server: 1 is the owner, anyone
	// else their plex.tv id.
	Account int64 `json:"account"`
	// GUID is the item's, plex://movie/<id> or plex://episode/<id>, a
	// film's edition after it; Type says which.
	GUID string `json:"guid"`
	Type string `json:"type"`
	// Show is an episode's show's guid, "" when Plex no longer holds the
	// episode; Season and Episode its numbers, -1 when unknown.
	Show    string `json:"show,omitempty"`
	Season  int32  `json:"season"`
	Episode int32  `json:"episode"`
	// ViewedAt is in seconds since the epoch.
	ViewedAt int64 `json:"viewedAt"`
	// Marked is a title marked as watched, not played.
	Marked bool `json:"marked,omitempty"`
}

// ActivitySetting is one account's standing with one item.
type ActivitySetting struct {
	Account int64  `json:"account"`
	GUID    string `json:"guid"`
	Type    string `json:"type"`
	// Show, Season and Episode are an episode's, as a view's; a season's
	// Show is its show.
	Show    string `json:"show,omitempty"`
	Season  int32  `json:"season"`
	Episode int32  `json:"episode"`
	// Rating is the account's own, 0 to 10; nil when it gave none.
	Rating  *float64 `json:"rating,omitempty"`
	RatedAt int64    `json:"ratedAt,omitempty"`
	// ViewOffset is where it stopped and Duration the item's length, both
	// in milliseconds; ViewCount how often it played it through.
	ViewOffset   int64 `json:"viewOffset,omitempty"`
	Duration     int64 `json:"duration,omitempty"`
	ViewCount    int32 `json:"viewCount,omitempty"`
	LastViewedAt int64 `json:"lastViewedAt,omitempty"`
	ChangedAt    int64 `json:"changedAt"`
}

// ActivitySeason is how many episodes with a file Plex holds of a season,
// and when the first of them was added, in seconds; 0 when Plex does not say.
type ActivitySeason struct {
	Season   int32 `json:"season"`
	Episodes int32 `json:"episodes"`
	AddedAt  int64 `json:"addedAt,omitempty"`
}

// ActivityShow is what Plex holds of a show a page names.
type ActivityShow struct {
	GUID    string           `json:"guid"`
	Seasons []ActivitySeason `json:"seasons"`
}

// ActivityPage is one read.
type ActivityPage struct {
	// Cursor is where the next read starts.
	Cursor   string            `json:"cursor"`
	Views    []ActivityView    `json:"views"`
	Settings []ActivitySetting `json:"settings"`
	Shows    []ActivityShow    `json:"shows"`
	// More says a table had more rows than the limit: read again.
	More bool `json:"more,omitempty"`
}

// Activity reads the page after the cursor ("" is the start): at most
// limit rows of each kind, for account alone when it is not 0.
func (c *Client) Activity(ctx context.Context, after string, account int64, limit int) (ActivityPage, error) {
	q := url.Values{}
	if after != "" {
		q.Set("after", after)
	}
	if account > 0 {
		q.Set("account", strconv.FormatInt(account, 10))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(min(limit, ActivityMaxLimit)))
	}
	p := ActivityPath
	if len(q) > 0 {
		p += "?" + q.Encode()
	}
	var out ActivityPage
	err := c.doAt(ctx, "plexpush.Activity", http.MethodGet, p, nil, &out)
	return out, err
}
