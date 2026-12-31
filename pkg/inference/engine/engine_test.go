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

package engine_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/inference/engine"
)

const eog engine.Token = 1

// model is the fake's weights: the token that follows a sequence. It reads
// the whole sequence, so a backend whose sequence is not exactly the tokens
// the engine believes it holds answers differently from the reference.
func model(seq []engine.Token) engine.Token {
	h := uint32(len(seq)) * 2654435761
	for _, t := range seq {
		h = (h ^ uint32(t)) * 16777619
	}
	if h%13 == 0 {
		return eog
	}
	return 10 + engine.Token(h%26)
}

func letter(t engine.Token) []byte { return []byte{byte('a' + t - 10)} }

// reference is what a model answers to prompt with no engine in between.
func reference(next func([]engine.Token) engine.Token, piece func(engine.Token) []byte, prompt []engine.Token, limit int) string {
	seq := append([]engine.Token(nil), prompt...)
	var out []byte
	for n := 0; limit == 0 || n < limit; n++ {
		t := next(seq)
		if t == eog {
			break
		}
		out = append(out, piece(t)...)
		seq = append(seq, t)
	}
	return string(out)
}

type entry struct {
	t        engine.Token
	pos, seq int
	output   bool
}

// fake is a Backend in Go. It fails the test when the engine asks for what
// llama.cpp would refuse or silently get wrong: a token out of position, a
// sample from a row with no logits, a recurrent state out of step.
type fake struct {
	t         *testing.T
	ctx       int
	batchSize int
	next      func([]engine.Token) engine.Token
	piece     func(engine.Token) []byte
	// recurrent makes Remove refuse to step back, as a model with a
	// recurrent state does.
	recurrent bool
	decodeErr error

	mu      sync.Mutex
	seqs    [][]engine.Token
	state   []int // tokens the recurrent state has read, per sequence
	batch   []entry
	decoded []entry
	batches [][]entry
	removes []string
	open    int
}

func newFake(t *testing.T, seqs int) *fake {
	t.Helper()
	return &fake{t: t, ctx: 4096, batchSize: 16, next: model, piece: letter, seqs: make([][]engine.Token, seqs), state: make([]int, seqs)}
}

func (f *fake) Tokenize(text string) []engine.Token {
	out := make([]engine.Token, len(text))
	for i := range len(text) {
		out[i] = 10 + engine.Token(text[i]-'a')
	}
	return out
}
func (f *fake) Piece(t engine.Token) []byte         { return f.piece(t) }
func (f *fake) EndOfGeneration(t engine.Token) bool { return t == eog }
func (f *fake) ContextTokens() int                  { return f.ctx }
func (f *fake) BatchTokens() int                    { return f.batchSize }
func (f *fake) Sequences() int                      { return len(f.seqs) }
func (f *fake) Clear()                              { f.batch = f.batch[:0] }
func (f *fake) Snapshots() bool                     { return f.recurrent }
func (f *fake) Add(t engine.Token, pos, seq int, output bool) {
	f.batch = append(f.batch, entry{t, pos, seq, output})
}

func (f *fake) Decode() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.batch) > f.batchSize {
		f.t.Errorf("a batch of %d tokens, and the most is %d", len(f.batch), f.batchSize)
	}
	if err := f.decodeErr; err != nil {
		f.decodeErr = nil
		return err
	}
	for _, e := range f.batch {
		if e.pos != len(f.seqs[e.seq]) {
			f.t.Errorf("sequence %d: a token at position %d, and it holds %d", e.seq, e.pos, len(f.seqs[e.seq]))
		}
		if f.state[e.seq] != len(f.seqs[e.seq]) {
			f.t.Errorf("sequence %d: decoding at %d with the recurrent state at %d", e.seq, len(f.seqs[e.seq]), f.state[e.seq])
		}
		if e.pos >= f.ctx {
			f.t.Errorf("sequence %d: position %d is past the context of %d", e.seq, e.pos, f.ctx)
		}
		f.seqs[e.seq] = append(f.seqs[e.seq], e.t)
		f.state[e.seq]++
	}
	f.decoded = append(f.decoded[:0], f.batch...)
	f.batches = append(f.batches, append([]entry(nil), f.batch...))
	return nil
}

