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

// Package stub is an in-cluster stand-in for an OpenAI-compatible chat server
// (llama.cpp behind llama-swap), so the kind end-to-end rig can run the
// recommend agent's turn with no model. The caller is pkg/llm's Client, driven
// by pkg/recommend/harness: an explore phase with tools on, which ends when the
// model answers with no tool calls, then a commit request with tool_choice
// "none" and a json_schema response_format.
//
// It answers, in this order:
//
//   - commit: a response_format schema is present; the content is a document
//     built from the schema (shelf_top and shelf_near get picks from their
//     enums, any other schema its smallest valid document);
//   - explore: tools are offered and tool_choice is not "none"; one call to
//     search_library (else the first tool) until a tool result is in the
//     conversation, then "Nothing more to look up.";
//   - plain: "ok".
//
// It also answers POST /v1/embeddings (the recommend agent's cards encoder):
// for each input a unit vector of 16 numbers drawn from a hash of its text.
//
// GET /_stub/requests lists the last requests it saw (DELETE forgets them) so
// a test can assert what the agent asked.
package stub

import (
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxBodyBytes = 8 << 20
	maxEntries   = 200
	maxToolBytes = 4000
	reason       = "e2e: chosen by the stub"
	callID       = "call_e2e_1"
	doneText     = "Nothing more to look up."
)

// The cases an Entry records.
const (
	CaseCommit      = "commit"
	CaseExploreCall = "explore-call"
	CaseExploreDone = "explore-done"
	CasePlain       = "plain"
	CaseEmbeddings  = "embeddings"
)

// Dimensions is the length of a vector.
const Dimensions = 16

// Entry is one request the stub answered.
type Entry struct {
	At         time.Time `json:"at"`
	Model      string    `json:"model"`
	Messages   int       `json:"messages"`
	Tools      []string  `json:"tools,omitempty"`
	ToolChoice string    `json:"toolChoice,omitempty"`
	SchemaName string    `json:"schemaName,omitempty"`
	// ToolResults is the content of each role=tool message, each cut to 4000 bytes.
	ToolResults []string `json:"toolResults,omitempty"`
	// Inputs is how many texts an embeddings request held, and Prefixed how
	// many of them began "search_document: ".
	Inputs   int `json:"inputs,omitempty"`
	Prefixed int `json:"prefixed,omitempty"`
	// Case is "commit", "explore-call", "explore-done", "plain" or
	// "embeddings".
	Case string `json:"case"`
	// ToolCall is "<name> <arguments>" when it answered a call.
	ToolCall string `json:"toolCall,omitempty"`
	Content  string `json:"content,omitempty"`
}

type request struct {
	Model    string `json:"model"`
	Messages []struct {
		Role      string `json:"role"`
		Content   any    `json:"content"`
		ToolCalls []any  `json:"tool_calls"`
	} `json:"messages"`
	Tools []struct {
		Function struct {
			Name       string         `json:"name"`
			Parameters map[string]any `json:"parameters"`
		} `json:"function"`
	} `json:"tools"`
	ToolChoice     any `json:"tool_choice"`
	ResponseFormat struct {
		JSONSchema struct {
			Name   string         `json:"name"`
			Schema map[string]any `json:"schema"`
		} `json:"json_schema"`
	} `json:"response_format"`
}

type server struct {
	log     *slog.Logger
	mu      sync.Mutex
	entries []Entry
}

// NewHandler returns the stub's handler.
func NewHandler(logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	s := &server{log: logger}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", s.chat)
	mux.HandleFunc("POST /v1/embeddings", s.embeddings)
	mux.HandleFunc("GET /_stub/requests", s.list)
	mux.HandleFunc("DELETE /_stub/requests", s.forget)
	ok := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok"))
	}
	mux.HandleFunc("GET /healthz", ok)
	mux.HandleFunc("GET /health", ok) // an engine's, which a Model's pod is probed at
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func badRequest(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": msg}})
}

