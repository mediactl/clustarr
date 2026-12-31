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

package stub

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/recommend/content/embed"
)

func start(t *testing.T) (*httptest.Server, *llm.Client) {
	t.Helper()
	srv := httptest.NewServer(NewHandler(slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	return srv, &llm.Client{BaseURL: srv.URL, Model: "m", HTTP: srv.Client()}
}

func searchTool() llm.Tool {
	return llm.Tool{
		Name: "search_library",
		Parameters: map[string]any{
			"type":     "object",
			"required": []string{"kind"},
			"properties": map[string]any{
				"kind":  map[string]any{"type": "string", "enum": []string{"movie", "series"}},
				"limit": map[string]any{"type": "integer"},
			},
		},
	}
}

func idEnum(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "tmdb:" + string(rune('a'+i))
	}
	return out
}

func obj(required []string, props map[string]any) map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": required, "properties": props}
}

func arr(items map[string]any, limit int) map[string]any {
	return map[string]any{"type": "array", "items": items, "maxItems": limit}
}

func enumStr(v []string) map[string]any { return map[string]any{"type": "string", "enum": v} }

func common() map[string]any {
	return map[string]any{
		"notes":  arr(obj([]string{"text"}, map[string]any{"text": map[string]any{"type": "string"}}), 3),
		"passed": arr(obj([]string{"id"}, map[string]any{"id": enumStr(idEnum(5))}), 3),
	}
}

func topSchema() map[string]any {
	props := common()
	props["top"] = arr(obj([]string{"id", "reason", "basis"}, map[string]any{
		"id": enumStr(idEnum(5)), "reason": map[string]any{"type": "string"},
		"basis": arr(map[string]any{"type": "string"}, 6),
	}), 10)
	return obj([]string{"top", "notes", "passed"}, props)
}

func nearSchema(seeds, pools []string, ids []string) map[string]any {
	panel := map[string]any{
		"picks": arr(obj([]string{"id", "reason"}, map[string]any{
			"id": enumStr(ids), "reason": map[string]any{"type": "string"},
		}), 5),
		"name": map[string]any{"type": "string"},
	}
	if len(seeds) > 0 {
		panel["seed"] = enumStr(seeds)
	}
	if len(pools) > 0 {
		panel["pool"] = enumStr(pools)
	}
	props := common()
	props["next"] = arr(obj([]string{"id"}, map[string]any{"id": enumStr(ids)}), 0)
	props["panels"] = arr(obj([]string{"picks"}, panel), len(seeds)+len(pools))
	return obj([]string{"next", "panels", "notes", "passed"}, props)
}

func user() []llm.ChatMessage {
	return []llm.ChatMessage{{Role: llm.RoleSystem, Content: "sys"}, {Role: llm.RoleUser, Content: "recommend"}}
}

func TestExploreCallsSearchLibraryThenFinishes(t *testing.T) {
	_, c := start(t)
	other := llm.Tool{Name: "get_titles"}

	ans, err := c.Chat(t.Context(), llm.Chat{Messages: user(), Tools: []llm.Tool{other, searchTool()}})
	require.NoError(t, err)
	require.Len(t, ans.ToolCalls, 1)
	assert.Equal(t, "search_library", ans.ToolCalls[0].Name)
	assert.JSONEq(t, `{"kind":"movie"}`, ans.ToolCalls[0].Arguments)
	assert.Equal(t, "call_e2e_1", ans.ToolCalls[0].ID)
	assert.Equal(t, "tool_calls", ans.FinishReason)
	assert.Empty(t, ans.Content)

	msgs := append(user(), ans.Message(), llm.ChatMessage{Role: llm.RoleTool, ToolCallID: "call_e2e_1", Content: "[]"})
	ans, err = c.Chat(t.Context(), llm.Chat{Messages: msgs, Tools: []llm.Tool{searchTool()}})
	require.NoError(t, err)
	assert.Empty(t, ans.ToolCalls)
	assert.Equal(t, "Nothing more to look up.", ans.Content)
	assert.Equal(t, "stop", ans.FinishReason)
	assert.Positive(t, ans.Usage.CompletionTokens)
}

