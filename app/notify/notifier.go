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

package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

const (
	// DefaultTimeout bounds one post, inside the consumer's first
	// delivery deadline (30 s).
	DefaultTimeout = 10 * time.Second
	// maxResponse caps how much of a webhook's answer is read: the body is
	// drained for the connection's reuse and a sample of it logged on a
	// refusal, never more.
	maxResponse = 64 << 10
	// sample is how much of a refusing webhook's answer is logged.
	sample = 256
)

// Message is the JSON body posted to the webhook.
type Message struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Event     string `json:"event"`
	Old       string `json:"old"`
	New       string `json:"new"`
	Version   int64  `json:"version"`
	At        string `json:"at"`
}

// Limiter paces the posts: the caller owns the rate.
type Limiter interface {
	Wait(ctx context.Context) error
}

// Notifier posts the events that match a rule.
type Notifier struct {
	// Rules select the events; an event no rule matches is acknowledged
	// and nothing is posted.
	Rules []Rule
	// URL answers the webhook's address at each post, uncached, so a
	// Secret that is rotated is the next post's. The address is a secret:
	// it is never logged, and an error from reading it must not hold it.
	URL func(ctx context.Context) (string, error)
	// Client posts; nil is a client with DefaultTimeout that follows no
	// redirect (a redirect from a webhook is a misconfiguration, not an
	// answer).
	Client *http.Client
	// Limiter, when set, paces the posts.
	Limiter Limiter
}

// Subscription is the notifier's durable (events.ConsumerNotifyLibrary),
// read from the topology so its tuning lives in one place.
func (n *Notifier) Subscription() events.Subscription {
	spec, ok := events.Default().Consumer(events.ConsumerNotifyLibrary)
	if !ok {
		// Unreachable: the durable is in the default topology. A zero
		// Subscription fails Validate loudly at Subscribe time.
		return events.Subscription{}
	}
	return spec.Subscription()
}

// Start consumes the library events until ctx ends. Run it on the leader
// only (k8s.LeaderOnly); with no rule it consumes nothing.
func (n *Notifier) Start(ctx context.Context, bus events.Subscriber) error {
	if len(n.Rules) == 0 {
		return nil
	}
	ctx = logging.Subsystem(ctx, "notify")
	stop, err := bus.Subscribe(ctx, n.Subscription(), n.Handle)
	if err != nil {
		return fmt.Errorf("notify: subscribe: %w", err)
	}
	defer stop()
	logging.FromContext(ctx).Info("notify: posting library events", "rules", len(n.Rules))
	<-ctx.Done()
	return nil
}

func (n *Notifier) client() *http.Client {
	if n.Client != nil {
		return n.Client
	}
	return &http.Client{
		Timeout:       DefaultTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Handle posts one event if a rule matches it. A post the webhook accepts
// (2xx) is acknowledged; a 429, a 5xx or no answer is retried on the
// consumer's backoff (a 429's Retry-After is honoured); any other answer, a
// 4xx or a redirect, will not change on retry and is discarded -- dead-lettered
// and logged -- as is a message that cannot be read.
func (n *Notifier) Handle(ctx context.Context, m events.Message) error {
	env := m.Envelope()
	ctx = tracing.Extract(ctx, env)
	ctx, span := tracing.Start(ctx, "notify.Handle")
	defer span.End()
	log := logging.FromContext(ctx)

	var ev schema.LibraryEvent
	if err := schema.Decode(env.Schema, env.Data, &ev); err != nil {
		log.Warn("notify: an event could not be read; discarded", "schema", env.Schema, "err", err)
		return events.Discard("unreadable library event", err)
	}
	matched := false
	for _, r := range n.Rules {
		if r.Matches(ev) {
			matched = true
			break
		}
	}
	if !matched {
		return nil
	}
	body, err := json.Marshal(Message{
		Kind: ev.Kind, Namespace: ev.Ref.Namespace, Name: ev.Ref.Name, Event: ev.Event,
		Old: ev.Old, New: ev.New, Version: ev.Version, At: env.Time.UTC().Format(time.RFC3339),
	})
	if err != nil {
		return events.Discard("unencodable notification", err)
	}
	failed := func(outcome string) {
		metrics.NotifyFailed.WithLabelValues(ev.Kind, ev.Event, outcome).Inc()
	}

	if n.Limiter != nil {
		if err := n.Limiter.Wait(ctx); err != nil {
			failed("retry")
			return err
		}
	}
	target, err := n.URL(ctx)
	if err != nil || target == "" {
		if err == nil {
			err = errors.New("the webhook's Secret holds no address")
		}
		failed("retry")
		log.Warn("notify: the webhook's address could not be read; retried", "kind", ev.Kind, "event", ev.Event, "err", err)
		return fmt.Errorf("notify: %w", err)
	}
	ctx, post := tracing.Start(ctx, "notify.Post")
	defer post.End()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		failed("discarded")
		log.Warn("notify: the webhook's address is not a URL; discarded", "kind", ev.Kind, "event", ev.Event, "err", errors.Unwrap(err))
		return events.Discard("webhook address is not a URL", errors.New("invalid webhook address"))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "clustarr-notify")
	resp, err := n.client().Do(req)
	if err != nil {
		// A *url.Error holds the address; keep only its cause.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		failed("retry")
		log.Warn("notify: the webhook did not answer; retried", "kind", ev.Kind, "event", ev.Event, "attempt", m.Attempt(), "err", err)
		return fmt.Errorf("notify: post: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponse))

	switch code := resp.StatusCode; {
	case code >= 200 && code < 300:
		metrics.NotifySent.WithLabelValues(ev.Kind, ev.Event).Inc()
		return nil
	case code == http.StatusTooManyRequests:
		failed("retry")
		after := retryAfter(resp.Header.Get("Retry-After"))
		log.Warn("notify: the webhook is rate limiting; retried", "kind", ev.Kind, "event", ev.Event, "retryAfter", after)
		return events.Retry(after, fmt.Errorf("notify: the webhook answered %d", code))
	case code >= 500:
		failed("retry")
		log.Warn("notify: the webhook failed; retried", "kind", ev.Kind, "event", ev.Event, "status", code, "attempt", m.Attempt())
		return fmt.Errorf("notify: the webhook answered %d", code)
	default:
		failed("discarded")
		log.Error("notify: the webhook refused a notification; discarded", "kind", ev.Kind, "event", ev.Event,
			"status", code, "answer", clip(string(answer)))
		return events.Discard("webhook refused the notification", fmt.Errorf("the webhook answered %d", code))
	}
}

// retryAfter reads a Retry-After header's seconds; anything else is zero,
// the consumer's own backoff. Capped at the consumer's longest delay.
func retryAfter(h string) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(h))
	if err != nil || secs <= 0 {
		return 0
	}
	return min(time.Duration(secs)*time.Second, time.Hour)
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > sample {
		return s[:sample] + "..."
	}
	return s
}
