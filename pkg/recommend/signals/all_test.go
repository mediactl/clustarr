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

package signals_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

// unreadable is a bucket one key of which cannot be read.
type unreadable struct {
	events.KV
	key string
}

func (u unreadable) Get(ctx context.Context, key string) (events.Entry, error) {
	if key == u.key {
		return events.Entry{}, errors.New("nats: timeout")
	}
	return u.KV.Get(ctx, key)
}

// A reading of every record says how many were there and are none, and
// fails on one it could not read: a caller that deletes what belongs to a
// person the reading does not name must be able to tell "gone" from "not
// read".
func TestAReadingCountsWhatDoesNotDecodeAndFailsOnWhatItCannotRead(t *testing.T) {
	bus := membus.New(clockwork.NewFakeClockAt(time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)))
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	kv := bus.KV(events.BucketRecommendSignals)
	for _, account := range []int64{7, 8, 9} {
		b, err := json.Marshal(signals.Record{Account: account})
		require.NoError(t, err)
		_, err = kv.Put(t.Context(), signals.Key(account), b)
		require.NoError(t, err)
	}
	_, err := kv.Put(t.Context(), signals.Key(8), []byte("{"))
	require.NoError(t, err)
	_, err = kv.Put(t.Context(), "cursor", []byte("not a person's record"))
	require.NoError(t, err)

	recs, undecodable, err := signals.AllCounted(t.Context(), kv)
	require.NoError(t, err)
	assert.Equal(t, 1, undecodable)
	require.Len(t, recs, 2)
	assert.Equal(t, []int64{7, 9}, []int64{recs[0].Account, recs[1].Account})

	_, _, err = signals.Read(t.Context(), kv, 8)
	require.ErrorIs(t, err, signals.ErrUndecodable)

	_, _, err = signals.AllCounted(t.Context(), unreadable{KV: kv, key: signals.Key(9)})
	require.Error(t, err, "a record that could not be read is not skipped")
	require.NotErrorIs(t, err, signals.ErrUndecodable)

	all, err := signals.All(t.Context(), kv)
	require.NoError(t, err)
	assert.Len(t, all, 2)
}
