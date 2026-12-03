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

package tables

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
)

// Reader reads the rows a page at a time: the data service's.
type Reader struct{ db *sql.DB }

// NewReader reads through db.
func NewReader(db *sql.DB) *Reader { return &Reader{db: db} }

// Source is what one kind of a provider's rows was made from.
type Source struct {
	Kind, Digest, Account string
	FetchedAt             time.Time
	RowCount              int
}

// Sources are p's sources by kind.
func (r *Reader) Sources(ctx context.Context, p Provider) (map[string]Source, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT kind, digest, account, fetched_at, row_count FROM livetv.source WHERE namespace = $1 AND provider = $2`,
		p.Namespace, p.Name)
	if err != nil {
		return nil, fmt.Errorf("livetv tables: sources of %s/%s: %w", p.Namespace, p.Name, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]Source{}
	for rows.Next() {
		var s Source
		var at sql.NullTime
		if err := rows.Scan(&s.Kind, &s.Digest, &s.Account, &at, &s.RowCount); err != nil {
			return nil, fmt.Errorf("livetv tables: sources of %s/%s: %w", p.Namespace, p.Name, err)
		}
		s.FetchedAt = at.Time
		out[s.Kind] = s
	}
	return out, rows.Err()
}

const entryColumns = `key, name, grp, tvg_id, guide_id, tvg_name, logo, url, user_agent`

func scanEntry(rows *sql.Rows) (livetvstore.PlaylistEntry, error) {
	var e livetvstore.PlaylistEntry
	err := rows.Scan(&e.Key, &e.Name, &e.Group, &e.TvgID, &e.GuideID, &e.TvgName, &e.Logo, &e.URL, &e.UserAgent)
	return e, err
}

// likePattern is s as a LIKE pattern's literal, lower-cased.
func likePattern(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(s))
}

// PlaylistPage is a page of p's playlist by name: of one group when group
// is set, of the entries whose name holds query when query is set; and how
// many entries match.
func (r *Reader) PlaylistPage(ctx context.Context, p Provider, group, query string, limit, offset int) ([]livetvstore.PlaylistEntry, int, error) {
	where := `namespace = $1 AND provider = $2 AND ($3 = '' OR grp = $3) AND ($4 = '' OR lower(name) LIKE '%' || $4 || '%')`
	args := []any{p.Namespace, p.Name, group, likePattern(query)}
	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM livetv.playlist_entry WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("livetv tables: playlist of %s/%s: %w", p.Namespace, p.Name, err)
	}
	rows, err := r.db.QueryContext(ctx, `SELECT `+entryColumns+` FROM livetv.playlist_entry WHERE `+where+
		` ORDER BY lower(name), key LIMIT $5 OFFSET $6`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("livetv tables: playlist of %s/%s: %w", p.Namespace, p.Name, err)
	}
	defer func() { _ = rows.Close() }()
	var out []livetvstore.PlaylistEntry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("livetv tables: playlist of %s/%s: %w", p.Namespace, p.Name, err)
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// Group is one of a playlist's groups and how many entries it holds.
type Group struct {
	Name    string
	Entries int
}

// PlaylistGroups are p's playlist's groups by name.
func (r *Reader) PlaylistGroups(ctx context.Context, p Provider) ([]Group, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT grp, count(*) FROM livetv.playlist_entry WHERE namespace = $1 AND provider = $2 GROUP BY grp ORDER BY grp`,
		p.Namespace, p.Name)
	if err != nil {
		return nil, fmt.Errorf("livetv tables: groups of %s/%s: %w", p.Namespace, p.Name, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Group
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.Name, &g.Entries); err != nil {
			return nil, fmt.Errorf("livetv tables: groups of %s/%s: %w", p.Namespace, p.Name, err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// PlaylistEntries are the entries of p's playlist keys name, by key; a key
// the playlist does not hold is left out.
func (r *Reader) PlaylistEntries(ctx context.Context, p Provider, keys []string) (map[string]livetvstore.PlaylistEntry, error) {
	out := map[string]livetvstore.PlaylistEntry{}
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx, `SELECT `+entryColumns+` FROM livetv.playlist_entry WHERE namespace = $1 AND provider = $2 AND key = ANY($3)`,
		p.Namespace, p.Name, keys)
	if err != nil {
		return nil, fmt.Errorf("livetv tables: entries of %s/%s: %w", p.Namespace, p.Name, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, fmt.Errorf("livetv tables: entries of %s/%s: %w", p.Namespace, p.Name, err)
		}
		out[e.Key] = e
	}
	return out, rows.Err()
}

// GuideChannels are p's guide channels whose name or id holds query, the
// closest first -- the name equal, then starting with it, then holding it
// each by name; every channel by name when query is empty; at most limit.
func (r *Reader) GuideChannels(ctx context.Context, p Provider, query string, limit int) ([]livetvstore.GuideChannel, error) {
	q := likePattern(strings.TrimSpace(query))
	rows, err := r.db.QueryContext(ctx, `
SELECT id, display_name, icon FROM livetv.guide_channel
WHERE namespace = $1 AND provider = $2 AND ($3 = '' OR lower(display_name) LIKE '%' || $3 || '%' OR lower(id) LIKE '%' || $3 || '%')
ORDER BY (lower(display_name) = $3) DESC, (lower(display_name) LIKE $3 || '%') DESC, lower(display_name), id
LIMIT $4`, p.Namespace, p.Name, q, limit)
	if err != nil {
		return nil, fmt.Errorf("livetv tables: guide channels of %s/%s: %w", p.Namespace, p.Name, err)
	}
	defer func() { _ = rows.Close() }()
	var out []livetvstore.GuideChannel
	for rows.Next() {
		var c livetvstore.GuideChannel
		if err := rows.Scan(&c.ID, &c.DisplayName, &c.Icon); err != nil {
			return nil, fmt.Errorf("livetv tables: guide channels of %s/%s: %w", p.Namespace, p.Name, err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Window is a page of a guide: its channels in the guide's order, how many
// it holds, and the programmes of the page's channels that overlap the
// window, by channel then start.
type Window struct {
	Channels   []livetvstore.IndexChannel
	Total      int
	Programmes []livetvstore.IndexProgramme
}

// GuideWindow is p's guide's channels offset to offset+limit and their
// programmes overlapping [from, to).
func (r *Reader) GuideWindow(ctx context.Context, p Provider, from, to time.Time, limit, offset int) (Window, error) {
	var w Window
	if err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM livetv.guide_number WHERE namespace = $1 AND provider = $2`,
		p.Namespace, p.Name).Scan(&w.Total); err != nil {
		return w, fmt.Errorf("livetv tables: guide of %s/%s: %w", p.Namespace, p.Name, err)
	}
	rows, err := r.db.QueryContext(ctx, `SELECT number, name, logo FROM livetv.guide_number WHERE namespace = $1 AND provider = $2 ORDER BY ord LIMIT $3 OFFSET $4`,
		p.Namespace, p.Name, limit, offset)
	if err != nil {
		return w, fmt.Errorf("livetv tables: guide of %s/%s: %w", p.Namespace, p.Name, err)
	}
	var numbers []string
	for rows.Next() {
		var c livetvstore.IndexChannel
		if err := rows.Scan(&c.Number, &c.Name, &c.Logo); err != nil {
			_ = rows.Close()
			return w, fmt.Errorf("livetv tables: guide of %s/%s: %w", p.Namespace, p.Name, err)
		}
		w.Channels = append(w.Channels, c)
		numbers = append(numbers, c.Number)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil || len(numbers) == 0 {
		return w, err
	}
	prows, err := r.db.QueryContext(ctx, `
SELECT channel, start, stop, title, sub_title, descr, episode, image, poster, backdrop, still, plex_guid, array_to_json(categories)::text, live, new
FROM livetv.programme
WHERE namespace = $1 AND provider = $2 AND channel = ANY($3) AND start < $5 AND stop > $4
ORDER BY channel, start`, p.Namespace, p.Name, numbers, from, to)
	if err != nil {
		return w, fmt.Errorf("livetv tables: programmes of %s/%s: %w", p.Namespace, p.Name, err)
	}
	defer func() { _ = prows.Close() }()
	for prows.Next() {
		var pr livetvstore.IndexProgramme
		var cats string
		if err := prows.Scan(&pr.Channel, &pr.Start, &pr.Stop, &pr.Title, &pr.SubTitle, &pr.Desc, &pr.Episode,
			&pr.Image, &pr.Poster, &pr.Backdrop, &pr.Still, &pr.PlexGUID, &cats, &pr.Live, &pr.New); err != nil {
			return w, fmt.Errorf("livetv tables: programmes of %s/%s: %w", p.Namespace, p.Name, err)
		}
		if err := json.Unmarshal([]byte(cats), &pr.Categories); err != nil {
			return w, fmt.Errorf("livetv tables: programmes of %s/%s: %w", p.Namespace, p.Name, err)
		}
		if len(pr.Categories) == 0 {
			pr.Categories = nil
		}
		w.Programmes = append(w.Programmes, pr)
	}
	return w, prows.Err()
}
