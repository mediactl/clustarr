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

package llama_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/inference/engine"
	"github.com/mediactl/clustarr/pkg/inference/llama"
)

// These tests run a real model through llama.cpp. They need its libraries
// and a small model, which no checkout carries:
//
//	CLUSTARR_LLAMA_LIB         the directory of llama.cpp's shared libraries
//	CLUSTARR_LLAMA_TEST_MODEL  a GGUF file (stories260K.gguf is enough)
//
// One process loads the libraries once, so every test shares one model.
var (
	loadOnce sync.Once
	loaded   *llama.Model
	errLoad  error
	logLines []string
	logMu    sync.Mutex
)

func model(t *testing.T) *llama.Model {
	t.Helper()
	lib, path := os.Getenv("CLUSTARR_LLAMA_LIB"), os.Getenv("CLUSTARR_LLAMA_TEST_MODEL")
	if lib == "" || path == "" {
		t.Skip("CLUSTARR_LLAMA_LIB and CLUSTARR_LLAMA_TEST_MODEL are not set")
	}
	loadOnce.Do(func() {
		loaded, errLoad = llama.Load(llama.Options{
			Library: lib, Path: path, ContextTokens: 256, Sequences: 2, BatchTokens: 64, GPULayers: -1,
			Log: sink,
		})
	})
	require.NoError(t, errLoad)
	return loaded
}

// sink keeps llama.cpp's log. The first model a process loads says where
// the log goes for all of them, so every load here names it.
func sink(_ llama.Level, line string) {
	logMu.Lock()
	defer logMu.Unlock()
	logLines = append(logLines, line)
}

// run starts an engine over m for the length of the test.
func run(t *testing.T, m *llama.Model) *engine.Engine {
	t.Helper()
	e := engine.New(m, engine.Options{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = e.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return e
}

func ask(t *testing.T, e *engine.Engine, m *llama.Model, prompt string, s engine.Sampling, limit int) engine.Result {
	t.Helper()
	res, err := e.Generate(context.Background(), engine.Request{Prompt: m.Tokenize(prompt), Sampling: s, MaxTokens: limit}, nil)
	require.NoError(t, err)
	return res
}

func TestALoadedModelDescribesItself(t *testing.T) {
	m := model(t)
	info := m.Info()
	assert.NotEmpty(t, info.Description)
	assert.NotEmpty(t, info.Architecture)
	assert.Positive(t, info.Parameters)
	assert.Equal(t, 256, m.ContextTokens(), "each sequence has the context asked for, not a share of it")
	assert.Equal(t, 2, m.Sequences())
	assert.Equal(t, 64, m.BatchTokens())

	toks := m.Tokenize("Once upon a time")
	require.NotEmpty(t, toks)
	var text []byte
	for _, tok := range toks {
		text = append(text, m.Piece(tok)...)
	}
	assert.Contains(t, string(text), "Once upon a time")

	logMu.Lock()
	defer logMu.Unlock()
	require.NotEmpty(t, logLines, "llama.cpp's log reaches the sink")
	for _, l := range logLines {
		assert.NotContains(t, l, "\n", "a line at a time")
	}
}

// "off" has read every weight when the load returns. A file left mapped has
// not: its first request waits on the disk for the tensors in host memory.
func TestLazyOffLeavesNoWeightsInTheFile(t *testing.T) {
	model(t)
	// Its own copy: the model the other tests share keeps the file mapped.
	weights, err := os.ReadFile(os.Getenv("CLUSTARR_LLAMA_TEST_MODEL"))
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "lazy.gguf")
	require.NoError(t, os.WriteFile(path, weights, 0o600))
	mapped := func(lazy string) bool {
		m, err := llama.Load(llama.Options{
			Library: os.Getenv("CLUSTARR_LLAMA_LIB"), Path: path, ContextTokens: 64, BatchTokens: 64, Lazy: lazy, Log: sink,
		})
		require.NoError(t, err)
		defer m.Close()
		maps, err := os.ReadFile("/proc/self/maps")
		require.NoError(t, err)
		return strings.Contains(string(maps), path)
	}
	assert.True(t, mapped("on"), "rows on demand need the file mapped")
	assert.False(t, mapped("off"))
}

// Warming leaves nothing behind: the context is empty, and the answers are
// the ones a model that was not warmed gives.
func TestWarmingLeavesNoTrace(t *testing.T) {
	model(t)
	answer := func(warm bool) []byte {
		m, err := llama.Load(llama.Options{
			Library: os.Getenv("CLUSTARR_LLAMA_LIB"), Path: os.Getenv("CLUSTARR_LLAMA_TEST_MODEL"),
			ContextTokens: 64, BatchTokens: 64, GPULayers: -1, Log: sink,
		})
		require.NoError(t, err)
		defer m.Close()
		if warm {
			require.NoError(t, m.Warm())
		}
		e := engine.New(m, engine.Options{})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); _ = e.Run(ctx) }()
		defer func() { cancel(); <-done }()
		return []byte(ask(t, e, m, "Once upon a time", engine.Sampling{}, 24).Text)
	}
	cold := answer(false)
	require.NotEmpty(t, cold)
	assert.Equal(t, string(cold), string(answer(true)))
}