func (f *fake) Remove(seq, from int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recurrent && from < f.state[seq] {
		f.removes = append(f.removes, fmt.Sprintf("refused %d@%d", seq, from))
		return false
	}
	f.removes = append(f.removes, fmt.Sprintf("%d@%d", seq, from))
	f.seqs[seq] = f.seqs[seq][:from]
	f.state[seq] = min(f.state[seq], from)
	return true
}

func (f *fake) Reset(seq int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removes = append(f.removes, fmt.Sprintf("reset %d", seq))
	f.seqs[seq], f.state[seq] = nil, 0
}

func (f *fake) Save(seq int) []byte {
	if !f.recurrent {
		return nil
	}
	return []byte(fmt.Sprint(f.state[seq]))
}

func (f *fake) Restore(seq int, state []byte) bool {
	var at int
	if _, err := fmt.Sscan(string(state), &at); err != nil || at > len(f.seqs[seq]) {
		return false
	}
	f.state[seq] = at
	return true
}

func (f *fake) Sampler(s engine.Sampling) (engine.Sampler, error) {
	if s.Grammar == "bad" {
		return nil, errors.New("the grammar does not parse")
	}
	f.mu.Lock()
	f.open++
	f.mu.Unlock()
	return &fakeSampler{f: f}, nil
}

type fakeSampler struct{ f *fake }

func (s *fakeSampler) Sample(output int) engine.Token {
	f := s.f
	if output < 0 || output >= len(f.decoded) || !f.decoded[output].output {
		f.t.Errorf("a sample from row %d, which has no logits", output)
		return eog
	}
	e := f.decoded[output]
	return f.next(f.seqs[e.seq][:e.pos+1])
}

func (s *fakeSampler) Close() {
	s.f.mu.Lock()
	s.f.open--
	s.f.mu.Unlock()
}

// run starts an engine over f for the test's length.
func run(t *testing.T, f *fake, opts engine.Options) *engine.Engine {
	t.Helper()
	e := engine.New(f, opts)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = e.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		f.mu.Lock()
		defer f.mu.Unlock()
		assert.Zero(t, f.open, "samplers left open")
	})
	return e
}

func prompt(f *fake, s string) []engine.Token { return f.Tokenize(s) }

func ask(t *testing.T, e *engine.Engine, req engine.Request) engine.Result {
	t.Helper()
	var pieces strings.Builder
	res, err := e.Generate(t.Context(), req, func(s string) { pieces.WriteString(s) })
	require.NoError(t, err)
	assert.Equal(t, res.Text, pieces.String(), "the pieces are not the answer")
	return res
}

func TestAnAnswerIsTheModels(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prompt string
		batch  int
		limit  int
	}{
		{"a short prompt", "hello", 16, 0},
		{"a prompt of many batches", strings.Repeat("abcdefg", 9), 16, 0},
		{"a prompt of exactly one batch", "abcdefghijklmnop", 16, 0},
		{"a batch of one token", "hello", 1, 0},
		{"cut at its limit", "hello", 16, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, 1)
			f.batchSize = tc.batch
			e := run(t, f, engine.Options{})
			p := prompt(f, tc.prompt)
			res := ask(t, e, engine.Request{Prompt: p, MaxTokens: tc.limit})
			want := reference(model, letter, p, tc.limit)
			assert.Equal(t, want, res.Text)
			assert.Equal(t, len(p), res.PromptTokens)
			assert.Zero(t, res.CachedTokens)
			assert.Equal(t, len(want), res.CompletionTokens)
			wantFinish := engine.FinishStop
			if tc.limit > 0 && len(reference(model, letter, p, 0)) > tc.limit {
				wantFinish = engine.FinishLength
			}
			assert.Equal(t, wantFinish, res.Finish)
		})
	}
}

