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

package events

import (
	"context"
	"errors"
	"io"
	"time"
)

// Receipt is the broker's acknowledgement of a publish.
type Receipt struct {
	// Stream is the stream that stored the message.
	Stream string

	// Seq is the stream sequence the message was stored at. For a duplicate
	// it is the sequence of the message already stored.
	Seq uint64

	// Duplicate reports that the broker recognised HeaderMsgID inside the
	// stream's deduplication window and stored nothing new.
	Duplicate bool
}

// PublishOptions is the resolved effect of a list of PublishOption values.
// Bus implementations read it instead of the option funcs themselves.
type PublishOptions struct {
	// MsgID is the deduplication key. It defaults to Envelope.ID.
	MsgID string

	// ScheduleAt, when non-zero, holds the message until that instant.
	ScheduleAt time.Time

	// ExpectStream, when set, fails the publish unless the subject resolves
	// to that stream.
	ExpectStream string
}

// PublishOption modifies a single Publish call.
type PublishOption func(*PublishOptions)

// WithMsgID overrides Envelope.ID as the deduplication key for this publish.
func WithMsgID(id string) PublishOption {
	return func(o *PublishOptions) { o.MsgID = id }
}

// WithScheduleAt asks the broker to hold the message until t. It requires the
// target stream to have AllowMsgSchedules set, which every CLUSTARR_WORK_*
// stream does. Scheduling in the past delivers immediately.
func WithScheduleAt(t time.Time) PublishOption {
	return func(o *PublishOptions) { o.ScheduleAt = t }
}

// WithExpectStream fails the publish unless the subject resolves to the named
// stream. It guards against a subject typo silently landing in another
// stream.
func WithExpectStream(s string) PublishOption {
	return func(o *PublishOptions) { o.ExpectStream = s }
}

// ResolvePublishOptions folds opts over the defaults implied by e.
func ResolvePublishOptions(e *Envelope, opts []PublishOption) PublishOptions {
	var o PublishOptions
	if e != nil {
		o.MsgID = e.ID
	}
	for _, fn := range opts {
		fn(&o)
	}
	return o
}

// Publisher writes messages to a stream.
type Publisher interface {
	// Publish stores e on subject and waits for the broker acknowledgement.
	// It returns ErrQueueFull when a DiscardNew work stream is at its limit.
	Publish(ctx context.Context, subject string, e *Envelope, opts ...PublishOption) (Receipt, error)
}

// Subscription describes a durable pull consumer. The zero value is not
// usable: Stream, Durable and Filters are required.
type Subscription struct {
	// Stream is the stream to consume from.
	Stream string

	// Durable is the durable consumer name, shared by every replica of a
	// service so they compete for the same messages.
	Durable string

	// Filters limits delivery to these subjects. Wildcards are allowed.
	Filters []string

	// AckWait is how long the broker waits for a settlement before it
	// redelivers. It applies only when Backoff is empty: see Backoff.
	AckWait time.Duration

	// MaxDeliver caps total delivery attempts. It must be strictly greater
	// than len(Backoff) so the final attempt is not a fresh backoff step.
	MaxDeliver int

	// Backoff is the redelivery schedule. Entry i is the delay applied after
	// attempt i+1 fails; attempts past the end reuse the last entry.
	//
	// When it is set it is also the acknowledgement deadline, replacing
	// AckWait, because that is what JetStream does: delivery n that goes
	// unsettled -- a handler still running, not one that failed -- is
	// redelivered Backoff[n-1] after it was made (the last entry past the
	// end). Every bus follows that rule.
	Backoff []time.Duration

	// MaxInFlight is how many handlers this subscription runs at once in this
	// process: the consumer's Slots (spec §9.2). It is not the broker's cap.
	MaxInFlight int

	// MaxAckPending is the durable's cap on unacknowledged deliveries across
	// every process that consumes it. Pull writes it into the durable it
	// creates; Subscribe never writes consumer config. Zero means MaxInFlight.
	MaxAckPending int

	// Drain is how long running handlers keep their context once the
	// subscription stops, its ctx ending or its stop function called. Zero
	// cancels them at once. Close never drains. With RequeueOnStop it is how
	// long the stop waits for the handlers it cancelled at once.
	Drain time.Duration

	// Heartbeat asks the broker for idle heartbeats at this interval, so a
	// long-idle consumer notices a broken connection.
	Heartbeat time.Duration

	// HandlerTimeout is the explicit handler budget only
	// (ConsumerSpec.HandlerTimeout, never its AckWait fallback). Above zero
	// the bus sends InProgress every third of the delivery's deadline while
	// the handler runs, cancels the handler's context with ErrHandlerBudget at
	// the budget, and with ErrLapsed one deadline after the delivery lapses
	// (split §9.3 as amended 2026-10-07, "Handler budget"). Zero: no bus
	// heartbeat, no deadline.
	HandlerTimeout time.Duration

	// SampleFrequency is ConsumerSpec.SampleFrequency, which Pull writes
	// into the durable it creates (a transcode pool's); Subscribe never
	// writes consumer config.
	SampleFrequency string

	// RequeueOnStop is ConsumerSpec.RequeueOnStop. Once the subscription
	// stops, its running handlers' context is cancelled at once with cause
	// ErrStopping instead of kept for Drain, and a delivery whose handler
	// then returns an error (RequeueIfStopping), or that arrives while it
	// stops, is requeued: a fresh copy re-enqueued and the delivery acked
	// (RequeueError), so a stop never spends one of MaxDeliver. Drain bounds
	// only how long the stop waits for the cancelled handlers.
	RequeueOnStop bool
}

