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

package server

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"

	"github.com/mediactl/clustarr/pkg/inference/embed"
	"github.com/mediactl/clustarr/pkg/inference/engine"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// maxInputs is the most texts one request may send, OpenAI's own figure.
const maxInputs = 2048

// Embedder makes vectors of tokenised texts. It is an *embed.Embedder.
type Embedder interface {
	Embed(ctx context.Context, inputs [][]engine.Token) (embed.Result, error)
}

// embeddingsRequest is OpenAI's request for vectors. Its "model" is not
// looked at, since there is one, nor its "user".
type embeddingsRequest struct {
	// Input is a text or a list of texts.
	Input json.RawMessage `json:"input"`
	// EncodingFormat is "float", a list of numbers and the default, or
	// "base64", the vector's little-endian 32-bit floats, which is what
	// OpenAI's own clients ask for.
	EncodingFormat string `json:"encoding_format"`
	// Dimensions, when set, must be the model's own: a vector is not cut
	// here.
	Dimensions *int `json:"dimensions"`
}

type embeddingsResponse struct {
	Object string          `json:"object"`
	Data   []embedding     `json:"data"`
	Model  string          `json:"model"`
	Usage  embeddingsUsage `json:"usage"`
}

type embedding struct {
	Object string `json:"object"`
	Index  int    `json:"index"`
	// Embedding is a list of numbers, or text in base64.
	Embedding any `json:"embedding"`
}

type embeddingsUsage struct {
	PromptTokens int `json:"prompt_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

// texts reads a request's input: one text, or a list of them. Lists of
// token numbers, which OpenAI also takes, are refused: they are numbers of
// another model's vocabulary.
func (r *embeddingsRequest) texts() ([]string, error) {
	var one string
	if json.Unmarshal(r.Input, &one) == nil {
		return []string{one}, nil
	}
	var many []string
	if json.Unmarshal(r.Input, &many) != nil {
		return nil, errors.New(`"input" is a text or a list of texts; tokens are not taken, since this model's are its own`)
	}
	switch {
	case len(many) == 0:
		return nil, errors.New(`"input" is an empty list`)
	case len(many) > maxInputs:
		return nil, fmt.Errorf(`"input" has %d texts, and a request takes %d`, len(many), maxInputs)
	}
	return many, nil
}

func (s *Server) embeddings(w http.ResponseWriter, r *http.Request) {
	if s.Embedder == nil {
		refuse(w, http.StatusNotImplemented, "not_supported_error", "This model writes text and gives no embeddings; ask it at /v1/chat/completions.")
		return
	}
	ctx, span := tracing.Start(r.Context(), "model.embed")
	defer span.End()
	log := logging.FromContext(ctx)
	bad := func(err error) {
		metrics.ModelRequestsTotal.WithLabelValues("refused").Inc()
		log.InfoContext(ctx, "model: a request refused", "err", err)
		refuse(w, http.StatusBadRequest, "invalid_request_error", err.Error())
	}

	var req embeddingsRequest
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	if err != nil {
		bad(fmt.Errorf("the request is not one for embeddings: %w", err))
		return
	}
	texts, err := req.texts()
	switch {
	case err != nil:
		bad(err)
		return
	case req.EncodingFormat != "" && req.EncodingFormat != "float" && req.EncodingFormat != "base64":
		bad(fmt.Errorf(`"encoding_format" %q is not float or base64`, req.EncodingFormat))
		return
	case req.Dimensions != nil && *req.Dimensions != s.Dimensions:
		bad(fmt.Errorf(`"dimensions" is %d, and this model's vectors are %d`, *req.Dimensions, s.Dimensions))
		return
	}
	inputs := make([][]engine.Token, len(texts))
	for i, text := range texts {
		inputs[i] = s.Tokens.Tokenize(text)
	}

	res, err := s.Embedder.Embed(ctx, inputs)
	switch {
	case err == nil:
	case errors.Is(err, embed.ErrEmpty), errors.Is(err, embed.ErrTooLong):
		bad(err)
		return
	case errors.Is(err, embed.ErrBusy), errors.Is(err, embed.ErrStopped):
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
	metrics.ModelRequestsTotal.WithLabelValues("ok").Inc()
	metrics.ModelTokensTotal.WithLabelValues("prompt").Add(float64(res.Tokens))
	metrics.ModelRequestSeconds.WithLabelValues("queued").Observe(res.Queued.Seconds())
	metrics.ModelRequestSeconds.WithLabelValues("prompt").Observe(res.Work.Seconds())
	log.DebugContext(ctx, "model: embedded", "inputs", len(inputs), "tokens", res.Tokens,
		"queued", res.Queued.String(), "work", res.Work.String())

	out := embeddingsResponse{
		Object: "list", Model: s.Name, Data: make([]embedding, len(res.Vectors)),
		Usage: embeddingsUsage{PromptTokens: res.Tokens, TotalTokens: res.Tokens},
	}
	for i, v := range res.Vectors {
		out.Data[i] = embedding{Object: "embedding", Index: i, Embedding: v}
		if req.EncodingFormat == "base64" {
			out.Data[i].Embedding = packed(v)
		}
	}
	answer(w, http.StatusOK, out)
}

// packed is a vector as OpenAI's base64 form has it: each number's four
// bytes, low byte first.
func packed(v []float32) string {
	raw := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(raw[4*i:], math.Float32bits(x))
	}
	return base64.StdEncoding.EncodeToString(raw)
}
