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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/llm"
)

// chatServer answers every request with status and body and records the
// request's JSON.
func chatServer(t *testing.T, status int, answer string) (*llm.Client, *map[string]any) {
	t.Helper()
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		assert.NoError(t, json.Unmarshal(b, &got))
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	return &llm.Client{BaseURL: srv.URL, Model: "m"}, &got
}

const callsAnswer = `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[
{"id":"a","type":"function","function":{"name":"similar_titles","arguments":"{\"id\":\"1\"}"}},
{"type":"function","function":{"name":"watch_history","arguments":"{}"}}]}}],"usage":{"completion_tokens":7,"prompt_tokens":3}}`

func TestChatSendsToolsChoiceEffortAndParallelCalls(t *testing.T) {
	c, got := chatServer(t, 200, callsAnswer)
	a, err := c.Chat(t.Context(), llm.Chat{
		Messages: []llm.ChatMessage{
			{Role: llm.RoleSystem, Content: "s"},
			{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "x", Name: "t"}}},
			{Role: llm.RoleTool, ToolCallID: "x", Content: "r"},
		},
		Tools:           []llm.Tool{{Name: "similar_titles", Description: "d"}},
		ReasoningEffort: llm.EffortLow,
		MaxTokens:       50,
	})
	require.NoError(t, err)
	require.Len(t, a.ToolCalls, 2)
	assert.Equal(t, "a", a.ToolCalls[0].ID)
	assert.JSONEq(t, `{"id":"1"}`, a.ToolCalls[0].Arguments)
	assert.Equal(t, "call_1", a.ToolCalls[1].ID, "a call with no id is given one")
	assert.Equal(t, 7, a.Usage.CompletionTokens)
	assert.Equal(t, "tool_calls", a.FinishReason)

	g := *got
	assert.Equal(t, "auto", g["tool_choice"])
	assert.Equal(t, true, g["parallel_tool_calls"])
	assert.Equal(t, "low", g["reasoning_effort"])
	assert.EqualValues(t, 50, g["max_tokens"])
	assert.NotContains(t, g, "response_format")
	tools := g["tools"].([]any)
	fn := tools[0].(map[string]any)["function"].(map[string]any)
	assert.Equal(t, "similar_titles", fn["name"])
	assert.Equal(t, "object", fn["parameters"].(map[string]any)["type"], "no parameters still send an object schema")

	msgs := g["messages"].([]any)
	asst := msgs[1].(map[string]any)
	assert.Nil(t, asst["content"], "an assistant message that only calls tools has null content")
	call := asst["tool_calls"].([]any)[0].(map[string]any)
	assert.Equal(t, "{}", call["function"].(map[string]any)["arguments"])
	assert.Equal(t, "x", msgs[2].(map[string]any)["tool_call_id"])
	assert.Equal(t, "s", msgs[0].(map[string]any)["content"])
}

func TestChatToolChoiceNoneWithASchema(t *testing.T) {
	c, got := chatServer(t, 200, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"a\":1}"}}]}`)
	a, err := c.Chat(t.Context(), llm.Chat{
		Messages:   []llm.ChatMessage{{Role: llm.RoleUser, Content: "u"}},
		Tools:      []llm.Tool{{Name: "t"}},
		ToolChoice: "none",
		SchemaName: "picks", Schema: map[string]any{"type": "object"},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":1}`, a.Content)
	assert.Equal(t, "none", (*got)["tool_choice"])
	rf := (*got)["response_format"].(map[string]any)
	assert.Equal(t, "json_schema", rf["type"])
	js := rf["json_schema"].(map[string]any)
	assert.Equal(t, "picks", js["name"])
	assert.Equal(t, true, js["strict"])
	assert.NotContains(t, *got, "reasoning_effort")
	assert.NotContains(t, *got, "max_tokens")
}

func TestChatWithoutToolsSendsNoToolFields(t *testing.T) {
	c, got := chatServer(t, 200, `{"choices":[{"finish_reason":"stop","message":{"content":"hi"}}]}`)
	_, err := c.Chat(t.Context(), llm.Chat{Messages: []llm.ChatMessage{{Role: llm.RoleUser, Content: "u"}}})
	require.NoError(t, err)
	for _, k := range []string{"tools", "tool_choice", "parallel_tool_calls"} {
		assert.NotContains(t, *got, k)
	}
}

func TestChatFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"server error", 500, `oops`, llm.ErrUnavailable},
		{"rate limited", 429, `slow`, llm.ErrUnavailable},
		{"refused", 400, `bad schema`, llm.ErrRefused},
		{"truncated with no calls", 200, `{"choices":[{"finish_reason":"length","message":{"content":"{\"pi"}}]}`, llm.ErrBadAnswer},
		{"no choices", 200, `{"choices":[]}`, llm.ErrBadAnswer},
		{"not json", 200, `<html>`, llm.ErrBadAnswer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := chatServer(t, tc.status, tc.body)
			_, err := c.Chat(t.Context(), llm.Chat{Messages: []llm.ChatMessage{{Role: llm.RoleUser, Content: "u"}}})
			assert.ErrorIs(t, err, tc.want)
		})
	}
}

func TestChatCutShortIsABadAnswerThatSaysSoAndKeepsItsUsage(t *testing.T) {
	c, _ := chatServer(t, 200, `{"choices":[{"finish_reason":"length","message":{"content":""}}],"usage":{"prompt_tokens":1236,"completion_tokens":4000}}`)
	a, err := c.Chat(t.Context(), llm.Chat{Messages: []llm.ChatMessage{{Role: llm.RoleUser, Content: "u"}}})
	require.ErrorIs(t, err, llm.ErrCutShort)
	require.ErrorIs(t, err, llm.ErrBadAnswer, "a caller that knows only a bad answer still retries it")
	assert.Equal(t, 1236, a.Usage.PromptTokens, "the server's count of the prompt comes with it")
	assert.Equal(t, 4000, a.Usage.CompletionTokens)
}

func TestChatCutShortWithCallsStands(t *testing.T) {
	c, _ := chatServer(t, 200, `{"choices":[{"finish_reason":"length","message":{"tool_calls":[{"id":"a","type":"function","function":{"name":"t","arguments":"{}"}}]}}]}`)
	a, err := c.Chat(t.Context(), llm.Chat{Messages: []llm.ChatMessage{{Role: llm.RoleUser, Content: "u"}}})
	require.NoError(t, err)
	assert.Len(t, a.ToolCalls, 1)
}

func TestAnswerMessageCarriesTheCalls(t *testing.T) {
	m := llm.Answer{Content: "c", ToolCalls: []llm.ToolCall{{ID: "a", Name: "t"}}}.Message()
	assert.Equal(t, llm.RoleAssistant, m.Role)
	assert.Equal(t, "c", m.Content)
	require.Len(t, m.ToolCalls, 1)
}

// strict refuses a request that holds chat_template_kwargs, or every request
// when always, with a body that quotes what it was sent.
func strict(t *testing.T, always bool) (*llm.Client, *int) {
	t.Helper()
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		body, _ := io.ReadAll(r.Body)
		if always || strings.Contains(string(body), "chat_template_kwargs") {
			http.Error(w, "unrecognized argument in "+string(body), http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"hi"}}]}`)
	}))
	t.Cleanup(srv.Close)
	return &llm.Client{BaseURL: srv.URL, Model: "m"}, &asked
}

func TestAServerThatRefusesTheThinkingSwitchIsAskedAgainWithout(t *testing.T) {
	ask := llm.Chat{Messages: []llm.ChatMessage{{Role: llm.RoleUser, Content: "born 1980"}}, NoThinking: true}

	c, asked := strict(t, false)
	a, err := c.Chat(t.Context(), ask)
	require.NoError(t, err)
	assert.Equal(t, "hi", a.Content)
	assert.Equal(t, 2, *asked)

	c, asked = strict(t, true)
	_, err = c.Chat(t.Context(), ask)
	require.ErrorIs(t, err, llm.ErrRefused)
	assert.Equal(t, 2, *asked)
	assert.Contains(t, err.Error(), "400")
	assert.NotContains(t, err.Error(), "born 1980", "a refusal's body may quote a person: it is in no error")
}