// A conversation that grows decodes what is new: the slot keeps the prompt
// and the answer, and the next prompt, which holds both, starts after them.
func TestAGrowingConversationDecodesOnlyWhatIsNew(t *testing.T) {
	for _, recurrent := range []bool{false, true} {
		t.Run(fmt.Sprintf("recurrent=%v", recurrent), func(t *testing.T) {
			f := newFake(t, 1)
			f.recurrent = recurrent
			e := run(t, f, engine.Options{})

			p1 := prompt(f, "thefirstmessage")
			r1 := ask(t, e, engine.Request{Prompt: p1})
			require.NotEmpty(t, r1.Text)

			// The next prompt is the first, its answer, and a new message.
			p2 := append(append(append([]engine.Token(nil), p1...), prompt(f, r1.Text)...), prompt(f, "andthesecond")...)
			before := len(f.batches)
			r2 := ask(t, e, engine.Request{Prompt: p2})
			assert.Equal(t, reference(model, letter, p2, 0), r2.Text)
			// The slot holds the prompt and the answer, which is the new
			// prompt's beginning: nothing is cut, whatever the model.
			assert.Equal(t, len(p1)+len(r1.Text), r2.CachedTokens)
			decoded := 0
			for _, b := range f.batches[before:] {
				for _, en := range b {
					if en.pos < len(p2) {
						decoded++
					}
				}
			}
			assert.Equal(t, len(p2)-r2.CachedTokens, decoded, "prompt tokens decoded for the second request")
		})
	}
}

// The next prompt of a real conversation is not the last prompt and its
// answer token for token: a template writes the answer back its own way. The
// shared part is then the last prompt, or a little more. A model that can
// step back keeps all of it; a recurrent one returns to the state saved one
// token before the last prompt's end.
func TestAnAnswerWrittenBackDifferentlyKeepsThePrompt(t *testing.T) {
	for _, recurrent := range []bool{false, true} {
		t.Run(fmt.Sprintf("recurrent=%v", recurrent), func(t *testing.T) {
			f := newFake(t, 1)
			f.recurrent = recurrent
			e := run(t, f, engine.Options{})
			p1 := prompt(f, "thefirstmessage")
			r1 := ask(t, e, engine.Request{Prompt: p1})
			require.Greater(t, len(r1.Text), 2)
			// The answer's first two tokens stand; the rest is rewritten.
			p2 := append(append(append([]engine.Token(nil), p1...), prompt(f, r1.Text[:2])...), 99, 98, 97)
			r2 := ask(t, e, engine.Request{Prompt: p2})
			assert.Equal(t, reference(model, letter, p2, 0), r2.Text)
			if recurrent {
				assert.Equal(t, len(p1)-1, r2.CachedTokens)
			} else {
				assert.Equal(t, len(p1)+2, r2.CachedTokens)
			}
			// And the request after that finds a state to return to as well.
			p3 := append(append([]engine.Token(nil), p2...), 96, 95)
			r3 := ask(t, e, engine.Request{Prompt: p3})
			assert.Equal(t, reference(model, letter, p3, 0), r3.Text)
			assert.GreaterOrEqual(t, r3.CachedTokens, len(p2)-1)
		})
	}
}

// A prompt that parts from what the slot holds keeps the shared part.
func TestAPromptThatDivergesKeepsWhatIsShared(t *testing.T) {
	for _, recurrent := range []bool{false, true} {
		t.Run(fmt.Sprintf("recurrent=%v", recurrent), func(t *testing.T) {
			f := newFake(t, 1)
			f.recurrent = recurrent
			e := run(t, f, engine.Options{})
			p1 := prompt(f, "sharedprefixthenone")
			ask(t, e, engine.Request{Prompt: p1})
			p2 := prompt(f, "sharedprefixthentwoandmore")
			r2 := ask(t, e, engine.Request{Prompt: p2})
			assert.Equal(t, reference(model, letter, p2, 0), r2.Text)
			if recurrent {
				// No state was saved inside the shared part.
				assert.Zero(t, r2.CachedTokens)
			} else {
				assert.Equal(t, len("sharedprefixthen"), r2.CachedTokens)
			}
		})
	}
}

// The same prompt again decodes its last token only: the logits of a
// finished request are gone. A recurrent model has the state saved before
// that token to come back to.
func TestTheSamePromptAgain(t *testing.T) {
	for _, recurrent := range []bool{false, true} {
		t.Run(fmt.Sprintf("recurrent=%v", recurrent), func(t *testing.T) {
			f := newFake(t, 1)
			f.recurrent = recurrent
			e := run(t, f, engine.Options{})
			p := prompt(f, "askedtwiceover")
			r1 := ask(t, e, engine.Request{Prompt: p})
			r2 := ask(t, e, engine.Request{Prompt: p})
			assert.Equal(t, r1.Text, r2.Text)
			assert.Equal(t, len(p)-1, r2.CachedTokens)
		})
	}
}

