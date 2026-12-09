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

// Package natsbus implements events.Bus on NATS JetStream.
//
// It is the production bus. Streams, durable pull consumers with their
// dead-letter watchers, and key/value buckets are created from an
// events.Topology by Ensure (the manager's alone once the split lands, spec
// §5.9); Subscribe only binds what Ensure created, and Pull alone creates its
// own dynamic durable. Handler errors are translated into explicit
// acknowledgements, delayed negative acknowledgements and dead-letter copies
// by the shared events.Settle policy, a final delivery whose handler hangs
// past its acknowledgement deadline is dead-lettered from JetStream's
// MAX_DELIVERIES advisory, which every subscription watches for its own
// consumer, and each subscription runs up to MaxInFlight handlers, plus as
// many again while handlers are past their acknowledgement deadline, so its
// observable behaviour matches membus.
package natsbus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// DefaultRequestTimeout bounds a Request that arrives with no context
// deadline of its own.
const DefaultRequestTimeout = 45 * time.Second

// DefaultCallTimeout bounds one JetStream API call the bus makes for its
// caller: a key/value Get, Create, Update, Put or Delete, a bucket's bind, a
// stream or consumer lookup, a consumer's create, update or delete, a
// publish's acknowledgement. JetStream answers one in milliseconds, but a
// request sent as the connection drops can be lost, and nats.go puts its
// own default deadline on a call only when the caller's context carries
// none: a reconcile's carries five minutes. On talos on 2026-12-08 the
// manager's connection dropped seconds after each start (nats-server cut
// it as a slow consumer): at the roll to sha-7dad128 a DownloadClient
// reconcile waited all five minutes on one engine-record read, and at the
// roll to sha-a169676 the next one waited on EnsureConsumer, each holding
// the usenet engines' roll. Bounded, the call fails in seconds and its
// caller retries on the reconnected bus. A key/value listing, Entries and
// Watch take as long as the bucket does, and Ensure as long as the
// topology does: those are not bounded.
const DefaultCallTimeout = 10 * time.Second

// jsStoreFailed is the JetStream API error code the server returns when a
// DiscardNew stream refuses a publish because it is at its limit.
const jsStoreFailed jetstream.ErrorCode = 10077

// settleTimeout bounds settling one delivery -- the acknowledgement, the
// negative acknowledgement or the dead-letter copy and termination -- once
// its handler has returned.
const settleTimeout = 10 * time.Second

type options struct {
	domain         string
	apiPrefix      string
	requestTimeout time.Duration
	callTimeout    time.Duration
	hooks          events.Hooks
	serveLimits    events.ServeLimits
	log            *slog.Logger
	// Slow-consumer shedding (slowconsumer.go): who else serves a verb,
	// and how long a responder drops before it leaves and stays out.
	peers                 PeerCounter
	slowLeave, slowRejoin time.Duration
	// blobs holds the object stores' bytes (WithBlobs, ADR-0029).
	blobs events.BlobStore
}

// Option configures the bus.
type Option func(*options)

// WithDomain binds to JetStream in a leaf-node domain.
func WithDomain(d string) Option {
	return func(o *options) { o.domain = d }
}

// WithAPIPrefix binds to JetStream behind a non-default API prefix.
func WithAPIPrefix(p string) Option {
	return func(o *options) { o.apiPrefix = p }
}

// WithRequestTimeout sets the fallback deadline for Request calls whose
// context carries none.
func WithRequestTimeout(d time.Duration) Option {
	return func(o *options) { o.requestTimeout = d }
}

// WithCallTimeout bounds each JetStream API call the bus makes for its
// caller (DefaultCallTimeout lists them) below whatever deadline its
// context carries; zero or less is DefaultCallTimeout.
func WithCallTimeout(d time.Duration) Option {
	return func(o *options) { o.callTimeout = d }
}

// bounded is ctx with at most the bus's call timeout left, the earlier of
// the two deadlines.
func (b *Bus) bounded(ctx context.Context) (context.Context, context.CancelFunc) {
	d := b.opts.callTimeout
	if d <= 0 {
		d = DefaultCallTimeout
	}
	return context.WithTimeout(ctx, d)
}

