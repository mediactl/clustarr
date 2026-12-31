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

// Package engine is the loop that answers requests from one loaded model.
//
// A llama context is not safe to call from two goroutines, so one goroutine,
// Run, owns it. A caller hands Generate a tokenised prompt and waits; Run
// gives it a slot (a sequence of the context), packs every slot's next
// tokens into one batch, decodes the batch once, and samples a token for
// each slot that asked for one.
//
// A slot keeps the tokens it has decoded after its request ends. The next
// request goes to the slot it shares the longest prefix with and decodes
// only what differs: a conversation that grows by a message at a time pays
// for the new message, not for its history.
//
// The package knows nothing of llama.cpp: Backend is what it asks of it
// (pkg/inference/llama answers on yzma), so the scheduling is tested with a
// backend that is a few lines of Go.
package engine

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Token is a token of the model's vocabulary.
type Token = int32

// Backend is the loaded model and its context. Tokenize, Piece and
// EndOfGeneration read the vocabulary only and are safe from any goroutine;
// every other method is called by Run's goroutine alone.
type Backend interface {
	// Tokenize is text as tokens, special tokens in it parsed as such.
	Tokenize(text string) []Token
	// Piece is the bytes a token stands for; they need not be whole runes.
	Piece(t Token) []byte
	// EndOfGeneration reports whether t ends an answer.
	EndOfGeneration(t Token) bool

	// ContextTokens is the most tokens one sequence holds.
	ContextTokens() int
	// BatchTokens is the most tokens one Decode takes.
	BatchTokens() int
	// Sequences is how many sequences the context holds.
	Sequences() int

	// Clear empties the batch.
	Clear()
	// Add puts a token of seq at pos into the batch; output asks for its
	// logits, which a Sampler then reads by the token's index in the batch.
	Add(t Token, pos, seq int, output bool)
	// Decode runs the batch.
	Decode() error

	// Remove forgets seq's tokens from position from on. It is false, with
	// nothing changed, where the model cannot (a recurrent state holds one
	// position and cannot step back).
	Remove(seq, from int) bool
	// Reset forgets all of seq.
	Reset(seq int)
	// Snapshots reports whether Remove can refuse, so that a state is worth
	// saving to come back to.
	Snapshots() bool
	// Save is seq's state as it stands, for Restore; nil if it has none.
	Save(seq int) []byte
	// Restore puts seq back at a saved state.
	Restore(seq int, state []byte) bool

	// Sampler makes the chain that picks one request's tokens.
	Sampler(s Sampling) (Sampler, error)
}

// Sampler picks a request's tokens and remembers them (a grammar's place,
// a penalty's window).
type Sampler interface {
	// Sample picks the token after the one at output in the batch just
	// decoded.
	Sample(output int) Token
	Close()
}

// Sampling is how a request's tokens are picked. A zero Temperature is the
// likeliest token every time.
type Sampling struct {
	Temperature      float32
	TopK             int32
	TopP             float32
	MinP             float32
	Seed             uint32
	PresencePenalty  float32
	FrequencyPenalty float32

	// Grammar, when set, is the GBNF the answer must fit, from its rule
	// "root".
	Grammar string
	// Triggers make the grammar lazy: it holds nothing until the answer so
	// far matches one of these patterns, and then holds the answer from the
	// pattern's first group on. A pattern is written from ^ to $, to be
	// matched against the whole answer; llama.cpp searches for any other
	// anywhere in it.
	Triggers []string
}

// Request is one answer to make.
type Request struct {
	// Prompt is the whole prompt; what of it a slot already holds is not
	// decoded again.
	Prompt   []Token
	Sampling Sampling
	// MaxTokens ends the answer at that many tokens; 0 is as many as the
	// context has room for.
	MaxTokens int
	// Stop ends the answer before the first of these texts.
	Stop []string
}

// Finish is why an answer ended.
type Finish string

const (
	// FinishStop: the model ended it, or a stop text was reached.
	FinishStop Finish = "stop"
	// FinishLength: MaxTokens or the context ran out first.
	FinishLength Finish = "length"
)

// Result is an answer and what it cost.
type Result struct {
	Text   string
	Finish Finish
	// PromptTokens is the prompt's length; CachedTokens how many of them
	// the slot already held.
	PromptTokens     int
	CachedTokens     int
	CompletionTokens int
	// Queued is the wait for a slot, Prompt the decoding of the prompt,
	// Generation the sampling of the answer.
	Queued     time.Duration
	Prompt     time.Duration
	Generation time.Duration
}