// Two requests at once are two sequences of one batch, and each is answered
// as if it were alone.
func TestTwoRequestsShareABatch(t *testing.T) {
	f := newFake(t, 2)
	prompts := []string{strings.Repeat("first", 8), strings.Repeat("second", 9)}
	got := make([]engine.Result, len(prompts))
	errs := make([]error, len(prompts))
	// Both are waiting before the engine takes its first, or a fake that
	// answers at once would finish one before the other had asked.
	synctest.Test(t, func(t *testing.T) {
		e := engine.New(f, engine.Options{})
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		for i, p := range prompts {
			wg.Go(func() {
				got[i], errs[i] = e.Generate(ctx, engine.Request{Prompt: prompt(f, p)}, nil)
			})
		}
		synctest.Wait()
		done := make(chan struct{})
		go func() { defer close(done); _ = e.Run(ctx) }()
		wg.Wait()
		cancel()
		<-done
	})
	for i, p := range prompts {
		require.NoError(t, errs[i])
		assert.Equal(t, reference(model, letter, prompt(f, p), 0), got[i].Text, p)
	}
	shared := false
	for _, b := range f.batches {
		seen := map[int]bool{}
		for _, en := range b {
			seen[en.seq] = true
		}
		shared = shared || len(seen) == 2
	}
	assert.True(t, shared, "no batch held both sequences")
}

// A third request waits for a slot, and goes to the one that holds its
// prefix.
func TestARequestGoesToTheSlotThatHoldsItsPrefix(t *testing.T) {
	f := newFake(t, 2)
	e := run(t, f, engine.Options{})
	a, b := prompt(f, "alphaconversation"), prompt(f, "bravoconversation")
	ra := ask(t, e, engine.Request{Prompt: a})
	ask(t, e, engine.Request{Prompt: b})
	// alpha's slot is the one unused longest: a stranger would take it. A
	// request that continues bravo must not.
	b2 := append(append([]engine.Token(nil), b...), prompt(f, "more")...)
	rb2 := ask(t, e, engine.Request{Prompt: b2})
	assert.GreaterOrEqual(t, rb2.CachedTokens, len(b)-1)
	a2 := append(append([]engine.Token(nil), a...), prompt(f, ra.Text+"more")...)
	ra2 := ask(t, e, engine.Request{Prompt: a2})
	assert.GreaterOrEqual(t, ra2.CachedTokens, len(a))
	assert.Equal(t, reference(model, letter, a2, 0), ra2.Text)
}

func TestStopTextsAndRunes(t *testing.T) {
	// The model writes a fixed text a token at a time; the pieces split a
	// rune and a stop text across tokens.
	pieces := [][]byte{[]byte("caf"), {0xc3}, {0xa9}, []byte(" <"), []byte("/s"), []byte("x "), []byte("<"), []byte("/stop"), []byte(">"), []byte("never")}
	next := func(seq []engine.Token) engine.Token {
		n := 0
		for _, t := range seq {
			if t >= 100 {
				n++
			}
		}
		if n >= len(pieces) {
			return eog
		}
		return engine.Token(100 + n)
	}
	piece := func(t engine.Token) []byte { return pieces[t-100] }

	f := newFake(t, 1)
	f.next, f.piece = next, piece
	e := run(t, f, engine.Options{})
	var got []string
	res, err := e.Generate(t.Context(), engine.Request{Prompt: []engine.Token{10, 11}, Stop: []string{"</stop>", "zzz"}}, func(s string) { got = append(got, s) })
	require.NoError(t, err)
	assert.Equal(t, "café </sx ", res.Text)
	assert.Equal(t, engine.FinishStop, res.Finish)
	assert.Equal(t, res.Text, strings.Join(got, ""))
	for _, s := range got {
		assert.Equal(t, s, strings.ToValidUTF8(s, ""), "a piece that is not whole runes: %q", s)
		assert.NotContains(t, s, "</stop", "a stop text's beginning was given out")
	}
}

func TestAnAnswerEndsWhereTheContextDoes(t *testing.T) {
	f := newFake(t, 1)
	f.ctx = 12
	f.next = func([]engine.Token) engine.Token { return 10 }
	e := run(t, f, engine.Options{})
	res := ask(t, e, engine.Request{Prompt: prompt(f, "abcdef")})
	assert.Equal(t, engine.FinishLength, res.Finish)
	assert.LessOrEqual(t, res.PromptTokens+res.CompletionTokens, f.ctx)

	_, err := e.Generate(t.Context(), engine.Request{Prompt: prompt(f, "abcdefghijkl")}, nil)
	require.ErrorIs(t, err, engine.ErrPromptTooLong)
}

