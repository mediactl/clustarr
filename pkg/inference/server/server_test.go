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
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/inference/chat"
	"github.com/mediactl/clustarr/pkg/inference/engine"
	"github.com/mediactl/clustarr/pkg/inference/llama"
	"github.com/mediactl/clustarr/pkg/inference/server"
	"github.com/mediactl/clustarr/pkg/llm"
)

// scripted stands where the engine does: it keeps what it was asked and
// answers what the test wrote.
type scripted struct {
	mu      sync.Mutex
	asked   []engine.Request
	prompts []string
	answers []engine.Result
	err     error
}

func (s *scripted) Generate(_ context.Context, req engine.Request, _ func(string)) (engine.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, req)
	if s.err != nil {
		return engine.Result{}, s.err
	}
	res := s.answers[0]
	s.answers = s.answers[1:]
	res.PromptTokens = len(req.Prompt)
	return res, nil
}

// Tokenize is a token a byte, and keeps the text it was given.
func (s *scripted) Tokenize(text string) []engine.Token {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prompts = append(s.prompts, text)
	out := make([]engine.Token, len(text))
	for i := range len(text) {
		out[i] = engine.Token(text[i])
	}
	return out
}

func serve(t *testing.T, s *scripted) (*httptest.Server, *llm.Client) {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "test", "data", "inference", "qwen4.jinja"))
	require.NoError(t, err)
	tpl, err := chat.New(chat.Source{Template: string(src), EOS: "<|im_end|>"})
	require.NoError(t, err)
	front := &server.Front{}
	ts := httptest.NewServer(front)
	t.Cleanup(ts.Close)

	resp, err := ts.Client().Get(ts.URL + "/health")
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, "nothing is served before a model is loaded")
	require.False(t, front.Ready())

	front.Serve(&server.Server{
		Name: "qwen4", Engine: s, Tokens: s, Template: tpl,
		Defaults: engine.Sampling{Temperature: 1, TopK: 20, TopP: 0.95},
		Now:      func() time.Time { return time.Unix(1798675200, 0) },
	})
	require.True(t, front.Ready())
	return ts, &llm.Client{BaseURL: ts.URL, Model: "anything", HTTP: ts.Client()}
}

var search = llm.Tool{Name: "search_library", Description: "Search the library.", Parameters: map[string]any{
	"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}, "limit": map[string]any{"type": "integer"}}, "required": []any{"query"},
}}

