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

package recommend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/mediactl/clustarr/pkg/events"
)

// Store is people's recommendations and dismissals as the data service
// serves them: Picks is clustarr-recommend, which the recommend agent
// writes and the store only reads; Dismissed is
// clustarr-recommend-dismissed, which only the store writes.
type Store struct {
	Picks     events.KV
	Dismissed events.KV
}

// maxDismissRetries bounds Dismiss's compare-and-swap.
const maxDismissRetries = 5

// List is account's recommendations without what it dismissed; ok is
// false when none were built for it yet.
func (s *Store) List(ctx context.Context, account int64) (picks Picks, ok bool, err error) {
	e, err := s.Picks.Get(ctx, AccountKey(account))
	if errors.Is(err, events.ErrKeyNotFound) {
		return Picks{Account: account}, false, nil
	}
	if err != nil {
		return Picks{}, false, fmt.Errorf("recommend: the picks of %d: %w", account, err)
	}
	if err := json.Unmarshal(e.Value, &picks); err != nil {
		return Picks{}, false, fmt.Errorf("recommend: the picks of %d: %w", account, err)
	}
	d, _, err := s.dismissed(ctx, account)
	if err != nil {
		return Picks{}, false, err
	}
	gone := d.Set()
	kept := picks.Picks[:0]
	for _, p := range picks.Picks {
		if !gone[p.Key()] {
			kept = append(kept, p)
		}
	}
	picks.Picks = kept
	return picks, true, nil
}

// People are the accounts with picks built, in key order.
func (s *Store) People(ctx context.Context) ([]int64, error) {
	keys, err := s.Picks.Keys(ctx)
	if err != nil {
		return nil, fmt.Errorf("recommend: the people with picks: %w", err)
	}
	out := make([]int64, 0, len(keys))
	for _, k := range keys {
		if n, err := strconv.ParseInt(k, 10, 64); err == nil && n > 0 {
			out = append(out, n)
		}
	}
	return out, nil
}

// Dismiss records that account does not want key recommended again.
func (s *Store) Dismiss(ctx context.Context, account int64, key string) error {
	for range maxDismissRetries {
		d, rev, err := s.dismissed(ctx, account)
		if err != nil {
			return err
		}
		d.Add(key)
		b, err := json.Marshal(d)
		if err != nil {
			return err
		}
		if rev == 0 {
			_, err = s.Dismissed.Create(ctx, AccountKey(account), b)
		} else {
			_, err = s.Dismissed.Update(ctx, AccountKey(account), b, rev)
		}
		if errors.Is(err, events.ErrKeyExists) || errors.Is(err, events.ErrRevisionMismatch) {
			continue
		}
		if err != nil {
			return fmt.Errorf("recommend: the dismissals of %d: %w", account, err)
		}
		return nil
	}
	return fmt.Errorf("recommend: the dismissals of %d: %w", account, events.ErrRevisionMismatch)
}

// dismissed is account's dismissals and their revision, 0 for none.
func (s *Store) dismissed(ctx context.Context, account int64) (Dismissed, uint64, error) {
	e, err := s.Dismissed.Get(ctx, AccountKey(account))
	if errors.Is(err, events.ErrKeyNotFound) {
		return Dismissed{}, 0, nil
	}
	if err != nil {
		return Dismissed{}, 0, fmt.Errorf("recommend: the dismissals of %d: %w", account, err)
	}
	var d Dismissed
	if err := json.Unmarshal(e.Value, &d); err != nil {
		// A record that does not decode is begun again rather than kept
		// forever unwritable.
		return Dismissed{}, e.Revision, nil //nolint:nilerr // see above
	}
	return d, e.Revision, nil
}