// Validate reports whether the subscription is internally consistent.
func (s Subscription) Validate() error {
	switch {
	case s.Stream == "":
		return fieldErr("Subscription.Stream", "is required")
	case s.Durable == "":
		return fieldErr("Subscription.Durable", "is required")
	case len(s.Filters) == 0:
		return fieldErr("Subscription.Filters", "is required")
	case s.MaxDeliver > 0 && s.MaxDeliver <= len(s.Backoff):
		return fieldErr("Subscription.MaxDeliver",
			"must be strictly greater than len(Backoff)")
	}
	return nil
}

// DefaultAckWait is JetStream's acknowledgement deadline for a consumer that
// sets neither AckWait nor Backoff (nats-server JsAckWaitDefault).
const DefaultAckWait = 30 * time.Second

// AckDeadline is how long delivery attempt of s (1-based; 0 reads as 1) has
// before the broker makes it again. With Backoff set, nats-server replaces
// AckWait with Backoff[0] and times delivery n out on Backoff[n-1], the last
// entry past the end (server/consumer.go:678-682, checkPending); without it,
// every delivery gets AckWait. An InProgress restarts the same clock. The
// natsbus lapse reaper and membus share this one rule (spec §9.2).
func AckDeadline(s Subscription, attempt uint64) time.Duration {
	if n := len(s.Backoff); n > 0 {
		i := 0
		if attempt > 1 {
			i = int(min(attempt-1, uint64(n-1)))
		}
		return s.Backoff[i]
	}
	if s.AckWait > 0 {
		return s.AckWait
	}
	return DefaultAckWait
}

// Timing is how the broker times a durable's deliveries: the three numbers a
// subscriber's lapse reaper, its delayed naks and Settle read. A subscription
// takes them from the durable it binds, not from its caller's compiled copy,
// so an older agent on a newer topology times and settles on the broker's
// numbers (split §9.2 and §9.3 as amended 2026-10-07, S5).
type Timing struct {
	AckWait    time.Duration
	Backoff    []time.Duration
	MaxDeliver int
}

// Timing returns s's AckWait, Backoff and MaxDeliver.
func (s Subscription) Timing() Timing {
	return Timing{
		AckWait:    s.AckWait,
		Backoff:    append([]time.Duration(nil), s.Backoff...),
		MaxDeliver: s.MaxDeliver,
	}
}

// WithTiming returns a copy of s with t's AckWait, Backoff and MaxDeliver.
func (s Subscription) WithTiming(t Timing) Subscription {
	s.AckWait = t.AckWait
	s.Backoff = append([]time.Duration(nil), t.Backoff...)
	s.MaxDeliver = t.MaxDeliver
	return s
}

// Equal compares what AckDeadline derives for attempts 1..len(Backoff)+1, and
// MaxDeliver, so an AckWait the broker replaced with Backoff[0] is no skew. A
// MaxDeliver of zero or less is unlimited either way: the broker stores -1
// for the 0 a spec leaves unset.
func (t Timing) Equal(u Timing) bool {
	if max(t.MaxDeliver, 0) != max(u.MaxDeliver, 0) {
		return false
	}
	ts := Subscription{AckWait: t.AckWait, Backoff: t.Backoff}
	us := Subscription{AckWait: u.AckWait, Backoff: u.Backoff}
	for attempt := uint64(1); attempt <= uint64(max(len(t.Backoff), len(u.Backoff))+1); attempt++ {
		if AckDeadline(ts, attempt) != AckDeadline(us, attempt) {
			return false
		}
	}
	return true
}