func TestPlainAnswersOK(t *testing.T) {
	_, c := start(t)
	ans, err := c.Chat(t.Context(), llm.Chat{Messages: user(), Tools: []llm.Tool{searchTool()}, ToolChoice: "none"})
	require.NoError(t, err)
	assert.Equal(t, "ok", ans.Content)
	assert.Equal(t, "stop", ans.FinishReason)
}

func TestCommitTop(t *testing.T) {
	_, c := start(t)
	ans, err := c.Chat(t.Context(), llm.Chat{
		Messages: user(), Tools: []llm.Tool{searchTool()}, ToolChoice: "none",
		SchemaName: "shelf_top", Schema: topSchema(),
	})
	require.NoError(t, err)
	assert.Equal(t, "stop", ans.FinishReason)
	var doc struct {
		Top []struct {
			ID    string   `json:"id"`
			Basis []string `json:"basis"`
		} `json:"top"`
		Notes  []any `json:"notes"`
		Passed []any `json:"passed"`
	}
	require.NoError(t, json.Unmarshal([]byte(ans.Content), &doc))
	require.Len(t, doc.Top, 3)
	seen := map[string]bool{}
	for _, p := range doc.Top {
		assert.Contains(t, idEnum(5), p.ID)
		seen[p.ID] = true
		assert.NotNil(t, p.Basis)
	}
	assert.Len(t, seen, 3)
	assert.NotNil(t, doc.Notes)
	assert.NotNil(t, doc.Passed)
}

func TestCommitNear(t *testing.T) {
	ids := idEnum(8)
	tests := []struct {
		name         string
		seeds, pools []string
		wantPanels   int
	}{
		{"two seeds", []string{"s1", "s2"}, nil, 2},
		{"seed and pool", []string{"s1"}, []string{"p1"}, 2},
		{"pool only", nil, []string{"p1"}, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, c := start(t)
			ans, err := c.Chat(t.Context(), llm.Chat{
				Messages: user(), ToolChoice: "none",
				SchemaName: "shelf_near", Schema: nearSchema(tc.seeds, tc.pools, ids),
			})
			require.NoError(t, err)
			var doc struct {
				Next   []any `json:"next"`
				Panels []struct {
					Seed  string `json:"seed"`
					Pool  string `json:"pool"`
					Name  string `json:"name"`
					Picks []struct {
						ID string `json:"id"`
					} `json:"picks"`
				} `json:"panels"`
			}
			require.NoError(t, json.Unmarshal([]byte(ans.Content), &doc))
			require.Len(t, doc.Panels, tc.wantPanels)
			assert.Empty(t, doc.Next)
			seen := map[string]bool{}
			for _, p := range doc.Panels {
				assert.True(t, p.Seed != "" || p.Pool != "")
				assert.Equal(t, "e2e row", p.Name)
				require.NotEmpty(t, p.Picks)
				for _, pick := range p.Picks {
					assert.Contains(t, ids, pick.ID)
					assert.False(t, seen[pick.ID], "id %s repeated", pick.ID)
					seen[pick.ID] = true
				}
			}
		})
	}
}

func TestCommitOtherSchemaIsMinimal(t *testing.T) {
	_, c := start(t)
	schema := obj([]string{"label", "n", "tags", "ok", "kind"}, map[string]any{
		"label": map[string]any{"type": "string"},
		"n":     map[string]any{"type": "integer", "minimum": 2},
		"tags":  arr(map[string]any{"type": "string"}, 3),
		"ok":    map[string]any{"type": "boolean"},
		"kind":  enumStr([]string{"x", "y"}),
		"extra": map[string]any{"type": "string"},
	})
	ans, err := c.Chat(t.Context(), llm.Chat{Messages: user(), SchemaName: "other", Schema: schema})
	require.NoError(t, err)
	assert.JSONEq(t, `{"label":"","n":2,"tags":[],"ok":false,"kind":"x"}`, ans.Content)
}

