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

// Package server is a served model's HTTP side: OpenAI's chat completions
// over one engine, or its embeddings over one embedder, with the health and
// model routes a client of llama.cpp's own server expects.
//
// A model answers one of the two, by what its weights are: the route of the
// other says so, with a 501.
package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/mediactl/clustarr/pkg/inference/chat"
	"github.com/mediactl/clustarr/pkg/inference/engine"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// maxBody is the most a request may send: a 32k-token conversation with
// its tools is under a megabyte.
const maxBody = 16 << 20

// randomSeed is llama.cpp's word for a seed of its own choosing.
const randomSeed = 0xFFFFFFFF

// Generator answers a prompt. It is an *engine.Engine.
type Generator interface {
	Generate(ctx context.Context, req engine.Request, text func(string)) (engine.Result, error)
}

// Tokenizer is the model's own.
type Tokenizer interface {
	Tokenize(text string) []engine.Token
}

// Server serves one loaded model: Engine and Template for one that writes
// text, Embedder and Dimensions for an embedding model.
type Server struct {
	// Name is the model's name, which /v1/models gives and a completion
	// repeats; a request's own "model" is not looked at, since there is
	// one.
	Name     string
	Engine   Generator
	Tokens   Tokenizer
	Template *chat.Template
	// Embedder is set, and Engine left nil, for an embedding model.
	Embedder Embedder
	// Dimensions is the length of the Embedder's vectors.
	Dimensions int
	// Defaults are the sampling settings a request does not name.
	Defaults engine.Sampling
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Front is the listener's handler from the process's first moment: until a
// model is loaded it answers that one is loading, as llama.cpp's server
// does, so a probe tells loading from gone.
type Front struct {
	mux atomic.Pointer[http.ServeMux]
}

// Serve puts s behind f.
func (f *Front) Serve(s *Server) {
	if s.Now == nil {
		s.Now = time.Now
	}
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) {
		answer(w, http.StatusOK, map[string]string{"status": "ok"})
	}
	mux.HandleFunc("GET /health", ok)
	mux.HandleFunc("GET /v1/health", ok)
	mux.HandleFunc("GET /v1/models", s.models)
	mux.HandleFunc("POST /v1/chat/completions", s.chats(s.complete))
	mux.HandleFunc("POST /apply-template", s.chats(s.prompt))
	mux.HandleFunc("POST /v1/embeddings", s.embeddings)
	f.mux.Store(mux)
}

// Ready says a model is being served.
func (f *Front) Ready() bool { return f.mux.Load() != nil }

