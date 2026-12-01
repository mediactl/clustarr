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

package remediation

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/util/workqueue"

	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// afterQueue records the delayed adds made to it.
type afterQueue struct {
	workqueue.TypedRateLimitingInterface[Key]
	after map[Key]time.Duration
}

func (q *afterQueue) AddAfter(k Key, d time.Duration) { q.after[k] = d }

// A live answer from a file's record bucket is checked: its key is passed
// again five minutes on, and an answer first taken in then -- by that pass
// or a later one -- is a stall, logged with the key's passes since the
// answer (the architect's stall detector on set 17's start, 2026-12-01: One
// Piece s21e08 sat 34 minutes in Swapping with its swap's probe answered,
// and nothing said why). Taken in sooner, or needing nothing, it is quiet;
// a catch-up's entry and a start's backlog arm nothing.
func TestALiveAnswerIsCheckedForBeingTakenIn(t *testing.T) {
	k := Key{Kind: KindMediaFile, Namespace: "media", Name: "one-piece-s21e08"}
	answered := time.Date(2026, 11, 29, 4, 51, 39, 0, time.UTC)
	live := wakeAt{hasSeq: true, seq: 346529, requested: answered.Add(-21 * time.Second)}
	probed := []string{"probeHash{a>b}", "probedAt", "mediaInfo", "conditions[Ready]"}
	table := func() (*wakeTable, *afterQueue, *time.Time) {
		w := newWakeTable()
		now := answered
		w.clock = func() time.Time { return now }
		q := &afterQueue{after: map[Key]time.Duration{}}
		w.queue = q
		return w, q, &now
	}
	logged := func() (context.Context, *bytes.Buffer) {
		var buf bytes.Buffer
		return logging.NewContext(context.Background(), slog.New(slog.NewTextHandler(&buf, nil))), &buf
	}
	pass := func(fields ...string) *passInfo {
		return &passInfo{wrote: len(fields) > 0, by: "status", fields: fields}
	}

	t.Run("taken in by its own wake", func(t *testing.T) {
		w, q, now := table()
		w.armAnswerCheck(k, "S16/clustarr-probes", live)
		assert.Equal(t, answerCheckAfter, q.after[k], "the check's pass is queued")
		ctx, buf := logged()
		*now = answered.Add(2 * time.Second)
		w.checkAnswer(ctx, k, pass(probed...), []string{"S16/clustarr-probes"}, reconcileResult{}, nil, *now)
		assert.Empty(t, w.answers, "taken in: the check is done")
		assert.Empty(t, buf.String())
	})

	t.Run("taken in only by the check's pass", func(t *testing.T) {
		w, _, now := table()
		w.armAnswerCheck(k, "S16/clustarr-probes", live)
		ctx, buf := logged()
		*now = answered.Add(40 * time.Second)
		w.checkAnswer(ctx, k, pass("transcode{phase:Running>Swapping}"), []string{"S17/clustarr-transcodes"}, reconcileResult{after: time.Hour, timed: true}, nil, *now)
		require.Len(t, w.answers, 1, "a pass that moved no fed field leaves the check standing")
		*now = answered.Add(answerCheckAfter)
		w.checkAnswer(ctx, k, pass(probed...), []string{TriggerTimer}, reconcileResult{}, nil, *now)
		assert.Empty(t, w.answers)
		out := buf.String()
		assert.Contains(t, out, "a record answer was taken in only after it waited its check")
		assert.Contains(t, out, "waited=5m0s")
		assert.Contains(t, out, "pass0=\"+40s triggers=S17/clustarr-transcodes wrote=status fields=transcode{phase:Running>Swapping} next=+1h0m0s\"")
		assert.Contains(t, out, "pass1=\"+5m0s triggers=timer wrote=status")
	})

	t.Run("nothing to take in", func(t *testing.T) {
		w, _, now := table()
		w.armAnswerCheck(k, "S16/clustarr-probes", live)
		ctx, buf := logged()
		*now = answered.Add(answerCheckAfter)
		w.checkAnswer(ctx, k, pass(), []string{TriggerTimer}, reconcileResult{}, nil, *now)
		assert.Empty(t, w.answers, "idle: the check is done")
		assert.Empty(t, buf.String())
	})

	t.Run("armed for none but a file bucket's live answer, out of a start", func(t *testing.T) {
		w, q, _ := table()
		w.armAnswerCheck(k, "S16/clustarr-probes", wakeAt{hasSeq: true, seq: 1}) // a catch-up's entry: no stamp
		w.armAnswerCheck(k, "own/MediaFile", live)
		w.armAnswerCheck(Key{Kind: KindEpisode, Namespace: "media", Name: "e"}, "S2'/clustarr-searches", live)
		assert.Empty(t, w.answers)
		assert.Empty(t, q.after)

		w.shadow = &shadowStart{}
		w.armAnswerCheck(k, "S16/clustarr-probes", live)
		assert.Empty(t, w.answers, "a start's backlog is no stall")
		w.shadow.closed = true
		w.armAnswerCheck(k, "S16/clustarr-probes", live)
		assert.Len(t, w.answers, 1, "once the start is over")
	})
}