// Subscriber reads messages from a stream through a durable pull consumer.
type Subscriber interface {
	// Subscribe binds to the durable s names, which the topology declares and
	// the manager's EnsureTopology creates, and delivers to h. It never
	// creates or updates consumer config: s.MaxInFlight is only this
	// process's slots. A missing durable, or one that disappears later, is
	// waited for. The stop function stops fetching, lets running handlers
	// keep their context for up to s.Drain, then cancels it and waits; it
	// does not delete the durable.
	Subscribe(ctx context.Context, s Subscription, h Handler) (stop func(), err error)
}

// DeadLetterWatcher dead-letters a durable's lapsed final deliveries without
// consuming the durable. The manager runs one per static consumer
// (busconn.WatchDeadLetters) as a backstop, so a lapse a draining pod leaves
// behind is copied even while the durable's domain is at zero replicas (spec
// §5.9). natsbus binds the durable's watcher on StreamAdvisories, which the
// pods consuming the durable share; membus sweeps the durable for lapsed
// final deliveries.
type DeadLetterWatcher interface {
	WatchDeadLetters(ctx context.Context, sub Subscription) (stop func(), err error)
}

// WedgeReporter reports a process's subscriptions wedged by handlers that
// ignore their context: Wedged names each one whose every slot lapsed
// handlers have held for longer than its handler budget plus its
// first-delivery deadline, which only a restart cures. It reads the bus's own
// state, never the broker's, so a NATS outage never makes it fail; the `bus`
// liveness check is built on it (split §3.3 and §9.3 as amended 2026-10-07).
// natsbus and membus implement it.
type WedgeReporter interface {
	Wedged() error
}

// Puller hands out one message per Next call from a durable pull consumer.
// Nothing is fetched ahead, so a caller that works on a message for hours
// never holds a second, prefetched one past its ack window. The caller
// settles each message itself (Ack, Nak, Term); nothing settles it for them.
type Puller interface {
	// Next blocks until the consumer delivers a message to this caller or
	// ctx ends. The returned context carries Hooks.AfterReceive's result.
	Next(ctx context.Context) (context.Context, Message, error)
	// Stop releases the puller. It never deletes the durable.
	Stop()
}

// PullSubscriber is a bus that can pull one message at a time. Pull creates
// or updates the durable s describes; s.MaxAckPending (s.MaxInFlight when
// unset) is the durable's MaxAckPending across every puller that shares it.
type PullSubscriber interface {
	Pull(ctx context.Context, s Subscription) (Puller, error)
}

// StreamAdmin inspects queue state and removes what has lost its owner.
type StreamAdmin interface {
	// DeleteSubscription deletes the durable and its dead-letter watcher.
	// A missing one is not an error.
	DeleteSubscription(ctx context.Context, stream, durable string) error
	// PurgeSubject removes every stored message on subject, which may be a
	// wildcard filter ("*" for one token, a trailing ">" for the rest) as
	// well as a literal subject -- every implementation matches it as
	// [SubjectMatches] does.
	PurgeSubject(ctx context.Context, stream, subject string) error
	// Subjects lists the subjects under filter that hold stored messages.
	Subjects(ctx context.Context, stream, filter string) ([]string, error)
	// Subscriptions lists the durable consumers that exist on stream,
	// sorted: every durable Ensure declared or a Pull created, and no
	// DeleteSubscription has removed since. It is how an owner finds the
	// durables of things that are gone (transcode's pool sweep). A
	// dead-letter watcher lives on StreamAdvisories, not on stream, so it
	// is not listed here. A missing stream is ErrStreamNotFound.
	Subscriptions(ctx context.Context, stream string) ([]string, error)
	// ConsumerState reads one durable's backlog. A missing stream is
	// ErrStreamNotFound, a missing durable ErrConsumerNotFound.
	ConsumerState(ctx context.Context, stream, durable string) (ConsumerState, error)
	// EnsureConsumer creates or updates the durable c describes on
	// c.Stream, and its dead-letter watcher (DeadLetterWatcherSpec),
	// idempotently. It is for a durable Default() cannot declare because it
	// comes and goes with an object -- an engine instance's
	// (EngineConsumer) -- and only the manager calls it (ADR-0019 §8.5,
	// ruling R15); DeleteSubscription removes both. A missing stream is
	// ErrStreamNotFound.
	EnsureConsumer(ctx context.Context, c ConsumerSpec) error
	// Message reads the message stored at seq on stream: its subject and
	// envelope, rebuilt from its headers (EnvelopeFromHeaders). It is how the
	// manager's advisory intake finds the task a MSG_NAKED advisory names
	// (ADR-0019 §8.2, ruling R16). A sequence the stream no longer holds is
	// ErrMessageNotFound, a missing stream ErrStreamNotFound.
	Message(ctx context.Context, stream string, seq uint64) (subject string, env *Envelope, err error)
	// Missing names every stream, consumer, KV bucket and object store of t
	// that does not exist, as TopologyObject.String spells it, in
	// Topology.Objects order. It is empty when everything exists. Agents wait
	// on it at start (pkg/busconn.AwaitTopology): they never create topology,
	// the manager does (spec §5.9). Only a failure to ask is an error.
	Missing(ctx context.Context, t Topology) ([]string, error)
}

