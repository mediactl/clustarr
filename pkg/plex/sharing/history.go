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

package sharing

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// View is one play in the server's watch history: who watched what, when.
// RatingKey is the movie's or the episode's; ShowKey is an episode's
// show's, which a recommendation goes by.
type View struct {
	Account   int64
	RatingKey string
	ShowKey   string
	Type      string
	Title     string
	ShowTitle string
	ViewedAt  time.Time
}

// Item is one library item's ids at its providers, read from its Guid
// list ("tmdb://603" is Source tmdb, ID 603).
type Item struct {
	RatingKey string
	Type      string
	Title     string
	Year      int32
	Guids     map[string]string
}

type historyContainer struct {
	MediaContainer struct {
		Metadata []struct {
			AccountID        int64  `json:"accountID"`
			RatingKey        string `json:"ratingKey"`
			GrandparentKey   string `json:"grandparentKey"`
			Type             string `json:"type"`
			Title            string `json:"title"`
			GrandparentTitle string `json:"grandparentTitle"`
			ViewedAt         int64  `json:"viewedAt"`
		} `json:"Metadata"`
	} `json:"MediaContainer"`
}

type metadataContainer struct {
	MediaContainer struct {
		Metadata []struct {
			RatingKey string `json:"ratingKey"`
			Type      string `json:"type"`
			Title     string `json:"title"`
			Year      int32  `json:"year"`
			// PlexGUID is Plex's own guid ("plex://movie/..."). It is named
			// so the key "guid" lands here: encoding/json matches names
			// without case when no field matches exactly, and Plex sends
			// both "guid" (a string) and "Guid" (the provider ids).
			PlexGUID string `json:"guid"`
			Guid     []struct {
				ID string `json:"id"`
			} `json:"Guid"`
		} `json:"Metadata"`
	} `json:"MediaContainer"`
}

// MaxHistory caps one History read.
const MaxHistory = 5000

// History reads the server's watch history of every account since since,
// newest first, at most limit views (at most MaxHistory).
func (s *Server) History(ctx context.Context, since time.Time, limit int) ([]View, error) {
	if limit <= 0 || limit > MaxHistory {
		limit = MaxHistory
	}
	q := url.Values{}
	q.Set("sort", "viewedAt:desc")
	q.Set("X-Plex-Container-Start", "0")
	q.Set("X-Plex-Container-Size", strconv.Itoa(limit))
	if !since.IsZero() {
		q.Set("viewedAt>", strconv.FormatInt(since.Unix(), 10))
	}
	var c historyContainer
	if err := s.get(ctx, "/status/sessions/history/all?"+q.Encode(), &c); err != nil {
		return nil, err
	}
	out := make([]View, 0, len(c.MediaContainer.Metadata))
	for _, m := range c.MediaContainer.Metadata {
		at := time.Unix(m.ViewedAt, 0)
		if m.RatingKey == "" || (!since.IsZero() && at.Before(since)) {
			continue
		}
		out = append(out, View{
			Account:   m.AccountID,
			RatingKey: m.RatingKey,
			ShowKey:   ratingKeyOf(m.GrandparentKey),
			Type:      m.Type,
			Title:     m.Title,
			ShowTitle: m.GrandparentTitle,
			ViewedAt:  at,
		})
	}
	return out, nil
}

type watchedContainer struct {
	MediaContainer struct {
		Metadata []struct {
			RatingKey            string `json:"ratingKey"`
			GrandparentRatingKey string `json:"grandparentRatingKey"`
			Type                 string `json:"type"`
			Title                string `json:"title"`
			GrandparentTitle     string `json:"grandparentTitle"`
			LastViewedAt         int64  `json:"lastViewedAt"`
		} `json:"Metadata"`
	} `json:"MediaContainer"`
}

// watchedPage is how many items one Watched request asks a section for.
const watchedPage = 200