// The likeliest token every time is the same answer every time, whatever of
// the prompt the context already held, and beside whatever else is decoding.
func TestAnAnswerDoesNotDependOnWhatTheContextHeld(t *testing.T) {
	m := model(t)
	e := run(t, m)
	const prompt = "Once upon a time, there was a little girl named Lily. She"

	first := ask(t, e, m, prompt, engine.Sampling{}, 24)
	require.Equal(t, 24, first.CompletionTokens)
	require.Equal(t, engine.FinishLength, first.Finish)
	require.NotEmpty(t, first.Text)

	again := ask(t, e, m, prompt, engine.Sampling{}, 24)
	assert.Equal(t, first.Text, again.Text)
	assert.Equal(t, again.PromptTokens-1, again.CachedTokens, "all of the prompt but its last token was held")

	// The conversation going on: the answer is now part of the prompt.
	longer := ask(t, e, m, prompt+first.Text, engine.Sampling{}, 16)
	assert.Positive(t, longer.CachedTokens)

	// A prompt that shares only a beginning: the tail is taken off the
	// sequence and the answer is what a fresh context gives.
	const other = "Once upon a time, there was a big dog named Max. He"
	cut := ask(t, e, m, other, engine.Sampling{}, 24)
	assert.Positive(t, cut.CachedTokens)

	var wg sync.WaitGroup
	var a, b engine.Result
	var errA, errB error
	both := func(text string, res *engine.Result, err *error) {
		*res, *err = e.Generate(context.Background(), engine.Request{Prompt: m.Tokenize(text), MaxTokens: 24}, nil)
	}
	wg.Go(func() { both(prompt, &a, &errA) })
	wg.Go(func() { both(other, &b, &errB) })
	wg.Wait()
	require.NoError(t, errA)
	require.NoError(t, errB)
	assert.Equal(t, first.Text, a.Text, "two answers decoded in one batch are the two answers")
	assert.Equal(t, cut.Text, b.Text)
}

func TestAGrammarHoldsTheAnswer(t *testing.T) {
	m := model(t)
	e := run(t, m)
	res := ask(t, e, m, "Once upon a time", engine.Sampling{Temperature: 0.8, TopK: 40, Seed: 7, Grammar: `root ::= " " ("yes" | "no") " " [a-z]+ "."`}, 12)
	assert.Regexp(t, `^ (yes|no) [a-z]+\.?$`, res.Text)

	_, err := m.Sampler(engine.Sampling{Grammar: `root ::= (`})
	require.ErrorIs(t, err, llama.ErrGrammar)
}

// A lazy grammar holds nothing until its trigger is written, and what is
// written from the trigger on.
func TestALazyGrammarWaitsForItsTrigger(t *testing.T) {
	m := model(t)
	e := run(t, m)
	res := ask(t, e, m, "Once upon a time", engine.Sampling{
		Grammar:  `root ::= "." " yes"+ `,
		Triggers: []string{`^[\s\S]*?(\.)[\s\S]*$`},
	}, 40)
	i := indexByte(res.Text, '.')
	require.GreaterOrEqual(t, i, 0, "the model writes a sentence within forty tokens: %q", res.Text)
	assert.Regexp(t, `^\.( yes)+ ?$`, res.Text[i:], "after the trigger only what the grammar allows: %q", res.Text)
}

func TestAGrammarIsAskedWhatItAllows(t *testing.T) {
	m := model(t)
	// The test model's tokenizer puts a space before a text's first word.
	g := engine.Sampling{Grammar: `root ::= " "? ("yes" | "no" " more"?)`}
	for text, want := range map[string]bool{"yes": true, "no": true, "no more": true, "yes more": false, "n": false, "": false, "maybe": false} {
		got, err := m.Fits(g, text)
		require.NoError(t, err)
		assert.Equal(t, want, got, "%q", text)
	}
	lazy := engine.Sampling{Grammar: `root ::= "<go>" [a-z]+`, Triggers: []string{`^[\s\S]*?(<go>)[\s\S]*$`}}
	for text, want := range map[string]bool{"Anything at all.": true, "Well. <go>now": true, "Well. <go>NOW": false, "Well. <go>": false} {
		got, err := m.Fits(lazy, text)
		require.NoError(t, err)
		assert.Equal(t, want, got, "%q", text)
	}
	_, err := m.Fits(engine.Sampling{Grammar: "root ::= ("}, "x")
	require.ErrorIs(t, err, llama.ErrGrammar)
}

func indexByte(s string, c byte) int {
	for i := range len(s) {
		if s[i] == c {
			return i
		}
	}
	return -1
}

func TestSamplingDefaultsComeFromTheFile(t *testing.T) {
	m := model(t)
	d := m.Defaults()
	assert.Positive(t, d.Temperature)
	assert.Positive(t, d.TopK)
}
