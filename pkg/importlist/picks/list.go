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

// Package picks is the import list of the recommendations engine's picks
// (the recommendations design, 2026-12-16, §12): each person's best picks
// of one kind that the library lacks, less what they dismissed. The
// recommend agent writes the picks; this package only reads them.
package picks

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
)

// Source is the people's picks: pkg/recommend.Store.
type Source interface {
	People(ctx context.Context) ([]int64, error)
	List(ctx context.Context, account int64) (recommend.Picks, bool, error)
}

// DefaultTop is how many of each person's picks a list adds when its
// config names no number.
const DefaultTop = 3

// List is one kind of a recommendations list.
type List struct {
	name   string
	kind   commonv1.MediaKind
	source Source
	users  map[string]bool
	top    int
}

// New is the list of kind, movie or series, from source.
func New(name string, kind commonv1.MediaKind, cfg importlist.RecommendationsConfig, source Source) (*List, error) {
	if kind != commonv1.MediaKindMovie && kind != commonv1.MediaKindSeries {
		return nil, fmt.Errorf("picks: %s is not recommended: %w", kind, ErrUnsupportedKind)
	}
	l := &List{name: name, kind: kind, source: source, top: cfg.Top}
	if l.top <= 0 {
		l.top = DefaultTop
	}
	for _, u := range cfg.Users {
		if u = strings.TrimSpace(u); u != "" {
			if l.users == nil {
				l.users = map[string]bool{}
			}
			l.users[strings.ToLower(u)] = true
		}
	}
	return l, nil
}

// ErrUnsupportedKind is a kind the engine recommends none of.
var ErrUnsupportedKind = errors.New("picks: unsupported kind")

func (l *List) Name() string             { return l.name }
func (l *List) Kind() commonv1.MediaKind { return l.kind }

// Fetch is each named person's best top picks of the list's kind that the
// library lacks, best first, a title two people share once.
func (l *List) Fetch(ctx context.Context) ([]importlist.Item, error) {
	ctx, span := tracing.Start(ctx, "importlist.picks.fetch")
	defer span.End()
	want := recommend.KindMovie
	if l.kind == commonv1.MediaKindSeries {
		want = recommend.KindSeries
	}
	people, err := l.source.People(ctx)
	if err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}
	var out []importlist.Item
	seen := map[string]bool{}
	for _, account := range people {
		p, ok, err := l.source.List(ctx, account)
		if err != nil {
			tracing.RecordError(span, err)
			return nil, err
		}
		if !ok || (l.users != nil && !l.users[strings.ToLower(p.Username)]) {
			continue
		}
		n := 0
		for _, pick := range p.Picks {
			if pick.Kind != want || pick.InLibrary || pick.TmdbID <= 0 {
				continue
			}
			if n == l.top {
				break
			}
			n++
			if seen[pick.Key()] {
				continue
			}
			seen[pick.Key()] = true
			item := importlist.Item{Title: pick.Title, Year: pick.Year}
			item.ExternalIDs.TMDB = strconv.FormatInt(pick.TmdbID, 10)
			if pick.TvdbID > 0 {
				item.ExternalIDs.TVDB = strconv.FormatInt(pick.TvdbID, 10)
			}
			out = append(out, item)
		}
	}
	return out, nil
}