// CoreSubscriber subscribes to a core NATS subject, no stream and no
// durable: the manager's ack-metric sampling of JetStream's
// $JS.EVENT.METRIC.CONSUMER.ACK subjects (ADR-0019 §8.2, ruling R16). h runs
// on the connection's delivery goroutine, so it must not block. limits bound
// the subscription's client-side buffer (ADR-0020 §2; zero fields take
// their defaults), and subject names it in clustarr_nats_dropped_messages,
// so it must be a bounded pattern, never one carrying ids. The stop
// function unsubscribes; so does ctx ending. Optional: natsbus implements
// it, membus does not (it publishes no JetStream metrics).
type CoreSubscriber interface {
	SubscribeCore(ctx context.Context, subject string, limits CoreLimits, h func(subject string, data []byte)) (stop func(), err error)
}

// Requester is the micro-style request/reply half of the bus: a single reply
// per request, load-balanced across a queue group.
type Requester interface {
	// Request encodes in as JSON, sends it to subject and decodes the single
	// reply into out. It returns ErrNoResponders when nothing is serving the
	// subject and the context error on deadline. A responder's failure is
	// an *ResponderError matching ErrResponderFailed (the handler erred or
	// panicked) or ErrResponderBusy (no slot or queue place), carrying only
	// the handler's text, never its error chain (serve.go).
	Request(ctx context.Context, subject string, in, out any) error

	// Serve registers h as a responder on subject inside queue group queue.
	// Handlers run concurrently up to the bus's ServeLimits, each no longer
	// than its caller waits (serve.go), until stop, Drain or Close.
	//
	// stop drains this responder, as Drain drains every one (ADR-0020 §1):
	// it takes no new request, still answers the requests already buffered
	// client-side, and waits for its running handlers, which keep their
	// context for up to the bus's request timeout before it is cancelled.
	// A runnable calls it at <-ctx.Done(), as it calls Subscribe's stop. It
	// is idempotent.
	Serve(subject, queue string, h func(ctx context.Context, data []byte) ([]byte, error)) (stop func(), err error)
}

// Entry is a single key/value revision.
type Entry struct {
	// Bucket is the bucket the entry was read from.
	Bucket string

	// Key is the entry key.
	Key string

	// Value is the stored bytes. It is nil for a delete or purge entry.
	Value []byte

	// Revision is the monotonic revision of this value, used for CAS updates.
	Revision uint64

	// Created is when this revision was written.
	Created time.Time

	// Delta is how far this entry is behind the bucket's latest revision.
	Delta uint64

	// Operation says whether this revision is a put, a delete or a purge.
	Operation KVOp
}

// KVOp is the kind of revision an Entry represents.
type KVOp string

// Key/value operations.
const (
	KVPut    KVOp = "put"
	KVDelete KVOp = "delete"
	KVPurge  KVOp = "purge"
	// KVSynced is no entry of the bucket: a watch opened with
	// WatchMarkSynced delivers one, with no key and no revision, once it
	// has delivered every value the bucket held when it opened.
	KVSynced KVOp = "synced"
)

// KVOptions is the resolved effect of a list of KVOption values.
type KVOptions struct {
	// TTL is the per-key expiry, overriding the bucket TTL when non-zero.
	TTL time.Duration
}

// KVOption modifies a single key/value write.
type KVOption func(*KVOptions)

// WithTTL gives the created key its own expiry, overriding the bucket TTL.
func WithTTL(d time.Duration) KVOption {
	return func(o *KVOptions) { o.TTL = d }
}

// ResolveKVOptions folds opts into a KVOptions value.
func ResolveKVOptions(opts []KVOption) KVOptions {
	var o KVOptions
	for _, fn := range opts {
		fn(&o)
	}
	return o
}