// Watched reads what the token's own account has watched in every movie
// and show section, last viewed since since: each watched movie and
// episode, as a View with no Account, at most limit (at most MaxHistory).
// It is what History leaves out: Plex writes a title marked as watched to
// the history with a view type /status/sessions/history/all does not
// answer (talos, 2026-12-16: Brazil, marked watched, was missing from the
// history and present here), and Plex answers it only for the token's
// account.
func (s *Server) Watched(ctx context.Context, since time.Time, limit int) ([]View, error) {
	if limit <= 0 || limit > MaxHistory {
		limit = MaxHistory
	}
	var c container
	if err := s.get(ctx, "/library/sections", &c); err != nil {
		return nil, err
	}
	var out []View
	for _, d := range c.MediaContainer.Directory {
		var typ string
		switch d.Type {
		case "movie":
			typ = "1"
		case "show":
			typ = "4"
		default:
			continue
		}
		for start := 0; len(out) < limit; start += watchedPage {
			q := url.Values{}
			q.Set("type", typ)
			q.Set("unwatched", "0")
			q.Set("sort", "lastViewedAt:desc")
			if !since.IsZero() {
				q.Set("lastViewedAt>>", strconv.FormatInt(since.Unix(), 10))
			}
			q.Set("X-Plex-Container-Start", strconv.Itoa(start))
			q.Set("X-Plex-Container-Size", strconv.Itoa(min(watchedPage, limit-len(out))))
			var w watchedContainer
			if err := s.get(ctx, "/library/sections/"+url.PathEscape(d.Key)+"/all?"+q.Encode(), &w); err != nil {
				return nil, err
			}
			for _, m := range w.MediaContainer.Metadata {
				at := time.Unix(m.LastViewedAt, 0)
				if m.RatingKey == "" || m.LastViewedAt == 0 || (!since.IsZero() && at.Before(since)) {
					continue
				}
				out = append(out, View{
					RatingKey: m.RatingKey,
					ShowKey:   m.GrandparentRatingKey,
					Type:      m.Type,
					Title:     m.Title,
					ShowTitle: m.GrandparentTitle,
					ViewedAt:  at,
				})
			}
			if len(w.MediaContainer.Metadata) < watchedPage {
				break
			}
		}
	}
	return out, nil
}

// itemBatch is how many items one Items call asks for at once.
const itemBatch = 50

// Items reads the items of ratingKeys with their provider ids, asking for
// itemBatch at once. An item the server no longer holds is left out.
func (s *Server) Items(ctx context.Context, ratingKeys []string) ([]Item, error) {
	var out []Item
	for start := 0; start < len(ratingKeys); start += itemBatch {
		batch := ratingKeys[start:min(start+itemBatch, len(ratingKeys))]
		esc := make([]string, len(batch))
		for i, k := range batch {
			esc[i] = url.PathEscape(k)
		}
		var c metadataContainer
		if err := s.get(ctx, "/library/metadata/"+strings.Join(esc, ","), &c); err != nil {
			return nil, err
		}
		for _, m := range c.MediaContainer.Metadata {
			it := Item{RatingKey: m.RatingKey, Type: m.Type, Title: m.Title, Year: m.Year, Guids: map[string]string{}}
			for _, g := range m.Guid {
				if src, id, ok := strings.Cut(g.ID, "://"); ok && id != "" {
					it.Guids[src] = id
				}
			}
			out = append(out, it)
		}
	}
	return out, nil
}

type sectionContainer struct {
	MediaContainer struct {
		LibrarySectionTitle string `json:"librarySectionTitle"`
		Metadata            []struct {
			LibrarySectionTitle string `json:"librarySectionTitle"`
		} `json:"Metadata"`
	} `json:"MediaContainer"`
}

// Section is the title of the library section holding the item Plex knows
// by guid ("plex://movie/5d776b59ad5437001f79c6f8"), across every section;
// "" when none holds it.
func (s *Server) Section(ctx context.Context, guid string) (string, error) {
	q := url.Values{}
	q.Set("guid", guid)
	q.Set("X-Plex-Container-Start", "0")
	q.Set("X-Plex-Container-Size", "1")
	var c sectionContainer
	if err := s.get(ctx, "/library/all?"+q.Encode(), &c); err != nil {
		return "", err
	}
	if len(c.MediaContainer.Metadata) == 0 {
		return "", nil
	}
	if t := c.MediaContainer.Metadata[0].LibrarySectionTitle; t != "" {
		return t, nil
	}
	return c.MediaContainer.LibrarySectionTitle, nil
}

// ratingKeyOf is the rating key of a "/library/metadata/<key>" path.
func ratingKeyOf(key string) string {
	const prefix = "/library/metadata/"
	if !strings.HasPrefix(key, prefix) {
		return ""
	}
	return strings.TrimPrefix(key, prefix)
}