// WithServeLimits bounds each Serve call's handlers: how many run at once
// and how many requests wait for a slot before one is refused with
// events.ErrResponderBusy. A zero field takes its default
// (events.DefaultServeConcurrency, events.DefaultServeQueue).
func WithServeLimits(l events.ServeLimits) Option {
	return func(o *options) { o.serveLimits = l }
}

// WithLogger sets the logger the connection's asynchronous errors are
// reported on (asyncErrors, under events.nats; none by default, never
// slog.Default), and the one every
// Serve handler's context carries (logging.FromContext), none by default:
// without it a responder's lines are discarded, which on talos (2026-10-28)
// hid every refusal and 429 the index agent's download verb answered.
func WithLogger(l *slog.Logger) Option {
	return func(o *options) { o.log = l }
}

// WithHooks installs the observability hooks called around every publish and
// receive. The default is the zero events.Hooks, which are no-ops.
func WithHooks(h events.Hooks) Option {
	return func(o *options) { o.hooks = h }
}

// Bus is a JetStream-backed events.Bus.
type Bus struct {
	nc   *nats.Conn
	js   jetstream.JetStream
	opts options

	mu     sync.Mutex
	closed bool
	// draining is set by Drain: new subscriptions and responders are
	// refused, while publishes, requests and KV writes still work.
	draining bool
	topology events.Topology
	buckets  map[string]jetstream.KeyValue
	// reads lets one whole read of a bucket through at a time on the
	// connection (wholeread.go).
	reads      *readGate
	responders []*responder
	subs       []*subscription
	cores      []*coreSub
	// retired keeps, per retired durable, what Ensure found of it
	// (events.MergeRetired).
	retired map[string]events.RetiredReport

	// serveCtx parents every responder's handler context; Close cancels it,
	// so handlers still running or waiting for a slot stop with the bus.
	serveCtx    context.Context
	serveCancel context.CancelFunc

	// observer is told every Request's outcome (events.RequestObserver).
	observer atomic.Pointer[func(subject string, err error)]
}

var _ events.Bus = (*Bus)(nil)

// New wraps a live NATS connection. It does not create anything: call Ensure
// with a topology before publishing or subscribing.
func New(nc *nats.Conn, opts ...Option) (*Bus, error) {
	if nc == nil {
		return nil, errors.New("natsbus: nil connection")
	}
	o := options{requestTimeout: DefaultRequestTimeout, callTimeout: DefaultCallTimeout}
	for _, fn := range opts {
		fn(&o)
	}
	// Report the connection's asynchronous errors -- a slow consumer's
	// dropped messages above all, which nats.go reports nowhere else but its
	// default handler's stderr line -- unless the caller installed its own
	// handler (S7).
	ae := newAsyncErrors(o.log)
	if !callersErrorHandler(nc.Opts.AsyncErrorCB) {
		nc.SetErrorHandler(ae.onError)
	}
	// A DisconnectedErrCB silences a DisconnectedCB, so neither is replaced.
	if nc.Opts.DisconnectedErrCB == nil && nc.Opts.DisconnectedCB == nil {
		nc.SetDisconnectErrHandler(ae.onDisconnect)
	}
	if nc.Opts.ReconnectedCB == nil {
		nc.SetReconnectHandler(ae.onReconnect)
	}
	open := func(opts ...jetstream.JetStreamOpt) (jetstream.JetStream, error) {
		switch {
		case o.domain != "":
			return jetstream.NewWithDomain(nc, o.domain, opts...)
		case o.apiPrefix != "":
			return jetstream.NewWithAPIPrefix(nc, o.apiPrefix, opts...)
		default:
			return jetstream.New(nc, opts...)
		}
	}
	js, err := open()
	if err != nil {
		return nil, fmt.Errorf("natsbus: open jetstream: %w", err)
	}
	base := context.Background()
	if o.log != nil {
		base = logging.NewContext(base, o.log)
	}
	serveCtx, serveCancel := context.WithCancel(base)
	b := &Bus{
		serveCtx:    serveCtx,
		serveCancel: serveCancel,
		nc:          nc,
		js:          js,
		opts:        o,
		buckets:     map[string]jetstream.KeyValue{},
		reads:       newReadGate(),
		retired:     map[string]events.RetiredReport{},
	}
	// Every core subscription's dropped count, sampled until Drain or
	// Close (ADR-0020 §3).
	go b.sampleDropped()
	return b, nil
}

