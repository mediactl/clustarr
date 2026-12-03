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

// Package executor is the Live TV executor's core (ADR-0025 part 8): it
// follows the plan records the manager's provider controller writes, reads
// the Secrets a plan names, gives the tuner each plan's Config whole, and
// publishes what the tuner knows of each provider as its status record. It
// decides nothing about a provider: a plan it cannot apply leaves the
// provider served as it was, and the status record says why.
package executor

import (
	"context"
	"errors"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/app/livetv/tuner"
	"github.com/mediactl/clustarr/app/livetv/tunerconfig"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/records"
)

// Why a plan was not applied (clustarr_livetv_plans_refused_total{reason}).
const (
	reasonSecret  = "secret"
	reasonVersion = "version"
	reasonDecode  = "decode"
)

const (
	defaultRetry    = 5 * time.Second
	defaultMaxRetry = 5 * time.Minute
	defaultReread   = time.Minute
	// refollowInitial and refollowMax bound the wait before the plans are
	// followed again after their watch closed.
	refollowInitial = time.Second
	refollowMax     = 30 * time.Second
	// republishInitial and republishMax bound the wait before a status
	// record that could not be written is written again.
	republishInitial = 5 * time.Second
	republishMax     = 5 * time.Minute
	// defaultSecretTimeout bounds one read of a Secret.
	defaultSecretTimeout = 10 * time.Second
	// defaultEmptyGrace is how long an executor that found no plan on
	// record waits for one before it takes requests.
	defaultEmptyGrace = 2 * time.Minute
)

// reportCut says how many channels a status record had to leave out to fit
// its value (clustarr_livetv_status_channels_unreported): their status
// stays as it was, and at any real lineup's size the answer is none.
func reportCut(ctx context.Context, provider schema.Ref, dropped int) {
	label := provider.Namespace + "/" + provider.Name
	metrics.LiveTVStatusChannelsUnreported.WithLabelValues(label).Set(float64(dropped))
	if dropped > 0 {
		logging.FromContext(ctx).Warn("livetv: a provider's status record left channels out to fit its value; their status stays as it was",
			"provider", label, "channels", dropped, "limit", livetvstatus.MaxValue)
	}
}

// Tuner is what the executor needs of app/livetv/tuner.
type Tuner interface {
	Apply(tuner.Config)
	Remove(types.NamespacedName)
	Snapshot(types.NamespacedName) (tuner.Snapshot, bool)
}

// Runner follows the plans and serves them.
type Runner struct {
	// Plans is the clustarr-livetv-plans bucket.
	Plans events.KV
	// Secrets reads a Secret a plan names, by name.
	Secrets tunerconfig.SecretGetter
	Tuner   Tuner
	// Status publishes each provider's status record.
	Status *livetvstatus.Publisher
	// Retry is the first wait before a plan refused for its Secret is tried
	// again, doubling to MaxRetry: 5 s and 5 min when zero. It is a failed
	// read tried again, never a Secret read on a timer.
	Retry, MaxRetry time.Duration
	// Reread is the least time between two reads of a provider's Secrets
	// that AuthFailed asks for: a minute when zero.
	Reread time.Duration
	// SecretTimeout bounds one read of a Secret, 10 s when zero: a read that
	// outlasts it is a refused plan, retried, and never holds every other
	// provider's plan behind it (the plans are applied one at a time).
	SecretTimeout time.Duration
	// EmptyGrace is how long an executor that finds no plan on record waits
	// for one before it says it has started, two minutes when zero. No plan
	// is either a cluster with no provider or a manager that has not written
	// yet (the first roll of the executor, a bucket made again): in the
	// second case the providers' statuses name devices this executor would
	// answer 404 for, where the tuner being away answers nothing, which Plex
	// has always ridden out.
	EmptyGrace time.Duration
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	once    sync.Once
	synced  chan struct{}
	started chan struct{}
	wake    chan struct{}
	ctx     context.Context

	// applying serialises every Apply and Remove: the follower's, a retry's
	// and an authentication failure's.
	applying sync.Mutex

	mu      sync.Mutex
	held    map[types.NamespacedName]*held
	byKey   map[string]types.NamespacedName // a plan's bucket key -> its provider
	pending map[job]struct{}
	// graceTimer ends the wait of an executor that found no plan on record,
	// and graceOver says it has ended.
	graceTimer *time.Timer
	graceOver  bool
}

