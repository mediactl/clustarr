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

package engine

import (
	"bytes"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"
)

// slot is one sequence of the context: the tokens it holds, and the request
// it is answering, if any.
type slot struct {
	id int
	// tokens are what the sequence holds, in order: token i is at position
	// i. They outlive the request that put them there.
	tokens []Token
	// saved are the states the sequence can be put back to, oldest first.
	saved []checkpoint
	// used is when the slot last finished a request.
	used time.Time

	job     *job
	sampler Sampler
	// todo is the part of the prompt not yet decoded.
	todo []Token
	// next is the sampled token the next batch decodes; has says there is
	// one.
	next Token
	has  bool
	// output is the index in the batch just decoded of the token to sample
	// after, or -1.
	output int
	// fresh is set by the batch that finished the prompt.
	fresh bool
	// mark is set by a batch after which the state is worth saving.
	mark bool

	// raw is the answer's bytes; sent how many of them were given to the
	// caller; scanned how many were looked through for a stop text.
	raw     []byte
	sent    int
	scanned int
	made    int
	cached  int
	prompt  int

	startedAt time.Time
	promptAt  time.Time
}

// checkpoint is a sequence's state after its first at tokens.
type checkpoint struct {
	at    int
	state []byte
}

// admit gives waiting requests to free slots. A request goes to the free
// slot that already holds the most of its prompt.
func (e *Engine) admit() {
	kept := e.waiting[:0]
	for _, j := range e.waiting {
		if j.ctx.Err() != nil {
			j.done <- outcome{err: j.ctx.Err()}
			continue
		}
		s := e.pick(j.req.Prompt)
		if s == nil {
			kept = append(kept, j)
			continue
		}
		if err := e.start(s, j); err != nil {
			j.done <- outcome{err: err}
		}
	}
	// Zero what was not kept, so a finished job is not held by the array.
	for i := len(kept); i < len(e.waiting); i++ {
		e.waiting[i] = nil
	}
	e.waiting = kept
}

// pick is the free slot sharing the longest prefix with prompt; among equals
// the one unused longest, so a slot whose history another conversation will
// want back is the last to be overwritten.
func (e *Engine) pick(prompt []Token) *slot {
	var best *slot
	bestN := -1
	for _, s := range e.slots {
		if s.job != nil {
			continue
		}
		n := common(s.tokens, prompt)
		if n > bestN || (n == bestN && s.used.Before(best.used)) {
			best, bestN = s, n
		}
	}
	return best
}

// common is the length of the prefix a and b share.
func common(a, b []Token) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

// start sets s to answer j: the sequence is cut back to what it shares with
// the prompt, and the rest of the prompt is left to decode.
func (e *Engine) start(s *slot, j *job) error {
	sm, err := e.b.Sampler(j.req.Sampling)
	if err != nil {
		return fmt.Errorf("engine: the sampler: %w", err)
	}
	prompt := j.req.Prompt
	keep := common(s.tokens, prompt)
	// The last token of the prompt is always decoded: its logits are what
	// the first token of the answer is sampled from.
	keep = min(keep, len(prompt)-1)
	keep = e.cut(s, keep)

	now := e.opts.Now()
	*s = slot{
		id: s.id, tokens: s.tokens, saved: s.saved, used: s.used,
		job: j, sampler: sm, todo: prompt[keep:], output: -1,
		cached: keep, prompt: len(prompt), startedAt: now,
	}
	return nil
}

// cut leaves s holding its first keep tokens, or fewer where the model
// cannot step back that far, and returns how many it holds.
func (e *Engine) cut(s *slot, keep int) int {
	switch {
	case keep == len(s.tokens):
	case keep == 0:
		e.b.Reset(s.id)
	case e.b.Remove(s.id, keep):
	default:
		// The model holds one position. Go back to the newest state saved
		// at or before keep, and decode again from there.
		keep = e.rewind(s, keep)
	}
	s.tokens = s.tokens[:keep]
	for len(s.saved) > 0 && s.saved[len(s.saved)-1].at > keep {
		s.saved = s.saved[:len(s.saved)-1]
	}
	return keep
}

// rewind takes s back to its newest saved state at or before keep, and
// says where that is; with none the sequence starts over.
func (e *Engine) rewind(s *slot, keep int) int {
	for _, c := range slices.Backward(s.saved) {
		if c.at > keep {
			continue
		}
		if e.b.Restore(s.id, c.state) && e.b.Remove(s.id, c.at) {
			return c.at
		}
		break
	}
	e.b.Reset(s.id)
	return 0
}

// save keeps s's state as it stands, for a later request to come back to.
func (e *Engine) save(s *slot) {
	state := e.b.Save(s.id)
	if state == nil {
		return
	}
	if n := len(s.saved); n > 0 && s.saved[n-1].at == len(s.tokens) {
		s.saved[n-1].state = state
		return
	}
	if len(s.saved) >= e.opts.Checkpoints {
		s.saved = append(s.saved[:0], s.saved[1:]...)
	}
	s.saved = append(s.saved, checkpoint{at: len(s.tokens), state: state})
}

