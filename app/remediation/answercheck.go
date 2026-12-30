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
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// The answer check is the stall detector of the architect's ruling on set
// 17's start (2026-12-01): set 16b left One Piece s21e08 in Swapping for 34
// minutes after its swap's probe was answered, until a new manager's
// start-up pass took the answer in, and with no log store on talos nothing
// said why. No harness reproduced it. So a live answer from a file's record
// bucket is checked: a pass of its key is queued answerCheckAfter on, and
// if the answer is first taken in at or after that moment -- a pass moves
// a field the bucket feeds (bucketFeeds) -- it sat untaken that long, and
// the key's passes since the answer are logged with it: whether any ran,
// on what triggers, what each wrote, its error and what it asked for next.
// The verification pass takes the answer in, so a stall heals as it is
// told. An answer no pass takes in by then needed nothing (a superseded
// seq, an answer status already holds): idle.
//
// A start's backlog is no stall: no check is armed while the start's
// shadow is open.

// answerCheckAfter is how long a live answer may wait for its pass.
const answerCheckAfter = 5 * time.Minute

// answerTrailMax bounds the passes an answer check keeps.
const answerTrailMax = 8

// answerCheck is a live record answer this process has yet to see taken in.
type answerCheck struct {
	source string
	at     time.Time
	trail  []passTrail
}

// passTrail is one pass of a checked key: what the stall log tells of it.
type passTrail struct {
	at       time.Time
	triggers []string
	wrote    bool
	by       string
	fields   []string
	err      bool
	after    time.Duration
}

// armAnswerCheck checks the answer source delivered live for k: one check a
// key, the earliest answer's.
func (w *wakeTable) armAnswerCheck(k Key, source string, at wakeAt) {
	if _, fed := bucketFeeds[source]; !fed || !at.hasSeq || at.requested.IsZero() {
		return // a catch-up's entry, or no file record bucket's answer
	}
	if sh := w.shadowOf(); sh != nil && !sh.over() {
		return
	}
	w.mu.Lock()
	if w.answers == nil {
		w.answers = map[Key]*answerCheck{}
	}
	if _, pending := w.answers[k]; pending || w.clock == nil {
		w.mu.Unlock()
		return
	}
	w.answers[k] = &answerCheck{source: source, at: w.clock()}
	q := w.queue
	w.mu.Unlock()
	if q != nil {
		q.AddAfter(k, answerCheckAfter) // the verification pass: read as the timer's
	}
}

// checkAnswer reads the pass of k that just ended against k's answer check.
func (w *wakeTable) checkAnswer(ctx context.Context, k Key, info *passInfo, triggers []string, res reconcileResult, err error, now time.Time) {
	w.mu.Lock()
	c := w.answers[k]
	if c == nil {
		w.mu.Unlock()
		return
	}
	c.trail = append(c.trail, passTrail{at: now, triggers: triggers, wrote: info.wrote, by: info.by, fields: info.fields, err: err != nil, after: res.after})
	if len(c.trail) > answerTrailMax {
		c.trail = c.trail[len(c.trail)-answerTrailMax:]
	}
	took := info.wrote && fedBy(c.source, info.fields)
	due := !now.Before(c.at.Add(answerCheckAfter))
	if !took && !due {
		w.mu.Unlock()
		return
	}
	delete(w.answers, k)
	w.mu.Unlock()
	_, bucket, _ := strings.Cut(c.source, "/")
	switch {
	case took && !due:
		metrics.RemediationAnswerChecksTotal.WithLabelValues(bucket, "taken").Inc()
	case took:
		metrics.RemediationAnswerChecksTotal.WithLabelValues(bucket, "stalled").Inc()
		args := []any{
			"kind", string(k.Kind), "namespace", k.Namespace, "name", k.Name, "source", c.source,
			"answeredAt", c.at.UTC().Format(time.RFC3339), "waited", now.Sub(c.at).Round(time.Second).String(),
			"fields", strings.Join(info.fields, " "),
		}
		for i, p := range c.trail {
			args = append(args, "pass"+strconv.Itoa(i), p.String(c.at))
		}
		logging.FromContext(ctx).Warn("remediation: a record answer was taken in only after it waited its check", args...)
	default:
		metrics.RemediationAnswerChecksTotal.WithLabelValues(bucket, "idle").Inc()
	}
}

// String is the pass as a stall log line tells it, timed from the answer.
func (p passTrail) String(from time.Time) string {
	var b strings.Builder
	b.WriteString("+" + p.at.Sub(from).Round(time.Second).String())
	b.WriteString(" triggers=" + strings.Join(p.triggers, ","))
	switch {
	case p.err:
		b.WriteString(" error")
	case p.wrote:
		b.WriteString(" wrote=" + p.by)
		if len(p.fields) > 0 {
			b.WriteString(" fields=" + strings.Join(p.fields, " "))
		}
	default:
		b.WriteString(" unchanged")
	}
	if p.after > 0 {
		b.WriteString(" next=+" + p.after.Round(time.Second).String())
	}
	return b.String()
}

// fedBy reports whether fields (MovedFields' names) hold one source's
// bucket feeds.
func fedBy(source string, fields []string) bool {
	feeds := bucketFeeds[source]
	for _, f := range fields {
		name, _, _ := strings.Cut(f, "{")
		if feeds[name] {
			return true
		}
	}
	return false
}
