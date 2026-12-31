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

package embed_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content/card"
	"github.com/mediactl/clustarr/pkg/recommend/content/embed"
)

type server struct {
	mu       sync.Mutex
	requests [][]string
	// answer writes the response to the k-th request, or says it did not.
	answer func(w http.ResponseWriter, k int, input []string) bool
}

func (s *server) client(t *testing.T) *embed.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/embeddings" || json.Unmarshal(b, &req) != nil || req.Model != "m" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		s.mu.Lock()
		k := len(s.requests)
		s.requests = append(s.requests, req.Input)
		s.mu.Unlock()
		if s.answer != nil && s.answer(w, k, req.Input) {
			return
		}
		vectors(w, req.Input)
	}))
	t.Cleanup(srv.Close)
	return &embed.Client{BaseURL: srv.URL + "/", Model: "m", HTTP: srv.Client(), Limiter: rate.NewLimiter(rate.Inf, 1)}
}

// vectors answers each input with its length, out of order.
func vectors(w http.ResponseWriter, input []string) {
	var data []map[string]any
	for i, in := range slices.Backward(input) {
		data = append(data, map[string]any{"index": i, "embedding": []float32{float32(len(in)), 1}})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

// cards are n cards of invented films, written by the card package.
func cards(n int, summary int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = card.Text(recommend.Title{Kind: recommend.KindMovie, Title: fmt.Sprintf("Film %02d", i), Summary: strings.Repeat("x", summary)}, nil)
	}
	return out
}

func TestSixteenCardsARequestEachWithThePrefix(t *testing.T) {
	s := &server{}
	in := cards(35, 3)
	got, err := s.client(t).Vectors(t.Context(), in)
	require.NoError(t, err)
	require.Len(t, s.requests, 3)
	assert.Len(t, s.requests[0], 16)
	assert.Len(t, s.requests[1], 16)
	assert.Len(t, s.requests[2], 3)
	assert.Equal(t, "search_document: "+in[16], s.requests[1][0])
	require.Len(t, got, 35)
	for i := range got {
		require.Equal(t, []float32{float32(len("search_document: " + in[i])), 1}, got[i])
	}
}

// refuseLongerThan answers as pkg/inference/server does an input past the
// context.
func refuseLongerThan(limit int) func(http.ResponseWriter, int, []string) bool {
	return func(w http.ResponseWriter, _ int, input []string) bool {
		for i, in := range input {
			if len(in) > limit {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
					"message": fmt.Sprintf("input %d: the input does not fit the model's context: 900 tokens, and it holds 512", i),
				}})
				return true
			}
		}
		return false
	}
}

func TestACardTooLongIsShortenedAndAskedAgain(t *testing.T) {
	in := cards(3, 3)
	in[1] = cards(1, 400)[0]
	s := &server{answer: refuseLongerThan(200)}
	got, err := s.client(t).Vectors(t.Context(), in)
	require.NoError(t, err)
	// 400 characters, then 200, then 100, which fits.
	require.Len(t, s.requests, 3)
	assert.Contains(t, s.requests[2][1], "Overview: "+strings.Repeat("x", 100))
	assert.NotContains(t, s.requests[2][1], strings.Repeat("x", 101))
	for _, v := range got {
		assert.NotNil(t, v)
	}
}

func TestACardStillTooLongAfterThreeCutsHasNoVector(t *testing.T) {
	in := cards(3, 3)
	in[1] = cards(1, 600)[0]
	s := &server{answer: refuseLongerThan(100)}
	got, err := s.client(t).Vectors(t.Context(), in)
	require.NoError(t, err)
	// The first ask, three cuts (300, 150, 75 characters), then without it.
	require.Len(t, s.requests, 5)
	assert.Len(t, s.requests[4], 2)
	assert.NotNil(t, got[0])
	assert.Nil(t, got[1])
	assert.NotNil(t, got[2])
}