// JetStream exposes the underlying context for the few callers that need
// JetStream directly, such as the message replay path.
func (b *Bus) JetStream() jetstream.JetStream { return b.js }

// Ensure applies t and remembers it, so Publish can resolve a subject to its
// stream without a round trip, then retires t.Retired (events.Retire).
func (b *Bus) Ensure(ctx context.Context, t events.Topology) error {
	if err := b.ensureBlobBuckets(ctx, t); err != nil {
		return err
	}
	if err := events.EnsureTopology(ctx, b.js, t); err != nil {
		return err
	}
	// The retirement runs last: t.Retired names durables a release removed,
	// which Ensure deletes and purges every time (loop spec 2026-10-06
	// §4.15, §7.3.9).
	reports, err := events.Retire(ctx, b, t.Retired, time.Now().UTC())
	b.mu.Lock()
	b.topology = t
	events.MergeRetired(b.retired, reports)
	b.mu.Unlock()
	return err
}

var _ events.RetiredReporter = (*Bus)(nil)

// RetiredReports implements events.RetiredReporter.
func (b *Bus) RetiredReports() []events.RetiredReport {
	b.mu.Lock()
	defer b.mu.Unlock()
	return events.SortedRetired(b.retired)
}

// Close stops every subscription and responder at once, without a drain:
// the hard abort Drain falls back to (ADR-0020 §1). It does not close the
// NATS connection, which the caller owns.
func (b *Bus) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	responders, subs, cores := b.responders, b.subs, b.cores
	b.responders, b.subs, b.cores = nil, nil, nil
	b.mu.Unlock()
	b.serveCancel()

	for _, s := range subs {
		s.halt()
	}
	var errs []error
	for _, r := range responders {
		errs = append(errs, r.halt())
	}
	for _, c := range cores {
		c.stop()
	}
	return errors.Join(errs...)
}

// accepting reports whether the bus still takes new subscriptions and
// responders: not closed and not draining.
func (b *Bus) accepting() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.closed && !b.draining
}

// unsubscribe removes a core-NATS subscription, treating one the connection
// has already dropped as removed.
func unsubscribe(s *nats.Subscription) error {
	if err := s.Unsubscribe(); err != nil &&
		!errors.Is(err, nats.ErrConnectionClosed) &&
		!errors.Is(err, nats.ErrBadSubscription) {
		return err
	}
	return nil
}

// Publish stores e on subject and waits for the server acknowledgement.
func (b *Bus) Publish(ctx context.Context, subject string, e *events.Envelope,
	opts ...events.PublishOption,
) (events.Receipt, error) {
	b.mu.Lock()
	closed := b.closed
	top := b.topology
	b.mu.Unlock()
	if closed {
		return events.Receipt{}, events.ErrClosed
	}

	o := events.ResolvePublishOptions(e, opts)
	env := e.Clone()
	if env == nil {
		env = &events.Envelope{}
	}
	env.ID = o.MsgID
	if env.Time.IsZero() {
		env.Time = time.Now().UTC()
	}
	b.opts.hooks.RunBeforePublish(ctx, env)

	msg := &nats.Msg{Subject: subject, Data: env.Data, Header: nats.Header{}}
	for k, v := range env.ToHeaders() {
		msg.Header.Set(k, v)
	}

	var popts []jetstream.PublishOpt
	if o.MsgID != "" {
		popts = append(popts, jetstream.WithMsgID(o.MsgID))
	}
	if o.ExpectStream != "" {
		popts = append(popts, jetstream.WithExpectStream(o.ExpectStream))
	}
	if !o.ScheduleAt.IsZero() {
		hold, err := events.ScheduleSubject(subject)
		if err != nil {
			return events.Receipt{}, err
		}
		msg.Subject = hold
		popts = append(popts,
			jetstream.WithScheduleTarget(subject),
			jetstream.WithScheduleAt(o.ScheduleAt))
	}

	pctx, cancel := b.bounded(ctx)
	defer cancel()
	ack, err := b.js.PublishMsg(pctx, msg, popts...)
	if err != nil {
		return events.Receipt{}, publishError(top, subject, err)
	}
	return events.Receipt{Stream: ack.Stream, Seq: ack.Sequence, Duplicate: ack.Duplicate}, nil
}

