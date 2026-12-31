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

package plex

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"

	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

// errTokenRefused is a token Discover does not take, or no longer does.
var errTokenRefused = errors.New("importlist/plex: Discover refused the token")

// Tokens keeps, in memory alone, the token plex.tv gave for each managed
// member of a Plex Home, for every Home and Watch it is given to
// (WithTokens). plex.tv answers a run of profile switches 429 (talos,
// 2026-12-31: at the seventh in four seconds), so a member is switched to
// once and again only when Discover refuses the token kept. The zero value is
// ready, and it is safe for concurrent use.
type Tokens struct {
	mu   sync.Mutex
	held map[tokenKey]string
}

// tokenKey is a member as one Home's administrator reaches it with one PIN: a
// PIN the list corrects is tried, not passed over for a token kept.
type tokenKey struct {
	admin       [sha256.Size]byte
	member, pin string
}

// use calls do with a token of the Home's member m: the one kept, or when
// there is none, or do's error is errTokenRefused for it, a new one.
func (t *Tokens) use(ctx context.Context, tv *sharing.TV, admin string, m sharing.HomeMember, pins map[string]string, do func(token string) error) error {
	key := tokenKey{admin: sha256.Sum256([]byte(admin)), member: m.UUID}
	if m.Protected {
		key.pin, _ = pinOf(pins, m.Title)
	}
	t.mu.Lock()
	token := t.held[key]
	t.mu.Unlock()
	if token != "" {
		if err := do(token); !errors.Is(err, errTokenRefused) {
			return err
		}
	}
	token, err := switchTo(ctx, tv, m, pins)
	if err != nil {
		return err
	}
	t.mu.Lock()
	if t.held == nil {
		t.held = map[tokenKey]string{}
	}
	t.held[key] = token
	t.mu.Unlock()
	return do(token)
}