func TestALoadingModelIsWaitedFor(t *testing.T) {
	loading := func(times int) func(http.ResponseWriter, int, []string) bool {
		return func(w http.ResponseWriter, k int, _ []string) bool {
			if k >= times {
				return false
			}
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
	}
	s := &server{answer: loading(1)}
	began := time.Now()
	got, err := s.client(t).Vectors(t.Context(), cards(1, 3))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, time.Since(began), time.Second)
	assert.Len(t, s.requests, 2)
	assert.NotNil(t, got[0])

	// The wait is bounded.
	s = &server{answer: loading(100)}
	c := s.client(t)
	c.MaxWait = 1500 * time.Millisecond
	_, err = c.Vectors(t.Context(), cards(1, 3))
	require.ErrorIs(t, err, embed.ErrUnavailable)
	assert.Len(t, s.requests, 2)
}

func TestWhatIsNotAVectorForEachInputIsRefused(t *testing.T) {
	say := func(status int, body string) func(http.ResponseWriter, int, []string) bool {
		return func(w http.ResponseWriter, k int, _ []string) bool {
			if k == 0 {
				return false
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
			return true
		}
	}
	// A whole and well-formed answer, but for its size.
	big := `{"data":[{"index":0,"embedding":[1,1]}],"pad":"` + strings.Repeat("a", embed.MaxResponseBytes) + `"}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"over the cap", http.StatusOK, big, embed.ErrBadAnswer},
		{"not JSON", http.StatusOK, "hello", embed.ErrBadAnswer},
		{"too few", http.StatusOK, `{"data":[]}`, embed.ErrBadAnswer},
		{"an index out of range", http.StatusOK, `{"data":[{"index":1,"embedding":[1,1]}]}`, embed.ErrBadAnswer},
		{"an empty vector", http.StatusOK, `{"data":[{"index":0,"embedding":[]}]}`, embed.ErrBadAnswer},
		{"another length", http.StatusOK, `{"data":[{"index":0,"embedding":[1]}]}`, embed.ErrBadAnswer},
		{"a 400 naming nothing", http.StatusBadRequest, `{"error":{"message":"no"}}`, embed.ErrRefused},
		{"not found", http.StatusNotFound, "", embed.ErrRefused},
		{"broken", http.StatusInternalServerError, "", embed.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &server{answer: say(tc.status, tc.body)}
			// Seventeen cards: the first request is answered.
			in := cards(17, 3)
			got, err := s.client(t).Vectors(t.Context(), in)
			require.ErrorIs(t, err, tc.want)
			assert.NotContains(t, err.Error(), "Film")
			require.Len(t, got, 17)
			assert.NotNil(t, got[0], "what was answered is kept")
			assert.Nil(t, got[16])
		})
	}
}

// A credential written into the endpoint's URL reaches no error.
func TestNoErrorRepeatsTheURL(t *testing.T) {
	for _, base := range []string{
		"http://someuser:hunter2@127.0.0.1:1",   // nobody listens
		"http://someuser:hunter2@[::1",          // does not parse
		"http://someuser:hunter2@host:notaport", // does not parse
		"someuser:hunter2@host",                 // no scheme
		"http://someuser@host",
		"http://127.0.0.1:1/hunter2", // a usable URL with a secret in its path
	} {
		c := &embed.Client{BaseURL: base, Model: "m"}
		_, err := c.Vectors(t.Context(), cards(1, 3))
		require.ErrorIs(t, err, embed.ErrUnavailable, base)
		refused := embed.CheckURL(base)
		// The last alone is one the client may be given.
		assert.Equal(t, strings.Contains(base, "/hunter2"), refused == nil, base)
		errs := []error{err, refused}
		if refused == nil {
			errs = errs[:1]
		}
		for _, e := range errs {
			for _, secret := range []string{"someuser", "hunter2", "notaport"} {
				assert.NotContains(t, e.Error(), secret, base)
			}
		}
	}
	for _, base := range []string{"http://model:8080", "https://model.ns.svc/prefix"} {
		assert.NoError(t, embed.CheckURL(base))
	}
}