// publishError maps JetStream publish failures onto the package sentinels the
// rest of Clustarr switches on.
func publishError(top events.Topology, subject string, err error) error {
	if errors.Is(err, nats.ErrReconnectBufExceeded) {
		// Never sent: the client is reconnecting with its buffer full. It
		// is transient, like a timeout -- the caller's backoff sends it
		// again -- and never dropped silently (ADR-0020 §6).
		return fmt.Errorf("natsbus: publish %q: %w: %w", subject, events.ErrTransient, err)
	}
	var apiErr *jetstream.APIError
	if errors.As(err, &apiErr) && apiErr.ErrorCode == jsStoreFailed {
		return fmt.Errorf("natsbus: publish %q: %s: %w",
			subject, apiErr.Description, events.ErrQueueFull)
	}
	if errors.Is(err, jetstream.ErrNoStreamResponse) {
		if _, ok := top.StreamForSubject(subject); !ok {
			return fmt.Errorf("natsbus: no stream for subject %q: %w",
				subject, events.ErrStreamNotFound)
		}
	}
	return fmt.Errorf("natsbus: publish %q: %w", subject, err)
}

// Subscribe binds to the durable pull consumer sub names and starts consuming
// it. It never creates or updates consumer config, for the durable or for its
// dead-letter watcher: both are topology objects the manager's EnsureTopology
// creates (spec §5.9), so an older process cannot revert a newer topology,
// and sub's tuning other than MaxInFlight and Drain is the topology's, not the
// caller's: lapses, delayed naks and Settle read the bound durable's AckWait,
// Backoff and MaxDeliver, with a warning per bind when they differ from sub's
// (S5). It returns at once; the subscription binds the durable and its
// watcher when they exist, waiting while either is missing, and binds them
// again if they disappear while it runs, as a NATS restart wipes a
// memory-backed stream.
//
// Slots. Up to sub.MaxInFlight handlers run at once (one when it is unset),
// as on membus, each on its own goroutine, and the subscription fetches only
// for free slots: sub.MaxInFlight is this process's share, and the durable's
// MaxAckPending, the topology's, is the cap across every process. A handler
// past its delivery's acknowledgement deadline (events.AckDeadline) gives its
// slot back while fewer than MaxInFlight are past theirs, so a hung handler
// does not stop the next task, and at most twice MaxInFlight handlers ever
// run at once. See subscription.
//
// The stop function stops fetching, lets running handlers keep their context
// for up to sub.Drain, then cancels it and waits for them, as membus's does.
// Close cancels the handlers' context at once and does not wait.
func (b *Bus) Subscribe(ctx context.Context, sub events.Subscription,
	h events.Handler,
) (func(), error) {
	if err := sub.Validate(); err != nil {
		return nil, err
	}
	if !b.accepting() {
		return nil, events.ErrClosed
	}

	s := newSubscription(ctx, b, sub, func(hctx context.Context, eff events.Subscription, m jetstream.Msg, dh deliveryHooks) {
		b.handle(hctx, eff, h, m, dh)
	})
	b.mu.Lock()
	if b.closed || b.draining {
		b.mu.Unlock()
		s.halt()
		return nil, events.ErrClosed
	}
	b.subs = append(b.subs, s)
	b.mu.Unlock()
	s.start()
	return s.stop, nil
}

// forget drops a stopped subscription from the bus's list.
func (b *Bus) forget(s *subscription) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, x := range b.subs {
		if x == s {
			b.subs = append(b.subs[:i], b.subs[i+1:]...)
			return
		}
	}
}

var _ events.RequestObserver = (*Bus)(nil)

