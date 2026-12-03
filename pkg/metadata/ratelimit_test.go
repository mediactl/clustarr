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

package metadata_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/mediactl/clustarr/pkg/metadata"
)

func TestDefaultLimitsMatchTheDocumentedProviderLimits(t *testing.T) {
	l := metadata.DefaultLimits()

	// docs/research/metadata.md §4.5 / §2.1-2.6.
	require.Equal(t, rate.Limit(30), l.TMDB, "TMDB: ~40 rps envelope, plan for ~30")
	require.Equal(t, 40, l.TMDBBurst)
	require.Equal(t, rate.Limit(1), l.MusicBrainz, "MusicBrainz: 1 request/second per IP, hard limit")
	require.Equal(t, 1, l.MusicBrainzBurst)
	require.InDelta(t, float64(200)/3600, float64(l.ComicVine), 0.0001, "ComicVine: 200 requests per resource per hour")
}

func TestNewLimiterUsesTheGivenRateAndBurst(t *testing.T) {
	limiter := metadata.NewLimiter(rate.Limit(1), 1)

	require.Equal(t, rate.Limit(1), limiter.Limit())
	require.Equal(t, 1, limiter.Burst())
}

// Wait marks a call its limiter turns away, so a gateway can tell its own
// refusal from a provider's failure: the limiter's "would exceed context
// deadline", and a context that ends while it waits. An admitted call waits
// and returns nil.
func TestWaitMarksTheLimitersRefusal(t *testing.T) {
	lim := rate.NewLimiter(rate.Every(time.Hour), 1)
	require.NoError(t, metadata.Wait(context.Background(), lim), "the burst admits the first call")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := metadata.Wait(ctx, lim)
	require.ErrorIs(t, err, metadata.ErrLimiterRefused, "the next token is an hour away, past the deadline")
	require.Contains(t, err.Error(), "would exceed context deadline")

	gone, stop := context.WithCancel(context.Background())
	stop()
	spent := rate.NewLimiter(rate.Every(time.Hour), 1)
	require.True(t, spent.Allow())
	err = metadata.Wait(gone, spent)
	require.ErrorIs(t, err, metadata.ErrLimiterRefused)
	require.True(t, errors.Is(err, context.Canceled), "the context's own error is kept")
}

// A call is never admitted to wait into the last MinCallTime of its
// deadline: a token it would get there buys a request that cannot finish
// (talos, 2026-12-03, where MusicBrainz's queue admitted album lookups with
// tenths of a second left and nearly every one timed out). It is refused at
// once and takes no token, so the next call that can use the token gets it.
func TestWaitAdmitsNoCallIntoItsLastMinCallTime(t *testing.T) {
	const every = 300 * time.Millisecond
	lim := rate.NewLimiter(rate.Every(every), 1)
	require.True(t, lim.Allow(), "spend the burst: the next token is 300 ms away")

	ctx, cancel := context.WithTimeout(context.Background(), metadata.MinCallTime+every/3)
	defer cancel()
	start := time.Now()
	err := metadata.Wait(ctx, lim)
	require.ErrorIs(t, err, metadata.ErrLimiterRefused, "admitted, it would start with less than MinCallTime left")
	require.Less(t, time.Since(start), every/2, "refused at once, not after waiting")

	roomy, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	start = time.Now()
	require.NoError(t, metadata.Wait(roomy, lim))
	require.Less(t, time.Since(start), every+every/2, "the refused call reserved nothing: this one waits one interval, not two")
}

// A call with less than MinCallTime left waits for no token, but takes one
// that is free at once: nothing is queued ahead of it to lose a turn to.
func TestWaitLetsAShortCallTakeAFreeToken(t *testing.T) {
	lim := rate.NewLimiter(rate.Every(time.Hour), 1)
	ctx, cancel := context.WithTimeout(context.Background(), metadata.MinCallTime/2)
	defer cancel()
	require.NoError(t, metadata.Wait(ctx, lim), "the burst's token is free")

	err := metadata.Wait(ctx, lim)
	require.ErrorIs(t, err, metadata.ErrLimiterRefused, "none is free, and there is no time to wait for one")
	require.Contains(t, err.Error(), "less than")
}
