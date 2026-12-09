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

package download

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/app/indexer/limits"
	idxstatus "github.com/mediactl/clustarr/app/indexer/status"
	"github.com/mediactl/clustarr/pkg/cardigann"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/torznab"
)

// The closed set of metric outcome values. An indexer-supplied string -- a
// Content-Type, a tracker error, a GUID -- must NEVER reach a label.
const (
	resultOK             = "ok"
	resultMagnet         = "magnet"
	resultRedirect       = "redirect"
	resultNoURL          = "no_url"
	resultBadRequest     = "bad_request"
	resultNotFound       = "not_found"
	resultDisabled       = "disabled"
	resultUnauthorized   = "unauthorized"
	resultHTTPError      = "http_error"
	resultTransport      = "transport_error"
	resultTooLarge       = "too_large"
	resultInvalidPayload = "invalid_payload"
	resultNotConfigured  = "not_configured"
)

// unknownIndexerLabel keeps an unresolved request off the metric's label
// space: req.IndexerRef.Name is caller-supplied and unbounded, and the number
// of distinct values a bad caller could mint is not.
const unknownIndexerLabel = "_unknown"

// maxGUIDLogChars bounds a GUID before it reaches a log line. A GUID is very
// often the release's details URL, passkey included, so it is redacted like a
// URL first -- and it never reaches a metric label at all.
const maxGUIDLogChars = 128