// ObserveRequests implements events.RequestObserver.
func (b *Bus) ObserveRequests(fn func(subject string, err error)) {
	if fn == nil {
		b.observer.Store(nil)
		return
	}
	b.observer.Store(&fn)
}

var _ events.WedgeReporter = (*Bus)(nil)

// Wedged implements events.WedgeReporter: it names every subscription of
// this process whose lapsed cap handlers that ignore their context have held
// past its handler budget plus its first-delivery deadline. It reads only the
// subscriptions' own state, never the broker (split §3.3 as amended
// 2026-10-07).
func (b *Bus) Wedged() error {
	b.mu.Lock()
	subs := append([]*subscription(nil), b.subs...)
	b.mu.Unlock()
	now := time.Now()
	var errs []error
	for _, s := range subs {
		errs = append(errs, s.wedged(now))
	}
	return errors.Join(errs...)
}

// receive wraps one delivery the way every consumer path must: decode the
// envelope, run Hooks.AfterReceive, and bind the message to its subscription.
// Subscribe's handle and Pull's Next share it, so a message looks identical
// whether a handler or a caller settles it.
//
// h.onProgress, when set, is called on every InProgress the handler sends, so
// the subscription's lapse deadline follows the server's, and h.lapsed mutes a
// lapsed delivery's InProgress and Nak; Pull passes the zero deliveryHooks.
func (b *Bus) receive(ctx context.Context, jm jetstream.Msg, sub events.Subscription,
	h deliveryHooks,
) (context.Context, *message, error) {
	msg := newMessage(jm, sub.Backoff, sub.Durable)
	msg.onProgress = h.onProgress
	msg.lapsed = h.lapsed
	hctx := b.opts.hooks.RunAfterReceive(ctx, msg.Envelope())
	return hctx, msg, nil
}

func (b *Bus) handle(ctx context.Context, sub events.Subscription,
	h events.Handler, jm jetstream.Msg, dh deliveryHooks,
) {
	hctx, msg, rerr := b.receive(ctx, jm, sub, dh)
	if rerr != nil {
		// receive cannot fail today (see its doc comment); if a future step
		// inside it can, leave the delivery unsettled for redelivery rather
		// than losing it or panicking the dispatch goroutine.
		logging.FromContext(ctx).Error("bus: receive failed; message left for redelivery",
			"durable", sub.Durable, "err", rerr)
		return
	}
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = events.Discard(fmt.Sprintf("handler panicked: %v", r), nil)
			}
		}()
		err = h(hctx, msg)
	}()
	if msg.settledByHandler() {
		return
	}
	// Settle on a context of its own: the handler's may be cancelled by now
	// (a stop, or the service shutting down), and a handler that finished
	// its work must still get its acknowledgement to the server, or the
	// message is redelivered and the work done twice.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer cancel()
	err = events.RequeueIfStopping(hctx, err, sub)
	s := events.Settle(err, msg.Attempt(), sub)
	if s.Action == events.SettleRequeue {
		// A stop cut it off: not a failure, so not the error below.
		logging.FromContext(hctx).Info("bus: delivery requeued",
			"durable", sub.Durable, "schema", msg.Envelope().Schema, "msg_id", msg.Envelope().ID,
			"attempt", msg.Attempt(), "reason", s.Reason, "err", err)
	} else if err != nil {
		// A handler that fails on every delivery is otherwise completely
		// silent: the message is naked and redelivered forever with nothing
		// written anywhere. That is how an illegal NATS KV key in the
		// metadata cache went undiagnosed until someone rebuilt the image
		// with a temporary print in this function. The error belongs in the
		// log at the moment it is settled, with what was decided about it.
		logging.FromContext(hctx).Error("bus: handler failed",
			"durable", sub.Durable,
			"schema", msg.Envelope().Schema,
			"msg_id", msg.Envelope().ID,
			"attempt", msg.Attempt(),
			"action", string(s.Action),
			"reason", s.Reason,
			"err", err)
	}
	switch s.Action {
	case events.SettleAck:
		_ = msg.Ack(sctx)
	case events.SettleNak:
		_ = msg.Nak(sctx, s.Delay)
	case events.SettleTerm:
		b.deadLetter(sctx, msg, sub.Durable, s.Reason)
		_ = msg.Term(sctx, s.Reason)
	case events.SettleRequeue:
		b.requeue(sctx, msg, sub, s.Reason)
	}
}

