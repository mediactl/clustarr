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

// Package chat is the conversation side of a served model: an OpenAI chat
// request turned into the prompt the model's own template writes and the
// grammar its answer must fit, and the model's text turned back into a
// message with its reasoning, its content and its tool calls.
//
// It runs no model. The template is the Jinja source the model file carries,
// rendered by github.com/ardanlabs/jinja; nothing here is written for one
// model, but a tool call is only as a template writes it, and two ways of
// writing one are known (Format).
package chat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ErrRequest is a request this package refuses: the caller's to fix.
var ErrRequest = errors.New("chat: bad request")

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRequest}, args...)...)
}

// Request is an OpenAI chat completion request, as much of it as is served.
// Messages and Tools stay as they were sent: the template reads them, and
// the order of their keys is part of the prompt.
type Request struct {
	Model             string          `json:"model"`
	Messages          json.RawMessage `json:"messages"`
	Tools             json.RawMessage `json:"tools"`
	ToolChoice        json.RawMessage `json:"tool_choice"`
	ParallelToolCalls *bool           `json:"parallel_tool_calls"`
	ReasoningEffort   string          `json:"reasoning_effort"`
	ResponseFormat    *ResponseFormat `json:"response_format"`
	// TemplateArguments are variables for the template beyond the request's
	// own (llama.cpp's name for them).
	TemplateArguments json.RawMessage `json:"chat_template_kwargs"`

	MaxTokens           int `json:"max_tokens"`
	MaxCompletionTokens int `json:"max_completion_tokens"`

	Temperature      *float32 `json:"temperature"`
	TopP             *float32 `json:"top_p"`
	TopK             *int32   `json:"top_k"`
	MinP             *float32 `json:"min_p"`
	Seed             *uint32  `json:"seed"`
	PresencePenalty  *float32 `json:"presence_penalty"`
	FrequencyPenalty *float32 `json:"frequency_penalty"`
	Stop             Stops    `json:"stop"`

	Stream        bool `json:"stream"`
	StreamOptions struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
}

// Limit is the most tokens the answer may be; 0 is none named.
func (r *Request) Limit() int {
	if r.MaxCompletionTokens > 0 {
		return r.MaxCompletionTokens
	}
	return max(r.MaxTokens, 0)
}

// ResponseFormat holds the answer to JSON: any object, or a schema's.
type ResponseFormat struct {
	// Type is "text", "json_object" or "json_schema".
	Type       string `json:"type"`
	JSONSchema *struct {
		Name   string         `json:"name"`
		Schema map[string]any `json:"schema"`
	} `json:"json_schema"`
	// Schema is llama.cpp's own place for a schema, beside "json_object".
	Schema map[string]any `json:"schema"`
}

// Stops is OpenAI's "stop": one text or several.
type Stops []string

// UnmarshalJSON reads a string or a list of them.
func (s *Stops) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		*s = nil
		return nil
	}
	if b[0] == '"' {
		var one string
		if err := json.Unmarshal(b, &one); err != nil {
			return err
		}
		*s = Stops{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*s = many
	return nil
}

// Decode reads a request.
func Decode(r io.Reader) (*Request, error) {
	var req Request
	if err := json.NewDecoder(r).Decode(&req); err != nil {
		return nil, refuse("the body is not a chat request: %v", err)
	}
	return &req, nil
}

// Message is what the model answered.
type Message struct {
	// Reasoning is what it wrote before its answer, where its template has
	// it think first.
	Reasoning string
	Content   string
	ToolCalls []ToolCall
}

// ToolCall is one call the model made. Arguments is a JSON object.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// Usage counts a completion's tokens.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	Details          struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

// Timings is what a completion cost in time, under llama.cpp's names.
type Timings struct {
	CacheTokens     int     `json:"cache_n"`
	PromptTokens    int     `json:"prompt_n"`
	PromptMillis    float64 `json:"prompt_ms"`
	PromptPerSecond float64 `json:"prompt_per_second"`
	AnswerTokens    int     `json:"predicted_n"`
	AnswerMillis    float64 `json:"predicted_ms"`
	AnswerPerSecond float64 `json:"predicted_per_second"`
	QueuedMillis    float64 `json:"queued_ms"`
}

// Completion is the answer to a Request, in OpenAI's shape.
type Completion struct {
	ID      string   `json:"id"`
	Object  string   `json:"object"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
	Usage   *Usage   `json:"usage,omitempty"`
	Timings *Timings `json:"timings,omitempty"`
}

// Choice is the one answer of a Completion. Message is set on a whole
// answer and Delta on a piece of a streamed one.
type Choice struct {
	Index        int        `json:"index"`
	Message      *WireReply `json:"message,omitempty"`
	Delta        *WireReply `json:"delta,omitempty"`
	FinishReason *string    `json:"finish_reason"`
}

// WireReply is an assistant message as OpenAI writes it.
type WireReply struct {
	Role string `json:"role,omitempty"`
	// Content is null on a message that only calls tools.
	Content          *string        `json:"content"`
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	ToolCalls        []WireToolCall `json:"tool_calls,omitempty"`
}

// WireToolCall is a tool call as OpenAI writes it.
type WireToolCall struct {
	Index    *int   `json:"index,omitempty"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Reply is m as OpenAI writes it.
func (m Message) Reply() *WireReply {
	out := &WireReply{Role: "assistant", ReasoningContent: m.Reasoning}
	if m.Content != "" || len(m.ToolCalls) == 0 {
		out.Content = &m.Content
	}
	for _, c := range m.ToolCalls {
		w := WireToolCall{ID: c.ID, Type: "function"}
		w.Function.Name, w.Function.Arguments = c.Name, c.Arguments
		out.ToolCalls = append(out.ToolCalls, w)
	}
	return out
}