// held is one provider as the executor holds it.
type held struct {
	provider schema.Ref
	plan     *tunerconfig.Plan
	// cfg is the plan's Config, decoded; ok is false for a plan that does
	// not decode.
	cfg tunerconfig.Config
	ok  bool
	// applied is the digest of the plan the tuner was last given.
	applied string
	// err is why plan is not applied; "" when it is.
	err string
	// said is the digest of the plan whose refusal was logged and counted.
	said string
	// wait is the next retry's wait, and timer the retry.
	wait  time.Duration
	timer *time.Timer
	// read is when the plan's Secrets were last read.
	read time.Time
	// unpublished is the wait before the next try at a status record that
	// could not be written; zero when the last write went through.
	unpublished time.Duration
}

type job struct {
	key  types.NamespacedName
	kind int
}

const (
	jobPublish = iota
	jobRetry
	jobAuth
)

func (r *Runner) init() {
	r.once.Do(func() {
		r.synced = make(chan struct{})
		r.started = make(chan struct{})
		r.wake = make(chan struct{}, 1)
		r.held = map[types.NamespacedName]*held{}
		r.byKey = map[string]types.NamespacedName{}
		r.pending = map[job]struct{}{}
		if r.Retry <= 0 {
			r.Retry = defaultRetry
		}
		if r.MaxRetry <= 0 {
			r.MaxRetry = defaultMaxRetry
		}
		if r.Reread <= 0 {
			r.Reread = defaultReread
		}
		if r.SecretTimeout <= 0 {
			r.SecretTimeout = defaultSecretTimeout
		}
		if r.EmptyGrace <= 0 {
			r.EmptyGrace = defaultEmptyGrace
		}
		if r.Status != nil && r.Status.OnWritten == nil {
			r.Status.OnWritten = reportCut
		}
	})
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// NeedLeaderElection is false: cmd/livetv holds no lease and calls Start
// itself. It is one replica, since one process holds a provider's upstream
// connections.
func (r *Runner) NeedLeaderElection() bool { return false }

// Synced closes once the plans on record when Start began are applied (or
// refused): from then the executor serves what the manager last decided.
func (r *Runner) Synced() <-chan struct{} {
	r.init()
	return r.synced
}

// Started closes once the executor serves what was on record when it
// began: the plans are held (Synced) and the tuner has rendered every one of
// them it applied. Until then a device a provider's status names answers
// 404, so this, and not Synced, is when the pod may take Plex's requests. It
// is a latch: a plan that changes later is served by the render before it
// until its own lands, and never takes the pod out of the Service.
func (r *Runner) Started() <-chan struct{} {
	r.init()
	return r.started
}

// markStarted closes Started once the plans are held and each applied one
// is rendered.
func (r *Runner) markStarted() {
	select {
	case <-r.started:
		return
	case <-r.synced:
	default:
		return
	}
	r.mu.Lock()
	applied := make(map[types.NamespacedName]string, len(r.held))
	for key, h := range r.held {
		if h.applied != "" {
			applied[key] = h.applied
		}
	}
	empty := len(r.held) == 0 && !r.graceOver
	if empty && r.graceTimer == nil {
		// Nothing on record: wait for a manager that may be about to write.
		r.graceTimer = time.AfterFunc(r.EmptyGrace, func() {
			r.mu.Lock()
			r.graceOver = true
			r.mu.Unlock()
			r.markStarted()
		})
	}
	r.mu.Unlock()
	if empty {
		return
	}
	for key, digest := range applied {
		if s, ok := r.Tuner.Snapshot(key); !ok || s.Plan != digest {
			return
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.started:
	default:
		close(r.started)
	}
}

// Changed is the tuner's notice that a provider's snapshot moved: its
// status record is published. It never blocks.
func (r *Runner) Changed(key types.NamespacedName) { r.enqueue(job{key, jobPublish}) }

// AuthFailed is the tuner's notice that a provider's upstream refused its
// credentials: its plan's Secrets are read again and the plan applied with
// them, at most once in Reread. It never blocks.
func (r *Runner) AuthFailed(key types.NamespacedName) { r.enqueue(job{key, jobAuth}) }

func (r *Runner) enqueue(j job) {
	r.init()
	r.mu.Lock()
	r.pending[j] = struct{}{}
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Start follows the plans until ctx ends. A watch that closes is opened
// again, and the bucket's plans handed on again: applying one twice changes
// nothing.
func (r *Runner) Start(ctx context.Context) error {
	r.init()
	ctx = logging.Subsystem(ctx, "livetv.executor")
	r.ctx = ctx
	log := logging.FromContext(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.work(ctx)
	}()
	defer func() { <-done }()

	reader := records.NewReader(r.Plans, tunerconfig.PlanSpec())
	wait := refollowInitial
	for {
		began := time.Now()
		err := reader.Follow(ctx, func(key string, plan *tunerconfig.Plan, ok bool) { r.handle(ctx, key, plan, ok) }, r.markSynced)
		if ctx.Err() != nil {
			r.stopTimers()
			return nil
		}
		if time.Since(began) > refollowMax {
			wait = refollowInitial
		}
		log.Warn("livetv: the plans' watch closed; following again", "err", err, "in", wait)
		select {
		case <-ctx.Done():
			r.stopTimers()
			return nil
		case <-time.After(wait):
		}
		wait = min(wait*2, refollowMax)
	}
}

func (r *Runner) markSynced() {
	select {
	case <-r.synced:
	default:
		close(r.synced)
	}
	r.markStarted()
}

func (r *Runner) stopTimers() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.graceTimer != nil {
		r.graceTimer.Stop()
	}
	for _, h := range r.held {
		if h.timer != nil {
			h.timer.Stop()
		}
	}
}

// work publishes status records and re-reads Secrets off the tuner's and
// the follower's goroutines.
func (r *Runner) work(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		}
		r.mu.Lock()
		jobs := make([]job, 0, len(r.pending))
		for j := range r.pending {
			jobs = append(jobs, j)
		}
		clear(r.pending)
		r.mu.Unlock()
		for _, j := range jobs {
			switch j.kind {
			case jobPublish:
				r.publish(ctx, j.key)
			default:
				r.reapply(ctx, j.key, j.kind == jobAuth)
			}
		}
		r.markStarted()
	}
}