// requeue settles msg as events.SettleRequeue: a fresh copy of the stored
// message -- its envelope, under events.RequeueMsgID -- published to the
// subject it came on and confirmed, then the delivery acknowledged, so the
// copy has spent no delivery and is never dead-lettered for this one.
// Without sub.RequeueOnStop it naks at once instead, as it does when the
// copy is not stored. A lapsed delivery's requeue is muted, as its nak is:
// the broker has redelivered it, and the live copy is another handler's.
func (b *Bus) requeue(ctx context.Context, msg *message, sub events.Subscription, reason string) {
	if !sub.RequeueOnStop {
		_ = msg.Nak(ctx, 0)
		return
	}
	err := msg.requeue(ctx, func(ctx context.Context, env *events.Envelope, id string) error {
		_, err := b.Publish(ctx, msg.Subject(), env, events.WithMsgID(id), events.WithExpectStream(sub.Stream))
		return err
	})
	if err != nil {
		logging.FromContext(ctx).Warn("bus: requeue failed; the delivery is naked instead and spends one",
			"durable", sub.Durable, "msg_id", msg.Envelope().ID, "reason", reason, "err", err)
	}
}

// deadLetter copies the message to CLUSTARR_DLQ before the delivery is
// terminated. If the copy cannot be stored the delivery is still terminated:
// redelivering a message a handler has refused would loop forever.
func (b *Bus) deadLetter(ctx context.Context, msg events.Message, durable, reason string) {
	subject, env := events.DeadLetter(msg, durable, reason)
	pubCtx := ctx
	if pubCtx.Err() != nil {
		var cancel context.CancelFunc
		pubCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
	}
	if _, err := b.Publish(pubCtx, subject, env); err != nil {
		// The delivery is terminated regardless, so this log line is the
		// only record left of the message: say which one and why.
		logging.FromContext(ctx).Error("bus: dead-letter copy not stored; message terminated without one",
			"durable", durable,
			"msg_id", msg.Envelope().ID,
			"schema", msg.Envelope().Schema,
			"dlq_subject", subject,
			"reason", reason,
			"err", err)
	}
}

// Service error headers, as the NATS micro framework names them.
const (
	headerServiceError     = "Nats-Service-Error"
	headerServiceErrorCode = "Nats-Service-Error-Code"
)

// respondError answers a request with a header-only service error, the
// shape Request turns back into an *events.ResponderError on the caller's
// side. It carries no body, so it fits under any max_payload, and its text
// is folded onto one line, since a header value cannot carry a line break.
func respondError(m *nats.Msg, code int, msg string) {
	reply := &nats.Msg{Subject: m.Reply, Header: nats.Header{}}
	reply.Header.Set(headerServiceError, msg)
	reply.Header.Set(headerServiceErrorCode, strconv.Itoa(code))
	_ = m.RespondMsg(reply)
}

