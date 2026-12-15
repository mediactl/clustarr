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

package importlist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mediactl/clustarr/app/import/importliststate"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/importlist/letterboxd"
)

// kvFilms is a Letterboxd list's letterboxd.Store: one value in
// clustarr-importlist at importliststate.LetterboxdFilmsKey. The bucket's
// TTL (7 days) retires the films of a list nobody syncs any more; a daily
// sync rewrites them.
type kvFilms struct {
	kv  events.KV
	key string
}

type filmsValue struct {
	Films map[string]letterboxd.Film `json:"films"`
}

// Load implements letterboxd.Store; no value yet is no films.
func (s kvFilms) Load(ctx context.Context) (map[string]letterboxd.Film, error) {
	e, err := s.kv.Get(ctx, s.key)
	if errors.Is(err, events.ErrKeyNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var v filmsValue
	if err := json.Unmarshal(e.Value, &v); err != nil {
		// A value this cannot read is read again from the pages.
		return nil, nil //nolint:nilerr // an unreadable cache is an empty one
	}
	return v.Films, nil
}

// Save implements letterboxd.Store. A list too long for one value is not
// kept: its next sync reads its films' pages again.
func (s kvFilms) Save(ctx context.Context, films map[string]letterboxd.Film) error {
	b, err := json.Marshal(filmsValue{Films: films})
	if err != nil {
		return err
	}
	if len(b) > importliststate.SnapshotChunkBytes {
		return fmt.Errorf("%d films encode to %d bytes, more than one value holds", len(films), len(b))
	}
	_, err = s.kv.Put(ctx, s.key, b)
	return err
}
