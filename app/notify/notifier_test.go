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

package notify_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/notify"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

var failedTranscode = []notify.Rule{{Kind: "MediaFile", Event: "transcode-phase", New: "Failed"}}

func value(c prometheus.Counter) float64 {
	var m dto.Metric
	if err := c.Write(&m); err != nil {
		return -1
	}
	return m.GetCounter().GetValue()
}

// webhook is a receiver that records its posts and answers as told.
type webhook struct {
	*httptest.Server
	mu     sync.Mutex
	bodies [][]byte
	types  []string
	status atomic.Int32
	header http.Header
}

func newWebhook(t *testing.T, status int) *webhook {
	t.Helper()
	w := &webhook{header: http.Header{}}
	w.status.Store(int32(status))
	w.Server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.mu.Lock()
		w.bodies = append(w.bodies, b)
		w.types = append(w.types, r.Method+" "+r.Header.Get("Content-Type"))
		w.mu.Unlock()
		for k, v := range w.header {
			rw.Header()[k] = v
		}
		rw.WriteHeader(int(w.status.Load()))
		_, _ = rw.Write([]byte("the receiver's answer"))
	}))
	t.Cleanup(w.Close)
	return w
}

func (w *webhook) posts() [][]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([][]byte(nil), w.bodies...)
}

func event(kind, ev, old, new string) schema.LibraryEvent {
	return schema.LibraryEvent{
		Kind: kind, Ref: schema.Ref{Namespace: "media", Name: "heat-2160p"}, Event: ev, Old: old, New: new, Version: 41,
	}
}

// sentAt is every test envelope's time. It is now, not a fixed date: the
// in-memory bus ages a message by its envelope's time against the stream's
// MaxAge, so a fixed date past MaxAge is dropped before any consumer sees it
// (2026-12-07: this test failed every run from four days after it was written).
var sentAt = time.Now().UTC().Truncate(time.Second)

func envelope(t *testing.T, e schema.LibraryEvent) *events.Envelope {
	t.Helper()
	name, data, err := schema.Encode(e)
	require.NoError(t, err)
	return &events.Envelope{
		ID: events.MsgIDForLibraryEvent(e.Kind, 7), Type: "library.Event", Schema: name, Source: "manager@test",
		Key: e.Ref.Key(), Time: sentAt, Data: data,
	}
}

// message is a delivery the notifier's Handle needs: its envelope and attempt.
type message struct {
	events.Message
	env *events.Envelope
}

func (m message) Envelope() *events.Envelope { return m.env }
func (m message) Attempt() uint64            { return 1 }

func notifier(w *webhook, rules []notify.Rule) *notify.Notifier {
	return &notify.Notifier{
		Rules: rules,
		URL:   func(context.Context) (string, error) { return w.URL + "/hook?token=sekret", nil },
	}
}

// TestAMatchingEventIsPostedOnceAndANonMatchingOneNever: through a durable
// consumer on the library stream, each event that moved a kind's column to a
// rule's value is one POST with the message's fields, and nothing else is.
// Falsify by matching on the kind and event alone, or by posting twice.
func TestAMatchingEventIsPostedOnceAndANonMatchingOneNever(t *testing.T) {
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))
	w := newWebhook(t, http.StatusNoContent)
	n := notifier(w, failedTranscode)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = n.Start(ctx, bus) }()
	t.Cleanup(func() { cancel(); <-done })

	publish := func(seq int64, e schema.LibraryEvent) {
		env := envelope(t, e)
		env.ID = events.MsgIDForLibraryEvent(e.Kind, seq)
		_, err := bus.Publish(ctx, events.LibraryEventSubject(e.Kind, e.Event), env)
		require.NoError(t, err)
	}
	sent := value(metrics.NotifySent.WithLabelValues("MediaFile", "transcode-phase"))
	publish(1, event("MediaFile", "transcode-phase", "Running", "Succeeded")) // another value
	publish(2, event("MediaFile", "subtitles-phase", "", "Failed"))           // another event
	publish(3, event("Episode", "download-phase", "", "Failed"))              // another kind
	publish(4, event("MediaFile", "transcode-phase", "Running", "Failed"))    // the one

	require.Eventually(t, func() bool { return len(w.posts()) >= 1 }, 10*time.Second, 20*time.Millisecond)
	time.Sleep(300 * time.Millisecond) // a second post, or one for a non-match, would show by now
	posts := w.posts()
	require.Len(t, posts, 1)
	assert.Equal(t, "POST application/json", w.types[0])
	var got map[string]any
	require.NoError(t, json.Unmarshal(posts[0], &got))
	assert.Equal(t, map[string]any{
		"kind": "MediaFile", "namespace": "media", "name": "heat-2160p", "event": "transcode-phase",
		"old": "Running", "new": "Failed", "version": float64(41), "at": sentAt.Format(time.RFC3339),
	}, got)
	assert.InDelta(t, sent+1, value(metrics.NotifySent.WithLabelValues("MediaFile", "transcode-phase")), 0)
}