// WatchOptions is the resolved effect of a list of WatchOption values (loop
// spec §4.15 as amended 2026-10-07). An object-store watch uses them first;
// a KV watch takes the same set.
type WatchOptions struct {
	// UpdatesOnly skips the current values: only writes after the watch
	// opens are delivered, and an object watch sends no Synced marker. It
	// wins over FromRevision.
	UpdatesOnly bool
	// FromRevision starts the watch at this revision instead of at each
	// key's current value; 0 is the current values. A KV watch only: an
	// object store refuses it with ErrWatchOptionUnsupported.
	FromRevision uint64
	// MarkSynced has a KV watch deliver one KVSynced entry after the
	// values the bucket held when the watch opened, in order with them. A
	// reader that waits for "everything written so far" waits for it, not
	// for a revision: the bucket's last revision may be of an entry that
	// has since expired and is never delivered.
	MarkSynced bool
}

// WatchOption modifies a KV.Watch or an ObjectStore.Watch.
type WatchOption func(*WatchOptions)

// WatchUpdatesOnly opens a watch at the bucket's end (jetstream.UpdatesOnly).
func WatchUpdatesOnly() WatchOption { return func(o *WatchOptions) { o.UpdatesOnly = true } }

// WatchFromRevision opens a watch at revision rev
// (jetstream.ResumeFromRevision): every live value written at or after it,
// in revision order, then every change. An object store refuses it.
func WatchFromRevision(rev uint64) WatchOption {
	return func(o *WatchOptions) { o.FromRevision = rev }
}

// WatchMarkSynced has a KV watch deliver a KVSynced entry once what the
// bucket held when it opened has been delivered.
func WatchMarkSynced() WatchOption { return func(o *WatchOptions) { o.MarkSynced = true } }

// ResolveWatchOptions folds opts into a WatchOptions value.
func ResolveWatchOptions(opts []WatchOption) WatchOptions {
	var o WatchOptions
	for _, fn := range opts {
		fn(&o)
	}
	return o
}

// ErrWatchOptionUnsupported is returned by a watch given an option it cannot
// honour. nats.go accepts ResumeFromRevision on an object store and silently
// ignores it, replaying from the start (research E6), so an object store
// refuses WatchFromRevision rather than pretend.
var ErrWatchOptionUnsupported = errors.New("events: watch option unsupported")

// KVStatus is a bucket's backing stream: its last revision, and when it was
// created. A bucket deleted and created again has a new Created, and its
// revisions start over (loop spec 2026-10-06 §4.9: the records waker reads
// both to resume or replay).
type KVStatus struct {
	Bucket       string
	LastRevision uint64
	// FirstRevision is the oldest revision the bucket still holds, 0 for
	// an empty one.
	FirstRevision uint64
	Created       time.Time
}

// KV is a single bucket of the broker's key/value store.
type KV interface {
	// Get returns the current revision of key, or ErrKeyNotFound.
	Get(ctx context.Context, key string) (Entry, error)

	// Create writes key only if it is absent, returning ErrKeyExists
	// otherwise. This is the primitive behind the grab lease.
	Create(ctx context.Context, key string, val []byte, opts ...KVOption) (uint64, error)

	// Update writes key only if its current revision is rev, returning
	// ErrRevisionMismatch otherwise. It also clears any per-key TTL.
	Update(ctx context.Context, key string, val []byte, rev uint64) (uint64, error)

	// Put writes key unconditionally.
	Put(ctx context.Context, key string, val []byte) (uint64, error)

	// Delete places a delete marker on key. Deleting an absent key is not an
	// error.
	Delete(ctx context.Context, key string) error

	// DeleteRevision places a delete marker on key only if its current
	// revision is rev, returning ErrRevisionMismatch otherwise -- including
	// when the key has been deleted or has expired since rev was read. It is
	// Delete with Update's compare-and-swap: a caller that read a value and
	// decided to delete it cannot delete a value another writer put there
	// meanwhile, as a value check followed by Delete can.
	DeleteRevision(ctx context.Context, key string, rev uint64) error

	// Watch streams the current value of every key matching pattern, in
	// revision order, then every subsequent change, never dropping one: a
	// slow reader neither loses an update nor blocks a writer.
	// WatchUpdatesOnly skips the current values; WatchFromRevision starts at
	// a revision. The channel is closed when ctx is cancelled or the bus
	// closes.
	//
	// A watch that replays the values of a wildcard's keys is a whole read
	// of the bucket, as Keys and Entries are, and natsbus makes one at a
	// time on its connection: another waits, until the first's initial
	// values are off the wire, or for ctx. nats-server sends a whole read
	// up to its flow-control window ahead of the client (32 MiB) and cuts
	// a client past 64 MiB as a slow consumer, so two at once to a busy
	// process lose its connection: the manager at each start on talos
	// until 2026-12-08.
	Watch(ctx context.Context, pattern string, opts ...WatchOption) (<-chan Entry, error)

	// Keys lists every live key, sorted. An empty bucket is no keys and no
	// error.
	Keys(ctx context.Context) ([]string, error)

	// Entries reads every live key's current entry in one pass, in revision
	// order; a deleted or expired key is not among them, and an empty bucket
	// is no entries and no error. It is the read of a whole bucket: Keys
	// followed by a Get per key is a request to the broker for every key,
	// one after another.
	Entries(ctx context.Context) ([]Entry, error)

	// Status reads the bucket's last revision and creation time. A missing
	// bucket is ErrBucketNotFound.
	Status(ctx context.Context) (KVStatus, error)
}