// handle is one entry of the plans bucket.
func (r *Runner) handle(ctx context.Context, kvKey string, plan *tunerconfig.Plan, ok bool) {
	r.applying.Lock()
	defer r.applying.Unlock()
	if !ok {
		// A key deleted, or a value that is no plan this build reads (a
		// later schema): nothing says the provider is gone, so it stays
		// served, and its status says its plan is unreadable.
		r.mu.Lock()
		key, known := r.byKey[kvKey]
		h := r.held[key]
		r.mu.Unlock()
		if known && h != nil {
			r.refuse(ctx, key, h, "", reasonDecode, "the plan on record is not one this build reads", false)
		}
		return
	}
	provider, named := plan.Provider()
	if !named {
		return
	}
	key := types.NamespacedName{Namespace: provider.Namespace, Name: provider.Name}
	if plan.Removed {
		r.remove(key, kvKey)
		return
	}

	r.mu.Lock()
	h := r.held[key]
	if h != nil && h.plan != nil && h.plan.Digest == plan.Digest && h.plan.Version == plan.Version && (h.applied == plan.Digest || h.err != "") {
		// The same plan handed on again (the watch reopened): applied, or
		// refused and being retried.
		r.mu.Unlock()
		return
	}
	if h == nil {
		h = &held{}
		r.held[key] = h
	}
	if h.provider.UID != "" && h.provider.UID != provider.UID {
		r.Status.Forget(h.provider.UID)
	}
	if h.timer != nil {
		h.timer.Stop()
		h.timer = nil
	}
	h.provider, h.plan, h.err, h.wait = provider, plan, "", 0
	r.byKey[kvKey] = key
	cfg, err := plan.Decode()
	h.cfg, h.ok = cfg, err == nil
	r.mu.Unlock()

	if err != nil {
		reason := reasonDecode
		if errors.Is(err, tunerconfig.ErrUnknownVersion) {
			reason = reasonVersion
		}
		r.refuse(ctx, key, h, plan.Digest, reason, err.Error(), false)
		return
	}
	r.apply(ctx, key, h)
}