// Serve registers a queue-group responder on core NATS.
//
// nats.go calls a subscription's callback for one message at a time, so the
// callback never runs the handler and never blocks: it admits the request
// through the Serve's events.ServeGate, or refuses it at once with
// events.ErrResponderBusy, and hands it to a goroutine that waits for a
// handler slot. Up to the gate's limits run and wait at once; see
// pkg/events/serve.go for the rules and why.
//
// A handler's deadline is the caller's remaining time (events.HeaderTimeout,
// measured from receipt), capped at the bus's request timeout, which alone
// bounds a request that carries none. A request whose caller's time runs out
// before a slot frees is dropped unrun and unanswered. A handler that panics
// is logged with its stack and answered with events.ErrResponderFailed, and
// the responder keeps serving.
//
// The stop function drains the responder (ADR-0020 §1): nats.go's
// Subscription.Drain takes it out of the queue group and still delivers what
// it buffered, the respond goroutines finish, and its handlers' context is
// cancelled only after the request timeout plus responderDrainGrace. Drain
// does the same for every responder at once; Close cancels at once.
func (b *Bus) Serve(subject, queue string,
	h func(ctx context.Context, data []byte) ([]byte, error),
) (func(), error) {
	if !b.accepting() {
		return nil, events.ErrClosed
	}

	limits := b.opts.serveLimits.WithDefaults()
	gate := events.NewServeGate(limits)
	r := &responder{bus: b, subject: subject, queue: queue, limits: limits}
	r.ctx, r.cancel = context.WithCancel(b.serveCtx)
	r.cb = func(m *nats.Msg) {
		var callerLeft time.Duration
		hasCaller := false
		if m.Header != nil {
			callerLeft, hasCaller = events.ParseTimeout(m.Header.Get(events.HeaderTimeout))
		}
		timeout, bounded, expired := events.HandlerTimeout(b.opts.requestTimeout, callerLeft, hasCaller)
		if expired {
			logging.FromContext(r.ctx).Debug("bus: request dropped: its caller's deadline had passed",
				"subject", m.Subject)
			return
		}
		leave, ok := gate.Admit()
		if !ok {
			logging.FromContext(r.ctx).Warn("bus: request refused: responder busy",
				"subject", m.Subject, "concurrency", limits.Concurrency, "queue", limits.Queue)
			respondError(m, events.ServiceErrorBusy, events.BusyMessage(limits))
			return
		}
		ctx, cancel := r.ctx, context.CancelFunc(func() {})
		if bounded {
			// Measured from now, receipt, so a request that waits for a
			// slot spends its caller's time waiting, not on top of it.
			ctx, cancel = context.WithTimeout(ctx, timeout)
		}
		r.running.Add(1)
		go func() {
			defer r.running.Done()
			defer leave()
			defer cancel()
			b.respond(ctx, gate, subject, m, h)
		}()
	}

	sub, err := r.subscribe()
	if err != nil {
		r.cancel()
		return nil, fmt.Errorf("natsbus: serve %q: %w", subject, err)
	}
	r.sub = sub
	b.mu.Lock()
	if b.closed || b.draining {
		b.mu.Unlock()
		_ = r.halt()
		return nil, events.ErrClosed
	}
	b.responders = append(b.responders, r)
	b.mu.Unlock()
	stop := func() {
		ctx, cancel := context.WithTimeout(context.Background(), b.stopBudget())
		defer cancel()
		if err := r.drain(ctx); err != nil {
			logging.FromContext(r.ctx).Warn("bus: responder drain cut short; running handlers cancelled",
				"subject", subject, "err", err)
		}
		b.forgetResponder(r)
	}
	return stop, nil
}

// respond waits for a handler slot, runs h on one admitted request and
// answers it.
func (b *Bus) respond(ctx context.Context, gate *events.ServeGate, subject string,
	m *nats.Msg, h func(ctx context.Context, data []byte) ([]byte, error),
) {
	release, err := gate.Acquire(ctx)
	if err != nil {
		// The caller has given up (or the bus closed) before a slot
		// freed: nobody is listening for an answer, so run nothing.
		logging.FromContext(ctx).Debug("bus: request dropped: no handler slot before its deadline",
			"subject", m.Subject, "err", err)
		return
	}
	defer release()

	// AfterReceive mirrors the subscribe path (see handle): extract
	// whatever Request's BeforePublish call stamped in HeaderTrace, so
	// the handler's own spans and any outbound provider calls it makes
	// are children of the caller's trace rather than orphaned roots.
	reqEnv := &events.Envelope{}
	if m.Header != nil {
		if tp := m.Header.Get(events.HeaderTrace); tp != "" {
			reqEnv.Trace = tp
		}
	}
	ctx = b.opts.hooks.RunAfterReceive(ctx, reqEnv)

	data, stack, err := events.CallResponder(ctx, h, m.Data)
	if stack != nil {
		logging.FromContext(ctx).Error("bus: responder handler panicked",
			"subject", subject, "err", err, "stack", string(stack))
	}
	if err != nil {
		respondError(m, events.ServiceErrorFailed, events.OneLine(err))
		return
	}
	// A reply over one message's room crosses in parts (parts.go).
	if b.fitsOneMessage(len(data)) {
		err = m.Respond(data)
	} else {
		err = b.respondInParts(ctx, m, data)
	}
	if err != nil {
		// The connection refused to send the reply -- nats.ErrMaxPayload
		// when the body is over the server's max_payload, or over
		// events.MaxReplyBytes in parts -- and the requester would
		// otherwise wait out its whole deadline with nothing to say why
		// (2026-09-24: a 1.3 MB .nzb against the Helm chart's 1 MiB
		// default stranded every usenet grab as "context deadline
		// exceeded"). A header-only error reply always fits, so the
		// requester fails at once and names the cause.
		logging.FromContext(ctx).Error("bus: reply not sent",
			"subject", subject, "bytes", len(data), "err", err)
		respondError(m, events.ServiceErrorFailed, events.OneLine(
			fmt.Errorf("natsbus: reply of %d bytes to %q not sent: %w", len(data), subject, err)))
	}
}