// ObjectInfo describes one object in an ObjectStore, or the outcome of a
// write to it.
type ObjectInfo struct {
	// Name is the object's key inside the bucket, built by ArtworkKey.
	Name string

	// Size is the object's length in bytes.
	Size int64

	// Digest is the hex SHA-256 of the content.
	Digest string

	// ModTime is when this object was last written.
	ModTime time.Time

	// Headers are the caller-supplied headers Put stored alongside the
	// object (Content-Type, Clustarr-Source, Clustarr-Source-URL,
	// Clustarr-Rendered-From; spec §B.2).
	Headers map[string]string

	// Metadata is the object's metadata map, ObjectMeta.Metadata as the last
	// Put or SetMeta sent it (artwork design §B.2 as amended 2026-10-07).
	Metadata map[string]string

	// Blob is the key of the object's bytes in its BlobStore bucket
	// (ADR-0029): with the store's public base, the address its bytes are
	// served at. Empty on a tombstone.
	Blob string
}

// ObjectMeta is everything an object carries besides its bytes (artwork
// design §B.1 and §B.2 as amended 2026-10-07). A Put sends all of it: a Put
// replaces an object's whole record, so a key set any other way is gone
// after the next Put that does not send it again (research E3) -- the
// object-store twin of the server-side-apply complete-declaration rule. Each
// writer renders its complete set through one function.
type ObjectMeta struct {
	// Headers say how to serve the bytes and where they came from
	// (Content-Type, Clustarr-Source, Clustarr-Source-URL,
	// Clustarr-Rendered-From).
	Headers map[string]string

	// Metadata says whose bytes they are: the clustarr.io/* keys of the
	// artwork design §B.2 as amended (ArtworkMetaKey* in subjects.go).
	Metadata map[string]string

	// BlobName, when set, names the Put's blob: its key is the object's
	// name as a path, "/", and BlobName -- "185x278-<digest>.jpg" for an
	// artwork rendition (ADR-0029 as amended 2026-12-02) -- in place of a
	// random one. It must name these bytes alone (carry their digest): a
	// Put of other bytes under the same BlobName would replace a blob a
	// record names. Letters, digits, '.', '-' and '_', at most 128,
	// starting with a letter or digit. SetMeta ignores it.
	BlobName string
}

// ObjectEvent is one object-store watch delivery (artwork design §B.1 as
// amended 2026-10-07).
type ObjectEvent struct {
	// Info is the object's info after the change.
	Info ObjectInfo
	// Deleted marks a tombstone: Info carries only Name.
	Deleted bool
	// Synced marks the replay's end: Info is zero.
	Synced bool
}

// ObjectStoreStatus is an object store's index and the bytes it names
// (ADR-0029).
type ObjectStoreStatus struct {
	Bucket string
	// Created is when the store's index bucket was created: an index
	// deleted and created again has a new one, which is how a watcher
	// notices a re-creation the broker skips silently (research E9).
	Created time.Time
	// Bytes is the sum of the live objects' sizes, as the index records
	// them.
	Bytes uint64
	// MaxBytes is the store's budget, ObjectStoreSpec.MaxBytes, 0 for none.
	// Nothing refuses a write past it: the maintenance loop reports a store
	// nearly at it and evicts a cache store's oldest objects.
	MaxBytes uint64
}