// apply reads h's plan's Secrets and gives the tuner its Config. The caller
// holds applying.
func (r *Runner) apply(ctx context.Context, key types.NamespacedName, h *held) {
	r.mu.Lock()
	plan, cfg := h.plan, h.cfg
	h.read = r.now()
	r.mu.Unlock()
	creds, err := tunerconfig.ReadCredentials(ctx, r.secret, plan.Secrets)
	if err != nil {
		r.refuse(ctx, key, h, plan.Digest, reasonSecret, err.Error(), true)
		return
	}
	r.Tuner.Apply(tuner.Config(cfg.WithCredentials(creds)))
	r.mu.Lock()
	recovered := h.err != ""
	h.applied, h.err, h.wait = plan.Digest, "", 0
	if h.timer != nil {
		h.timer.Stop()
		h.timer = nil
	}
	r.mu.Unlock()
	if recovered {
		logging.FromContext(ctx).Info("livetv: a provider's plan is applied after all", "provider", key.String())
	}
	r.Changed(key)
}

// secret is one read of a Secret, bounded by SecretTimeout.
func (r *Runner) secret(ctx context.Context, namespace, name string) (map[string][]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, r.SecretTimeout)
	defer cancel()
	return r.Secrets(ctx, namespace, name)
}

// refuse records that h's plan is not applied: the provider keeps what it
// was served with, the status record says why, and a refusal for a Secret
// is tried again. It is logged and counted once per plan.
func (r *Runner) refuse(ctx context.Context, key types.NamespacedName, h *held, digest, reason, why string, retry bool) {
	r.mu.Lock()
	h.err = why
	first := h.said != digest || digest == ""
	h.said = digest
	var wait time.Duration
	if retry {
		if h.wait <= 0 {
			h.wait = r.Retry
		} else {
			h.wait = min(h.wait*2, r.MaxRetry)
		}
		wait = h.wait
		if h.timer != nil {
			h.timer.Stop()
		}
		h.timer = time.AfterFunc(wait, func() { r.enqueue(job{key, jobRetry}) })
	}
	r.mu.Unlock()
	if first {
		metrics.LiveTVPlansRefusedTotal.WithLabelValues(reason).Inc()
		logging.FromContext(ctx).Warn("livetv: a provider's plan is not applied; it keeps what it was served with",
			"provider", key.String(), "reason", reason, "err", why, "retry", retry)
	}
	r.Changed(key)
}

// reapply reads a provider's Secrets again and applies its plan: a refused
// plan's retry, or (auth) the tuner's notice that its upstream refused the
// credentials, which reads at most once in Reread.
func (r *Runner) reapply(ctx context.Context, key types.NamespacedName, auth bool) {
	r.applying.Lock()
	defer r.applying.Unlock()
	r.mu.Lock()
	h := r.held[key]
	skip := h == nil || !h.ok || (auth && r.now().Sub(h.read) < r.Reread) || (!auth && h.err == "")
	r.mu.Unlock()
	if skip {
		return
	}
	r.apply(ctx, key, h)
}

// remove ends a provider whose plan is withdrawn.
func (r *Runner) remove(key types.NamespacedName, kvKey string) {
	r.mu.Lock()
	h := r.held[key]
	delete(r.held, key)
	delete(r.byKey, kvKey)
	if h != nil && h.timer != nil {
		h.timer.Stop()
	}
	r.mu.Unlock()
	if h == nil {
		return
	}
	r.Tuner.Remove(key)
	r.Status.Forget(h.provider.UID)
}

// publish writes a provider's status record: the tuner's snapshot of it and
// why its plan is not applied, if it is not.
func (r *Runner) publish(ctx context.Context, key types.NamespacedName) {
	r.mu.Lock()
	h := r.held[key]
	var (
		provider schema.Ref
		why      string
	)
	if h != nil {
		provider, why = h.provider, h.err
	}
	r.mu.Unlock()
	if h == nil {
		return
	}
	snap, _ := r.Tuner.Snapshot(key)
	_, err := r.Status.Publish(ctx, provider, livetvstatus.Report{Snapshot: snap, PlanError: why})
	if ctx.Err() != nil {
		return
	}
	r.mu.Lock()
	first := h.unpublished == 0
	switch {
	case err == nil:
		h.unpublished = 0
	case first:
		h.unpublished = republishInitial
	default:
		h.unpublished = min(h.unpublished*2, republishMax)
	}
	again := h.unpublished
	r.mu.Unlock()
	if err == nil {
		return
	}
	// Said once per outage, and tried again ever more slowly: a bus that is
	// away is away for every provider at once.
	if first {
		logging.FromContext(ctx).Warn("livetv: a provider's status record was not written; it is tried again until it is", "provider", key.String(), "err", err)
	}
	time.AfterFunc(again, func() { r.Changed(key) })
}
