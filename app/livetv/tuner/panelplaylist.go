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

package tuner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	neturl "net/url"
	"strings"

	"github.com/mediactl/clustarr/pkg/iptv/m3u"
)

// maxCategoriesBytes caps the panel's live category list: STRONG8K's is
// 82 KB for 921 categories (2026-12-14).
const maxCategoriesBytes = 16 << 20

var (
	// errCategoriesTooLarge is a category list over maxCategoriesBytes.
	errCategoriesTooLarge = errors.New("the category list is over the size cap")
	// errNoPanelStreams is a stream list without a live stream.
	errNoPanelStreams = errors.New("the panel's API lists no live stream")
)

// panelRefusedPlaylist reports a get.php the panel answered with a status
// other than a refusal of the credentials. Some panels serve no M3U at all
// and answer its every request at once, whatever the client: STRONG8K
// answers HTTP 884 with an empty body (2026-12-14) while its player_api.php
// lists every live stream and its streams play.
func panelRefusedPlaylist(err error) bool {
	var se *statusError
	return errors.As(err, &se) && !credentialsRefused(err)
}

// panelStream is one entry of player_api.php's get_live_streams. Panels send
// ids as numbers or strings.
type panelStream struct {
	StreamID   json.RawMessage `json:"stream_id"`
	Name       string          `json:"name"`
	GuideID    *string         `json:"epg_channel_id"`
	Icon       *string         `json:"stream_icon"`
	CategoryID json.RawMessage `json:"category_id"`
}

// rawID is a JSON number or string id as text.
func rawID(raw json.RawMessage) string {
	return strings.Trim(strings.TrimSpace(string(raw)), `"`)
}

// fetchPanelPlaylist reads the live playlist from the panel's API: its live
// categories and its live streams, as the entries its m3u_plus would list.
// An entry's tvg-id is the stream's epg_channel_id, its group the name of
// its category, its logo the stream's icon, and its URL the panel's
// /live/<username>/<password>/<id>.ts, so its key is the one get.php's
// line would have given it. The hash is of both answers.
func (t *Tuner) fetchPanelPlaylist(ctx context.Context, cfg Config) (m3u.Playlist, string, error) {
	h := sha256.New()
	cats, err := t.fetchPanelCategories(ctx, cfg, h)
	if err != nil {
		return m3u.Playlist{}, "", err
	}
	body, err := t.get(ctx, cfg, cfg.AccountURL()+"&action=get_live_streams")
	if err != nil {
		return m3u.Playlist{}, "", err
	}
	defer func() { _ = body.Close() }()
	lr := &io.LimitedReader{R: body, N: maxStreamsBytes + 1}
	dec := json.NewDecoder(io.TeeReader(lr, h))
	if tok, err := dec.Token(); err != nil {
		return m3u.Playlist{}, "", fmt.Errorf("read the stream list: %w", err)
	} else if tok != json.Delim('[') {
		return m3u.Playlist{}, "", errors.New("the stream list is not a JSON array")
	}
	live := cfg.Server + "/live/" + neturl.PathEscape(cfg.Username) + "/" + neturl.PathEscape(cfg.Password) + "/"
	var entries []m3u.Entry
	for dec.More() {
		var s panelStream
		if err := dec.Decode(&s); err != nil {
			if lr.N <= 0 {
				return m3u.Playlist{}, "", errStreamsTooLarge
			}
			return m3u.Playlist{}, "", fmt.Errorf("read the stream list: %w", err)
		}
		id := rawID(s.StreamID)
		if id == "" {
			continue
		}
		e := m3u.Entry{
			Name:    strings.TrimSpace(s.Name),
			TvgName: strings.TrimSpace(s.Name),
			Group:   cats[rawID(s.CategoryID)],
			URL:     live + neturl.PathEscape(id) + ".ts",
		}
		if s.GuideID != nil {
			e.TvgID = strings.TrimSpace(*s.GuideID)
		}
		if s.Icon != nil {
			e.Logo = strings.TrimSpace(*s.Icon)
		}
		entries = append(entries, e)
	}
	if lr.N <= 0 {
		return m3u.Playlist{}, "", errStreamsTooLarge
	}
	if len(entries) == 0 {
		// A panel down or in maintenance may answer an empty list: no
		// playlist, rather than a provider without channels.
		return m3u.Playlist{}, "", errNoPanelStreams
	}
	pl, err := m3u.FromEntries(entries)
	if err != nil {
		return m3u.Playlist{}, "", err
	}
	return pl, hex.EncodeToString(h.Sum(nil)), nil
}

// fetchPanelCategories reads player_api.php's get_live_categories: each
// category's name by its id.
func (t *Tuner) fetchPanelCategories(ctx context.Context, cfg Config, h hash.Hash) (map[string]string, error) {
	body, err := t.get(ctx, cfg, cfg.AccountURL()+"&action=get_live_categories")
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	lr := &io.LimitedReader{R: body, N: maxCategoriesBytes + 1}
	raw, err := io.ReadAll(io.TeeReader(lr, h))
	if err != nil {
		return nil, fmt.Errorf("read the category list: %w", err)
	}
	if lr.N <= 0 {
		return nil, errCategoriesTooLarge
	}
	var list []struct {
		ID   json.RawMessage `json:"category_id"`
		Name string          `json:"category_name"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("read the category list: %w", err)
	}
	out := make(map[string]string, len(list))
	for _, c := range list {
		if id := rawID(c.ID); id != "" {
			out[id] = strings.TrimSpace(c.Name)
		}
	}
	return out, nil
}
