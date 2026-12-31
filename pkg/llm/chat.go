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

package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// The roles of a chat message.
const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// Reasoning efforts the server takes (llama.cpp's reasoning_effort).
const (
	EffortLow  = "low"
	EffortHigh = "high"
)

// Tool names a function the model may call. Parameters is a JSON schema
// object; llama.cpp binds a call's arguments to it as the model writes them.
type Tool struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// ToolCall is one call the model made. Arguments is the JSON the model
// wrote, which the server has bound to the tool's schema.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// ChatMessage is one message of a conversation with tools: a system or
// user message, an assistant message that may hold several tool calls, or
// a tool's result (ToolCallID names the call it answers).
type ChatMessage struct {
	Role       string
	Content    string
	ToolCalls  []ToolCall
	ToolCallID string
}

// MarshalJSON writes the OpenAI shape: content is null on an assistant
// message that only calls tools.
func (m ChatMessage) MarshalJSON() ([]byte, error) {
	out := map[string]any{"role": m.Role}
	if m.Content != "" || len(m.ToolCalls) == 0 {
		out["content"] = m.Content
	} else {
		out["content"] = nil
	}
	if len(m.ToolCalls) > 0 {
		calls := make([]map[string]any, len(m.ToolCalls))
		for i, tc := range m.ToolCalls {
			args := tc.Arguments
			if args == "" {
				args = "{}"
			}
			calls[i] = map[string]any{
				"id": tc.ID, "type": "function",
				"function": map[string]any{"name": tc.Name, "arguments": args},
			}
		}
		out["tool_calls"] = calls
	}
	if m.ToolCallID != "" {
		out["tool_call_id"] = m.ToolCallID
	}
	return json.Marshal(out)
}

// Chat is one step of a conversation: the messages so far, the tools the
// model may call, and, with a Schema and no Tools, the JSON the answer
// must fit.
type Chat struct {
	Messages []ChatMessage
	Tools    []Tool
	// ToolChoice is "auto" (the default with Tools), "none" or "required".
	ToolChoice string
	// ReasoningEffort is EffortLow or EffortHigh; empty is the server's.
	ReasoningEffort string
	// NoThinking turns a reasoning model's thinking off through its chat
	// template (llama.cpp's chat_template_kwargs enable_thinking).
	NoThinking bool
	// SchemaName and Schema, when Schema is set, constrain the answer's
	// content to a JSON schema.
	SchemaName string
	Schema     map[string]any
	MaxTokens  int
}

// Answer is what the model said: its text, or the calls it made, which may
// be several.
type Answer struct {
	Content      string
	ToolCalls    []ToolCall
	FinishReason string
	Usage        Usage
}

// Message is the answer as the next turn's assistant message.
func (a Answer) Message() ChatMessage {
	return ChatMessage{Role: RoleAssistant, Content: a.Content, ToolCalls: a.ToolCalls}
}

// Chat sends one step. An answer cut short at the token limit is
// ErrCutShort, which is an ErrBadAnswer, unless it made tool calls; its
// Usage is still the server's.
func (c *Client) Chat(ctx context.Context, req Chat) (Answer, error) {
	ctx, span := tracing.Start(ctx, "llm.chat.tools")
	defer span.End()
	a, err := c.chat(ctx, req)
	if err != nil {
		tracing.RecordError(span, err)
	}
	return a, err
}

func (c *Client) chat(ctx context.Context, req Chat) (Answer, error) {
	body := map[string]any{"model": c.Model, "messages": req.Messages}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, len(req.Tools))
		for i, t := range req.Tools {
			params := t.Parameters
			if params == nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			tools[i] = map[string]any{"type": "function", "function": map[string]any{
				"name": t.Name, "description": t.Description, "parameters": params,
			}}
		}
		body["tools"] = tools
		choice := req.ToolChoice
		if choice == "" {
			choice = "auto"
		}
		body["tool_choice"] = choice
		// Several calls in one message are the point of the harness.
		body["parallel_tool_calls"] = true
	}
	if req.ReasoningEffort != "" {
		body["reasoning_effort"] = req.ReasoningEffort
	}
	if req.NoThinking {
		body["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
	}
	if req.Schema != nil {
		body["response_format"] = map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name": req.SchemaName, "strict": true, "schema": req.Schema,
			},
		}
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	cmp, err := c.post(ctx, body)
	// chat_template_kwargs is no part of OpenAI's route, and a strict server
	// refuses the request that holds it: such a refusal is asked once more
	// without.
	if req.NoThinking && errors.Is(err, ErrRefused) {
		delete(body, "chat_template_kwargs")
		cmp, err = c.post(ctx, body)
	}
	if err != nil {
		return Answer{}, err
	}
	ch := cmp.Choices[0]
	a := Answer{Content: ch.Message.Content, FinishReason: ch.FinishReason, Usage: cmp.Usage}
	for i, tc := range ch.Message.ToolCalls {
		id := tc.ID
		if id == "" {
			id = fmt.Sprintf("call_%d", i)
		}
		a.ToolCalls = append(a.ToolCalls, ToolCall{ID: id, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
	}
	if ch.FinishReason == "length" && len(a.ToolCalls) == 0 {
		return a, fmt.Errorf("%w: %w", ErrBadAnswer, ErrCutShort)
	}
	return a, nil
}
