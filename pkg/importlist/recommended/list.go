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

// Package recommended is the import list of one person's wants (the
// recommender design, 2026-12-16, §10): the titles the server lacks that
// the recommend agent found their taste scores at the list's bar, read from
// clustarr-recommend-wants. It asks nothing of anyone and reads no Secret;
// the bar and the person are the list's, the wants are the agent's.
package recommended

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
)

// DefaultMinScore is the bar of a config that names none, in tenths: 8.0.
const DefaultMinScore = int(wants.DefaultMinScore * 10)

// Wants reads every person's wants record: wants.Store.All.
type Wants func(ctx context.Context) ([]wants.Record, error)

// ErrUnsupportedKind is a kind a recommended list yields none of.
var ErrUnsupportedKind = errors.New("recommended: unsupported kind")

// List is one kind of a recommended list.
type List struct {
	name  string
	kind  commonv1.MediaKind
	cfg   importlist.RecommendedConfig
	wants Wants
}

// New is the list of kind, movie or series.
func New(name string, kind commonv1.MediaKind, cfg importlist.RecommendedConfig, w Wants) (*List, error) {
	if kind != commonv1.MediaKindMovie && kind != commonv1.MediaKindSeries {
		return nil, fmt.Errorf("recommended: %s is not wanted: %w", kind, ErrUnsupportedKind)
	}
	if cfg.MinScore <= 0 {
		cfg.MinScore = DefaultMinScore
	}
	return &List{name: name, kind: kind, cfg: cfg, wants: w}, nil
}

func (l *List) Name() string             { return l.name }
func (l *List) Kind() commonv1.MediaKind { return l.kind }

// Fetch is the person's wants of the list's kind at its bar, the best
// first. A person with no record yet is an empty list.
func (l *List) Fetch(ctx context.Context) (_ []importlist.Item, err error) {
	ctx, span := tracing.Start(ctx, "importlist.recommended.fetch")
	defer func() {
		tracing.RecordError(span, err)
		span.End()
	}()
	recs, err := l.wants(ctx)
	if err != nil {
		return nil, err
	}
	kind := recommend.KindMovie
	if l.kind == commonv1.MediaKindSeries {
		kind = recommend.KindSeries
	}
	var items []importlist.Item
	user := strings.TrimSpace(l.cfg.User)
	if user == "" {
		// No name is nobody, not everyone whose record has none.
		return nil, nil
	}
	for _, r := range recs {
		if name := strings.TrimSpace(r.Username); name == "" || !strings.EqualFold(name, user) {
			continue
		}
		for _, w := range r.Wants {
			// The record's score is cut to 0.01, never rounded up: a title
			// at 7.996 is under a bar of 8.0.
			if w.Kind != kind || w.Score*10 < float64(l.cfg.MinScore)-1e-9 {
				continue
			}
			item := importlist.Item{Title: w.Title, Year: w.Year}
			if w.TmdbID > 0 {
				item.ExternalIDs.TMDB = strconv.FormatInt(w.TmdbID, 10)
			}
			if w.TvdbID > 0 {
				item.ExternalIDs.TVDB = strconv.FormatInt(w.TvdbID, 10)
			}
			item.ExternalIDs.IMDb = w.ImdbID
			items = append(items, item)
		}
	}
	return items, nil
}