// TestTheWebhooksAnswerDecidesRetryOrDiscard: 2xx is done; 429 is retried
// after its Retry-After; 5xx is retried on the consumer's backoff; any other
// 4xx (and a redirect) is discarded, never retried. Falsify by retrying a 400.
func TestTheWebhooksAnswerDecidesRetryOrDiscard(t *testing.T) {
	type kind int
	const (
		ack kind = iota
		retry
		retryAfter
		discard
	)
	for name, c := range map[string]struct {
		status int
		header http.Header
		want   kind
	}{
		"200":          {200, nil, ack},
		"204":          {204, nil, ack},
		"500":          {500, nil, retry},
		"503":          {503, nil, retry},
		"429":          {429, http.Header{"Retry-After": {"90"}}, retryAfter},
		"429 no wait":  {429, nil, retryAfter},
		"400":          {400, nil, discard},
		"404":          {404, nil, discard},
		"410":          {410, nil, discard},
		"redirect":     {302, http.Header{"Location": {"http://elsewhere.invalid/"}}, discard},
		"unauthorized": {401, nil, discard},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWebhook(t, c.status)
			w.header = c.header
			n := notifier(w, failedTranscode)
			err := n.Handle(t.Context(), message{env: envelope(t, event("MediaFile", "transcode-phase", "Running", "Failed"))})
			require.Len(t, w.posts(), 1)
			var re *events.RetryError
			var de *events.DiscardError
			switch c.want {
			case ack:
				require.NoError(t, err)
			case retry:
				require.Error(t, err)
				assert.False(t, errors.As(err, &de), "a server error is retried")
				assert.False(t, errors.As(err, &re) && re.After > 0, "on the consumer's own backoff")
			case retryAfter:
				require.ErrorAs(t, err, &re)
				if name == "429" {
					assert.Equal(t, 90*time.Second, re.After)
				} else {
					assert.Zero(t, re.After)
				}
			case discard:
				require.ErrorAs(t, err, &de)
			}
		})
	}
}

// TestNoAnswerIsRetriedAndNeverNamesTheWebhook: a receiver that is away, or
// too slow, is retried; the address is a secret and appears in no error.
func TestNoAnswerIsRetriedAndNeverNamesTheWebhook(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { time.Sleep(time.Second) }))
	t.Cleanup(slow.Close)
	gone := httptest.NewServer(http.NotFoundHandler())
	goneURL := gone.URL
	gone.Close()
	for name, u := range map[string]string{"slow": slow.URL + "/hook?token=sekret", "refused": goneURL + "/hook?token=sekret"} {
		t.Run(name, func(t *testing.T) {
			n := &notify.Notifier{
				Rules:  failedTranscode,
				URL:    func(context.Context) (string, error) { return u, nil },
				Client: &http.Client{Timeout: 100 * time.Millisecond},
			}
			err := n.Handle(t.Context(), message{env: envelope(t, event("MediaFile", "transcode-phase", "", "Failed"))})
			require.Error(t, err)
			var de *events.DiscardError
			assert.False(t, errors.As(err, &de))
			assert.NotContains(t, err.Error(), "sekret")
		})
	}
}

// TestAnUnreadableEventIsDiscardedAndAMissingAddressRetried.
func TestAnUnreadableEventIsDiscardedAndAMissingAddressRetried(t *testing.T) {
	w := newWebhook(t, 200)
	n := notifier(w, failedTranscode)
	env := envelope(t, event("MediaFile", "transcode-phase", "", "Failed"))
	env.Data = []byte("{not json")
	var de *events.DiscardError
	require.ErrorAs(t, n.Handle(t.Context(), message{env: env}), &de)

	n.URL = func(context.Context) (string, error) { return "", errors.New("no such Secret") }
	err := n.Handle(t.Context(), message{env: envelope(t, event("MediaFile", "transcode-phase", "", "Failed"))})
	require.Error(t, err)
	assert.False(t, errors.As(err, &de))
	assert.Empty(t, w.posts())
}

// countingBus counts subscriptions.
type countingBus struct {
	events.Subscriber
	n atomic.Int32
}

func (b *countingBus) Subscribe(ctx context.Context, s events.Subscription, h events.Handler) (func(), error) {
	b.n.Add(1)
	return func() {}, nil
}

// TestWithNoRuleNothingIsSubscribed: the notifier is off when it has no
// rule.
func TestWithNoRuleNothingIsSubscribed(t *testing.T) {
	bus := &countingBus{}
	n := &notify.Notifier{URL: func(context.Context) (string, error) { return "http://x.invalid", nil }}
	require.NoError(t, n.Start(t.Context(), bus))
	assert.Zero(t, bus.n.Load())

	ctx, cancel := context.WithCancel(t.Context())
	n.Rules = failedTranscode
	done := make(chan error)
	go func() { done <- n.Start(ctx, bus) }()
	require.Eventually(t, func() bool { return bus.n.Load() == 1 }, 5*time.Second, 10*time.Millisecond)
	cancel()
	require.NoError(t, <-done)
}

func TestRulesParse(t *testing.T) {
	r, err := notify.ParseRule("MediaFile/transcode-phase=Failed")
	require.NoError(t, err)
	assert.Equal(t, notify.Rule{Kind: "MediaFile", Event: "transcode-phase", New: "Failed"}, r)
	assert.Equal(t, "MediaFile/transcode-phase=Failed", r.String())
	r, err = notify.ParseRule("Episode/has-file")
	require.NoError(t, err)
	assert.True(t, r.Matches(event("Episode", "has-file", "false", "true")))
	assert.True(t, r.Matches(event("Episode", "has-file", "true", "false")))
	assert.False(t, r.Matches(event("Book", "has-file", "false", "true")))
	for _, bad := range []string{"", "MediaFile", "/x", "x/", "a/b/c", "=Failed"} {
		_, err := notify.ParseRule(bad)
		assert.Error(t, err, bad)
	}
	_, err = notify.ParseRules([]string{"A/b", "nope"})
	assert.ErrorContains(t, err, "nope")
	assert.False(t, strings.Contains(err.Error(), "A/b"))
}