// Service is the rpc.index.download handler.
type Service struct {
	// Client is the manager's cached client; it reads Indexer and Secret.
	// The verb writes no status: status.grabsInWindow is the Indexer
	// reconciler's projection of the grab ring.
	Client client.Client

	// Bus carries the grab ring in clustarr-indexer-limits, which every grab
	// reserves on before the indexer is asked (app/indexer/limits) -- and
	// is refused at spec.limits.grabLimit. A nil Bus disables accounting,
	// and with it the limit, rather than failing the grab.
	Bus events.Bus

	// Fetch builds the Fetcher for one spec.generic Indexer. D1-8 supplies
	// NewFetcherFor; a test supplies a stub.
	Fetch FetcherFor

	// Definitions builds the Fetcher for a definition-backed Indexer
	// (spec.definition or spec.definitionRef). Production supplies
	// clientcache.ClientCache.DefinitionFetcherFor, which dispatches to
	// cardigann.Engine.Download. A nil Definitions REFUSES a
	// definition-backed grab rather than falling back to Fetch: a plain GET
	// skips the definition's download block (its before-request and link
	// selectors), and for most trackers the link a search returned is a
	// details page, so the fallback would hand grab an HTML page.
	Definitions FetcherFor

	// Manifests builds the direct engine's payload for a release of an
	// Indexer whose releases are direct downloads (spec.libgen, ADR-0031):
	// production supplies clients.LibgenManifest, encoded. Nothing is
	// fetched for one -- the engine asks the sources itself -- so neither
	// Fetch nor Definitions is consulted. A nil Manifests refuses such a
	// grab.
	Manifests ManifestFor

	// Payloads keeps each fetched .nzb (events.BucketPayloads), and answers
	// a release asked for again without the indexer (kept.go). nil keeps
	// nothing.
	Payloads events.ObjectStore

	// Now is the clock. nil means time.Now.
	Now func() time.Time

	// perIndexer holds one mutex per indexer UID (lockIndexer).
	perIndexer sync.Map
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// fail builds the ONE shape a failure takes: a populated Error, scrubbed of
// this indexer's secret values and truncated, because grab writes it onto
// a Download's status condition where a human reads it.
func fail(scrub func(string) string, format string, args ...any) schema.DownloadResponse {
	msg := fmt.Sprintf(format, args...)
	if scrub != nil {
		msg = scrub(msg)
	}
	return schema.DownloadResponse{Error: truncate(msg, maxErrorChars)}
}

// Handle is the rpc.index.download body. It NEVER returns an error: after a
// successful decode every failure is a populated DownloadResponse.Error, so
// the caller can distinguish "this release could not be fetched" (a reply)
// from "the request never reached index" (a transport error). The RPC
// wrapper owns the decode and is the only place a transport error is produced
// for this verb.
func (s *Service) Handle(ctx context.Context, req schema.DownloadRequest) schema.DownloadResponse {
	ctx, span := tracing.Start(ctx, "index.download")
	defer span.End()
	start := s.now()

	resp, result, label := s.handle(ctx, req)

	metrics.IndexerQueriesTotal.WithLabelValues(label, result).Inc()
	metrics.IndexerQueryDuration.WithLabelValues(label, "download").
		Observe(s.now().Sub(start).Seconds())
	span.SetAttributes(
		attribute.String("indexer.namespace", req.IndexerRef.Namespace),
		attribute.String("indexer.name", req.IndexerRef.Name),
		attribute.String("download.result", result),
		attribute.Int("download.bytes", len(resp.Bytes)),
	)
	if resp.Error != "" {
		tracing.RecordError(span, errors.New(resp.Error))
	}
	return resp
}

// handle validates the request, then resolves and fetches. It returns the
// reply, the closed-vocabulary outcome and the bounded metric label.
func (s *Service) handle(
	ctx context.Context, req schema.DownloadRequest,
) (schema.DownloadResponse, string, string) {
	switch {
	case req.IndexerRef.Namespace == "" || req.IndexerRef.Name == "":
		// Ruling R10's hole, closed by construction. Resolving a
		// namespace-less ref cluster-wide would let namespace A's release
		// be fetched with namespace B's passkey and counted against B's
		// grab budget. This verb has zero callers today, so refusing costs
		// nothing.
		return fail(nil, "index: indexerRef.namespace and indexerRef.name are required"),
			resultBadRequest, unknownIndexerLabel
	case req.GUID == "":
		return fail(nil, "index: guid is required"), resultBadRequest, unknownIndexerLabel
	case req.URL == "":
		// relindex.Query has no GUID field and ADR-0003 fixes the Store at
		// four methods, so index cannot resolve a guid to a URL.
		// Carried item.
		return fail(nil, "index: release has no download URL; "+
			"index cannot resolve a guid without one"), resultNoURL, unknownIndexerLabel
	case s.Client == nil || s.Fetch == nil:
		return fail(nil, "index: download verb is not configured"),
			resultNotConfigured, unknownIndexerLabel
	}
	return s.fetchAndCount(ctx, req)
}

func (s *Service) fetchAndCount(
	ctx context.Context, req schema.DownloadRequest,
) (schema.DownloadResponse, string, string) {
	var idx indexv1alpha1.Indexer
	key := types.NamespacedName{Namespace: req.IndexerRef.Namespace, Name: req.IndexerRef.Name}
	if err := s.Client.Get(ctx, key, &idx); err != nil {
		if apierrors.IsNotFound(err) {
			return fail(nil, "index: indexer %s not found", key),
				resultNotFound, unknownIndexerLabel
		}
		return fail(nil, "index: read indexer %s: %v", key, err),
			resultTransport, unknownIndexerLabel
	}
	// From here the label is a Kubernetes object name: bounded cardinality.
	label := idx.Name
	if idx.Spec.Enabled != nil && !*idx.Spec.Enabled {
		return fail(nil, "index: indexer %s is disabled", key), resultDisabled, label
	}
	// status.disabledUntil is deliberately NOT checked: escalation is health,
	// and this release was already selected by a search that succeeded.
	// Refusing here strands an approved grab. Download failures also do not
	// feed RecordFailure -- a dead link is a release-level fact, not an
	// indexer-level one. Carried item.
	log := logging.FromContext(ctx).With(
		"indexer", idx.Name, "namespace", idx.Namespace,
		"guid", truncate(redactRawURL(req.GUID), maxGUIDLogChars))

	if directSource(&idx) {
		resp, result := s.manifest(ctx, &idx, req, log)
		return resp, result, label
	}

	// A release fetched before is answered from what that fetch left: the
	// indexer is not asked, so nothing below -- its pauses, its limit, its
	// per-release cooldown -- applies.
	if resp, ok := s.keptPayload(ctx, idx.UID, req.GUID, log); ok {
		return resp, resultKept, label
	}

	// spec.limits.grabLimit IS checked, and before the indexer is asked: the
	// reservation is the grab. A GUID already in the window -- catalog
	// reserves its grab before it creates the Download that leads here --
	// holds its slot and passes. A grab that then does not happen gives its
	// slot back (settleGrab).
	// One fetch per indexer at a time: a burst that arrives together asks
	// the indexer once, and the rest read the pause the first fetch
	// recorded instead of each spending a hit (about 35 entries retry
	// together when a pause ends).
	unlock := s.lockIndexer(string(idx.UID))
	defer unlock()

	if until, paused := s.grabPaused(ctx, &idx, log); paused {
		// The indexer refused a fetch with 429 and is not asked again
		// until then; the engine waits for RetryAt.
		return schema.DownloadResponse{Error: limits.GrabLimitMessage(key.String(), until), RetryAt: &until},
			limits.ResultGrabLimited, label
	}
	if until, refusals, paused := s.releasePaused(ctx, &idx, req.GUID, log); paused {
		// This release is in the indexer's per-NZB cooldown; the indexer's
		// other releases are fetched meanwhile.
		return schema.DownloadResponse{Error: limits.GrabLimitMessage(key.String(), until), RetryAt: &until, ReleaseRefusals: refusals},
			limits.ResultGrabLimited, label
	}
	held, allowed := s.reserveGrab(ctx, &idx, req.GUID, log)
	if !allowed {
		retryAt := held.RetryAt
		return schema.DownloadResponse{Error: limits.GrabLimitMessage(key.String(), retryAt), RetryAt: &retryAt},
			limits.ResultGrabLimited, label
	}
	grabbed := false
	defer func() { s.settleGrab(ctx, &idx, req.GUID, held, grabbed, log) }()

	fetchFor := s.Fetch
	if definitionBacked(&idx) {
		if s.Definitions == nil {
			return fail(nil, "index: indexer %s is definition-backed and the Cardigann download path is not configured", key),
				resultNotConfigured, label
		}
		fetchFor = s.Definitions
	}
	f, err := fetchFor(ctx, &idx)
	if err != nil {
		return fail(nil, "index: build client for %s: %v", key, cardigann.RedactErr(err)),
			resultTransport, label
	}

	res, err := f.Fetch(ctx, req.URL)
	if err != nil {
		return fail(f.Scrub, "index: fetch from %s: %v", key, cardigann.RedactErr(err)),
			resultTransport, label
	}
	if res == nil {
		// Fetch is an injected interface: D1-8 supplies NewFetcherFor, a
		// test supplies a stub. A nil result with a nil error is a broken
		// implementation, and a nil dereference here would take down the
		// RPC responder rather than failing one grab.
		return fail(nil, "index: fetcher for %s returned no result", key),
			resultTransport, label
	}

	// A 429's body says whose refusal it is, and classify never reads an
	// error page, so it is sniffed first.
	cooldown := res.Status == http.StatusTooManyRequests && releaseCooldown(res.Body)
	resp, result := s.classify(f, res, log)
	// A URL that was never sent is not a grab against this indexer: it named
	// another host, and the caller fetches it from there itself.
	grabbed = resp.Error == "" && !res.NotSent
	switch {
	case cooldown:
		// One release's cooldown (nzb-life: "You already downloaded this
		// NZB in the last 24 hours"): the indexer serves anything else,
		// so only this release waits.
		if until, refusals, ok := s.pauseRelease(ctx, &idx, req.GUID, retryAfterHeader(res.Header), log); ok {
			resp.Error = limits.GrabLimitMessage(key.String(), until)
			resp.RetryAt = &until
			resp.ReleaseRefusals = refusals
		}
	case res.Status == http.StatusTooManyRequests:
		// The indexer's own limit, which spec.limits.grabLimit did not
		// know: pause its grabs for Retry-After, or the escalating
		// default, and tell the caller when to come back.
		if until, ok := s.pauseGrabs(ctx, &idx, retryAfterHeader(res.Header), log); ok {
			resp.Error = limits.GrabLimitMessage(key.String(), until)
			resp.RetryAt = &until
		}
	case grabbed:
		s.clearGrabPause(ctx, &idx, log)
		s.clearReleasePause(ctx, &idx, req.GUID, log)
		s.keepPayload(ctx, idx.UID, req.GUID, resp, log)
	}
	return resp, result, label
}

// lockIndexer serialises this process's fetches to one indexer and returns
// the unlock.
func (s *Service) lockIndexer(uid string) func() {
	v, _ := s.perIndexer.LoadOrStore(uid, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// maxCooldownSniffBytes bounds how much of a 429's body releaseCooldown
// reads: an error page's first kilobytes carry its message.
const maxCooldownSniffBytes = 16 << 10

// releaseCooldownPhrases are what an indexer says when a 429 refuses this
// one release and not the account: nzb-life's "Already Downloaded -- You
// already downloaded this NZB in the last 24 hours" (2026-10-16).
var releaseCooldownPhrases = []string{"already downloaded"}

// releaseCooldown reports whether a 429's body names a per-release
// cooldown. It reads part of the body and leaves closing it to classify.
func releaseCooldown(body io.Reader) bool {
	if body == nil {
		return false
	}
	b, err := io.ReadAll(io.LimitReader(body, maxCooldownSniffBytes))
	if err != nil && len(b) == 0 {
		return false
	}
	text := strings.ToLower(string(b))
	for _, p := range releaseCooldownPhrases {
		if strings.Contains(text, p) {
			return true
		}
	}
	return false
}

// releasePaused reports a cooldown a 429 set on one release of idx and
// the refusals behind it; an accounting outage reads as no pause, as
// reserveGrab fails open.
func (s *Service) releasePaused(ctx context.Context, idx *indexv1alpha1.Indexer, guid string, log *slog.Logger) (time.Time, int32, bool) {
	if s.Bus == nil {
		return time.Time{}, 0, false
	}
	until, refusals, paused, err := limits.ReleaseCooldown(ctx, s.Bus.KV(events.BucketIndexerLimits), idx, guid, s.now())
	if err != nil {
		log.Warn("app/indexer/download: reading the release cooldown failed; asking the indexer", "err", err)
		return time.Time{}, 0, false
	}
	return until, refusals, paused
}

func (s *Service) pauseRelease(ctx context.Context, idx *indexv1alpha1.Indexer, guid string, retryAfter time.Duration, log *slog.Logger) (time.Time, int32, bool) {
	if s.Bus == nil {
		return time.Time{}, 0, false
	}
	until, refusals, err := limits.PauseRelease(ctx, s.Bus.KV(events.BucketIndexerLimits), idx, guid, retryAfter, s.now())
	if err != nil {
		log.Warn("app/indexer/download: recording the release cooldown failed", "err", err)
		return time.Time{}, 0, false
	}
	log.Info("app/indexer/download: the indexer answered 429 for this release alone; it is in cooldown",
		"until", until, "retryAfter", retryAfter, "refusals", refusals)
	return until, refusals, true
}

// clearReleasePause forgets a served release's refusals.
func (s *Service) clearReleasePause(ctx context.Context, idx *indexv1alpha1.Indexer, guid string, log *slog.Logger) {
	if s.Bus == nil {
		return
	}
	if err := limits.ClearReleasePause(ctx, s.Bus.KV(events.BucketIndexerLimits), idx, guid); err != nil {
		log.Warn("app/indexer/download: clearing the release cooldown failed", "err", err)
	}
}

// grabPaused reports a pause a 429 set on idx; an accounting outage reads
// as no pause, as reserveGrab fails open.
func (s *Service) grabPaused(ctx context.Context, idx *indexv1alpha1.Indexer, log *slog.Logger) (time.Time, bool) {
	if s.Bus == nil {
		return time.Time{}, false
	}
	until, paused, err := limits.GrabPaused(ctx, s.Bus.KV(events.BucketIndexerLimits), idx, s.now())
	if err != nil {
		log.Warn("app/indexer/download: reading the grab pause failed; asking the indexer", "err", err)
		return time.Time{}, false
	}
	return until, paused
}

func (s *Service) pauseGrabs(ctx context.Context, idx *indexv1alpha1.Indexer, retryAfter time.Duration, log *slog.Logger) (time.Time, bool) {
	if s.Bus == nil {
		return time.Time{}, false
	}
	until, err := limits.PauseGrabs(ctx, s.Bus.KV(events.BucketIndexerLimits), idx, retryAfter, s.now())
	if err != nil {
		log.Warn("app/indexer/download: recording the grab pause failed", "err", err)
		return time.Time{}, false
	}
	log.Warn("app/indexer/download: the indexer answered 429; its grabs are paused", "until", until, "retryAfter", retryAfter)
	return until, true
}

func (s *Service) clearGrabPause(ctx context.Context, idx *indexv1alpha1.Indexer, log *slog.Logger) {
	if s.Bus == nil {
		return
	}
	if err := limits.ClearGrabPause(ctx, s.Bus.KV(events.BucketIndexerLimits), idx); err != nil {
		log.Warn("app/indexer/download: clearing the grab pause failed", "err", err)
	}
}

// retryAfterHeader reads Retry-After as whole seconds; indexers never send
// the HTTP-date form. Missing or unreadable is zero.
func retryAfterHeader(h http.Header) time.Duration {
	if h == nil {
		return 0
	}
	secs, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After")))
	if err != nil || secs <= 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}

// reserveGrab reserves guid's grab on idx's ring. An accounting outage fails
// OPEN, logged: it must never strand a grab, and the ring catches up at the
// next one. No bus is no accounting.
func (s *Service) reserveGrab(
	ctx context.Context, idx *indexv1alpha1.Indexer, guid string, log *slog.Logger,
) (limits.Reservation, bool) {
	if s.Bus == nil {
		return limits.Reservation{Allowed: true}, true
	}
	r, err := limits.ReserveGrab(ctx, s.Bus.KV(events.BucketIndexerLimits), idx, guid, s.now())
	if err != nil {
		log.Warn("app/indexer/download: grab accounting failed; fetching anyway", "err", err)
		metrics.IndexerQueriesTotal.WithLabelValues(idx.Name, limits.ResultGrabFailed).Inc()
		return limits.Reservation{Allowed: true}, true
	}
	if !r.Allowed {
		log.Info("app/indexer/download: grab limit reached; not asking the indexer",
			"grabs", r.Count, "retryAt", r.RetryAt)
	}
	return r, r.Allowed
}

// settleGrab finishes a reservation once the fetch is over. A grab that
// happened is counted (or was a redelivery of one already counted) and, if
// it filled the window, announced as indexer.limited; one that did not --
// a failed fetch, a link to another host -- gives back the slot this call
// took. Both are best effort: the reply is already decided.
func (s *Service) settleGrab(
	ctx context.Context, idx *indexv1alpha1.Indexer, guid string, held limits.Reservation, grabbed bool, log *slog.Logger,
) {
	switch {
	case !held.Counted:
		if grabbed {
			metrics.IndexerQueriesTotal.WithLabelValues(idx.Name, limits.ResultGrabDuplicate).Inc()
		}
	case !grabbed:
		if err := limits.ReleaseGrab(ctx, s.Bus.KV(events.BucketIndexerLimits), idx, guid, s.now()); err != nil {
			log.Warn("app/indexer/download: giving back the slot of a grab that did not happen failed", "err", err)
		}
	default:
		metrics.IndexerQueriesTotal.WithLabelValues(idx.Name, limits.ResultGrabCounted).Inc()
		if held.Crossed(limits.GrabLimit(idx)) {
			idxstatus.PublishTransitions(ctx, s.Bus, idx, idxstatus.Transition{
				Prev: idx.Status, Grabs: &held.Count, At: s.now(),
			})
		}
	}
}

// classify turns one FetchResult into the reply. DownloadResponse carries
// "exactly one of Bytes, MagnetURL or RedirectURL", so every branch sets
// exactly one -- or an Error and none.
func (s *Service) classify(
	f Fetcher, res *FetchResult, log *slog.Logger,
) (schema.DownloadResponse, string) {
	// A link result never carries a body from this package's own fetcher --
	// Fetch closes the 3xx body itself and leaves Body nil -- but a Fetcher
	// is an interface, and a future one that sets both must not leak a
	// connection because this function returned early.
	if res.Body != nil && (res.MagnetURL != "" || res.OffHostURL != "") {
		_ = res.Body.Close()
	}

	switch {
	case res.MagnetURL != "":
		log.Debug("app/indexer/download: magnet link")
		return schema.DownloadResponse{MagnetURL: res.MagnetURL}, resultMagnet

	case res.OffHostURL != "":
		// Cause 1 of RedirectURL: the chain left the indexer's origin, where
		// our session cookie would not be sent anyway. Returned INTACT --
		// grab needs it -- and logged redacted, because it may carry a
		// passkey.
		log.Debug("app/indexer/download: handing back an off-host link",
			"url", redactRawURL(res.OffHostURL))
		return schema.DownloadResponse{RedirectURL: res.OffHostURL}, resultRedirect

	case res.Body == nil:
		// A Fetcher that reports neither a link nor a body is broken, not
		// the indexer. Say so rather than dereferencing nil.
		return fail(f.Scrub, "index: indexer returned HTTP %d with no body", res.Status),
			resultInvalidPayload
	}

	defer func() { _ = res.Body.Close() }()

	if res.Status == http.StatusUnauthorized || res.Status == http.StatusForbidden {
		return fail(f.Scrub, "index: indexer returned HTTP %d; "+
			"the session or passkey may have expired", res.Status), resultUnauthorized
	}
	if res.Status < 200 || res.Status >= 300 {
		// The STATUS only. An error page's body is attacker-controlled text
		// on its way to a status condition.
		resp := fail(f.Scrub, "index: indexer returned HTTP %d", res.Status)
		// Only a 404 or a 410 says the release is gone; a 5xx (Cloudflare's
		// 522 among them) says nothing about it (DownloadResponse.Gone).
		resp.Gone = res.Status == http.StatusNotFound || res.Status == http.StatusGone
		return resp, resultHTTPError
	}

	// Cause 2 of RedirectURL: too big to send. Decided on Content-Length
	// ALONE, before the body is touched, so a one-shot link is not spent on
	// bytes we would refuse.
	if res.ContentLen > MaxPayloadBytes {
		log.Info("app/indexer/download: body exceeds the payload cap; handing back the link",
			"contentLength", res.ContentLen, "max", MaxPayloadBytes)
		return schema.DownloadResponse{RedirectURL: res.FinalURL.String()}, resultRedirect
	}

	body, err := readPayload(res.Body)
	if err != nil {
		if errors.Is(err, ErrResponseTooLarge) {
			// No Content-Length, so this was only discovered mid-read. The
			// link may already be spent, which is why this is an Error and
			// not a RedirectURL.
			resp := fail(f.Scrub, "index: %v", err)
			resp.TooLarge = true
			return resp, resultTooLarge
		}
		return fail(f.Scrub, "index: read payload: %v", cardigann.RedactErr(err)), resultInvalidPayload
	}

	kind := sniffKind(body)
	if kind == kindHTML {
		return fail(f.Scrub, "index: indexer returned an HTML page, "+
			"not a download payload (session expired?)"), resultInvalidPayload
	}
	// A Newznab getnzb the indexer cannot serve is HTTP 200 and an <error>
	// document, which sniffs as an .nzb. Code 300, no such item, is the
	// release gone; any other (a download limit, credentials) is not.
	if kind == kindNZB {
		if e, err := torznab.ParseError(bytes.NewReader(body)); err == nil && e != nil {
			resp := fail(f.Scrub, "index: indexer answered error %d: %s", e.Code, e.Description)
			resp.Gone = e.Code == torznab.ErrNoSuchItem
			return resp, resultInvalidPayload
		}
	}
	return schema.DownloadResponse{
		Bytes:       body,
		ContentType: contentTypeFor(res.Header.Get("Content-Type"), kind),
	}, resultOK
}