// A caller that gives up frees its slot at the next batch, and the slot
// answers the next request rightly.
func TestACallerThatLeavesFreesItsSlot(t *testing.T) {
	f := newFake(t, 1)
	started := make(chan struct{})
	var once sync.Once
	gate := make(chan struct{})
	f.next = func(seq []engine.Token) engine.Token {
		once.Do(func() { close(started) })
		<-gate
		return 10
	}
	e := run(t, f, engine.Options{})
	ctx, cancel := context.WithCancel(t.Context())
	errc := make(chan error, 1)
	go func() {
		_, err := e.Generate(ctx, engine.Request{Prompt: prompt(f, "endless")}, nil)
		errc <- err
	}()
	<-started
	cancel()
	require.ErrorIs(t, <-errc, context.Canceled)
	close(gate)
	f.mu.Lock()
	f.next = model
	f.mu.Unlock()

	p := prompt(f, "afterwards")
	require.Eventually(t, func() bool {
		res, err := e.Generate(t.Context(), engine.Request{Prompt: p}, nil)
		return err == nil && res.Text == reference(model, letter, p, 0)
	}, 5*time.Second, 10*time.Millisecond)
}

func TestAFailedDecodeFailsItsRequestsAndNoOthers(t *testing.T) {
	f := newFake(t, 1)
	e := run(t, f, engine.Options{})
	p := prompt(f, "willfail")
	ask(t, e, engine.Request{Prompt: p})
	f.mu.Lock()
	f.decodeErr = errors.New("no room in the cache")
	f.mu.Unlock()
	_, err := e.Generate(t.Context(), engine.Request{Prompt: append(p, 12)}, nil)
	require.ErrorContains(t, err, "no room in the cache")
	// The sequence was reset: the next request starts from nothing and is
	// still answered rightly.
	p2 := append(append([]engine.Token(nil), p...), 13)
	res := ask(t, e, engine.Request{Prompt: p2})
	assert.Zero(t, res.CachedTokens)
	assert.Equal(t, reference(model, letter, p2, 0), res.Text)
}

func TestRefusals(t *testing.T) {
	f := newFake(t, 1)
	e := run(t, f, engine.Options{})
	_, err := e.Generate(t.Context(), engine.Request{}, nil)
	require.Error(t, err)
	_, err = e.Generate(t.Context(), engine.Request{Prompt: prompt(f, "x"), Sampling: engine.Sampling{Grammar: "bad"}}, nil)
	require.ErrorContains(t, err, "does not parse")
	// The slot is free after a refused request.
	ask(t, e, engine.Request{Prompt: prompt(f, "fine")})
}

func TestAFullQueueRefuses(t *testing.T) {
	f := newFake(t, 1)
	gate := make(chan struct{})
	f.next = func([]engine.Token) engine.Token { <-gate; return eog }
	e := run(t, f, engine.Options{Queue: 1})
	var wg sync.WaitGroup
	var busy, ok int
	var mu sync.Mutex
	for range 6 {
		wg.Go(func() {
			_, err := e.Generate(t.Context(), engine.Request{Prompt: prompt(f, "q")}, nil)
			mu.Lock()
			defer mu.Unlock()
			if errors.Is(err, engine.ErrBusy) {
				busy++
			} else if err == nil {
				ok++
			}
		})
	}
	time.Sleep(50 * time.Millisecond)
	close(gate)
	wg.Wait()
	assert.Positive(t, busy, "no request was refused")
	assert.Positive(t, ok, "no request was answered")
	assert.Equal(t, 6, busy+ok)
}

func TestStoppingEndsWhatIsHeld(t *testing.T) {
	f := newFake(t, 1)
	gate := make(chan struct{})
	f.next = func([]engine.Token) engine.Token { <-gate; return 10 }
	e := engine.New(f, engine.Options{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = e.Run(ctx) }()
	errc := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := e.Generate(context.Background(), engine.Request{Prompt: prompt(f, "held")}, nil)
			errc <- err
		}()
	}
	time.Sleep(30 * time.Millisecond)
	cancel()
	close(gate)
	<-done
	for range 2 {
		require.ErrorIs(t, <-errc, engine.ErrStopped)
	}
}
