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

// Package embed turns texts into vectors with one loaded embedding model:
// the other answer a served model gives, beside pkg/inference/engine's
// chat.
//
// A llama context is not safe to call from two goroutines, so one request
// at a time has it. A request's inputs are packed into batches, each input
// a sequence of its own, and each sequence's pooled vector is read after
// the batch is decoded. Nothing is kept between requests.
//
// The package knows nothing of llama.cpp: Backend is what it asks of it
// (pkg/inference/llama answers on yzma).
package embed

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// Token is a token of the model's vocabulary.
type Token = int32

// Backend is the loaded model and its context, made for embeddings. Its
// methods are called by one goroutine at a time.
type Backend interface {
	// ContextTokens is the most tokens one input may have.
	ContextTokens() int
	// BatchTokens is the most tokens one Decode takes; it is at least
	// ContextTokens, since an input is never split over two.
	BatchTokens() int
	// Sequences is how many inputs one Decode takes.
	Sequences() int
	// Dimensions is the length of a vector.
	Dimensions() int

	// Clear empties the batch.
	Clear()
	// Add puts a token of seq at pos into the batch.
	Add(t Token, pos, seq int, output bool)
	// Decode runs the batch.
	Decode() error
	// Reset forgets all of seq.
	Reset(seq int)
	// Vector is seq's pooled vector from the batch just decoded; nil if
	// there is none.
	Vector(seq int) []float32
}

var (
	// ErrEmpty is an input with no tokens.
	ErrEmpty = errors.New("the input is empty")
	// ErrTooLong is an input longer than the model's context. It is not
	// cut short: a vector of half a text is not that text's.
	ErrTooLong = errors.New("the input does not fit the model's context")
	// ErrBusy is a request refused because too many are waiting.
	ErrBusy = errors.New("too many requests are waiting for the model")
	// ErrStopped is a request the embedder did not finish because it was
	// stopped.
	ErrStopped = errors.New("the embedder has stopped")
)

// DefaultQueue is the requests that may wait when Options names none.
const DefaultQueue = 64

// Options are the embedder's own settings.
type Options struct {
	// Queue is how many requests may wait for the model; 0 is
	// DefaultQueue.
	Queue int
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Embedder makes vectors from one Backend.
type Embedder struct {
	b    Backend
	opts Options
	// turn is held by the request that has the backend.
	turn    chan struct{}
	waiting atomic.Int64
	// stopped is closed by Stop.
	stopped chan struct{}
	stop    sync.Once
}

// New is an embedder over b.
func New(b Backend, opts Options) *Embedder {
	if opts.Queue <= 0 {
		opts.Queue = DefaultQueue
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Embedder{b: b, opts: opts, turn: make(chan struct{}, 1), stopped: make(chan struct{})}
}

// Stop ends the embedder: a request being answered ends at its next batch,
// one waiting is refused, and when Stop returns nothing is calling the
// backend, nor will again, so it may be closed.
func (e *Embedder) Stop() {
	e.stop.Do(func() {
		close(e.stopped)
		e.turn <- struct{}{}
	})
}

// Result is a request's vectors and what they cost.
type Result struct {
	// Vectors are the inputs' vectors in the inputs' order, each of the
	// model's dimensions and of length one.
	Vectors [][]float32
	// Tokens is the tokens decoded.
	Tokens int
	// Queued is the wait for the model, Work the decoding.
	Queued time.Duration
	Work   time.Duration
}

// Embed is the vector of each of inputs. An input the model cannot take
// refuses the whole request, before anything is decoded, with the input's
// index in the error.
func (e *Embedder) Embed(ctx context.Context, inputs [][]Token) (Result, error) {
	room := min(e.b.ContextTokens(), e.b.BatchTokens())
	var res Result
	for i, in := range inputs {
		switch {
		case len(in) == 0:
			return Result{}, fmt.Errorf("input %d: %w", i, ErrEmpty)
		case len(in) > room:
			return Result{}, fmt.Errorf("input %d: %w: %d tokens, and it holds %d", i, ErrTooLong, len(in), room)
		}
		res.Tokens += len(in)
	}

	asked := e.opts.Now()
	select {
	case e.turn <- struct{}{}:
	default:
		// Someone has the model: wait a turn, if the queue has room.
		if e.waiting.Add(1) > int64(e.opts.Queue) {
			e.waiting.Add(-1)
			return Result{}, ErrBusy
		}
		select {
		case e.turn <- struct{}{}:
			e.waiting.Add(-1)
		case <-ctx.Done():
			e.waiting.Add(-1)
			return Result{}, ctx.Err()
		case <-e.stopped:
			e.waiting.Add(-1)
			return Result{}, ErrStopped
		}
	}
	defer func() { <-e.turn }()
	began := e.opts.Now()
	res.Queued = began.Sub(asked)

	dims, seqs, batch := e.b.Dimensions(), max(e.b.Sequences(), 1), e.b.BatchTokens()
	res.Vectors = make([][]float32, 0, len(inputs))
	for next := 0; next < len(inputs); {
		// A caller that left is not decoded for.
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		select {
		case <-e.stopped:
			return Result{}, ErrStopped
		default:
		}
		e.b.Clear()
		n, used := 0, 0
		for next+n < len(inputs) && n < seqs && used+len(inputs[next+n]) <= batch {
			e.b.Reset(n)
			for pos, t := range inputs[next+n] {
				e.b.Add(t, pos, n, true)
			}
			used += len(inputs[next+n])
			n++
		}
		if err := e.b.Decode(); err != nil {
			return Result{}, fmt.Errorf("embed: inputs %d to %d: %w", next, next+n-1, err)
		}
		for seq := range n {
			v := e.b.Vector(seq)
			if len(v) != dims {
				return Result{}, fmt.Errorf("embed: input %d: the model gave a vector of %d, and its vectors are %d", next+seq, len(v), dims)
			}
			res.Vectors = append(res.Vectors, unit(v))
		}
		next += n
	}
	res.Work = e.opts.Now().Sub(began)
	return res, nil
}

// unit is v scaled to length one, as OpenAI's vectors are: a dot product of
// two is their cosine. A vector of zeros is left as it is.
func unit(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	out := make([]float32, len(v))
	if sum == 0 {
		return out
	}
	norm := math.Sqrt(sum)
	for i, x := range v {
		out[i] = float32(float64(x) / norm)
	}
	return out
}
