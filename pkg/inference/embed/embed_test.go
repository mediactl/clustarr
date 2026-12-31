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

package embed_test

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/inference/embed"
)

// backend stands where the model does. A sequence's vector is (the sum of
// its tokens, how many it had, 0): enough to tell whose vector came back.
// It keeps the batches it decoded and refuses what a context would.
type backend struct {
	context, batch, seqs int

	cur     map[int][]embed.Token
	pos     map[int][]int
	last    map[int][]embed.Token
	batches [][]int // the token counts of each decoded batch, by sequence
	resets  int
	err     error
	// decoding, when set, is told a decode has begun and waits to be let
	// on.
	decoding chan struct{}
	release  chan struct{}
}

func (b *backend) ContextTokens() int { return b.context }
func (b *backend) BatchTokens() int   { return b.batch }
func (b *backend) Sequences() int     { return b.seqs }
func (b *backend) Dimensions() int    { return 3 }
func (b *backend) Reset(int)          { b.resets++ }

func (b *backend) Clear() { b.cur, b.pos = map[int][]embed.Token{}, map[int][]int{} }

func (b *backend) Add(t embed.Token, pos, seq int, output bool) {
	if !output {
		panic("every token of an input is asked for")
	}
	b.cur[seq] = append(b.cur[seq], t)
	b.pos[seq] = append(b.pos[seq], pos)
}

func (b *backend) Decode() error {
	if b.decoding != nil {
		b.decoding <- struct{}{}
		<-b.release
	}
	if b.err != nil {
		return b.err
	}
	total, counts := 0, make([]int, len(b.cur))
	for seq, toks := range b.cur {
		if seq >= b.seqs {
			return errors.New("a sequence the context does not have")
		}
		for i, p := range b.pos[seq] {
			if p != i {
				return errors.New("a sequence's positions do not start at nothing")
			}
		}
		total += len(toks)
		counts[seq] = len(toks)
	}
	if total > b.batch {
		return errors.New("more tokens than a batch takes")
	}
	b.batches = append(b.batches, counts)
	b.last = b.cur
	return nil
}

func (b *backend) Vector(seq int) []float32 {
	toks, ok := b.last[seq]
	if !ok {
		return nil
	}
	var sum float32
	for _, t := range toks {
		sum += float32(t)
	}
	return []float32{sum, float32(len(toks)), 0}
}

// input is n tokens of value v.
func input(n int, v embed.Token) []embed.Token {
	out := make([]embed.Token, n)
	for i := range out {
		out[i] = v
	}
	return out
}

// Inputs are packed into batches in their order, as many as the context
// has sequences and a batch has room, and never one over two batches; the
// vectors come back in the inputs' order, each of length one.
func TestInputsArePackedAndAnsweredInOrder(t *testing.T) {
	cases := []struct {
		name        string
		seqs, batch int
		lengths     []int
		wantBatches [][]int
	}{
		{"one sequence is one input a batch", 1, 8, []int{3, 2, 4}, [][]int{{3}, {2}, {4}}},
		{"as many as there are sequences", 2, 8, []int{3, 2, 4}, [][]int{{3, 2}, {4}}},
		{"as many as the batch has room for", 4, 8, []int{3, 2, 4, 8, 1}, [][]int{{3, 2}, {4}, {8}, {1}}},
		{"all of them when they fit", 4, 8, []int{1, 2, 3, 2}, [][]int{{1, 2, 3, 2}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &backend{context: 8, batch: tc.batch, seqs: tc.seqs}
			inputs := make([][]embed.Token, len(tc.lengths))
			for i, n := range tc.lengths {
				inputs[i] = input(n, embed.Token(i+1))
			}
			res, err := embed.New(b, embed.Options{}).Embed(context.Background(), inputs)
			require.NoError(t, err)
			assert.Equal(t, tc.wantBatches, b.batches)

			require.Len(t, res.Vectors, len(inputs))
			total := 0
			for i, n := range tc.lengths {
				total += n
				// (sum, count, 0) scaled to length one.
				sum, count := float64(n*(i+1)), float64(n)
				norm := math.Hypot(sum, count)
				assert.InDeltaSlice(t, []float64{sum / norm, count / norm, 0}, []float64{float64(res.Vectors[i][0]), float64(res.Vectors[i][1]), float64(res.Vectors[i][2])}, 1e-6, "input %d", i)
			}
			assert.Equal(t, total, res.Tokens)
			assert.Equal(t, len(inputs), b.resets, "every sequence is forgotten before it is used")
		})
	}
}