// ObjectStore is one object store (spec §B.1, ADR-0029): each object's
// record -- its size, digest, headers, metadata and the key of its bytes --
// is a value of the store's index, a KV bucket (ObjectIndexBucket), and its
// bytes are a blob of the BlobStore's bucket of the store's name, written
// once under a key of its own. pkg/events/objects implements it over any
// KV and BlobStore; natsbus binds it to NATS and S3, membus to memory.
type ObjectStore interface {
	// Get returns name's current info and its content. The caller must close
	// the reader, which fails at its end when the bytes do not hash to the
	// record's digest. A missing object is ErrObjectNotFound. A read bounded
	// by ctx that outlives it fails with ctx.Err().
	Get(ctx context.Context, name string) (ObjectInfo, io.ReadCloser, error)

	// Put writes name unconditionally, reading r to completion, and returns
	// the stored object's info. meta is a complete declaration: headers and
	// metadata the previous version carried and meta omits are gone.
	Put(ctx context.Context, name string, r io.Reader, meta ObjectMeta) (ObjectInfo, error)

	// SetMeta replaces name's headers and metadata without touching its
	// bytes. A missing or deleted object is ErrObjectNotFound.
	SetMeta(ctx context.Context, name string, meta ObjectMeta) error

	// Delete removes name. An object that is absent -- never written, or
	// already deleted -- is ErrObjectNotFound; deleting an absent object is
	// not the no-op it is for KV.
	Delete(ctx context.Context, name string) error

	// Info returns name's current metadata without its content. A missing
	// object is ErrObjectNotFound.
	Info(ctx context.Context, name string) (ObjectInfo, error)

	// List returns the info of every object whose name starts with prefix,
	// sorted by name. A prefix of whole segments ("movie/<uid>/") reads
	// only its records; any other is a whole read of the index (KV.Entries).
	List(ctx context.Context, prefix string) ([]ObjectInfo, error)

	// Watch replays the latest info of every object (a replay may include
	// tombstones for names deleted earlier), sends one Synced event, then
	// one event per Put, SetMeta or Delete, in the order the index recorded
	// them, never dropping one and never blocking a writer.
	// WatchUpdatesOnly skips the replay and the Synced event;
	// WatchFromRevision is ErrWatchOptionUnsupported. The channel closes on
	// ctx, Close, or a watch the broker cannot resume -- not on a plain
	// reconnect. An index re-created under a running watch is skipped
	// silently: compare Created (research E9). The replay is a whole read
	// of the index (KV.Watch).
	Watch(ctx context.Context, opts ...WatchOption) (<-chan ObjectEvent, error)

	// Created is when the store's index was created: one read of the index
	// bucket's state, none of its records. A watcher compares it to notice
	// an index created again under its watch.
	Created(ctx context.Context) (time.Time, error)

	// Status reports the store's index creation time, the bytes its live
	// objects hold and its budget. The bytes are a sum over every record,
	// so Status is a whole read of the index (KV.Entries): on talos the
	// artwork store's is about 52 MiB. A caller that needs only the
	// creation time calls Created.
	Status(ctx context.Context) (ObjectStoreStatus, error)
}

// ErrObjectNotFound is returned by ObjectStore.Get and ObjectStore.Info for a
// missing object, and by BlobStore.GetBlob for a missing blob.
var ErrObjectNotFound = errors.New("events: object not found")

// ErrNoBlobStore is what every ObjectStore method of a bus given no
// BlobStore returns (natsbus.WithBlobs; busconn reads it from
// CLUSTARR_S3_ENDPOINT): the process was started without object storage.
var ErrNoBlobStore = errors.New("events: no blob store: object storage is not configured (CLUSTARR_S3_ENDPOINT)")

// BlobInfo is one blob a BlobStore lists.
type BlobInfo struct {
	Key     string
	Size    int64
	ModTime time.Time
}

// BlobStore holds object stores' bytes (ADR-0029): one bucket per object
// store, named after it, each blob written once under a key no other write
// uses and never replaced. pkg/events/s3blobs implements it over S3
// (SeaweedFS in the chart); pkg/events/objects.MemoryBlobs in memory.
type BlobStore interface {
	// EnsureBucket creates bucket when it does not exist.
	EnsureBucket(ctx context.Context, bucket string) error

	// PutBlob writes key, reading r to its end. size is r's length, or -1
	// when it is not known. contentType may be empty.
	PutBlob(ctx context.Context, bucket, key string, r io.Reader, size int64, contentType string) error

	// GetBlob opens key for reading; the caller closes it. A missing blob
	// is ErrObjectNotFound.
	GetBlob(ctx context.Context, bucket, key string) (io.ReadCloser, error)

	// DeleteBlob removes key. A missing blob is not an error.
	DeleteBlob(ctx context.Context, bucket, key string) error

	// ListBlobs calls fn with every blob of bucket, in key order, and stops
	// at fn's first error, which it returns.
	ListBlobs(ctx context.Context, bucket string, fn func(BlobInfo) error) error
}

