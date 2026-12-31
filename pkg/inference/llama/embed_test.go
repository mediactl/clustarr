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
	"math"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/inference/embed"
	"github.com/mediactl/clustarr/pkg/inference/llama"
)

// These tests run a real embedding model through llama.cpp, beside
// model_test.go's:
//
//	CLUSTARR_LLAMA_TEST_EMBED_MODEL  an embedding model's GGUF file
//	                                 (nomic-embed-text-v1.5 is what they were
//	                                 written against)
var (
	embedOnce   sync.Once
	embedLoaded *llama.Model
	errEmbed    error
)

func embedder(t *testing.T) (*llama.Model, *embed.Embedder) {
	t.Helper()
	lib, path := os.Getenv("CLUSTARR_LLAMA_LIB"), os.Getenv("CLUSTARR_LLAMA_TEST_EMBED_MODEL")
	if lib == "" || path == "" {
		t.Skip("CLUSTARR_LLAMA_LIB and CLUSTARR_LLAMA_TEST_EMBED_MODEL are not set")
	}
	embedOnce.Do(func() {
		embedLoaded, errEmbed = llama.Load(llama.Options{Library: lib, Path: path, ContextTokens: 512, Sequences: 4, GPULayers: -1, Log: sink})
	})
	require.NoError(t, errEmbed)
	return embedLoaded, embed.New(embedLoaded, embed.Options{})
}

func vectors(t *testing.T, m *llama.Model, e *embed.Embedder, texts ...string) [][]float32 {
	t.Helper()
	inputs := make([][]embed.Token, len(texts))
	for i, s := range texts {
		inputs[i] = m.Tokenize(s)
	}
	res, err := e.Embed(context.Background(), inputs)
	require.NoError(t, err)
	require.Len(t, res.Vectors, len(texts))
	return res.Vectors
}

func cosine(a, b []float32) float64 {
	var dot float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
	}
	return dot
}

// What a model is for is read from its file: the embedding model's names a
// pooling, and the context made for it gives vectors of the model's own
// length; the model that writes text is not one.
func TestAnEmbeddingModelIsKnownByItsFile(t *testing.T) {
	m, _ := embedder(t)
	info := m.Info()
	assert.True(t, m.Embeddings())
	assert.NotEmpty(t, info.Pooling)
	assert.Positive(t, info.Dimensions)
	assert.Equal(t, info.Dimensions, m.Dimensions())
	assert.LessOrEqual(t, info.ContextTokens, info.TrainedContext, "an encoder has no positions past what it was trained to")
	assert.GreaterOrEqual(t, m.BatchTokens(), m.ContextTokens(), "an input is never split over two batches")

	if os.Getenv("CLUSTARR_LLAMA_TEST_MODEL") != "" {
		text := model(t)
		assert.False(t, text.Embeddings())
		assert.Zero(t, text.Dimensions())
		assert.Empty(t, text.Info().Pooling)
	}
}

// A vector is of length one, and nearer to a text that says the same than
// to one that says something else.
func TestVectorsCarryMeaning(t *testing.T) {
	m, e := embedder(t)
	v := vectors(t, m, e,
		"search_document: A retired detective is pulled back for one last murder case in a rainy city.",
		"search_document: An ageing police investigator returns to solve a final killing in a wet, grey town.",
		"search_document: A cheerful baking competition where amateurs make cakes in a tent.",
	)
	for i := range v {
		require.Len(t, v[i], m.Dimensions())
		assert.InDelta(t, 1, math.Sqrt(cosine(v[i], v[i])), 1e-4, "vector %d", i)
	}
	near, far := cosine(v[0], v[1]), cosine(v[0], v[2])
	assert.Greater(t, near, far+0.1, "the paraphrase (%.3f) is nearer than the other subject (%.3f)", near, far)
}

// A text's vector does not depend on what it shared a batch with, nor on
// what the context held before: alone, among others, and after others it
// is the same vector.
func TestAVectorDoesNotDependOnItsBatch(t *testing.T) {
	m, e := embedder(t)
	const text = "search_document: Two brothers drive across a continent to scatter their father's ashes."
	alone := vectors(t, m, e, text)[0]
	// Seven inputs over a context of four sequences: two batches, the text
	// in a different sequence of each.
	among := vectors(t, m, e, "search_document: one", text, "search_document: three, a longer one than the rest of them",
		"search_document: four", "search_document: five", "search_document: six", text)
	again := vectors(t, m, e, text)[0]

	assert.InDelta(t, 1, cosine(alone, among[1]), 1e-3)
	assert.InDelta(t, 1, cosine(alone, among[6]), 1e-3)
	assert.InDelta(t, 1, cosine(alone, again), 1e-5)
}

// An input longer than the context is refused whole, never cut.
func TestAnInputPastTheContextIsRefused(t *testing.T) {
	m, e := embedder(t)
	long := make([]embed.Token, m.ContextTokens()+1)
	copy(long, m.Tokenize("search_document: word"))
	for i := range long {
		if long[i] == 0 {
			long[i] = long[1]
		}
	}
	_, err := e.Embed(context.Background(), [][]embed.Token{m.Tokenize("search_document: short"), long})
	require.ErrorIs(t, err, embed.ErrTooLong)
	assert.ErrorContains(t, err, "input 1")
}