// Request sends in to subject and decodes the reply into out: one message,
// or the parts of one too large for that (parts.go).
//
// The request runs BeforePublish, exactly like Publish: a hook that stamps a
// trace (tracing.Inject) puts it in the wire request's HeaderTrace, and
// Serve's callback runs AfterReceive to pick it back up before its handler
// runs. The REPLY does not run BeforePublish, deliberately: unlike a
// fire-and-forget publish, a request/reply round trip is synchronous from
// the caller's point of view -- Request returns into the very ctx (and
// span) the caller already holds, so there is no second, independent hop
// for a hook to bridge on the way back, and nothing on the receiving end
// would ever read a trace header stamped on the reply.
func (b *Bus) Request(ctx context.Context, subject string, in, out any) (err error) {
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return events.ErrClosed
	}
	if fn := b.observer.Load(); fn != nil {
		defer func() { (*fn)(subject, err) }()
	}

	var data []byte
	switch v := in.(type) {
	case nil:
	case []byte:
		data = v
	default:
		enc, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("natsbus: encode request for %s: %w", subject, err)
		}
		data = enc
	}

	if _, ok := ctx.Deadline(); !ok && b.opts.requestTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, b.opts.requestTimeout)
		defer cancel()
	}

	reqEnv := &events.Envelope{}
	b.opts.hooks.RunBeforePublish(ctx, reqEnv)
	msg := &nats.Msg{Subject: subject, Data: data, Header: nats.Header{}}
	if reqEnv.Trace != "" {
		msg.Header.Set(events.HeaderTrace, reqEnv.Trace)
	}
	// Tell the responder how long this caller will wait, so it neither
	// runs a handler past that nor starts one after it (Serve).
	if left, ok := events.FormatTimeout(ctx); ok {
		msg.Header.Set(events.HeaderTimeout, left)
	}

	reply, err := b.nc.RequestMsgWithContext(ctx, msg)
	if err != nil {
		switch {
		case errors.Is(err, nats.ErrNoResponders):
			return fmt.Errorf("natsbus: %q: %w", subject, events.ErrNoResponders)
		case errors.Is(err, nats.ErrReconnectBufExceeded):
			// Never sent: the client is reconnecting with its buffer full
			// (ADR-0020 §6). ClassifyRequestError reads it as busy.
			return fmt.Errorf("natsbus: request %q: %w: %w", subject, events.ErrTransient, err)
		}
		return fmt.Errorf("natsbus: request %q: %w", subject, err)
	}
	if msg := reply.Header.Get(headerServiceError); msg != "" {
		code, _ := strconv.Atoi(reply.Header.Get(headerServiceErrorCode))
		return fmt.Errorf("natsbus: %s: %w", subject,
			&events.ResponderError{Code: code, Message: msg})
	}
	// A reply too large for one message arrives in parts (parts.go).
	body, err := b.collectParts(ctx, reply)
	if err != nil {
		return fmt.Errorf("natsbus: reply from %s: %w", subject, err)
	}
	switch v := out.(type) {
	case nil:
		return nil
	case *[]byte:
		*v = body
		return nil
	default:
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("natsbus: decode reply from %s: %w", subject, err)
		}
		return nil
	}
}
