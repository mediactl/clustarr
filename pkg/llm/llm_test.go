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

package llm_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/llm"
)

// talosAnswer is llama-swap's gpt-oss-20b answer to a ranking request on
// talos, 2026-12-16, its reasoning trimmed.
const talosAnswer = `{"choices":[{"finish_reason":"stop","index":0,"message":{"role":"assistant","reasoning_content":"We need...","content":"{\n  \"picks\": [\n    {\n      \"id\": \"c1\",\n      \"reason\": \"Epic sci-fi.\"\n    }\n  ]\n}"}}],"model":"gpt-oss-20b","usage":{"completion_tokens":541,"prompt_tokens":184,"total_tokens":725}}`

func TestJSONSendsTheSchemaAndDecodesTheContent(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		b, _ := io.ReadAll(r.Body)
		assert.NoError(t, json.Unmarshal(b, &body))
		_, _ = io.WriteString(w, talosAnswer)
	}))
	defer srv.Close()
	c := &llm.Client{BaseURL: srv.URL + "/", Model: "gpt-oss-20b"}
	var out struct {
		Picks []struct{ ID, Reason string } `json:"picks"`
	}
	u, err := c.JSON(t.Context(), llm.Request{
		SchemaName: "picks", Schema: map[string]any{"type": "object"}, MaxTokens: 100,
		Messages: []llm.Message{{Role: "user", Content: "hi"}},
	}, &out)
	require.NoError(t, err)
	assert.Equal(t, 541, u.CompletionTokens)
	require.Len(t, out.Picks, 1)
	assert.Equal(t, "c1", out.Picks[0].ID)
	assert.Equal(t, "gpt-oss-20b", body["model"])
	assert.EqualValues(t, 100, body["max_tokens"])
	rf := body["response_format"].(map[string]any)
	assert.Equal(t, "json_schema", rf["type"])
	assert.Equal(t, true, rf["json_schema"].(map[string]any)["strict"])
}

func TestJSONMapsFailures(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
		want   error
	}{
		"5xx":              {502, "bad gateway", llm.ErrUnavailable},
		"429":              {429, "busy", llm.ErrUnavailable},
		"unknown model":    {400, `{"error":"model not found"}`, llm.ErrRefused},
		"not JSON":         {200, `{"choices":[{"finish_reason":"stop","message":{"content":"Here are some films"}}]}`, llm.ErrBadAnswer},
		"cut short":        {200, `{"choices":[{"finish_reason":"length","message":{"content":"{\"picks\":["}}]}`, llm.ErrBadAnswer},
		"no choices":       {200, `{"choices":[]}`, llm.ErrBadAnswer},
		"not a completion": {200, `<html>`, llm.ErrBadAnswer},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, c.body)
			}))
			defer srv.Close()
			var out map[string]any
			_, err := (&llm.Client{BaseURL: srv.URL, Model: "m"}).JSON(t.Context(), llm.Request{Schema: map[string]any{}}, &out)
			assert.ErrorIs(t, err, c.want)
		})
	}
}

func TestJSONUnreachableIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	var out map[string]any
	_, err := (&llm.Client{BaseURL: url, Model: "m"}).JSON(t.Context(), llm.Request{Schema: map[string]any{}}, &out)
	assert.ErrorIs(t, err, llm.ErrUnavailable)
}