func TestRequestLog(t *testing.T) {
	srv, c := start(t)
	ctx := t.Context()
	_, err := c.Chat(ctx, llm.Chat{Messages: user(), Tools: []llm.Tool{searchTool()}})
	require.NoError(t, err)
	msgs := append(user(), llm.ChatMessage{Role: llm.RoleTool, ToolCallID: "x", Content: strings.Repeat("a", 5000)})
	_, err = c.Chat(ctx, llm.Chat{Messages: msgs, Tools: []llm.Tool{searchTool()}})
	require.NoError(t, err)
	_, err = c.Chat(ctx, llm.Chat{Messages: user(), Tools: []llm.Tool{searchTool()}, ToolChoice: "none", SchemaName: "shelf_top", Schema: topSchema()})
	require.NoError(t, err)
	_, err = c.Chat(ctx, llm.Chat{Messages: user()})
	require.NoError(t, err)

	get := func() []Entry {
		resp, err := srv.Client().Get(srv.URL + "/_stub/requests")
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		var out []Entry
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		return out
	}
	got := get()
	require.Len(t, got, 4)
	cases := make([]string, len(got))
	for i, e := range got {
		cases[i] = e.Case
	}
	assert.Equal(t, []string{"explore-call", "explore-done", "commit", "plain"}, cases)
	assert.Equal(t, []string{"search_library"}, got[0].Tools)
	assert.Equal(t, `search_library {"kind":"movie"}`, got[0].ToolCall)
	require.Len(t, got[1].ToolResults, 1)
	assert.Len(t, got[1].ToolResults[0], 4000)
	assert.Equal(t, "shelf_top", got[2].SchemaName)
	assert.Equal(t, "none", got[2].ToolChoice)
	assert.Equal(t, "m", got[0].Model)

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, srv.URL+"/_stub/requests", nil)
	require.NoError(t, err)
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
	assert.Empty(t, get())
}

func TestRequestLogIsCapped(t *testing.T) {
	srv, c := start(t)
	for range maxEntries + 5 {
		_, err := c.Chat(t.Context(), llm.Chat{Messages: user()})
		require.NoError(t, err)
	}
	resp, err := srv.Client().Get(srv.URL + "/_stub/requests")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var out []Entry
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	assert.Len(t, out, maxEntries)
}

func TestBadRequestsAndRoutes(t *testing.T) {
	srv, _ := start(t)
	tests := []struct {
		name, method, path, body string
		want                     int
	}{
		{"not json", http.MethodPost, "/v1/chat/completions", "nope", 400},
		{"no messages", http.MethodPost, "/v1/chat/completions", `{"model":"m","messages":[]}`, 400},
		{"healthz", http.MethodGet, "/healthz", "", 200},
		{"empty log", http.MethodGet, "/_stub/requests", "", 200},
		{"unknown", http.MethodGet, "/nope", "", 404},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), tc.method, srv.URL+tc.path, strings.NewReader(tc.body))
			require.NoError(t, err)
			resp, err := srv.Client().Do(req)
			require.NoError(t, err)
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			assert.Equal(t, tc.want, resp.StatusCode)
			switch tc.name {
			case "not json", "no messages":
				assert.Contains(t, string(b), `"error":{"message"`)
			case "empty log":
				assert.JSONEq(t, `[]`, string(b))
			}
		})
	}
}

// The route answers the recommend agent's own client.
func TestEmbeddings(t *testing.T) {
	srv, _ := start(t)
	c := &embed.Client{BaseURL: srv.URL, Model: "m", HTTP: srv.Client()}
	got, err := c.Vectors(t.Context(), []string{"Title: A", "Title: B", "Title: A"})
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.Len(t, got[0], Dimensions)
	assert.Equal(t, got[0], got[2])
	assert.NotEqual(t, got[0], got[1])
	var sq float64
	for _, x := range got[0] {
		sq += float64(x) * float64(x)
	}
	assert.InDelta(t, 1, sq, 1e-5)
}