var (
	// ErrPromptTooLong is a prompt that leaves the context no room for an
	// answer.
	ErrPromptTooLong = errors.New("the prompt does not fit the model's context")
	// ErrBusy is a request refused because too many are waiting.
	ErrBusy = errors.New("too many requests are waiting for the model")
	// ErrStopped is a request the engine did not finish because it was
	// stopped.
	ErrStopped = errors.New("the engine has stopped")
)

// Options are the engine's own settings.
type Options struct {
	// Queue is how many requests may wait for a slot; 0 is DefaultQueue.
	Queue int
	// Checkpoints is how many saved states a slot keeps where the model
	// needs them; 0 is DefaultCheckpoints.
	Checkpoints int
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

const (
	// DefaultQueue is the requests that may wait when Options names none.
	DefaultQueue = 64
	// DefaultCheckpoints is the states a slot keeps when Options names none.
	DefaultCheckpoints = 4
)

// Engine answers requests from one Backend.
type Engine struct {
	b     Backend
	opts  Options
	queue chan *job
	slots []*slot
	// waiting are the jobs taken off the queue that no slot is free for.
	waiting []*job
	// turn rotates which slot's prompt is packed first, so that one long
	// prompt does not hold the batch from the others.
	turn int
}

// New is an engine over b. Run must be started for it to answer.
func New(b Backend, opts Options) *Engine {
	if opts.Queue <= 0 {
		opts.Queue = DefaultQueue
	}
	if opts.Checkpoints <= 0 {
		opts.Checkpoints = DefaultCheckpoints
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	e := &Engine{b: b, opts: opts, queue: make(chan *job, opts.Queue)}
	for i := range b.Sequences() {
		e.slots = append(e.slots, &slot{id: i})
	}
	return e
}

// job is a request on its way through the engine.
type job struct {
	ctx      context.Context
	req      Request
	queuedAt time.Time
	// text carries the answer as it is written; done carries its end.
	text chan string
	done chan outcome
}

type outcome struct {
	res Result
	err error
}

// Generate answers req and returns when the answer is complete. text, when
// not nil, is called in the caller's goroutine with the answer's pieces as
// they are written; the pieces together are Result.Text.
func (e *Engine) Generate(ctx context.Context, req Request, text func(string)) (Result, error) {
	if len(req.Prompt) == 0 {
		return Result{}, errors.New("engine: an empty prompt")
	}
	if room := e.b.ContextTokens(); len(req.Prompt) >= room {
		return Result{}, fmt.Errorf("%w: %d tokens, and the context holds %d", ErrPromptTooLong, len(req.Prompt), room)
	}
	j := &job{ctx: ctx, req: req, queuedAt: e.opts.Now(), text: make(chan string, 64), done: make(chan outcome, 1)}
	select {
	case e.queue <- j:
	default:
		return Result{}, ErrBusy
	}
	for {
		select {
		case s := <-j.text:
			if text != nil {
				text(s)
			}
		case o := <-j.done:
			// The end is sent after the last piece: what is still in the
			// channel is the answer's tail.
			for {
				select {
				case s := <-j.text:
					if text != nil {
						text(s)
					}
					continue
				default:
				}
				break
			}
			return o.res, o.err
		case <-ctx.Done():
			// Run sees the same context and frees the slot at its next
			// batch; the caller does not wait for it.
			return Result{}, ctx.Err()
		}
	}
}

// Run answers requests until ctx ends. It is the only goroutine that calls
// the backend's context, and it starts from an empty one: what a context
// held before this engine had it is nothing a slot knows of.
func (e *Engine) Run(ctx context.Context) error {
	defer e.stop()
	for _, s := range e.slots {
		e.b.Reset(s.id)
	}
	for {
		if !e.busy() && len(e.waiting) == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case j := <-e.queue:
				e.waiting = append(e.waiting, j)
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		e.take()
		e.admit()
		e.step()
	}
}

// take moves what is queued into waiting without blocking.
func (e *Engine) take() {
	for {
		select {
		case j := <-e.queue:
			e.waiting = append(e.waiting, j)
		default:
			return
		}
	}
}

func (e *Engine) busy() bool {
	for _, s := range e.slots {
		if s.job != nil {
			return true
		}
	}
	return false
}

// stop ends every request the engine holds.
func (e *Engine) stop() {
	e.take()
	for _, j := range e.waiting {
		j.done <- outcome{err: ErrStopped}
	}
	e.waiting = nil
	for _, s := range e.slots {
		if s.job != nil {
			e.release(s, outcome{err: ErrStopped})
		}
	}
}
