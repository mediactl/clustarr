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

// Package embed asks an OpenAI-compatible server for the vectors of titles'
// cards (ADR-0034; the recommendation engine design, section 6.3): "POST
// /v1/embeddings", sixteen cards a request. The endpoint is the operator's,
// in the cluster. No card's text is logged, traced or put in an error.
package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/time/rate"

	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend/content/card"
)

const (
	// Batch is how many cards one request carries.
	Batch = 16
	// Prefix is what the model asks of a document: every card carries it.
	Prefix = "search_document: "
	// QueryPrefix is what it asks of a search typed for documents.
	QueryPrefix = "search_query: "
	// MaxDimensions is the longest vector taken.
	MaxDimensions = 8192
	// MaxResponseBytes caps a response: sixteen vectors of MaxDimensions
	// written as JSON are under 3 MB.
	MaxResponseBytes = 8 << 20
	// shortenings is how often one card is cut before its title goes with no
	// vector.
	shortenings = 3
)

// The waits for a model that is loading. A training heartbeats while it
// waits, so these bound how long one holds the agent, not its ack.
const (
	defaultMaxWait   = 2 * time.Minute
	defaultRetry     = 5 * time.Second
	longestRetry     = 30 * time.Second
	maxMessageLength = 400
)

var (
	// ErrUnavailable is the endpoint unreachable, answering 5xx, or still
	// loading after the wait.
	ErrUnavailable = errors.New("embed: endpoint unavailable")
	// ErrRefused is a 4xx that no shorter card answers.
	ErrRefused = errors.New("embed: request refused")
	// ErrBadAnswer is an answer that is not a vector for each input.
	ErrBadAnswer = errors.New("embed: answer not as asked")
)

// tooLong is how pkg/inference/server names an input past its context: "input
// 3: the input does not fit the model's context: ...".
var tooLong = regexp.MustCompile(`input (\d+):.*context`)

// Client asks one endpoint for one model. The caller owns pacing: Limiter,
// when set, is waited on before each request.
type Client struct {
	// BaseURL is the server's root, without /v1.
	BaseURL string
	Model   string
	HTTP    *http.Client
	Limiter *rate.Limiter
	// MaxWait is the longest one request waits for a loading model; two
	// minutes when zero.
	MaxWait time.Duration
}

// CheckURL refuses a base URL the client is not to be given: one that does not
// parse as an http or https address, or one with a user in it. The error does
// not repeat the URL, which may hold a credential.
func CheckURL(base string) error {
	u, err := url.Parse(base)
	switch {
	case err != nil, u.Scheme != "http" && u.Scheme != "https", u.Host == "":
		return errors.New("embed: the endpoint's URL is no http or https address")
	case u.User != nil:
		return errors.New("embed: the endpoint's URL holds a user, and takes none")
	}
	return nil
}

// bare is err without the URL net/http and net/url put in it.
func bare(err error) error {
	if u, ok := errors.AsType[*url.Error](err); ok {
		return u.Err
	}
	return err
}

// refusal is a 400 that names the input past the model's context.
type refusal struct{ index int }

func (r refusal) Error() string { return fmt.Sprintf("embed: input %d is too long", r.index) }

// Vectors answers one vector for each card's text, in order, the prefix put
// before each. A card the model's context does not take has its overview cut
// by half, up to three times, and then has no vector: nil. On an error the
// vectors already answered are returned with it, so that a caller keeps them.
func (c *Client) Vectors(ctx context.Context, cards []string) ([][]float32, error) {
	out := make([][]float32, len(cards))
	dim := 0
	for start := 0; start < len(cards); start += Batch {
		// pending are the positions of cards still to be answered, and
		// texts what is asked for each.
		var pending []int
		var texts []string
		for i := start; i < min(start+Batch, len(cards)); i++ {
			pending = append(pending, i)
			texts = append(texts, cards[i])
		}
		cuts := map[int]int{}
		for len(pending) > 0 {
			vectors, err := c.request(ctx, Prefix, texts)
			var long refusal
			if errors.As(err, &long) && long.index < len(pending) {
				at := pending[long.index]
				shorter, ok := card.Halve(texts[long.index])
				if ok && cuts[at] < shortenings {
					cuts[at]++
					texts[long.index] = shorter
					continue
				}
				pending = append(pending[:long.index], pending[long.index+1:]...)
				texts = append(texts[:long.index], texts[long.index+1:]...)
				continue
			}
			if err != nil {
				return out, err
			}
			for k, v := range vectors {
				if dim == 0 {
					dim = len(v)
				}
				if len(v) != dim {
					return out, fmt.Errorf("%w: a vector of %d after one of %d", ErrBadAnswer, len(v), dim)
				}
				out[pending[k]] = v
			}
			break
		}
	}
	return out, nil
}