// ObjectStoreAdmin is implemented by both buses (ADR-0020 §5, ADR-0029).
type ObjectStoreAdmin interface {
	// PurgeOrphanBlobs removes every blob of bucket no live record names
	// whose write is older than grace (a Put writes its blob before its
	// record, so grace covers one in progress), and every record older than
	// grace whose blob the store does not hold. A blob written before the
	// index was created is kept: an index lost and made again names none
	// of the bytes, and the purge would otherwise take them all.
	PurgeOrphanBlobs(ctx context.Context, bucket string, grace time.Duration) (OrphanPurge, error)
}

// Bus is the whole broker contract: publish, subscribe, request/reply,
// key/value, object storage and topology management.
type Bus interface {
	Publisher
	Subscriber
	Requester

	// KV binds to a bucket created by Ensure.
	KV(bucket string) KV

	// ObjectStore binds to an object-store bucket created by Ensure.
	ObjectStore(bucket string) ObjectStore

	// Ensure creates or updates every stream, consumer and bucket in t. It is
	// idempotent and safe to run from every replica at startup. It returns
	// ErrRetentionImmutable rather than recreating a stream whose retention
	// policy has changed.
	Ensure(ctx context.Context, t Topology) error

	// Drain is the graceful shutdown (ADR-0020 §1). It stops every pull
	// subscription the way its stop function does -- no more fetches, a nak
	// for anything still arriving, running handlers keeping their context
	// for up to Subscription.Drain -- and drains every responder: no new
	// request is taken, the requests already buffered are still answered,
	// and it waits for running handlers until ctx ends. Only then does it
	// cancel the handlers' context and close the bus, as Close does. It
	// returns ctx's error when ctx ended first. New subscriptions and
	// responders are refused once it starts; publishes, requests and KV
	// writes keep working until it returns, so a draining handler can
	// still settle and answer. It does not close the NATS connection,
	// which pkg/busconn.Shutdown drains after it.
	Drain(ctx context.Context) error

	// Close releases the connection and stops every subscription and
	// responder at once, cancelling running handlers without a drain: the
	// hard abort Drain falls back to.
	Close() error
}

// Hooks are the observability hooks a bus implementation calls around every
// publish and receive. They are plain function fields rather than an
// interface onto a specific observability package because pkg/events must
// not import pkg/obs: the dependency points the other way. Each concrete Bus
// (natsbus.Bus, membus.Bus) accepts a Hooks value through a constructor
// option, matching the package's existing functional-option style; service
// wiring supplies the hooks, typically pkg/obs/tracing.Inject and Extract via
// obs.BusHooks().
//
// The zero value is the correct "no observability" default: both fields are
// nil-checked before use, so a bus stays usable in tests and anywhere else
// with no hooks installed.
type Hooks struct {
	// BeforePublish runs on every outbound envelope, before it is encoded
	// onto the wire, so a header it sets (e.g. HeaderTrace) is on the wire
	// copy. pkg/obs/tracing.Inject satisfies it as written.
	BeforePublish func(ctx context.Context, e *Envelope)

	// AfterReceive runs on every inbound envelope, before the handler, and
	// returns the context the handler is given. pkg/obs/tracing.Extract
	// satisfies it as written.
	AfterReceive func(ctx context.Context, e *Envelope) context.Context
}

// RunBeforePublish calls h.BeforePublish if it is set. It is a no-op on the
// zero Hooks, so bus implementations can call it unconditionally.
func (h Hooks) RunBeforePublish(ctx context.Context, e *Envelope) {
	if h.BeforePublish != nil {
		h.BeforePublish(ctx, e)
	}
}

// RunAfterReceive calls h.AfterReceive if it is set and returns its result.
// A nil hook, or a hook that itself returns nil, is treated as "ctx
// unchanged" rather than as a nil context -- so bus implementations can call
// it unconditionally and pass the result straight to the handler.
func (h Hooks) RunAfterReceive(ctx context.Context, e *Envelope) context.Context {
	if h.AfterReceive == nil {
		return ctx
	}
	if out := h.AfterReceive(ctx, e); out != nil {
		return out
	}
	return ctx
}