// The recommender's client holds a conversation with tools through the
// server: the calls the model writes come back as calls, and go back to it
// as its template writes them.
func TestTheClientsConversation(t *testing.T) {
	s := &scripted{answers: []engine.Result{
		{Finish: engine.FinishStop, CompletionTokens: 40, CachedTokens: 0, Text: "They like crime.</think>\n\n" +
			"<tool_call>\n<function=search_library>\n<parameter=query>\n1995\n</parameter>\n<parameter=limit>\n5\n</parameter>\n</function>\n</tool_call>" +
			"<tool_call>\n<function=search_library>\n<parameter=query>\nheist\n</parameter>\n</function>\n</tool_call>"},
		{Finish: engine.FinishStop, CompletionTokens: 12, CachedTokens: 300, Text: "Collateral fits.</think>\n\nTry Collateral."},
		{Finish: engine.FinishStop, CompletionTokens: 9, Text: "Collateral.</think>\n\n" + `{"title": "Collateral"}`},
		{Finish: engine.FinishLength, CompletionTokens: 64, Text: "I am still thinking about"},
	}}
	_, client := serve(t, s)
	ctx := context.Background()
	convo := []llm.ChatMessage{{Role: llm.RoleSystem, Content: "You recommend films."}, {Role: llm.RoleUser, Content: "Like Heat?"}}

	first, err := client.Chat(ctx, llm.Chat{Messages: convo, Tools: []llm.Tool{search}, ReasoningEffort: llm.EffortLow, MaxTokens: 512})
	require.NoError(t, err)
	assert.Equal(t, "tool_calls", first.FinishReason)
	assert.Empty(t, first.Content)
	require.Len(t, first.ToolCalls, 2)
	assert.Equal(t, "search_library", first.ToolCalls[0].Name)
	assert.JSONEq(t, `{"query":"1995","limit":5}`, first.ToolCalls[0].Arguments, "a string that reads as a number is the string its parameter says it is")
	assert.JSONEq(t, `{"query":"heist"}`, first.ToolCalls[1].Arguments)
	assert.NotEqual(t, first.ToolCalls[0].ID, first.ToolCalls[1].ID)
	assert.Equal(t, 40, first.Usage.CompletionTokens)
	assert.Equal(t, len(s.prompts[0]), first.Usage.PromptTokens)

	asked := s.asked[0]
	assert.Equal(t, 512, asked.MaxTokens)
	assert.NotEmpty(t, asked.Sampling.Grammar)
	assert.NotEmpty(t, asked.Sampling.Triggers, "the model may answer in words, so the grammar waits for a call")
	assert.InDelta(t, 1.0, asked.Sampling.Temperature, 0.001, "the model's own settings where the request names none")
	assert.Equal(t, int32(20), asked.Sampling.TopK)
	assert.Contains(t, s.prompts[0], "Reasoning effort is set to low.")
	assert.True(t, strings.HasSuffix(s.prompts[0], "<|im_start|>assistant\n<think>"))

	convo = append(convo, first.Message(),
		llm.ChatMessage{Role: llm.RoleTool, ToolCallID: first.ToolCalls[0].ID, Content: `[{"title":"Heat"}]`},
		llm.ChatMessage{Role: llm.RoleTool, ToolCallID: first.ToolCalls[1].ID, Content: `[{"title":"Collateral"}]`})
	second, err := client.Chat(ctx, llm.Chat{Messages: convo, Tools: []llm.Tool{search}, ReasoningEffort: llm.EffortLow})
	require.NoError(t, err)
	assert.Equal(t, "stop", second.FinishReason)
	assert.Equal(t, "Try Collateral.", second.Content)
	assert.Empty(t, second.ToolCalls)
	assert.True(t, strings.HasPrefix(s.prompts[1], strings.TrimSuffix(s.prompts[0], "<think>")),
		"the conversation going on begins as it began, which is what lets the engine keep what it decoded")
	assert.Contains(t, s.prompts[1], "<function=search_library>\n<parameter=query>\n1995\n</parameter>\n<parameter=limit>\n5\n</parameter>\n</function>")
	assert.Contains(t, s.prompts[1], `[{"title":"Collateral"}]`)

	// The last answer: the tools still shown, none to be called, held to a
	// schema.
	third, err := client.Chat(ctx, llm.Chat{
		Messages: convo, Tools: []llm.Tool{search}, ToolChoice: "none", SchemaName: "pick",
		Schema: map[string]any{"type": "object", "properties": map[string]any{"title": map[string]any{"type": "string"}}, "required": []any{"title"}},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"title":"Collateral"}`, third.Content)
	assert.Contains(t, s.prompts[2], "search_library")
	assert.NotEmpty(t, s.asked[2].Sampling.Grammar)
	assert.Empty(t, s.asked[2].Sampling.Triggers, "a schema holds from the first token")

	// Out of tokens while still reasoning: nothing was answered.
	_, err = client.Chat(ctx, llm.Chat{Messages: convo, MaxTokens: 64})
	require.ErrorIs(t, err, llm.ErrCutShort)
}

func TestWhatARequestIsRefusedWith(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		body string
		want int
	}{
		"not a request":       {nil, `{"messages":`, http.StatusBadRequest},
		"nothing asked":       {nil, `{"messages":[]}`, http.StatusBadRequest},
		"a prompt too long":   {engine.ErrPromptTooLong, `{"messages":[{"role":"user","content":"Hi"}]}`, http.StatusBadRequest},
		"too many waiting":    {engine.ErrBusy, `{"messages":[{"role":"user","content":"Hi"}]}`, http.StatusServiceUnavailable},
		"the engine stopping": {engine.ErrStopped, `{"messages":[{"role":"user","content":"Hi"}]}`, http.StatusServiceUnavailable},
		"the model failing":   {errors.New("decode failed"), `{"messages":[{"role":"user","content":"Hi"}]}`, http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			ts, _ := serve(t, &scripted{err: tc.err})
			resp, err := ts.Client().Post(ts.URL+"/v1/chat/completions", "application/json", strings.NewReader(tc.body))
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			assert.Equal(t, tc.want, resp.StatusCode)
			var out struct {
				Error struct {
					Code    int
					Type    string
					Message string
				}
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
			assert.Equal(t, tc.want, out.Error.Code)
			assert.NotEmpty(t, out.Error.Message)
			if tc.want == http.StatusServiceUnavailable {
				assert.NotEmpty(t, resp.Header.Get("Retry-After"))
			}
		})
	}
}

func TestTheOtherRoutes(t *testing.T) {
	s := &scripted{answers: []engine.Result{
		{Finish: engine.FinishStop, CompletionTokens: 3, CachedTokens: 2, Prompt: 2 * time.Second, Generation: time.Second, Text: "</think>Hello."},
		{Finish: engine.FinishStop, CompletionTokens: 20, Text: "Hm.</think><tool_call>\n<function=search_library>\n<parameter=query>\nheat\n</parameter>\n</function>\n</tool_call>"},
	}}
	ts, _ := serve(t, s)
	get := func(path string) (int, map[string]any) {
		resp, err := ts.Client().Get(ts.URL + path)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	code, health := get("/health")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "ok", health["status"])
	code, models := get("/v1/models")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "qwen4", models["data"].([]any)[0].(map[string]any)["id"])
	code, _ = get("/v1/nothing")
	assert.Equal(t, http.StatusNotFound, code)

	// What a conversation is given to the model as, without asking it.
	resp, err := ts.Client().Post(ts.URL+"/apply-template", "application/json", strings.NewReader(`{"messages":[{"role":"user","content":"Hi"}],"reasoning_effort":"off"}`))
	require.NoError(t, err)
	var shown struct{ Prompt string }
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&shown))
	_ = resp.Body.Close()
	assert.True(t, strings.HasSuffix(shown.Prompt, "<|im_start|>user\nHi<|im_end|>\n<|im_start|>assistant\n<think></think>"), "%q", shown.Prompt)
	assert.Empty(t, s.asked, "the model was not asked")

	// A request's own settings are over the model's, and what it cost is
	// in the answer.
	resp, err = ts.Client().Post(ts.URL+"/v1/chat/completions", "application/json",
		strings.NewReader(`{"messages":[{"role":"user","content":"Hi"}],"temperature":0,"top_k":1,"seed":7,"stop":["END"],"max_completion_tokens":33}`))
	require.NoError(t, err)
	var whole chat.Completion
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&whole))
	_ = resp.Body.Close()
	asked := s.asked[0]
	assert.Zero(t, asked.Sampling.Temperature)
	assert.Equal(t, int32(1), asked.Sampling.TopK)
	assert.Equal(t, uint32(7), asked.Sampling.Seed)
	assert.InDelta(t, 0.95, asked.Sampling.TopP, 0.001)
	assert.Equal(t, []string{"END"}, asked.Stop)
	assert.Equal(t, 33, asked.MaxTokens)
	assert.Equal(t, "qwen4", whole.Model)
	assert.Equal(t, "chat.completion", whole.Object)
	assert.Equal(t, int64(1798675200), whole.Created)
	require.Len(t, whole.Choices, 1)
	assert.Equal(t, "Hello.", *whole.Choices[0].Message.Content)
	assert.Equal(t, "stop", *whole.Choices[0].FinishReason)
	assert.Equal(t, 2, whole.Usage.Details.CachedTokens)
	assert.Equal(t, whole.Usage.PromptTokens+3, whole.Usage.TotalTokens)
	assert.InDelta(t, 3.0, whole.Timings.AnswerPerSecond, 0.001)
	assert.InDelta(t, 2000.0, whole.Timings.PromptMillis, 0.001)
	assert.Equal(t, whole.Usage.PromptTokens-2, whole.Timings.PromptTokens, "the prompt tokens timed are those decoded")

	// A request for events gets the answer as events.
	resp, err = ts.Client().Post(ts.URL+"/v1/chat/completions", "application/json",
		strings.NewReader(`{"messages":[{"role":"user","content":"Hi"}],"stream":true,"stream_options":{"include_usage":true},
		  "tools":[{"type":"function","function":{"name":"search_library","parameters":{"type":"object","properties":{"query":{"type":"string"}}}}}]}`))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
	var events []chat.Completion
	done := false
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		switch {
		case !ok:
		case data == "[DONE]":
			done = true
		default:
			var ev chat.Completion
			require.NoError(t, json.Unmarshal([]byte(data), &ev))
			events = append(events, ev)
		}
	}
	require.True(t, done)
	require.Len(t, events, 3)
	assert.Equal(t, "chat.completion.chunk", events[0].Object)
	delta := events[0].Choices[0].Delta
	assert.Equal(t, "Hm.", delta.ReasoningContent)
	require.Len(t, delta.ToolCalls, 1)
	assert.Equal(t, 0, *delta.ToolCalls[0].Index)
	assert.JSONEq(t, `{"query":"heat"}`, delta.ToolCalls[0].Function.Arguments)
	assert.Nil(t, events[0].Choices[0].FinishReason)
	assert.Equal(t, "tool_calls", *events[1].Choices[0].FinishReason)
	assert.Empty(t, events[2].Choices)
	assert.Equal(t, 20, events[2].Usage.CompletionTokens)
}

// The whole of it on a real model: llama.cpp, the engine, a template, HTTP.
// It needs what pkg/inference/llama's tests need.
func TestARealModelAnswersOverHTTP(t *testing.T) {
	lib, path := os.Getenv("CLUSTARR_LLAMA_LIB"), os.Getenv("CLUSTARR_LLAMA_TEST_MODEL")
	if lib == "" || path == "" {
		t.Skip("CLUSTARR_LLAMA_LIB and CLUSTARR_LLAMA_TEST_MODEL are not set")
	}
	m, err := llama.Load(llama.Options{Library: lib, Path: path, ContextTokens: 256, Sequences: 2})
	require.NoError(t, err)
	e := engine.New(m, engine.Options{})
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = e.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-stopped; m.Close() })

	// The test model tells stories and has no template of its own.
	tpl, err := chat.New(chat.Source{Template: `{% for m in messages %}{{ m.content }}{% endfor %}`})
	require.NoError(t, err)
	front := &server.Front{}
	front.Serve(&server.Server{Name: "stories", Engine: e, Tokens: m, Template: tpl, Defaults: m.Defaults()})
	ts := httptest.NewServer(front)
	t.Cleanup(ts.Close)

	ask := func(body string) chat.Completion {
		resp, err := ts.Client().Post(ts.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var out chat.Completion
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		return out
	}
	const story = `{"messages":[{"role":"user","content":"Once upon a time, there was a little girl named Lily. She"}],"temperature":0,"max_tokens":24`
	first := ask(story + `}`)
	require.NotEmpty(t, *first.Choices[0].Message.Content)
	assert.Equal(t, "length", *first.Choices[0].FinishReason)
	assert.Equal(t, 24, first.Usage.CompletionTokens)
	assert.Zero(t, first.Usage.Details.CachedTokens)
	assert.Positive(t, first.Timings.AnswerPerSecond)

	again := ask(story + `}`)
	assert.Equal(t, *first.Choices[0].Message.Content, *again.Choices[0].Message.Content)
	assert.Equal(t, again.Usage.PromptTokens-1, again.Usage.Details.CachedTokens)

	held := ask(story + `,"response_format":{"type":"json_schema","json_schema":{"name":"a","schema":{"type":"object","properties":{"n":{"type":"integer","minimum":1,"maximum":9}},"required":["n"]}}}}`)
	var got struct{ N int }
	require.NoError(t, json.Unmarshal([]byte(*held.Choices[0].Message.Content), &got), *held.Choices[0].Message.Content)
	assert.Equal(t, "stop", *held.Choices[0].FinishReason)
	assert.Positive(t, got.N)

	resp, err := ts.Client().Post(ts.URL+"/v1/chat/completions", "application/json",
		strings.NewReader(`{"messages":[{"role":"user","content":"`+strings.Repeat("Once upon a time. ", 200)+`"}]}`))
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "a prompt longer than the context")
}