// An input the model cannot take refuses the whole request before the
// model is asked anything, and says which input it was.
func TestAnInputTheModelCannotTakeRefusesTheRequest(t *testing.T) {
	cases := []struct {
		name   string
		inputs [][]embed.Token
		want   error
		says   string
	}{
		{"empty", [][]embed.Token{input(2, 1), {}}, embed.ErrEmpty, "input 1"},
		{"longer than the context", [][]embed.Token{input(2, 1), input(3, 1), input(9, 1)}, embed.ErrTooLong, "input 2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &backend{context: 8, batch: 8, seqs: 2}
			_, err := embed.New(b, embed.Options{}).Embed(context.Background(), tc.inputs)
			require.ErrorIs(t, err, tc.want)
			require.ErrorContains(t, err, tc.says)
			assert.Empty(t, b.batches)
		})
	}
}

func TestADecodeThatFailsFailsTheRequest(t *testing.T) {
	b := &backend{context: 8, batch: 8, seqs: 2, err: errors.New("no room")}
	_, err := embed.New(b, embed.Options{}).Embed(context.Background(), [][]embed.Token{input(2, 1)})
	require.ErrorContains(t, err, "no room")
}

// One request has the model at a time. A second waits its turn, as many
// wait as the queue holds, and one more is refused.
func TestRequestsTakeTurnsAndTheQueueIsBounded(t *testing.T) {
	b := &backend{context: 8, batch: 8, seqs: 1, decoding: make(chan struct{}), release: make(chan struct{})}
	e := embed.New(b, embed.Options{Queue: 1})
	ask := func() chan error {
		done := make(chan error, 1)
		go func() { _, err := e.Embed(context.Background(), [][]embed.Token{input(2, 1)}); done <- err }()
		return done
	}
	first := ask()
	<-b.decoding // the first has the model

	// Five more ask at once: one waits, and four are told it is busy.
	var rest []chan error
	for range 5 {
		rest = append(rest, ask())
	}
	var waiting []chan error
	busy := 0
	for _, done := range rest {
		select {
		case err := <-done:
			require.ErrorIs(t, err, embed.ErrBusy)
			busy++
		case <-time.After(100 * time.Millisecond):
			waiting = append(waiting, done)
		}
	}
	require.Len(t, waiting, 1)
	require.Equal(t, 4, busy)

	b.release <- struct{}{}
	require.NoError(t, <-first)
	<-b.decoding
	b.release <- struct{}{}
	require.NoError(t, <-waiting[0])
	assert.Len(t, b.batches, 2)
}

// A caller that leaves is not decoded for: between two batches its request
// ends.
func TestACallerThatLeftIsNotDecodedFor(t *testing.T) {
	b := &backend{context: 8, batch: 8, seqs: 1, decoding: make(chan struct{}), release: make(chan struct{})}
	e := embed.New(b, embed.Options{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := e.Embed(ctx, [][]embed.Token{input(2, 1), input(2, 2), input(2, 3)})
		done <- err
	}()
	<-b.decoding
	cancel()
	b.release <- struct{}{}
	require.ErrorIs(t, <-done, context.Canceled)
	assert.Len(t, b.batches, 1)
}

// Stop returns when nothing is calling the model: the request being
// answered ends at its next batch, and one that asks afterwards is refused.
func TestStopWaitsOutTheRequestBeingAnswered(t *testing.T) {
	b := &backend{context: 8, batch: 8, seqs: 1, decoding: make(chan struct{}), release: make(chan struct{})}
	e := embed.New(b, embed.Options{})
	done := make(chan error, 1)
	go func() {
		_, err := e.Embed(context.Background(), [][]embed.Token{input(2, 1), input(2, 2)})
		done <- err
	}()
	<-b.decoding

	stopped := make(chan struct{})
	go func() { e.Stop(); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("Stop returned while a batch was being decoded")
	case <-time.After(50 * time.Millisecond):
	}
	b.release <- struct{}{}
	require.ErrorIs(t, <-done, embed.ErrStopped)
	<-stopped
	assert.Len(t, b.batches, 1)

	_, err := e.Embed(context.Background(), [][]embed.Token{input(2, 1)})
	require.ErrorIs(t, err, embed.ErrStopped)
	e.Stop() // and again is nothing
}
