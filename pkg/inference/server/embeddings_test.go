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

package server_test

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/inference/embed"
	"github.com/mediactl/clustarr/pkg/inference/engine"
	"github.com/mediactl/clustarr/pkg/inference/server"
)

// vectored stands where the embedder does: an input's vector is (its
// length, 0.5), and it keeps what it was asked.
type vectored struct {
	asked [][]engine.Token
	err   error
}

func (v *vectored) Embed(_ context.Context, inputs [][]engine.Token) (embed.Result, error) {
	v.asked = inputs
	if v.err != nil {
		return embed.Result{}, v.err
	}
	res := embed.Result{}
	for _, in := range inputs {
		res.Vectors = append(res.Vectors, []float32{float32(len(in)), 0.5})
		res.Tokens += len(in)
	}
	return res, nil
}

func serveEmbeddings(t *testing.T, v *vectored) *httptest.Server {
	t.Helper()
	front := &server.Front{}
	ts := httptest.NewServer(front)
	t.Cleanup(ts.Close)
	front.Serve(&server.Server{Name: "nomic", Tokens: &scripted{}, Embedder: v, Dimensions: 2})
	return ts
}

func post(t *testing.T, ts *httptest.Server, path, body string) (int, map[string]any) {
	t.Helper()
	resp, err := ts.Client().Post(ts.URL+path, "application/json", strings.NewReader(body))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out), string(raw))
	return resp.StatusCode, out
}

// OpenAI's request for vectors, a text or a list of them, is answered in
// OpenAI's shape: a vector an input, in the inputs' order, and the tokens
// they came to.
func TestEmbeddingsAreAnsweredInOpenAIsShape(t *testing.T) {
	cases := []struct {
		name, body string
		lengths    []float64
	}{
		{"one text", `{"model":"anything","input":"abc"}`, []float64{3}},
		{"a list of texts", `{"input":["abcd","a",""],"user":"someone","encoding_format":"float","dimensions":2}`, []float64{4, 1, 0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := &vectored{}
			status, out := post(t, serveEmbeddings(t, v), "/v1/embeddings", tc.body)
			require.Equal(t, http.StatusOK, status, out)
			assert.Equal(t, "list", out["object"])
			assert.Equal(t, "nomic", out["model"], "the model served, whatever the request named")
			data := out["data"].([]any)
			require.Len(t, data, len(tc.lengths))
			total := 0.0
			for i, want := range tc.lengths {
				d := data[i].(map[string]any)
				assert.Equal(t, "embedding", d["object"])
				assert.InDelta(t, i, d["index"], 0)
				assert.Equal(t, []any{want, 0.5}, d["embedding"])
				total += want
			}
			assert.Equal(t, map[string]any{"prompt_tokens": total, "total_tokens": total}, out["usage"])
			require.Len(t, v.asked, len(tc.lengths))
		})
	}
}

// base64 is what OpenAI's own clients ask for: the vector's 32-bit floats,
// low byte first.
func TestEmbeddingsInBase64(t *testing.T) {
	status, out := post(t, serveEmbeddings(t, &vectored{}), "/v1/embeddings", `{"input":"abcde","encoding_format":"base64"}`)
	require.Equal(t, http.StatusOK, status, out)
	raw, err := base64.StdEncoding.DecodeString(out["data"].([]any)[0].(map[string]any)["embedding"].(string))
	require.NoError(t, err)
	require.Len(t, raw, 8)
	assert.InDelta(t, 5, math.Float32frombits(binary.LittleEndian.Uint32(raw[0:])), 0)
	assert.InDelta(t, 0.5, math.Float32frombits(binary.LittleEndian.Uint32(raw[4:])), 0)
}

// What cannot be answered as asked is refused with a 400 that says why, and
// the model is not asked.
func TestEmbeddingsRefused(t *testing.T) {
	cases := []struct {
		name, body, says string
		err              error
	}{
		{"not JSON", `input=abc`, "not one for embeddings", nil},
		{"no input", `{}`, "a text or a list of texts", nil},
		{"tokens", `{"input":[101,2023,102]}`, "tokens are not taken", nil},
		{"lists of tokens", `{"input":[[101,102]]}`, "tokens are not taken", nil},
		{"an empty list", `{"input":[]}`, "empty list", nil},
		{"too many texts", `{"input":[` + strings.Repeat(`"a",`, 2048) + `"a"]}`, "2049 texts", nil},
		{"another format", `{"input":"a","encoding_format":"hex"}`, "not float or base64", nil},
		{"other dimensions", `{"input":"a","dimensions":256}`, "this model's vectors are 2", nil},
		{"an input too long", `{"input":["a","b"]}`, "input 1", fmt.Errorf("input 1: %w: 9 tokens, and it holds 8", embed.ErrTooLong)},
		{"an input of no tokens", `{"input":["a",""]}`, "input 1", fmt.Errorf("input 1: %w", embed.ErrEmpty)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := &vectored{err: tc.err}
			status, out := post(t, serveEmbeddings(t, v), "/v1/embeddings", tc.body)
			require.Equal(t, http.StatusBadRequest, status, out)
			e := out["error"].(map[string]any)
			assert.Equal(t, "invalid_request_error", e["type"])
			assert.Contains(t, e["message"], tc.says)
			if tc.err == nil {
				assert.Nil(t, v.asked)
			}
		})
	}
}

// A model that has too many waiting, or is stopping, says to come back.
func TestEmbeddingsBusy(t *testing.T) {
	for _, err := range []error{embed.ErrBusy, embed.ErrStopped} {
		ts := serveEmbeddings(t, &vectored{err: err})
		resp, perr := ts.Client().Post(ts.URL+"/v1/embeddings", "application/json", strings.NewReader(`{"input":"a"}`))
		require.NoError(t, perr)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
		assert.Equal(t, "5", resp.Header.Get("Retry-After"))
	}
}

// A model answers one of the two routes, by what it is, and the other says
// which: a 501, as llama.cpp's server gives for embeddings it was not
// started for.
func TestAModelAnswersChatOrEmbeddings(t *testing.T) {
	embeds := serveEmbeddings(t, &vectored{})
	for _, path := range []string{"/v1/chat/completions", "/apply-template"} {
		status, out := post(t, embeds, path, `{"messages":[{"role":"user","content":"hi"}]}`)
		assert.Equal(t, http.StatusNotImplemented, status, path)
		assert.Contains(t, out["error"].(map[string]any)["message"], "/v1/embeddings")
	}
	status, out := post(t, embeds, "/v1/embeddings", `{"input":"a"}`)
	assert.Equal(t, http.StatusOK, status, out)

	chats, _ := serve(t, &scripted{})
	status, out = post(t, chats, "/v1/embeddings", `{"input":"a"}`)
	assert.Equal(t, http.StatusNotImplemented, status)
	assert.Contains(t, out["error"].(map[string]any)["message"], "/v1/chat/completions")
}