// step packs one batch, decodes it, and samples for every slot whose logits
// it produced.
func (e *Engine) step() {
	e.b.Clear()
	room := e.b.BatchTokens()
	n := 0
	var packed []*slot

	// A slot that is writing its answer needs one token: those first, so a
	// long prompt elsewhere does not stall them.
	for _, s := range e.slots {
		if s.job == nil || !s.has {
			continue
		}
		if s.job.ctx.Err() != nil {
			e.release(s, outcome{err: s.job.ctx.Err()})
			continue
		}
		if n == room {
			break
		}
		e.b.Add(s.next, len(s.tokens), s.id, true)
		s.tokens = append(s.tokens, s.next)
		s.has, s.output = false, n
		n++
		packed = append(packed, s)
	}
	// Then prompts, each a share of what is left, starting a slot further
	// on every batch.
	var reading []*slot
	for i := range e.slots {
		s := e.slots[(e.turn+i)%len(e.slots)]
		if s.job == nil || len(s.todo) == 0 {
			continue
		}
		if s.job.ctx.Err() != nil {
			e.release(s, outcome{err: s.job.ctx.Err()})
			continue
		}
		reading = append(reading, s)
	}
	e.turn++
	for i, s := range reading {
		take := min(len(s.todo), (room-n)/(len(reading)-i))
		// Where the model cannot step back, the prompt's last token gets a
		// batch of its own and the state before it is saved: the next
		// request, which is this prompt and more, or this prompt again,
		// starts from there.
		if e.b.Snapshots() && len(s.todo) > 1 && take >= len(s.todo)-1 {
			take, s.mark = len(s.todo)-1, true
		}
		if take == 0 {
			continue
		}
		for k, t := range s.todo[:take] {
			last := k == len(s.todo)-1
			e.b.Add(t, len(s.tokens), s.id, last)
			s.tokens = append(s.tokens, t)
			if last {
				s.output, s.fresh = n, true
			}
			n++
		}
		s.todo = s.todo[take:]
		packed = append(packed, s)
	}
	if n == 0 {
		return
	}

	if err := e.b.Decode(); err != nil {
		// What the context holds of these sequences is no longer known.
		for _, s := range packed {
			e.b.Reset(s.id)
			s.tokens, s.saved = nil, nil
			e.release(s, outcome{err: fmt.Errorf("engine: decoding: %w", err)})
		}
		return
	}

	now := e.opts.Now()
	for _, s := range packed {
		if s.mark {
			s.mark = false
			e.save(s)
		}
		if s.output < 0 {
			continue
		}
		if s.fresh {
			s.fresh = false
			s.promptAt = now
		}
		e.sample(s)
	}
}

// sample picks s's next token and ends its answer where it ends.
func (e *Engine) sample(s *slot) {
	t := s.sampler.Sample(s.output)
	s.output = -1
	if e.b.EndOfGeneration(t) {
		e.finish(s, FinishStop)
		return
	}
	s.made++
	s.raw = append(s.raw, e.b.Piece(t)...)
	if at := s.stopAt(); at >= 0 {
		s.raw = s.raw[:at]
		e.finish(s, FinishStop)
		return
	}
	s.deliver(false)
	limit := s.job.req.MaxTokens
	if (limit > 0 && s.made >= limit) || len(s.tokens)+1 >= e.b.ContextTokens() {
		e.finish(s, FinishLength)
		return
	}
	s.next, s.has = t, true
}

// stopAt is where in raw the first stop text begins, or -1.
func (s *slot) stopAt() int {
	stops := s.job.req.Stop
	if len(stops) == 0 {
		return -1
	}
	longest := 0
	for _, st := range stops {
		longest = max(longest, len(st))
	}
	from := max(0, s.scanned-longest+1)
	at := -1
	for _, st := range stops {
		if st == "" {
			continue
		}
		if i := bytes.Index(s.raw[from:], []byte(st)); i >= 0 && (at < 0 || from+i < at) {
			at = from + i
		}
	}
	s.scanned = len(s.raw)
	return at
}

// deliver gives the caller what of raw it has not had. Unless all is set it
// holds back a tail that may yet turn out to be a rune's first bytes or a
// stop text's beginning.
func (s *slot) deliver(all bool) {
	end := len(s.raw)
	if !all {
		end -= s.held()
	}
	if end <= s.sent {
		return
	}
	select {
	case s.job.text <- string(s.raw[s.sent:end]):
		s.sent = end
	default:
		// The caller is behind; it gets this with the next piece.
	}
}

// held is how many of raw's last bytes may not be given out yet.
func (s *slot) held() int {
	hold := 0
	// An unfinished rune at the end.
	for i := 1; i <= utf8.UTFMax && i <= len(s.raw); i++ {
		b := s.raw[len(s.raw)-i]
		if utf8.RuneStart(b) {
			if !utf8.FullRune(s.raw[len(s.raw)-i:]) {
				hold = i
			}
			break
		}
	}
	// A suffix that begins a stop text.
	for _, st := range s.job.req.Stop {
		for n := min(len(st)-1, len(s.raw)); n > hold; n-- {
			if bytes.HasSuffix(s.raw, []byte(st[:n])) {
				hold = n
				break
			}
		}
	}
	return hold
}

// finish ends s's answer and gives the caller its result.
func (e *Engine) finish(s *slot, why Finish) {
	now := e.opts.Now()
	j := s.job
	res := Result{
		Text: string(s.raw), Finish: why,
		PromptTokens: s.prompt, CachedTokens: s.cached, CompletionTokens: s.made,
		Queued: s.startedAt.Sub(j.queuedAt), Prompt: s.promptAt.Sub(s.startedAt), Generation: now.Sub(s.promptAt),
	}
	// The last pieces must reach the caller before the end does: block for
	// them, unless the caller has gone.
	if s.sent < len(s.raw) {
		select {
		case j.text <- string(s.raw[s.sent:]):
		case <-j.ctx.Done():
		}
	}
	e.release(s, outcome{res: res})
}

// release frees s for the next request. Its tokens stay: they are what the
// next request may share.
func (e *Engine) release(s *slot, o outcome) {
	j := s.job
	if s.sampler != nil {
		s.sampler.Close()
	}
	*s = slot{id: s.id, tokens: s.tokens, saved: s.saved, used: e.opts.Now(), output: -1}
	j.done <- o
}