func (f *Front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	mux := f.mux.Load()
	if mux == nil {
		refuse(w, http.StatusServiceUnavailable, "unavailable_error", "Loading model")
		return
	}
	mux.ServeHTTP(w, r)
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// refuse answers with an error in OpenAI's shape.
func refuse(w http.ResponseWriter, status int, kind, message string) {
	answer(w, status, map[string]any{"error": map[string]any{"code": status, "type": kind, "message": message}})
}

func (s *Server) models(w http.ResponseWriter, _ *http.Request) {
	answer(w, http.StatusOK, map[string]any{"object": "list", "data": []map[string]any{
		{"id": s.Name, "object": "model", "owned_by": "clustarr"},
	}})
}

// chats is h for a model that writes text, and a refusal for one that does
// not.
func (s *Server) chats(h http.HandlerFunc) http.HandlerFunc {
	if s.Engine != nil {
		return h
	}
	return func(w http.ResponseWriter, _ *http.Request) {
		refuse(w, http.StatusNotImplemented, "not_supported_error", "This is an embedding model and writes no text; ask it at /v1/embeddings.")
	}
}

// prompt answers a chat request with the prompt it would be given to the
// model as, and the grammar its answer would be held to, without asking the
// model: llama.cpp's route of the same name, for whoever wonders what a
// template made of a conversation.
func (s *Server) prompt(w http.ResponseWriter, r *http.Request) {
	req, err := chat.Decode(http.MaxBytesReader(w, r.Body, maxBody))
	var turn *chat.Turn
	if err == nil {
		turn, err = s.Template.Turn(req)
	}
	if err != nil {
		refuse(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	answer(w, http.StatusOK, map[string]any{"prompt": turn.Prompt, "grammar": turn.Grammar, "grammar_triggers": turn.Triggers})
}

func (s *Server) complete(w http.ResponseWriter, r *http.Request) {
	ctx, span := tracing.Start(r.Context(), "model.chat")
	defer span.End()
	log := logging.FromContext(ctx)

	req, err := chat.Decode(http.MaxBytesReader(w, r.Body, maxBody))
	var turn *chat.Turn
	if err == nil {
		turn, err = s.Template.Turn(req)
	}
	if err != nil {
		metrics.ModelRequestsTotal.WithLabelValues("refused").Inc()
		log.InfoContext(ctx, "model: a request refused", "err", err)
		refuse(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}

	res, err := s.Engine.Generate(ctx, engine.Request{
		Prompt:    s.Tokens.Tokenize(turn.Prompt),
		Sampling:  s.sampling(req, turn),
		MaxTokens: req.Limit(),
		Stop:      req.Stop,
	}, nil)
	switch {
	case err == nil:
	case errors.Is(err, engine.ErrPromptTooLong):
		metrics.ModelRequestsTotal.WithLabelValues("refused").Inc()
		log.InfoContext(ctx, "model: a request refused", "err", err)
		refuse(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	case errors.Is(err, engine.ErrBusy), errors.Is(err, engine.ErrStopped):
		metrics.ModelRequestsTotal.WithLabelValues("busy").Inc()
		w.Header().Set("Retry-After", "5")
		refuse(w, http.StatusServiceUnavailable, "unavailable_error", err.Error())
		return
	case r.Context().Err() != nil:
		// Nobody is there to answer.
		metrics.ModelRequestsTotal.WithLabelValues("gone").Inc()
		return
	default:
		metrics.ModelRequestsTotal.WithLabelValues("failed").Inc()
		tracing.RecordError(span, err)
		log.ErrorContext(ctx, "model: a request failed", "err", err)
		refuse(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	s.count(res)

	msg := turn.Parse(res.Text)
	finish := string(res.Finish)
	if len(msg.ToolCalls) > 0 {
		finish = "tool_calls"
	}
	log.DebugContext(ctx, "model: answered", "finish", finish,
		"promptTokens", res.PromptTokens, "cachedTokens", res.CachedTokens, "completionTokens", res.CompletionTokens,
		"queued", res.Queued.String(), "prompt", res.Prompt.String(), "answer", res.Generation.String())

	out := chat.Completion{
		ID: "chatcmpl-" + id(), Object: "chat.completion", Created: s.Now().Unix(), Model: s.Name,
		Usage: usage(res), Timings: timings(res),
	}
	if req.Stream {
		s.stream(w, out, msg, finish, req.StreamOptions.IncludeUsage)
		return
	}
	out.Choices = []chat.Choice{{Message: msg.Reply(), FinishReason: &finish}}
	answer(w, http.StatusOK, out)
}

// stream answers a request that asked for events. The answer is made whole
// first and sent as one event: its reasoning, its content and its calls are
// only told apart once it has ended.
func (s *Server) stream(w http.ResponseWriter, out chat.Completion, msg chat.Message, finish string, withUsage bool) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	event := func(c chat.Completion) {
		b, _ := json.Marshal(c)
		_, _ = w.Write([]byte("data: " + string(b) + "\n\n"))
	}
	use, timed := out.Usage, out.Timings
	out.Object, out.Usage, out.Timings = "chat.completion.chunk", nil, nil

	delta := msg.Reply()
	for i := range delta.ToolCalls {
		delta.ToolCalls[i].Index = &i
	}
	out.Choices = []chat.Choice{{Delta: delta}}
	event(out)
	empty := ""
	out.Choices = []chat.Choice{{Delta: &chat.WireReply{Content: &empty}, FinishReason: &finish}}
	out.Timings = timed
	event(out)
	if withUsage {
		out.Choices, out.Usage, out.Timings = []chat.Choice{}, use, nil
		event(out)
	}
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// sampling is the model's settings with the request's over them, and the
// grammar the turn made.
func (s *Server) sampling(req *chat.Request, turn *chat.Turn) engine.Sampling {
	sm := s.Defaults
	sm.Seed = randomSeed
	set := func(to, from *float32) {
		if from != nil {
			*to = *from
		}
	}
	set(&sm.Temperature, req.Temperature)
	set(&sm.TopP, req.TopP)
	set(&sm.MinP, req.MinP)
	set(&sm.PresencePenalty, req.PresencePenalty)
	set(&sm.FrequencyPenalty, req.FrequencyPenalty)
	if req.TopK != nil {
		sm.TopK = *req.TopK
	}
	if req.Seed != nil {
		sm.Seed = *req.Seed
	}
	sm.Grammar, sm.Triggers = turn.Grammar, turn.Triggers
	return sm
}

func (s *Server) count(res engine.Result) {
	metrics.ModelRequestsTotal.WithLabelValues("ok").Inc()
	metrics.ModelTokensTotal.WithLabelValues("prompt").Add(float64(res.PromptTokens - res.CachedTokens))
	metrics.ModelTokensTotal.WithLabelValues("cached").Add(float64(res.CachedTokens))
	metrics.ModelTokensTotal.WithLabelValues("completion").Add(float64(res.CompletionTokens))
	metrics.ModelRequestSeconds.WithLabelValues("queued").Observe(res.Queued.Seconds())
	metrics.ModelRequestSeconds.WithLabelValues("prompt").Observe(res.Prompt.Seconds())
	metrics.ModelRequestSeconds.WithLabelValues("answer").Observe(res.Generation.Seconds())
}

func usage(res engine.Result) *chat.Usage {
	u := &chat.Usage{PromptTokens: res.PromptTokens, CompletionTokens: res.CompletionTokens, TotalTokens: res.PromptTokens + res.CompletionTokens}
	u.Details.CachedTokens = res.CachedTokens
	return u
}

func timings(res engine.Result) *chat.Timings {
	decoded := res.PromptTokens - res.CachedTokens
	t := &chat.Timings{
		CacheTokens: res.CachedTokens, PromptTokens: decoded, AnswerTokens: res.CompletionTokens,
		PromptMillis: millis(res.Prompt), AnswerMillis: millis(res.Generation), QueuedMillis: millis(res.Queued),
	}
	if s := res.Prompt.Seconds(); s > 0 {
		t.PromptPerSecond = float64(decoded) / s
	}
	if s := res.Generation.Seconds(); s > 0 {
		t.AnswerPerSecond = float64(res.CompletionTokens) / s
	}
	return t
}

func millis(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func id() string {
	raw := make([]byte, 12)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}
