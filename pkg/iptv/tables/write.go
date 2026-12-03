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
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
)

// Provider names an IPTV provider: its namespace and name.
type Provider struct{ Namespace, Name string }

// Writer replaces a provider's rows, the executor's: each kind in one
// transaction, and only when what they are made from moved.
type Writer struct{ db *sql.DB }

// NewWriter writes through db.
func NewWriter(db *sql.DB) *Writer { return &Writer{db: db} }

// batch is one kind's replacement: the tables it clears, and what it
// copies into each.
type batch struct {
	kind      string
	digest    string
	account   string
	fetchedAt time.Time
	tables    []string
	copies    []copyIn
	rowCount  int
}

type copyIn struct {
	table   string
	columns []string
	rows    [][]any
}

// ReplacePlaylist makes p's playlist rows pl's, unless they were made from
// digest already; true when it replaced them.
func (w *Writer) ReplacePlaylist(ctx context.Context, p Provider, digest string, pl livetvstore.Playlist) (bool, error) {
	rows := make([][]any, 0, len(pl.Entries))
	seen := make(map[string]bool, len(pl.Entries))
	for _, e := range pl.Entries {
		if seen[e.Key] {
			continue // a key is one entry; the playlist's first stands
		}
		seen[e.Key] = true
		rows = append(rows, []any{p.Namespace, p.Name, e.Key, e.Name, e.Group, e.TvgID, e.GuideID, e.TvgName, e.Logo, e.URL, e.UserAgent})
	}
	return w.replace(ctx, p, batch{
		kind: KindPlaylist, digest: digest, account: pl.Account, fetchedAt: pl.FetchedAt,
		tables: []string{"playlist_entry"}, rowCount: len(rows),
		copies: []copyIn{{
			table:   "playlist_entry",
			columns: []string{"namespace", "provider", "key", "name", "grp", "tvg_id", "guide_id", "tvg_name", "logo", "url", "user_agent"},
			rows:    rows,
		}},
	})
}

// ReplaceGuideChannels makes p's guide channel rows chs, unless they were
// made from digest already; true when it replaced them.
func (w *Writer) ReplaceGuideChannels(ctx context.Context, p Provider, digest string, chs []livetvstore.GuideChannel) (bool, error) {
	rows := make([][]any, 0, len(chs))
	seen := make(map[string]bool, len(chs))
	for _, c := range chs {
		if seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		rows = append(rows, []any{p.Namespace, p.Name, c.ID, c.DisplayName, c.Icon})
	}
	return w.replace(ctx, p, batch{
		kind: KindGuideChannels, digest: digest, tables: []string{"guide_channel"}, rowCount: len(rows),
		copies: []copyIn{{table: "guide_channel", columns: []string{"namespace", "provider", "id", "display_name", "icon"}, rows: rows}},
	})
}

// ReplaceGuide makes p's guide rows -- its channels by number and their
// programmes -- g's, unless they were made from digest already; true when
// it replaced them.
func (w *Writer) ReplaceGuide(ctx context.Context, p Provider, digest string, g livetvstore.GuideIndex) (bool, error) {
	numbers := make([][]any, 0, len(g.Channels))
	seenNumber := make(map[string]bool, len(g.Channels))
	for i, c := range g.Channels {
		if seenNumber[c.Number] {
			continue
		}
		seenNumber[c.Number] = true
		numbers = append(numbers, []any{p.Namespace, p.Name, c.Number, c.Name, c.Logo, i})
	}
	programmes := make([][]any, 0, len(g.Programmes))
	seen := make(map[string]bool, len(g.Programmes))
	for _, pr := range g.Programmes {
		key := pr.Channel + "\x00" + pr.Start.UTC().Format(time.RFC3339Nano)
		if seen[key] {
			continue // one programme starts on a channel at a time; the guide's first stands
		}
		seen[key] = true
		categories := pr.Categories
		if categories == nil {
			categories = []string{}
		}
		programmes = append(programmes, []any{
			p.Namespace, p.Name, pr.Channel, pr.Start, pr.Stop, pr.Title, pr.SubTitle, pr.Desc, pr.Episode,
			pr.Image, pr.Poster, pr.Backdrop, pr.Still, pr.PlexGUID, categories, pr.Live, pr.New,
		})
	}
	return w.replace(ctx, p, batch{
		kind: KindGuide, digest: digest, fetchedAt: g.From, tables: []string{"guide_number", "programme"}, rowCount: len(programmes),
		copies: []copyIn{
			{table: "guide_number", columns: []string{"namespace", "provider", "number", "name", "logo", "ord"}, rows: numbers},
			{table: "programme", columns: []string{
				"namespace", "provider", "channel", "start", "stop", "title", "sub_title", "descr", "episode",
				"image", "poster", "backdrop", "still", "plex_guid", "categories", "live", "new",
			}, rows: programmes},
		},
	})
}

// replace runs b in one transaction: the source row read under its lock,
// nothing done when its digest is b's, else the kind's rows cleared and
// copied in and the source row written. A reader sees the old rows or the
// new ones.
func (w *Writer) replace(ctx context.Context, p Provider, b batch) (bool, error) {
	conn, err := w.db.Conn(ctx)
	if err != nil {
		return false, fmt.Errorf("livetv tables: %s of %s/%s: %w", b.kind, p.Namespace, p.Name, err)
	}
	defer func() { _ = conn.Close() }()
	replaced := false
	err = conn.Raw(func(dc any) error {
		sc, ok := dc.(*stdlib.Conn)
		if !ok {
			return errors.New("the connection is not pgx's")
		}
		pc := sc.Conn()
		tx, err := pc.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		// The lock is the source row's; a first batch has none to lock, and
		// two writers of one provider's kind are one executor.
		var have string
		err = tx.QueryRow(ctx, `SELECT digest FROM livetv.source WHERE namespace = $1 AND provider = $2 AND kind = $3 FOR UPDATE`,
			p.Namespace, p.Name, b.kind).Scan(&have)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil && have == b.digest {
			return nil
		}
		for _, t := range b.tables {
			if _, err := tx.Exec(ctx, `DELETE FROM livetv.`+t+` WHERE namespace = $1 AND provider = $2`, p.Namespace, p.Name); err != nil {
				return err
			}
		}
		for _, c := range b.copies {
			if len(c.rows) == 0 {
				continue
			}
			if _, err := tx.CopyFrom(ctx, pgx.Identifier{"livetv", c.table}, c.columns, pgx.CopyFromRows(c.rows)); err != nil {
				return fmt.Errorf("copy into %s: %w", c.table, err)
			}
		}
		var fetched any
		if !b.fetchedAt.IsZero() {
			fetched = b.fetchedAt
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO livetv.source (namespace, provider, kind, digest, account, fetched_at, row_count) VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (namespace, provider, kind) DO UPDATE SET digest = EXCLUDED.digest, account = EXCLUDED.account,
  fetched_at = EXCLUDED.fetched_at, row_count = EXCLUDED.row_count`,
			p.Namespace, p.Name, b.kind, b.digest, b.account, fetched, b.rowCount); err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		replaced = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("livetv tables: %s of %s/%s: %w", b.kind, p.Namespace, p.Name, err)
	}
	return replaced, nil
}