// Query answers the vector of a search typed for cards. It is not logged,
// traced or put in an error.
func (c *Client) Query(ctx context.Context, text string) ([]float32, error) {
	out, err := c.request(ctx, QueryPrefix, []string{text})
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

// request sends one batch, prefix before each text, waiting out a loading
// model.
func (c *Client) request(ctx context.Context, prefix string, texts []string) ([][]float32, error) {
	input := make([]string, len(texts))
	for i, t := range texts {
		input[i] = prefix + t
	}
	body, err := json.Marshal(map[string]any{"model": c.Model, "input": input})
	if err != nil {
		return nil, err
	}
	left := c.MaxWait
	if left <= 0 {
		left = defaultMaxWait
	}
	for {
		vectors, retry, err := c.send(ctx, body, len(texts))
		if retry <= 0 {
			return vectors, err
		}
		if retry > left {
			return nil, err
		}
		left -= retry
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(retry):
		}
	}
}

// send is one HTTP request. A retry above zero says the server asked to be
// asked again after it.
func (c *Client) send(ctx context.Context, body []byte, n int) (vectors [][]float32, retry time.Duration, err error) {
	if c.Limiter != nil {
		if err := c.Limiter.Wait(ctx); err != nil {
			return nil, 0, err
		}
	}
	// net/http quotes an unusable URL's scheme even once unwrapped, so one
	// is not handed to it.
	if CheckURL(c.BaseURL) != nil {
		return nil, 0, fmt.Errorf("%w: the endpoint's URL is not usable", ErrUnavailable)
	}
	ctx, span := tracing.Start(ctx, "recommend.embed.request", trace.WithAttributes(attribute.Int("inputs", n)))
	defer span.End()
	began := time.Now()
	defer func() {
		metrics.RecommendEmbedSeconds.WithLabelValues().Observe(time.Since(began).Seconds())
		tracing.RecordError(span, err)
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/v1/embeddings", bytes.NewReader(body))
	if err != nil {
		// A parse error quotes pieces of the URL even unwrapped.
		return nil, 0, fmt.Errorf("%w: the endpoint's URL does not make a request", ErrUnavailable)
	}
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, fmt.Errorf("%w: %w", ErrUnavailable, bare(err))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return nil, 0, fmt.Errorf("%w: read: %w", ErrUnavailable, err)
	}
	if len(raw) > MaxResponseBytes {
		return nil, 0, fmt.Errorf("%w: over %d bytes", ErrBadAnswer, MaxResponseBytes)
	}
	// A refusal's body is read for the input it names and never repeated: a
	// server may quote what it was sent.
	switch {
	case resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusTooManyRequests:
		return nil, after(resp.Header.Get("Retry-After")), fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	case resp.StatusCode >= 500:
		return nil, 0, fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	case resp.StatusCode == http.StatusBadRequest:
		if i, ok := named(raw); ok {
			return nil, 0, refusal{i}
		}
		return nil, 0, fmt.Errorf("%w: status %d", ErrRefused, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, 0, fmt.Errorf("%w: status %d", ErrRefused, resp.StatusCode)
	}
	vectors, err = decode(raw, n)
	return vectors, 0, err
}

// after is the wait a Retry-After of seconds asks for, a default with none,
// and never over longestRetry.
func after(header string) time.Duration {
	s, err := strconv.Atoi(strings.TrimSpace(header))
	if err != nil || s <= 0 {
		return defaultRetry
	}
	return min(time.Duration(min(s, 3600))*time.Second, longestRetry)
}

// named is the input a 400's message says is past the context.
func named(raw []byte) (int, bool) {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return 0, false
	}
	m := e.Error.Message
	match := tooLong.FindStringSubmatch(m[:min(len(m), maxMessageLength)])
	if match == nil {
		return 0, false
	}
	i, err := strconv.Atoi(match[1])
	return i, err == nil
}

// decode reads n vectors, each at its index, all finite and of one length.
func decode(raw []byte, n int) ([][]float32, error) {
	var answer struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return nil, fmt.Errorf("%w: not a list of vectors", ErrBadAnswer)
	}
	if len(answer.Data) != n {
		return nil, fmt.Errorf("%w: %d vectors for %d inputs", ErrBadAnswer, len(answer.Data), n)
	}
	out := make([][]float32, n)
	for _, d := range answer.Data {
		switch {
		case d.Index < 0 || d.Index >= n || out[d.Index] != nil:
			return nil, fmt.Errorf("%w: index %d", ErrBadAnswer, d.Index)
		case len(d.Embedding) == 0 || len(d.Embedding) > MaxDimensions:
			return nil, fmt.Errorf("%w: a vector of %d", ErrBadAnswer, len(d.Embedding))
		}
		for _, x := range d.Embedding {
			if x != x || math.IsInf(float64(x), 0) {
				return nil, fmt.Errorf("%w: a number that is none", ErrBadAnswer)
			}
		}
		out[d.Index] = d.Embedding
	}
	return out, nil
}
