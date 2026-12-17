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

// Package llm is a client for an OpenAI-compatible chat completions
// endpoint (llama-swap, llama.cpp's server, vLLM) asked for one JSON answer
// shaped by a JSON schema.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"golang.org/x/time/rate"

	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// MaxResponseBytes caps a completion's body: a reasoning model's answer
// with its reasoning is a few tens of kilobytes.
const MaxResponseBytes = 1 << 20

var (
	// ErrUnavailable is the endpoint unreachable, or answering 5xx or 429:
	// worth asking again later.
	ErrUnavailable = errors.New("llm: endpoint unavailable")
	// ErrRefused is a 4xx other than 429: the request is wrong (an unknown
	// model, a schema the server cannot take) and asking again will not help.
	ErrRefused = errors.New("llm: request refused")
	// ErrBadAnswer is an answer that is not the JSON the schema asked for,
	// or one cut short by the token limit.
	ErrBadAnswer = errors.New("llm: answer not as asked")
	// ErrCutShort is an answer the token limit ended before it was whole:
	// an ErrBadAnswer, and one a caller can ask again for with less
	// reasoning.
	ErrCutShort = errors.New("cut short at the token limit")
)

// Client asks one model. The caller owns pacing: Limiter, when set, is
// waited on before each request.
type Client struct {
	// BaseURL is the server's root, without /v1.
	BaseURL string
	Model   string
	// APIKey, when set, is sent as the bearer token.
	APIKey  string
	HTTP    *http.Client
	Limiter *rate.Limiter
}

// Message is one chat message.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Request is one question: messages, and the schema the answer must fit.
type Request struct {
	Messages []Message
	// SchemaName names the schema to the server.
	SchemaName string
	// Schema is a JSON schema object; the server constrains its output to it.
	Schema map[string]any
	// MaxTokens bounds the answer, a reasoning model's reasoning included.
	MaxTokens int
}

// Usage is the server's token count for one answer.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type completion struct {
	Choices []struct {
		Message struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage Usage `json:"usage"`
}

// JSON asks the model and decodes its answer into out.
func (c *Client) JSON(ctx context.Context, req Request, out any) (Usage, error) {
	ctx, span := tracing.Start(ctx, "llm.chat")
	defer span.End()
	u, err := c.json(ctx, req, out)
	if err != nil {
		tracing.RecordError(span, err)
	}
	return u, err
}

func (c *Client) json(ctx context.Context, req Request, out any) (Usage, error) {
	body := map[string]any{
		"model":    c.Model,
		"messages": req.Messages,
		"response_format": map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name": req.SchemaName, "strict": true, "schema": req.Schema,
			},
		},
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	cmp, err := c.post(ctx, body)
	if err != nil {
		return Usage{}, err
	}
	ch := cmp.Choices[0]
	if ch.FinishReason == "length" {
		return cmp.Usage, fmt.Errorf("%w: %w", ErrBadAnswer, ErrCutShort)
	}
	if err := json.Unmarshal([]byte(ch.Message.Content), out); err != nil {
		return cmp.Usage, fmt.Errorf("%w: content: %w", ErrBadAnswer, err)
	}
	return cmp.Usage, nil
}

// post sends one chat completions body and reads the first choice of the
// answer through the cap. Its error is ErrUnavailable, ErrRefused or
// ErrBadAnswer, or the context's.
func (c *Client) post(ctx context.Context, body map[string]any) (*completion, error) {
	if c.Limiter != nil {
		if err := c.Limiter.Wait(ctx); err != nil {
			return nil, err
		}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	hr.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		hr.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(hr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read: %w", ErrUnavailable, err)
	}
	if len(raw) > MaxResponseBytes {
		return nil, fmt.Errorf("%w: answer over %d bytes", ErrBadAnswer, MaxResponseBytes)
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	case resp.StatusCode >= 400:
		return nil, fmt.Errorf("%w: status %d: %s", ErrRefused, resp.StatusCode, snippet(raw))
	}
	var cmp completion
	if err := json.Unmarshal(raw, &cmp); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadAnswer, err)
	}
	if len(cmp.Choices) == 0 {
		return nil, fmt.Errorf("%w: no choices", ErrBadAnswer)
	}
	return &cmp, nil
}

// snippet is the start of a refusal's body, for the error.
func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}