func (s *server) list(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	out := slices.Clone(s.entries)
	s.mu.Unlock()
	if out == nil {
		out = []Entry{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) forget(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	s.entries = nil
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) chat(w http.ResponseWriter, r *http.Request) {
	var req request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		badRequest(w, "body is not a chat request: "+err.Error())
		return
	}
	if len(req.Messages) == 0 {
		badRequest(w, "no messages")
		return
	}
	choice, _ := req.ToolChoice.(string)
	e := Entry{
		At: time.Now().UTC(), Model: req.Model, Messages: len(req.Messages),
		ToolChoice: choice, SchemaName: req.ResponseFormat.JSONSchema.Name,
	}
	promptLen, hasToolResult := 0, false
	for _, m := range req.Messages {
		text, _ := m.Content.(string)
		promptLen += len(text)
		if m.Role == "tool" {
			hasToolResult = true
			e.ToolResults = append(e.ToolResults, text[:min(len(text), maxToolBytes)])
		}
	}
	for _, t := range req.Tools {
		e.Tools = append(e.Tools, t.Function.Name)
	}

	msg := map[string]any{"role": "assistant"}
	finish := "stop"
	var answerLen int
	switch {
	case req.ResponseFormat.JSONSchema.Schema != nil:
		e.Case = CaseCommit
		e.Content = commitDocument(req.ResponseFormat.JSONSchema.Name, req.ResponseFormat.JSONSchema.Schema)
		if req.ResponseFormat.JSONSchema.Name == packetSchema && req.Model == BrokenModel {
			e.Content = "not the JSON asked for"
		}
		msg["content"] = e.Content
		answerLen = len(e.Content)
	case len(req.Tools) > 0 && choice != "none" && !hasToolResult:
		e.Case = CaseExploreCall
		pick := 0
		for i, t := range req.Tools {
			if t.Function.Name == "search_library" {
				pick = i
				break
			}
		}
		t := req.Tools[pick]
		args, _ := json.Marshal(requiredArgs(t.Function.Parameters))
		e.ToolCall = t.Function.Name + " " + string(args)
		msg["content"] = nil
		msg["tool_calls"] = []any{map[string]any{
			"id": callID, "type": "function",
			"function": map[string]any{"name": t.Function.Name, "arguments": string(args)},
		}}
		finish = "tool_calls"
		answerLen = len(args)
	case len(req.Tools) > 0 && choice != "none":
		e.Case = CaseExploreDone
		e.Content = doneText
		msg["content"] = doneText
		answerLen = len(doneText)
	default:
		e.Case = CasePlain
		e.Content = "ok"
		msg["content"] = "ok"
		answerLen = 2
	}

	s.record(e)
	s.log.InfoContext(r.Context(), "llm stub: answered", "case", e.Case, "schema", e.SchemaName, "messages", e.Messages)

	completion := max(answerLen/4, 1)
	prompt := promptLen / 4
	writeJSON(w, http.StatusOK, map[string]any{
		"id": "chatcmpl-e2e", "object": "chat.completion", "created": e.At.Unix(), "model": req.Model,
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
		"usage":   map[string]any{"prompt_tokens": prompt, "completion_tokens": completion, "total_tokens": prompt + completion},
	})
}

// record keeps the last maxEntries requests.
func (s *server) record(e Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, e)
	if len(s.entries) > maxEntries {
		s.entries = slices.Clone(s.entries[len(s.entries)-maxEntries:])
	}
}

func (s *server) embeddings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil || len(req.Input) == 0 {
		badRequest(w, "body is not an embeddings request with a list of texts")
		return
	}
	e := Entry{At: time.Now().UTC(), Model: req.Model, Case: CaseEmbeddings, Inputs: len(req.Input)}
	data := make([]any, len(req.Input))
	for i, text := range req.Input {
		if strings.HasPrefix(text, "search_document: ") {
			e.Prefixed++
		}
		data[i] = map[string]any{"object": "embedding", "index": i, "embedding": vector(text)}
	}
	s.record(e)
	s.log.InfoContext(r.Context(), "llm stub: answered", "case", e.Case, "inputs", e.Inputs)
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "model": req.Model, "data": data})
}

// vector is a unit vector of Dimensions numbers, the same for the same text.
func vector(text string) []float32 {
	sum := sha256.Sum256([]byte(text))
	out := make([]float32, Dimensions)
	var sq float64
	for i := range out {
		x := float64(sum[i]) - 127.5
		out[i] = float32(x)
		sq += x * x
	}
	for i := range out {
		out[i] = float32(float64(out[i]) / math.Sqrt(sq))
	}
	return out
}

// requiredArgs fills a tool's required parameters from its schema.
func requiredArgs(params map[string]any) map[string]any {
	out := map[string]any{}
	props, _ := params["properties"].(map[string]any)
	req, _ := params["required"].([]any)
	for _, k := range req {
		name, _ := k.(string)
		sub, _ := props[name].(map[string]any)
		out[name] = minimal(sub)
	}
	return out
}

// minimal is the smallest value a schema accepts.
func minimal(s map[string]any) any {
	if enum, ok := s["enum"].([]any); ok && len(enum) > 0 {
		return enum[0]
	}
	switch s["type"] {
	case "object":
		return requiredArgs(s)
	case "array":
		return []any{}
	case "integer", "number":
		if m, ok := s["minimum"].(float64); ok {
			return m
		}
		return 0
	case "boolean":
		return false
	default:
		return ""
	}
}

func commitDocument(name string, schema map[string]any) string {
	var doc any
	switch name {
	case packetSchema:
		doc = packetDocument()
	case "shelf_top":
		doc = topDocument(schema)
	case "shelf_near":
		doc = nearDocument(schema)
	default:
		doc = minimal(schema)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// The recommendation engine's packet ask (pkg/recommend/packet). BrokenModel,
// named by a collection, answers it with no JSON at all.
const (
	packetSchema = "recommend_packet"
	BrokenModel  = "e2e-broken"
)

// packetDocument is the fixed reply to a packet: one title up two steps, one
// dropped, and one the packet does not hold.
func packetDocument() map[string]any {
	return map[string]any{"moves": []any{
		map[string]any{"n": 12, "nudge": "up2", "reason": reason},
		map[string]any{"n": 2, "nudge": "drop", "why": "wrong_mood", "reason": ""},
		map[string]any{"n": 99, "nudge": "up2", "reason": reason},
	}}
}

// dig walks a schema by keys; nil when a step is missing.
func dig(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		next, ok := m[k].(map[string]any)
		if !ok {
			return nil
		}
		m = next
	}
	return m
}

func enumOf(s map[string]any) []any {
	e, _ := s["enum"].([]any)
	return e
}

// limit is maxItems, or the fallback when the schema sets none.
func limit(s map[string]any, fallback int) int {
	if m, ok := s["maxItems"].(float64); ok {
		return min(int(m), fallback)
	}
	return fallback
}

func topDocument(schema map[string]any) map[string]any {
	top := dig(schema, "properties", "top")
	ids := enumOf(dig(top, "items", "properties", "id"))
	n := min(limit(top, 3), 3, len(ids))
	picks := []any{}
	for _, id := range ids[:n] {
		picks = append(picks, map[string]any{"id": id, "reason": reason, "basis": []any{}})
	}
	return map[string]any{"top": picks, "notes": []any{}, "passed": []any{}}
}

func nearDocument(schema map[string]any) map[string]any {
	panels := dig(schema, "properties", "panels")
	item := dig(panels, "items", "properties")
	ids := enumOf(dig(item, "picks", "items", "properties", "id"))
	per := min(limit(dig(item, "picks"), 4), 4, len(ids))
	type key struct{ field, value string }
	var keys []key
	for _, field := range []string{"seed", "pool"} {
		for _, v := range enumOf(dig(item, field)) {
			s, _ := v.(string)
			keys = append(keys, key{field, s})
		}
	}
	out := []any{}
	cursor := 0
	for _, k := range keys {
		if len(out) >= limit(panels, len(keys)) {
			break
		}
		picks := []any{}
		for range per {
			picks = append(picks, map[string]any{"id": ids[cursor%len(ids)], "reason": reason})
			cursor++
		}
		out = append(out, map[string]any{k.field: k.value, "name": "e2e row", "picks": picks})
	}
	return map[string]any{"next": []any{}, "panels": out, "notes": []any{}, "passed": []any{}}
}
