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
	"cmp"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"
)

// Retention is a stream's message retention policy.
type Retention string

// Retention policies.
const (
	// RetentionLimits keeps messages until MaxAge or MaxBytes is reached.
	RetentionLimits Retention = "limits"

	// RetentionInterest keeps a message until every known consumer has
	// acknowledged it.
	RetentionInterest Retention = "interest"

	// RetentionWorkQueue removes a message as soon as one worker
	// acknowledges it. It is immutable once a stream exists.
	RetentionWorkQueue Retention = "workqueue"
)

// Storage is a stream's backing store.
type Storage string

// Storage kinds.
const (
	StorageFile   Storage = "file"
	StorageMemory Storage = "memory"
)

// DiscardPolicy is what a stream does when it hits a limit.
type DiscardPolicy string

// Discard policies.
const (
	// DiscardOld drops the oldest message to make room.
	DiscardOld DiscardPolicy = "old"

	// DiscardNew rejects the publish with ErrQueueFull rather than dropping
	// anything already stored. It cannot be combined with
	// StreamSpec.AllowMsgSchedules: nats-server rejects that pairing.
	DiscardNew DiscardPolicy = "new"
)

// Byte-size helpers for stream limits.
const (
	KiB = 1 << 10
	MiB = 1 << 20
	GiB = 1 << 30
)

// StreamSpec is the declarative configuration of one stream.
type StreamSpec struct {
	Name              string
	Description       string
	Subjects          []string
	Retention         Retention
	Storage           Storage
	Discard           DiscardPolicy
	MaxAge            time.Duration
	MaxBytes          int64
	Duplicates        time.Duration
	Replicas          int
	DenyDelete        bool
	Compression       bool
	AllowMsgSchedules bool

	// Durable keeps the stream on file storage, at full size, in
	// ForSingleNode, outside the memory budget: for work that runs to
	// thousands of messages, which the scaled memory share cannot hold
	// without its discard-oldest dropping them -- or, worse, another
	// service's work beside them.
	Durable bool
}

// ConsumerSpec is the declarative configuration of one durable pull consumer.
type ConsumerSpec struct {
	Name          string
	Stream        string
	Description   string
	Filters       []string
	AckWait       time.Duration
	MaxDeliver    int
	BackOff       []time.Duration
	MaxAckPending int

	// Slots is how many handlers one process runs for this durable: the
	// per-pod concurrency and an autoscaled domain's HPA AverageValue target
	// (spec §9.2). MaxAckPending is the durable's cap across every process;
	// Validate holds Slots <= MaxAckPending.
	Slots int

	Heartbeat time.Duration

	// HandlerTimeout is the explicit per-message handler budget the bus
	// enforces (split §3.5.6 and §9.3 as amended 2026-10-07, "Handler
	// budget"): it heartbeats a running handler every third of the deadline,
	// cancels it with ErrHandlerBudget at the budget, and with ErrLapsed one
	// deadline after a lapse. Zero, the default, enforces nothing: fileimport
	// and the rescan heartbeat past their AckWait by design, so a budget at
	// AckWait would cancel them. Set it only from a bound that already
	// exists, or from the consumer's clustarr_work_duration_seconds tail.
	HandlerTimeout time.Duration

	// SampleFrequency is JetStream's ack sampling: "", or "<n>%" with
	// 0 < n <= 100 (ADR-0019 §8.2). It feeds metrics only; membus ignores
	// it.
	SampleFrequency string

	// Dispatched marks a task the manager dispatches and tracks (ADR-0019
	// §5.1): its nak and term advisories are CLUSTARR_TASK_EVENTS subjects
	// (TaskEventSubjects).
	Dispatched bool

	// RequeueOnStop hands back what a stopping process holds instead of
	// finishing it (Subscription.RequeueOnStop): its handlers are cancelled at
	// once with cause ErrStopping, and each delivery they hold is requeued as
	// a fresh copy (RequeueError), so a rollout or a scale-down never spends
	// a delivery and never dead-letters a task. Its StopBudget is
	// RequeueDrain, not AckWait. For work that is long and resumable, where
	// a pod waiting out its AckWait on SIGTERM costs more than redoing what
	// was cut off. Only on a WorkQueue stream (Validate): a copy on a Limits
	// stream would reach every durable bound to it.
	RequeueOnStop bool
}

// StopBudget is how long a stopping process gives this durable's running
// handlers, the Subscription.Drain its process sets and what its
// Deployment's grace covers (plus 25 s): RequeueDrain with RequeueOnStop,
// else AckWait, the handler budget (§3.5.6).
func (c ConsumerSpec) StopBudget() time.Duration {
	if c.RequeueOnStop {
		return RequeueDrain
	}
	return c.AckWait
}

// HandlerBudget is the explicit HandlerTimeout, else AckWait: what drain,
// grace and the wedge threshold size from (split §3.5.6 as amended
// 2026-10-07). Only the explicit HandlerTimeout is enforced.
func (c ConsumerSpec) HandlerBudget() time.Duration {
	if c.HandlerTimeout > 0 {
		return c.HandlerTimeout
	}
	return c.AckWait
}

// AutoscaleReplicaCeiling sizes an autoscaled consumer's MaxAckPending:
// Slots × 8, so up to 8 replicas each fill their slots (spec §9.1.1).
const AutoscaleReplicaCeiling = 8

// PerNodeSlotsCeiling sizes a per-node domain's durables
// (agentdomain.Domain.PerNode): MaxAckPending is AutoscaleReplicaCeiling ×
// PerNodeSlotsCeiling, a pod on each of up to 8 nodes running up to 8 slots
// (CLUSTARR_CONSUMER_SLOTS, else sized from its CPUs by SlotsForCPUs, which
// stops here), whatever its Slots. Such a domain's
// maxReplicas is its matching nodes, not MaxAckPending / slots: a cap below
// nodes × slots starves the last pods, and a Slots-sized one (8 at 1 slot)
// held markers to two pods on three nodes at three slots each (2026-10-15).
const PerNodeSlotsCeiling = 8

// Subscription converts the spec into the subscription a worker passes to
// Subscriber.Subscribe, so worker code never restates the tuning.
func (c ConsumerSpec) Subscription() Subscription {
	return Subscription{
		Stream:          c.Stream,
		Durable:         c.Name,
		Filters:         append([]string(nil), c.Filters...),
		AckWait:         c.AckWait,
		MaxDeliver:      c.MaxDeliver,
		Backoff:         append([]time.Duration(nil), c.BackOff...),
		MaxInFlight:     c.Slots,
		MaxAckPending:   c.MaxAckPending,
		Heartbeat:       c.Heartbeat,
		HandlerTimeout:  c.HandlerTimeout,
		SampleFrequency: c.SampleFrequency,
		RequeueOnStop:   c.RequeueOnStop,
	}
}

// SubscriptionSpec is the ConsumerSpec s describes: the inverse of
// ConsumerSpec.Subscription, Description and Dispatched aside. A Subscription
// carries neither, and ConsumerConfig never reads Dispatched, which only
// routes the durable's advisories (TaskEventSubjects). An unset MaxInFlight
// is one slot and an unset MaxAckPending the slot count, the defaults both
// buses apply. Pull creates its durable from it, and contracttest.Bind
// ensures a test's own durable from it.
func SubscriptionSpec(s Subscription) ConsumerSpec {
	slots := max(s.MaxInFlight, 1)
	return ConsumerSpec{
		Name:            s.Durable,
		Stream:          s.Stream,
		Filters:         append([]string(nil), s.Filters...),
		AckWait:         s.AckWait,
		MaxDeliver:      s.MaxDeliver,
		BackOff:         append([]time.Duration(nil), s.Backoff...),
		MaxAckPending:   cmp.Or(s.MaxAckPending, slots),
		Slots:           slots,
		Heartbeat:       s.Heartbeat,
		HandlerTimeout:  s.HandlerTimeout,
		SampleFrequency: s.SampleFrequency,
		RequeueOnStop:   s.RequeueOnStop,
	}
}

// TranscodeTaskConsumer is one pool's durable. It is not in Default(): pools
// come and go with profiles, so the worker's Pull creates it, and
// transcode's periodic sweep deletes it -- through StreamAdmin's
// Subscriptions and DeleteSubscription, which removes its dead-letter
// watcher too -- once no TranscodeProfile with its UID exists (admission's
// sweep, app/transcode/admission/sweep.go; loop spec §5.6). A profile
// that still exists keeps every class's durable, idle or not. There is no
// Heartbeat: the worker sends InProgress
// itself while it renews its lease (spec §17.3). AckWait governs redelivery
// of a crashed worker's task; every other redelivery is an explicit Nak (a
// held lease's HeldRetry, a drain, a fence's Nak(0) left to lapse instead),
// whose delay is the worker's own choice (spec §18.1), so this carries no
// BackOff schedule -- a Subscription's Backoff replaces AckWait as the
// redelivery timer for every delivery (Subscription.Backoff's doc comment,
// JetStream semantics mirrored by membus), which would silently floor or
// override those explicit Nak delays instead of honouring them. Retry policy
// is transcode's, not the queue's (spec §18.3); MaxDeliver is headroom for
// the worker's own settlement paths (held, drain, fence can each redeliver
// more than once) before the queue's own safety net -- dead-lettering a
// hung handler -- ever needs to fire.
func TranscodeTaskConsumer(profileUID, class string) ConsumerSpec {
	return ConsumerSpec{
		Name:          TranscodeTaskConsumerName(profileUID, class),
		Stream:        StreamWorkTranscode,
		Description:   "One transcode pool's tasks.",
		Filters:       []string{FilterTranscodeTasks(profileUID, class)},
		AckWait:       60 * time.Second,
		MaxDeliver:    16,
		MaxAckPending: 64,
		Slots:         1,
		// A task the manager dispatches (ADR-0019 §5.1): its nak and term
		// advisories reach CLUSTARR_TASK_EVENTS through the stream's
		// "<prefix>.CLUSTARR_WORK_TRANSCODE.*" wildcard.
		SampleFrequency: SampleFrequencyDispatched,
		Dispatched:      true,
	}
}

// BucketSpec is the declarative configuration of one key/value bucket.
type BucketSpec struct {
	Name        string
	Description string
	TTL         time.Duration
	History     uint8
	Storage     Storage
	Replicas    int

	// LimitMarkerTTL is how long tombstones for TTL-expired keys are kept.
	// A non-zero value is required for per-key TTL (KV WithTTL) to work.
	LimitMarkerTTL time.Duration

	// Durable keeps the bucket on file storage in ForSingleNode. It is for a
	// bucket whose contents are not rebuilt soon after a NATS restart and
	// that has no TTL bounding it inside the memory store.
	Durable bool

	// Records marks a records bucket (loop spec 2026-10-06 §4.3): one
	// compare-and-swap record per MediaFile UID, every write through
	// pkg/records. Validate holds it to Durable, History 1, MaxBytes and
	// MaxValueSize set, and a TTL of 0 or at least RecordsMinTTL
	// (SearchesTTL for clustarr-searches).
	Records bool
	// MaxBytes bounds the bucket; 0 is unbounded. A KV stream discards new,
	// so a full bucket refuses a write rather than evicting a live record.
	MaxBytes int64
	// MaxValueSize bounds one value; 0 is the server's limit.
	MaxValueSize int32
	// Metadata is the bucket's own metadata, ensured by Ensure (an object
	// store's index carries the store's, ObjectStoreSpec.Metadata).
	Metadata map[string]string
}

// ObjectStoreSpec is the declarative configuration of one object store
// (spec §B.1, ADR-0029): an index, the KV bucket ObjectIndexBucket(Name)
// that holds every object's record, and a BlobStore bucket named Name that
// holds the bytes. Ensure creates both.
type ObjectStoreSpec struct {
	// Name is the store's, its blob bucket's and, with "-index", its
	// index's: a valid S3 bucket name (3 to 63 lowercase letters, digits
	// and hyphens) whose index name is a valid KV bucket name.
	Name        string
	Description string
	// Storage and Replicas are the index's (BucketSpec.Storage, Replicas);
	// the blob bucket's copies are the BlobStore's own setting (the
	// SeaweedFS chart's defaultReplication).
	Storage  Storage
	Replicas int
	// MaxBytes is the store's budget: the maintenance loop reports a store
	// nearly at it (ObjectStoreNearlyFull) and evicts a Cache store's
	// oldest objects. Nothing refuses a write past it.
	MaxBytes int64
	// MaxAge expires objects this old; zero keeps them. It is the index's
	// TTL: a record older than it goes, and the orphan purge then removes
	// the blob it named. A record SetMeta wrote again is a new value, so
	// it ages from then.
	MaxAge time.Duration
	// Metadata is the index's own metadata, ensured by Ensure: its key
	// scheme (BucketMetaKeyKeyScheme) and, for the artwork store, the
	// object metadata version its writers use (artwork design §B.2 as
	// amended 2026-10-07) -- the scheme, not a claim the backfill finished.
	Metadata map[string]string
	// Cache marks a store whose every object can be made again from what
	// the library holds: the maintenance loop deletes its oldest-written
	// objects when it is nearly full (ObjectStoreNearlyFull down to
	// ObjectStoreEvictTo). A store that is not a cache is only reported
	// when nearly full.
	Cache bool
}

// ObjectStoreNearlyFull is the share of its MaxBytes at which an object
// store is reported, and a Cache store evicted; ObjectStoreEvictTo is the
// share an eviction brings it down to.
const (
	ObjectStoreNearlyFull = 0.85
	ObjectStoreEvictTo    = 0.70
)

// ObjectIndexBucket is the KV bucket that holds the records of the object
// store named store (ADR-0029).
func ObjectIndexBucket(store string) string { return store + "-index" }

// IndexBucket is o's index as a KV bucket: one record per live object,
// History 1, on file storage in ForSingleNode too, aged out at MaxAge.
func (o ObjectStoreSpec) IndexBucket() BucketSpec {
	return BucketSpec{
		Name:        ObjectIndexBucket(o.Name),
		Description: "The records of object store " + o.Name + ": " + o.Description,
		TTL:         o.MaxAge,
		History:     1,
		Storage:     o.Storage,
		Replicas:    o.Replicas,
		Durable:     true,
		Metadata:    maps.Clone(o.Metadata),
	}
}

// Topology is the full broker layout Clustarr expects: every stream, durable
// consumer, key/value bucket and object-store bucket.
type Topology struct {
	Streams      []StreamSpec
	Consumers    []ConsumerSpec
	Buckets      []BucketSpec
	ObjectStores []ObjectStoreSpec
	// Retired are durables a release removed: Ensure deletes each and purges
	// its filter, every time (loop spec 2026-10-06 §4.15, §7.3.9).
	Retired []RetiredConsumer
}

// TopologyKind is the kind of JetStream object a TopologyObject is.
type TopologyKind string

const (
	TopologyStream   TopologyKind = "stream"
	TopologyConsumer TopologyKind = "consumer"
	TopologyBucket   TopologyKind = "kv"
)

// TopologyObject is one stream, consumer, KV bucket or object store that a
// Topology declares.
type TopologyObject struct {
	Kind TopologyKind
	// Stream is a consumer's stream; empty for every other kind.
	Stream string
	Name   string
}

// String names o as StreamAdmin.Missing reports it: "stream CLUSTARR_EVENTS",
// "consumer CLUSTARR_WORK_CATALOG/catalog-metadata", "kv <bucket>" (an
// object store's index among them: "kv clustarr-artwork-index").
func (o TopologyObject) String() string {
	if o.Kind == TopologyConsumer {
		return string(o.Kind) + " " + o.Stream + "/" + o.Name
	}
	return string(o.Kind) + " " + o.Name
}

// Objects lists every NATS object t declares: its streams, then its
// consumers, then its KV buckets, then its object stores' indexes, each in
// declaration order. An object store's blob bucket is not among them: the
// manager ensures it before the index, so an index that exists names a
// bucket that does.
func (t Topology) Objects() []TopologyObject {
	out := make([]TopologyObject, 0, len(t.Streams)+len(t.Consumers)+len(t.Buckets)+len(t.ObjectStores))
	for _, s := range t.Streams {
		out = append(out, TopologyObject{Kind: TopologyStream, Name: s.Name})
	}
	for _, c := range t.Consumers {
		out = append(out, TopologyObject{Kind: TopologyConsumer, Stream: c.Stream, Name: c.Name})
	}
	for _, b := range t.Buckets {
		out = append(out, TopologyObject{Kind: TopologyBucket, Name: b.Name})
	}
	for _, o := range t.ObjectStores {
		out = append(out, TopologyObject{Kind: TopologyBucket, Name: ObjectIndexBucket(o.Name)})
	}
	return out
}

// Stream returns the named stream spec.
func (t Topology) Stream(name string) (StreamSpec, bool) {
	for _, s := range t.Streams {
		if s.Name == name {
			return s, true
		}
	}
	return StreamSpec{}, false
}

// ObjectStore returns the object store spec named name.
func (t Topology) ObjectStore(name string) (ObjectStoreSpec, bool) {
	for _, o := range t.ObjectStores {
		if o.Name == name {
			return o, true
		}
	}
	return ObjectStoreSpec{}, false
}

// Consumer returns the named consumer spec.
func (t Topology) Consumer(name string) (ConsumerSpec, bool) {
	for _, c := range t.Consumers {
		if c.Name == name {
			return c, true
		}
	}
	return ConsumerSpec{}, false
}

// StreamForSubject returns the stream whose subject filters cover subject.
func (t Topology) StreamForSubject(subject string) (StreamSpec, bool) {
	for _, s := range t.Streams {
		for _, f := range s.Subjects {
			if SubjectMatches(f, subject) {
				return s, true
			}
		}
	}
	return StreamSpec{}, false
}

// singleNodeMemoryBudget is the total MaxBytes ForSingleNode will reserve
// across every stream once it has switched them to memory storage.
//
// It exists because switching storage without resizing is not a safe
// translation. The production topology reserves roughly 8 GiB across its
// streams, which is unremarkable on disk and impossible in memory: the
// single-node NATS in config/nats sets max_memory_store to 256Mi (on a pod
// with a 2Gi limit, smoke finding O10; the store's cap, not the pod's, is
// the ceiling here), so the reservations are rejected and every controller
// CrashLoopBackOffs on the first stream it tries to create. 64 MiB leaves
// room for the buckets and for NATS' own overhead inside that ceiling.
const singleNodeMemoryBudget = 64 * MiB

// ForSingleNode returns a copy of t with one replica per stream, bucket and
// object store, and memory storage for the streams and buckets; object
// stores and Durable buckets stay on file storage (see the loops below). It is what tests and
// single-node dev clusters apply; production applies Default unchanged.
//
// Stream MaxBytes is scaled to fit singleNodeMemoryBudget, keeping the
// relative sizing the production topology chose rather than flattening every
// stream to the same cap.
func (t Topology) ForSingleNode() Topology {
	out := t.clone()

	var memory []StreamSpec
	var memoryAt []int
	for i := range out.Streams {
		out.Streams[i].Replicas = 1
		out.Streams[i].Compression = false
		out.Streams[i].DenyDelete = false
		if out.Streams[i].Durable {
			continue
		}
		out.Streams[i].Storage = StorageMemory
		memory = append(memory, out.Streams[i])
		memoryAt = append(memoryAt, i)
	}
	scaleToBudget(memory, singleNodeMemoryBudget, singleNodeMinStreamBytes)
	for j, i := range memoryAt {
		out.Streams[i] = memory[j]
	}
	for i := range out.Buckets {
		out.Buckets[i].Replicas = 1
		if !out.Buckets[i].Durable {
			out.Buckets[i].Storage = StorageMemory
		}
	}
	// An object store's index keeps its file storage (IndexBucket is
	// Durable): a record lost with a NATS restart would orphan bytes the
	// blob store still holds. Only the replica count drops.
	for i := range out.ObjectStores {
		out.ObjectStores[i].Replicas = 1
	}
	return out
}

// validBlobBucketName reports whether name is a valid S3 bucket name of the
// plain kind: 3 to 63 lowercase letters, digits and hyphens, a letter or
// digit at each end. Such a name has no dot, so its index (name + "-index")
// is a valid KV bucket name too.
func validBlobBucketName(name string) bool {
	if len(name) < 3 || len(name) > 63 || name[0] == '-' || name[len(name)-1] == '-' {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// singleNodeMinStreamBytes keeps a proportionally tiny stream usable. A
// stream whose MaxBytes rounds to near zero rejects its first publish, which
// reads as a broken bus rather than a full one.
const singleNodeMinStreamBytes = 1 * MiB

// scaleToBudget shrinks the streams' MaxBytes in proportion until together
// they reserve no more than budget, giving any stream whose share would fall
// below floor the floor instead. The floors come out of the budget first, so
// raising a tiny stream to its floor cannot push the total over the budget,
// as scaling everything and then flooring did once the advisory stream
// (64 MiB of ~9 GiB) was added. A stream with no MaxBytes is unlimited and is
// left alone.
func scaleToBudget(streams []StreamSpec, budget, floor int64) {
	var total int64
	for _, s := range streams {
		total += max(s.MaxBytes, 0)
	}
	if total <= budget {
		return
	}
	floored := map[int]bool{}
	for {
		var rest int64
		for i, s := range streams {
			if s.MaxBytes > 0 && !floored[i] {
				rest += s.MaxBytes
			}
		}
		left := budget - int64(len(floored))*floor
		grew := false
		for i, s := range streams {
			if s.MaxBytes > 0 && !floored[i] && s.MaxBytes*left/rest < floor {
				floored[i] = true
				grew = true
			}
		}
		if grew {
			continue
		}
		for i, s := range streams {
			switch {
			case s.MaxBytes <= 0:
			case floored[i]:
				streams[i].MaxBytes = floor
			default:
				streams[i].MaxBytes = s.MaxBytes * left / rest
			}
		}
		return
	}
}

func (t Topology) clone() Topology {
	out := Topology{
		Streams:      append([]StreamSpec(nil), t.Streams...),
		Consumers:    append([]ConsumerSpec(nil), t.Consumers...),
		Buckets:      append([]BucketSpec(nil), t.Buckets...),
		ObjectStores: append([]ObjectStoreSpec(nil), t.ObjectStores...),
		Retired:      append([]RetiredConsumer(nil), t.Retired...),
	}
	for i := range out.Streams {
		out.Streams[i].Subjects = append([]string(nil), out.Streams[i].Subjects...)
	}
	for i := range out.Consumers {
		out.Consumers[i].Filters = append([]string(nil), out.Consumers[i].Filters...)
		out.Consumers[i].BackOff = append([]time.Duration(nil), out.Consumers[i].BackOff...)
	}
	return out
}

// Validate checks the invariants the runtime depends on:
//
//   - every consumer names a stream in the topology;
//   - every consumer filter is covered by that stream's subjects;
//   - MaxDeliver is strictly greater than len(BackOff), so the last attempt
//     is a real attempt and not an unused backoff step, except a dead-letter
//     watcher's -1 (a consumer on StreamAdvisories, which retries without
//     limit);
//   - every consumer has at least one slot and a MaxAckPending of at least
//     its slots;
//   - every WorkQueue work stream allows message schedules unless it
//     discards new messages, since delay profiles publish grabs into the
//     future, and no stream pairs schedules with DiscardNew, which
//     nats-server refuses;
//   - the dead-letter stream and the advisory stream exist;
//   - every Records bucket is Durable, keeps one value, is bounded in bytes
//     and per value, and keeps a record at least 7 days or forever;
//   - every retired durable names a stream in the topology, is no longer a
//     consumer, and purges only that stream's subjects.
//
// recordsMinTTL is the shortest TTL a records bucket may keep a record:
// RecordsMinTTL, but SearchesTTL for clustarr-searches, whose answers are
// read for half an hour at most.
func recordsMinTTL(bucket string) time.Duration {
	if bucket == BucketSearches {
		return SearchesTTL
	}
	return RecordsMinTTL
}

func (t Topology) Validate() error {
	var errs []error
	seen := map[string]StreamSpec{}
	for _, s := range t.Streams {
		if s.Name == "" {
			errs = append(errs, fieldErr("StreamSpec.Name", "is required"))
			continue
		}
		if _, dup := seen[s.Name]; dup {
			errs = append(errs, fieldErr("StreamSpec.Name", "duplicate stream "+s.Name))
		}
		seen[s.Name] = s
		if len(s.Subjects) == 0 {
			errs = append(errs, fieldErr(s.Name+".Subjects", "is required"))
		}
		// The advisory stream is a WorkQueue only JetStream publishes to, and
		// a DiscardNew work queue (transcode, probe) cannot allow schedules,
		// which the next rule enforces.
		if s.Retention == RetentionWorkQueue && !s.AllowMsgSchedules &&
			s.Name != StreamAdvisories && s.Name != StreamTaskEvents && s.Discard != DiscardNew {
			errs = append(errs, fieldErr(s.Name+".AllowMsgSchedules",
				"work streams must allow message schedules, so delay profiles "+
					"can publish a grab into the future"))
		}
		if s.AllowMsgSchedules && s.Discard == DiscardNew {
			errs = append(errs, fieldErr(s.Name+".Discard",
				"nats-server refuses DiscardNew on a stream that allows message "+
					"schedules; use DiscardOld and size MaxBytes for headroom"))
		}
	}
	for _, required := range []string{StreamDLQ, StreamAdvisories} {
		if _, ok := seen[required]; !ok {
			errs = append(errs, fieldErr("Topology.Streams",
				"the "+required+" stream is required"))
		}
	}
	names := map[string]bool{}
	for _, c := range t.Consumers {
		if c.Name == "" {
			errs = append(errs, fieldErr("ConsumerSpec.Name", "is required"))
			continue
		}
		if names[c.Name] {
			errs = append(errs, fieldErr("ConsumerSpec.Name", "duplicate consumer "+c.Name))
		}
		names[c.Name] = true
		s, ok := seen[c.Stream]
		if !ok {
			errs = append(errs, fieldErr(c.Name+".Stream",
				"unknown stream "+c.Stream))
			continue
		}
		switch {
		case c.MaxDeliver == -1 && c.Stream == StreamAdvisories:
			// A dead-letter watcher retries a failed copy without limit.
		case c.MaxDeliver <= len(c.BackOff):
			errs = append(errs, fieldErr(c.Name+".MaxDeliver",
				fmt.Sprintf("must be strictly greater than len(BackOff)=%d, got %d "+
					"(only a dead-letter watcher on %s may be -1, unlimited)",
					len(c.BackOff), c.MaxDeliver, StreamAdvisories)))
		}
		if c.Slots < 1 {
			errs = append(errs, fieldErr(c.Name+".Slots",
				fmt.Sprintf("must be at least 1, got %d", c.Slots)))
		} else if c.MaxAckPending < c.Slots {
			errs = append(errs, fieldErr(c.Name+".MaxAckPending",
				fmt.Sprintf("must be at least Slots=%d, got %d: the cap across every "+
					"process cannot be below one process's slots", c.Slots, c.MaxAckPending)))
		}
		if len(c.Filters) == 0 {
			errs = append(errs, fieldErr(c.Name+".Filters", "is required"))
		}
		if c.RequeueOnStop && s.Retention != RetentionWorkQueue {
			errs = append(errs, fieldErr(c.Name+".RequeueOnStop",
				"needs a WorkQueue stream: a requeued copy on "+s.Name+" would reach every durable bound to it"))
		}
		if !validSampleFrequency(c.SampleFrequency) {
			errs = append(errs, fieldErr(c.Name+".SampleFrequency",
				fmt.Sprintf("must be empty or \"<n>%%\" with 0 < n <= 100, got %q", c.SampleFrequency)))
		}
		for _, f := range c.Filters {
			if !subjectCovered(s.Subjects, f) {
				errs = append(errs, fieldErr(c.Name+".Filters",
					"filter "+f+" is outside stream "+s.Name))
			}
		}
	}
	buckets := map[string]bool{}
	for _, b := range t.Buckets {
		if b.Name == "" {
			errs = append(errs, fieldErr("BucketSpec.Name", "is required"))
			continue
		}
		if buckets[b.Name] {
			errs = append(errs, fieldErr("BucketSpec.Name", "duplicate bucket "+b.Name))
		}
		buckets[b.Name] = true
		for _, r := range b.Name {
			if r == '.' {
				errs = append(errs, fieldErr("BucketSpec.Name",
					"bucket names cannot contain dots: "+b.Name))
				break
			}
		}
		if b.Records {
			if !b.Durable {
				errs = append(errs, fieldErr(b.Name+".Durable", "a records bucket must be Durable: it holds the only copy of a worker's answer"))
			}
			if b.History != 1 {
				errs = append(errs, fieldErr(b.Name+".History", "a records bucket keeps one value per key"))
			}
			if b.MaxBytes <= 0 {
				errs = append(errs, fieldErr(b.Name+".MaxBytes", "a records bucket must be bounded"))
			}
			if b.MaxValueSize <= 0 {
				errs = append(errs, fieldErr(b.Name+".MaxValueSize", "a records bucket must bound one value"))
			}
			if minTTL := recordsMinTTL(b.Name); b.TTL != 0 && b.TTL < minTTL {
				errs = append(errs, fieldErr(b.Name+".TTL", "a records bucket keeps a record at least 7 days, longer than any request timeout"))
			}
			if b.TTL > 0 && b.LimitMarkerTTL <= 0 {
				errs = append(errs, fieldErr(b.Name+".LimitMarkerTTL", "a records bucket with a TTL needs limit markers"))
			}
		}
	}
	objectStores := map[string]bool{}
	for _, o := range t.ObjectStores {
		if o.Name == "" {
			errs = append(errs, fieldErr("ObjectStoreSpec.Name", "is required"))
			continue
		}
		if objectStores[o.Name] {
			errs = append(errs, fieldErr("ObjectStoreSpec.Name", "duplicate object store "+o.Name))
		}
		objectStores[o.Name] = true
		if !validBlobBucketName(o.Name) {
			errs = append(errs, fieldErr("ObjectStoreSpec.Name",
				"an object store's name is its S3 bucket's: 3 to 63 lowercase letters, digits and hyphens, starting and ending with a letter or digit: "+o.Name))
		}
		if index := ObjectIndexBucket(o.Name); buckets[index] {
			errs = append(errs, fieldErr("ObjectStoreSpec.Name",
				"object store "+o.Name+"'s index "+index+" is also a declared bucket"))
		}
	}
	for _, r := range t.Retired {
		s, ok := seen[r.Stream]
		switch {
		case r.Durable == "":
			errs = append(errs, fieldErr("RetiredConsumer.Durable", "is required"))
		case !ok:
			errs = append(errs, fieldErr(r.Durable+".Stream", "unknown stream "+r.Stream))
		case names[r.Durable]:
			errs = append(errs, fieldErr(r.Durable, "is both a consumer and retired"))
		case r.Purge != "" && !subjectCovered(s.Subjects, r.Purge):
			errs = append(errs, fieldErr(r.Durable+".Purge", "filter "+r.Purge+" is outside stream "+s.Name))
		}
	}
	return errors.Join(errs...)
}

// validSampleFrequency accepts "" and "<n>%" with 0 < n <= 100.
func validSampleFrequency(f string) bool {
	if f == "" {
		return true
	}
	n, ok := strings.CutSuffix(f, "%")
	if !ok {
		return false
	}
	v, err := strconv.Atoi(n)
	return err == nil && v > 0 && v <= 100
}

// subjectCovered reports whether filter is inside one of the stream subjects.
// A stream subject of "a.b.>" covers "a.b.c.>" and "a.b.c.d".
func subjectCovered(subjects []string, filter string) bool {
	probe := filter
	if n := len(probe); n > 2 && probe[n-2:] == ".>" {
		probe = probe[:n-2] + ".x"
	}
	for _, s := range subjects {
		if s == filter || SubjectMatches(s, probe) {
			return true
		}
	}
	return false
}

func fieldErr(field, msg string) error {
	return fmt.Errorf("events: %s %s", field, msg)
}

// Default returns the production topology from the Clustarr design, the
// probe queue (probe.go) and the records buckets (records.go) included: its
// streams, every static durable consumer and, for each, the dead-letter
// watcher Subscribe binds, its key/value buckets and its object stores.
//
// Three declarations the design once carried are gone because nothing ever
// used them (gap fixes Z2): the catalog-import consumer and its
// clustarr.work.catalog.import subject, which amendment §A1 replaced with
// import-fileimport; the index-definitions consumer and its
// definitions-sync subject, which no worker consumed and nothing published,
// because Cardigann definitions arrive through index's startup bundle
// loader; and the clustarr-search-cache bucket, which nothing read or wrote.
// Ensure never deletes, except the durables Topology.Retired names, so a
// broker that already holds the two consumers or the bucket keeps them, idle
// and empty, until an operator removes them.
//
// ADR-0019's objects (agents.go) are added last: the intake and command
// streams and durables, the six agent-written records buckets, and the
// task-events stream over every Dispatched durable.
func Default() Topology {
	return withAgentTopology(Topology{
		Streams:      append(defaultStreams(), probeStream(), libraryStream()),
		Consumers:    withDeadLetterWatchers(append(defaultConsumers(), probeConsumers()...)),
		Buckets:      append(append(defaultBuckets(), probeBucket()), recordBuckets()...),
		ObjectStores: defaultObjectStores(),
		// Retired is empty: the one install that ran the previous release
		// is cut over by docs/runbooks/unify-cold-cutover.md, which deletes
		// its old durables and streams.
	})
}

func defaultStreams() []StreamSpec {
	// Work streams keep WorkQueue retention, an hour of deduplication and
	// message schedules, which delay profiles need to publish a grab into
	// the future.
	//
	// The design asks for DiscardNew as well, so a full queue refuses new
	// tasks instead of dropping queued ones. nats-server rejects that
	// pairing outright ("message scheduling cannot use discard new"), so
	// these streams use DiscardOld and are sized with enough headroom that
	// the limit is an alarm, not a routine event. Publishers still handle
	// ErrQueueFull, which remains reachable on any stream an operator
	// configures with DiscardNew.
	durableStream := func(s StreamSpec) StreamSpec {
		s.Durable = true
		return s
	}
	work := func(name, filter string, maxBytes int64) StreamSpec {
		return StreamSpec{
			Name:              name,
			Subjects:          []string{filter},
			Retention:         RetentionWorkQueue,
			Storage:           StorageFile,
			Discard:           DiscardOld,
			MaxBytes:          maxBytes,
			Duplicates:        time.Hour,
			Replicas:          3,
			AllowMsgSchedules: true,
		}
	}
	return []StreamSpec{
		{
			Name:        StreamEvents,
			Description: "Domain events consumed by the history projector.",
			Subjects:    []string{FilterAllEvents},
			Retention:   RetentionLimits,
			Storage:     StorageFile,
			Discard:     DiscardOld,
			MaxAge:      168 * time.Hour,
			MaxBytes:    2 * GiB,
			Duplicates:  10 * time.Minute,
			Replicas:    3,
			DenyDelete:  true,
			Compression: true,
		},
		{
			Name:        StreamReleases,
			Description: "Parsed indexer releases fanned out to the RSS matcher.",
			Subjects:    []string{FilterAllReleases},
			Retention:   RetentionLimits,
			Storage:     StorageFile,
			Discard:     DiscardOld,
			MaxAge:      72 * time.Hour,
			MaxBytes:    4 * GiB,
			Duplicates:  2 * time.Hour,
			Replicas:    3,
		},
		work(StreamWorkCatalog, FilterWorkCatalog, 1*GiB),
		// import (amendment §A1.6). Sized above index's and
		// caption's because a first scan of a large library enqueues one
		// message per directory chunk and every completed download enqueues
		// a fileimport; the other two enqueue per indexer and per subtitle
		// request.
		work(StreamWorkImport, FilterWorkImport, 512*MiB),
		work(StreamWorkIndex, FilterWorkIndex, 256*MiB),
		work(StreamWorkCaption, FilterWorkCaption, 256*MiB),
		// Skip-segment work (spec 2026-10-01 segment detection): TheIntroDB's
		// fetches, rescheduled by the thousand to its allowance's reset, and
		// segment detection's plans, tasks and results. Durable: on a single
		// node they filled catalog's memory work stream, whose
		// discard-oldest then dropped catalog's own work.
		durableStream(work(StreamWorkMarkers, FilterWorkMarkers, 256*MiB)),
		{
			Name:        StreamWorkTranscode,
			Description: "Transcode tasks the remediation loop dispatched.",
			Subjects:    []string{FilterWorkTranscode},
			Retention:   RetentionWorkQueue,
			Storage:     StorageFile,
			Discard:     DiscardNew,
			MaxBytes:    64 * MiB,
			Duplicates:  time.Hour,
			Replicas:    3,
		},
		{
			Name:        StreamDLQ,
			Description: "Dead-lettered tasks awaiting operator replay.",
			Subjects:    []string{FilterAllDLQ},
			Retention:   RetentionLimits,
			Storage:     StorageFile,
			Discard:     DiscardOld,
			MaxAge:      720 * time.Hour,
			MaxBytes:    1 * GiB,
			Duplicates:  10 * time.Minute,
			Replicas:    3,
		},
		{
			// Gap fixes Z2. WorkQueue, so an advisory is gone once a
			// replica has dead-lettered its message and acknowledged it,
			// and a watcher consumer created later is not handed advisories
			// already dealt with. It outlives the DLQ's own retention:
			// a work-queue message JetStream gave up on stays in its stream
			// until it is copied, however long every replica is down. An
			// advisory is under a kilobyte.
			Name:        StreamAdvisories,
			Description: "MAX_DELIVERIES advisories awaiting a dead-letter copy.",
			Subjects:    []string{FilterMaxDeliveriesAdvisories},
			Retention:   RetentionWorkQueue,
			Storage:     StorageFile,
			Discard:     DiscardOld,
			MaxAge:      720 * time.Hour,
			MaxBytes:    64 * MiB,
			Replicas:    3,
		},
	}
}

func defaultConsumers() []ConsumerSpec {
	s := time.Second
	m := time.Minute
	h := time.Hour
	return []ConsumerSpec{
		{
			Name: ConsumerCatalogRSSMatcher, Stream: StreamReleases,
			Filters: []string{FilterAllReleases},
			AckWait: 30 * s, MaxDeliver: 6,
			BackOff:       []time.Duration{1 * s, 5 * s, 30 * s, 2 * m, 10 * m},
			MaxAckPending: 256 * AutoscaleReplicaCeiling,
			Slots:         256,
		},
		{
			Name: ConsumerCatalogSearchHigh, Stream: StreamWorkCatalog,
			Filters: []string{"clustarr.work.catalog.search.high.>"},
			AckWait: 120 * s, MaxDeliver: 5,
			BackOff:         []time.Duration{30 * s, 2 * m, 10 * m},
			MaxAckPending:   8,
			Slots:           8,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			Name: ConsumerCatalogSearchNorm, Stream: StreamWorkCatalog,
			Filters: []string{
				"clustarr.work.catalog.search.normal.>",
				"clustarr.work.catalog.search.low.>",
				FilterCatalogWanted,
			},
			AckWait: 120 * s, MaxDeliver: 5,
			BackOff:         []time.Duration{30 * s, 2 * m, 10 * m, 1 * h},
			MaxAckPending:   8,
			Slots:           8,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			Name: ConsumerCatalogMetadata, Stream: StreamWorkCatalog,
			Filters: []string{FilterCatalogMetadata},
			AckWait: 60 * s, MaxDeliver: 8,
			BackOff:         []time.Duration{30 * s, 2 * m, 10 * m, 1 * h, 6 * h},
			MaxAckPending:   32,
			Slots:           32,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			// The metadata gateway's ImportArtwork durable (spec §B.7). Same
			// tuning as ConsumerCatalogMetadata: it runs inside the same
			// role and the fetch does the same class of work, one outbound
			// HTTP GET plus an object-store Put.
			Name: ConsumerCatalogArtworkFetch, Stream: StreamWorkCatalog,
			Filters: []string{FilterCatalogArtworkFetch},
			AckWait: 60 * s, MaxDeliver: 8,
			BackOff:         []time.Duration{30 * s, 2 * m, 10 * m, 1 * h, 6 * h},
			MaxAckPending:   32,
			Slots:           32,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			// The metadata agent's image-set worker (spec 2026-10-22): one
			// item's MediUX lookup, a few paced requests at most, and most
			// answered from the clustarr-mediux cache.
			Name: ConsumerCatalogImageSet, Stream: StreamWorkCatalog,
			Filters: []string{FilterCatalogImageSet},
			AckWait: 120 * s, MaxDeliver: 8,
			BackOff:         []time.Duration{30 * s, 2 * m, 10 * m, 1 * h, 6 * h},
			MaxAckPending:   8,
			Slots:           8,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			// The trailers agent's durable (ADR-0028, the data service
			// design §7.2): the remediation loop's trailers stage hands it
			// one item's look, carrying what the look reads of the item, and
			// the agent answers in clustarr-trailers before it acks. A look
			// that fetches takes minutes -- a download, a join, a probe, and
			// the pace after -- so the handler heartbeats through it; AckWait
			// is the 60 s a stopping pod's grace covers. One handler, since
			// the site is to see a trickle; MaxAckPending is above the slot
			// so that a look waiting out a backoff does not hold every other
			// one back.
			Name: ConsumerTrailers, Stream: StreamWorkCatalog,
			Filters: []string{FilterCatalogTrailers},
			AckWait: 60 * s, MaxDeliver: 4,
			BackOff:         []time.Duration{5 * m, 30 * m, 2 * h},
			MaxAckPending:   4,
			Slots:           1,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			// The recommend agent's durable (spec 2026-12-16, §14): the
			// manager hands it one recommended collection's candidates and
			// the agent answers in clustarr-recommend before it acks. A
			// ranking is one model call of up to five minutes, so the handler
			// heartbeats through it. One handler: the model serves one
			// request at a time. The last delivery writes the candidates in
			// score order when the model cannot be asked.
			Name: ConsumerRecommend, Stream: StreamWorkCatalog,
			Filters: []string{FilterCatalogRecommendBuild, FilterCatalogRecommendTurn},
			AckWait: 60 * s, MaxDeliver: 3,
			BackOff: []time.Duration{5 * m, 30 * m},
			// 32, as recommend-train below: a packet's turn that waits out
			// its thirty-minute floor (ADR-0034, design §8) holds its place
			// while it waits, and at 4 four people's would stop every turn.
			// Slots stays 1: one ask of the model at a time.
			MaxAckPending: 32,
			Slots:         1,
		},
		{
			// The recommend agent's second durable (the recommender design,
			// 2026-12-16, §8): a person's pools, Up next and panels formed
			// again after a play or a rating. It asks no model, so it has
			// its own slot and runs beside a turn in progress.
			Name: ConsumerRecommendSettle, Stream: StreamWorkCatalog,
			Filters: []string{FilterCatalogRecommendSettle},
			AckWait: 60 * s, MaxDeliver: 3,
			BackOff:       []time.Duration{1 * m, 5 * m},
			MaxAckPending: 4,
			Slots:         1,
		},
		{
			// The recommend agent's third durable (ADR-0034, design §10): the
			// ratings fetch and a library's training, one at a time and
			// minutes long, heartbeated. BackOff overrides the server's ack
			// wait, so its first step is the AckWait. A stopping pod hands the
			// task back rather than finishing it (RequeueOnStop): both tasks
			// start over from nothing.
			Name: ConsumerRecommendTrain, Stream: StreamWorkCatalog,
			Filters: []string{FilterCatalogRecommendRatings, FilterCatalogRecommendTrain},
			AckWait: 5 * m, MaxDeliver: 4,
			BackOff: []time.Duration{5 * m, 30 * m, 2 * h},
			// 32, the marker worker's figure and for its reason: a task
			// naked onto the BackOff holds its place while it waits, and at
			// 4 four failed trainings stopped every library's (kind,
			// 2026-12-31: 4 held, 28 undelivered). Slots stays 1: one
			// training at a time is the memory limit's assumption.
			MaxAckPending: 32,
			Slots:         1,
			RequeueOnStop: true,
		},
		{
			// The renderer role's durable (spec §C.6), same tuning again:
			// it is not leader-elected and scales by consumer, so the
			// headroom that matters is per-task retry budget, not
			// singleton throughput.
			Name: ConsumerCatalogArtworkRender, Stream: StreamWorkCatalog,
			Filters: []string{FilterCatalogArtworkRender},
			AckWait: 60 * s, MaxDeliver: 8,
			BackOff:         []time.Duration{30 * s, 2 * m, 10 * m, 1 * h, 6 * h},
			MaxAckPending:   4 * AutoscaleReplicaCeiling,
			Slots:           4,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			// The metadata gateway's marker worker (plex-analyze-bypass
			// §3.4): one TheIntroDB GET per file, rate-limited in-process.
			// MaxAckPending is the metadata consumer's 32, not fewer: a
			// message naked onto the BackOff holds its slot while it waits,
			// and 8 such (the first deploy's refused applies) stalled the
			// whole queue for up to an hour.
			Name: ConsumerCatalogMarkers, Stream: StreamWorkMarkers,
			Filters: []string{FilterCatalogMarkers},
			AckWait: 60 * s, MaxDeliver: 8,
			BackOff:         []time.Duration{30 * s, 2 * m, 10 * m, 1 * h, 6 * h},
			MaxAckPending:   32,
			Slots:           32,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			// Segment detection (spec 2026-10-01 §4.2): catalog's planner
			// turns a season's (or a movie's) plan into one analysis task.
			Name: ConsumerCatalogSegmentsPlan, Stream: StreamWorkMarkers,
			Filters: []string{FilterCatalogSegmentsPlan},
			AckWait: 60 * s, MaxDeliver: 5,
			BackOff:         []time.Duration{30 * s, 2 * m},
			MaxAckPending:   8,
			Slots:           8,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			// markers-worker: a season task decodes and analyzes up to
			// minutes of ffmpeg work, heartbeating with InProgress.
			Name: ConsumerMarkersAnalyze, Stream: StreamWorkMarkers,
			Filters: []string{FilterCatalogSegmentsAnalyze},
			AckWait: 30 * m, MaxDeliver: 3,
			BackOff: []time.Duration{1 * m, 10 * m},
			// A pod per node (agentdomain's markers domain is PerNode), each
			// of up to PerNodeSlotsCeiling slots.
			MaxAckPending: AutoscaleReplicaCeiling * PerNodeSlotsCeiling,
			Slots:         1,
			// Its TaskTimeout (app/segments/worker); every other consumer's
			// budget waits for its clustarr_work_duration_seconds tail.
			HandlerTimeout:  30 * m,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
			// A SIGTERMed pod waited out this 30-minute AckWait, its
			// analyses running to the end (2026-10-15). Its fingerprints are
			// cached per file in clustarr-fingerprints, so a season cut off
			// and requeued repeats little, and the requeue spends none of its
			// three deliveries however often rollouts cut it off.
			RequeueOnStop: true,
		},
		{
			Name: ConsumerCatalogHistory, Stream: StreamEvents,
			Filters: []string{FilterAllEvents},
			AckWait: 30 * s, MaxDeliver: 3,
			BackOff:       []time.Duration{5 * s, 30 * s},
			MaxAckPending: 512 * AutoscaleReplicaCeiling,
			Slots:         512,
		},
		// The manager's notifier (app/notify): library events that match a
		// rule, one webhook POST each. The backoff is how long a webhook may
		// stay away before a notice is dead-lettered: 30s, 1m, 5m, 15m and
		// 1h across six deliveries is about 80 minutes. A POST's own timeout
		// (10 s) is inside the first deadline.
		{
			Name: ConsumerNotifyLibrary, Stream: StreamLibrary,
			Description: "Library events matching a notification rule, posted to a webhook (leader-only, the manager).",
			Filters:     []string{FilterLibraryEvents},
			AckWait:     30 * s, MaxDeliver: 6,
			BackOff:       []time.Duration{30 * s, 1 * m, 5 * m, 15 * m, 60 * m},
			MaxAckPending: 64, Slots: 4,
		},
		// import (amendment §A1.6). AckWait is 60s on all three, which is
		// the floor set by terminationGracePeriodSeconds: 60 in
		// config/manager/import-worker.yaml, and the manifest and this
		// value must be changed together. A worker that is SIGTERMed must be
		// able to finish or give up an in-flight message inside the grace
		// period, or the pod is killed mid-task and the message is only
		// redelivered after its acknowledgement deadline expires.
		//
		// That deadline is not AckWait: each of the three also sets a
		// BackOff, and a BackOff replaces AckWait as the deadline
		// (Subscription.Backoff) -- delivery n must be settled, or extended
		// by an in-progress ack, within BackOff[n-1]: 30s on a first
		// delivery of a scan or a file import, 5m of an import list. Any unit
		// of work that can outlast it -- a chunked directory walk, a large
		// hardlink-or-copy import, a file probe -- must send in-progress acks
		// rather than have the deadline raised past the grace period.
		// app/import/worker/rescan and fileimport hold their heartbeat
		// interval and per-step timeouts to the shortest BackOff entry in
		// tests (TestTheWalkFitsTheScanConsumersAckDeadline,
		// TestTheImportFitsTheFileConsumersAckDeadline), so a change here
		// trips them.
		{
			Name: ConsumerImportScan, Stream: StreamWorkImport,
			Filters: []string{FilterImportScan},
			AckWait: 60 * s, MaxDeliver: 4,
			BackOff:       []time.Duration{30 * s, 2 * m, 10 * m},
			MaxAckPending: 4 * AutoscaleReplicaCeiling, Slots: 4, Heartbeat: 30 * s,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			Name: ConsumerImportList, Stream: StreamWorkImport,
			Filters: []string{FilterImportList},
			AckWait: 60 * s, MaxDeliver: 4,
			BackOff:       []time.Duration{5 * m, 30 * m, 2 * h},
			MaxAckPending: 2 * AutoscaleReplicaCeiling, Slots: 2, Heartbeat: 30 * s,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			// A file import is retried on this backoff when it could not
			// judge the files (fileimport's conclude, class transient: a
			// file unreadable, a probe or a placement failing), and walked
			// once more on its first step to confirm a release fault before
			// grab blocklists the release: the owner's three tries over
			// about an hour (2026-10-07). After the last delivery a
			// transient import is held for a person, never blocklisted.
			Name: ConsumerImportFile, Stream: StreamWorkImport,
			Filters: []string{FilterImportFile},
			AckWait: 60 * s, MaxDeliver: 4,
			BackOff:       []time.Duration{1 * m, 10 * m, 45 * m},
			MaxAckPending: 4 * AutoscaleReplicaCeiling, Slots: 4, Heartbeat: 30 * s,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			// The recycle-bin sweep (spec 2026-10-06 §3.5.3, OD36): one
			// global task the manager queues every 6 h, so the import
			// domain can scale to zero instead of keeping an hourly timer.
			// JetStream replaces AckWait with BackOff[0] on a first
			// delivery, so a sweep has 5 min; the handler sends in-progress
			// acks while it removes folders.
			Name: ConsumerImportRecycle, Stream: StreamWorkImport,
			Filters: []string{FilterImportRecycle},
			AckWait: 60 * s, MaxDeliver: 3,
			BackOff:       []time.Duration{5 * m, 30 * m},
			Slots:         1,
			MaxAckPending: 1 * AutoscaleReplicaCeiling, Heartbeat: 30 * s,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			// The NFO writes (2026-11-10 design §8.2): the manager renders
			// an item's artist.nfo or album.nfo and the images beside it,
			// the import agent writes the bytes atomically and answers in
			// clustarr-nfo. A write is small and fast; the handler
			// heartbeats while it fetches an image from the artwork store.
			Name: ConsumerImportNFO, Stream: StreamWorkImport,
			Filters: []string{FilterImportNFO},
			AckWait: 60 * s, MaxDeliver: 3,
			BackOff:       []time.Duration{1 * m, 10 * m},
			Slots:         2,
			MaxAckPending: 2 * AutoscaleReplicaCeiling, Heartbeat: 30 * s,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			// AckWait is 60s, the floor set by index's
			// terminationGracePeriodSeconds: 60 (config/manager/index.yaml).
			// It was 120s, which broke the rule the import block above
			// states: a worker that is SIGTERMed must be able to finish or
			// give up an in-flight message inside the grace period, or the
			// pod is killed mid-task and the message is only redelivered
			// after AckWait expires. An RSS poll of a slow indexer can
			// outlast 60s, so the worker sends in-progress acks on this
			// heartbeat rather than having AckWait raised past the grace
			// period. Spec 5's consumer table carries the same 60s.
			Name: ConsumerIndexRSS, Stream: StreamWorkIndex,
			Filters: []string{FilterIndexRSS},
			AckWait: 60 * s, MaxDeliver: 4,
			BackOff:         []time.Duration{1 * m, 5 * m, 15 * m},
			MaxAckPending:   4,
			Slots:           4,
			Heartbeat:       30 * s,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			Name: ConsumerCaptionFetchHigh, Stream: StreamWorkCaption,
			Filters: []string{"clustarr.work.caption.fetch.high.>"},
			AckWait: 90 * s, MaxDeliver: 8,
			BackOff:         []time.Duration{30 * s, 2 * m, 10 * m, 1 * h, 6 * h},
			MaxAckPending:   16,
			Slots:           16,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			Name: ConsumerCaptionFetchNormal, Stream: StreamWorkCaption,
			Filters: []string{
				"clustarr.work.caption.fetch.normal.>",
				"clustarr.work.caption.fetch.low.>",
			},
			AckWait: 90 * s, MaxDeliver: 8,
			BackOff:         []time.Duration{30 * s, 2 * m, 10 * m, 1 * h, 6 * h},
			MaxAckPending:   16,
			Slots:           16,
			SampleFrequency: SampleFrequencyDispatched,
			Dispatched:      true,
		},
		{
			Name: ConsumerDLQProjector, Stream: StreamDLQ,
			Filters: []string{FilterAllDLQ},
			AckWait: 30 * s, MaxDeliver: 3,
			BackOff:       []time.Duration{5 * s, 30 * s},
			MaxAckPending: 64 * AutoscaleReplicaCeiling,
			Slots:         64,
		},
	}
}

func defaultBuckets() []BucketSpec {
	const marker = 5 * time.Minute
	b := func(name string, ttl time.Duration, desc string) BucketSpec {
		return BucketSpec{
			Name: name, TTL: ttl, Description: desc,
			History: 1, Storage: StorageFile, Replicas: 3,
			LimitMarkerTTL: marker,
		}
	}
	durable := func(s BucketSpec) BucketSpec {
		s.Durable = true
		return s
	}
	records := func(s BucketSpec, maxBytes int64, maxValue int32) BucketSpec {
		s.Records, s.MaxBytes, s.MaxValueSize = true, maxBytes, maxValue
		return s
	}
	return []BucketSpec{
		// Durable: an exclusion is the owner's decision, re-synced from its
		// ImportExclusion only when that controller next reconciles, so a
		// memory bucket on a single node forgot every one of them at each
		// NATS restart (talos, 2026-10-16).
		durable(b(BucketImportExclusions, 0, "Exclusions the list and search paths consult; durable.")),
		// Durable: what a group's files carried is learned once, from imports
		// before a transcode drops a language, and cannot be learned again.
		durable(b(BucketReleaseGroups, 0, "The audio each release group's imported files carried.")),
		// Durable: the list is fetched once a day, and a restart that lost it
		// would leave every anime Ungoverned until the next fetch.
		durable(b(BucketMALDubs, 0, "The MAL-Dubs list: MAL ids of anime with an English dub.")),
		b(BucketIndexerSessions, 30*24*time.Hour, "Cardigann cookies and JWTs."),
		b(BucketIndexerLimits, 2*24*time.Hour, "Query and grab timestamp rings."),
		b(BucketProviderThrottle, 24*time.Hour, "Subtitle provider throttle table."),
		b(BucketMetadataCache, 30*24*time.Hour, "L2 metadata cache."),
		// Durable: a document is rebuilt only at its item's next refresh,
		// weeks apart, so a memory bucket on a single node would lose every
		// item's people with each NATS restart.
		durable(b(BucketMetadataExtended, 0, "People and similar titles per catalog item, for the Plex provider.")),
		// Durable: an entry is fetched from Plex once a week at most, so a
		// memory bucket would send a whole library refresh back to plex.tv
		// after every NATS restart.
		durable(b(BucketPlexExtras, 0, "Plex's extras per Plex id, for the Plex provider's extras route.")),
		durable(b(BucketTrailers, 0, "Each Movie's and Series' own trailer record, written by the trailers agent.")),
		// Durable: picks are rebuilt daily, but a NATS restart would empty
		// every page until then; dismissals are a person's own record.
		durable(b(BucketRecommend, 0, "Each recommended collection's picks, written by the recommend agent.")),
		durable(b(BucketRecommendHistory, 0, "Each person's watch history and candidates, written by the manager's recommendation pass.")),
		// Durable: the signals are rebuilt from Plex's database, but the
		// feed's cursor and the due turns are not; the catalog saves the
		// agent a wait on the manager after a NATS restart; the memory is a
		// person's notes, which only a rebuild turn writes again.
		durable(b(BucketRecommendSignals, 0, "Each person's plays, ratings and marks, written by the manager's activity feed.")),
		durable(b(BucketRecommendCatalog, 0, "Every Movie and Series as the recommend agent reads it, written by the manager's catalog pass.")),
		durable(b(BucketRecommendMemory, 0, "Each person's pools, notes and rows, written by the recommend agent.")),
		// Durable: the wants are rebuilt on the next settle, but the import
		// list that downloads them would see an empty list until then.
		durable(b(BucketRecommendWants, 0, "Each person's wanted titles the server lacks, written by the recommend agent.")),
		// A list is rebuilt at least weekly while its person is here, so one
		// left to expire is a person who is gone (RecommendListsTTL).
		// Durable: a list is rebuilt at the person's next settle, but the
		// manager remembers what it last asked for, so a memory bucket would
		// leave everyone with none for a week after a NATS restart.
		durable(b(BucketRecommendLists, RecommendListsTTL, "Each person's list for each library, written by the recommend agent.")),
		// Durable: MediUX is asked once per item a week; a memory bucket
		// would ask the whole library again after every NATS restart.
		durable(b(BucketMediux, 0, "MediUX's sets per TMDB id, id mappings and the content list, read through by the metadata agent.")),
		// Durable: only re-analysis rebuilds a file's raw segments, which the
		// merge into status.markers needs (spec 2026-10-01 §5.2).
		records(durable(b(BucketSegments, 0, "Raw segment analysis per MediaFile.")), SegmentsMaxBytes, SegmentsMaxValueSize),
		b(BucketProgress, 10*time.Minute, "1 Hz download and transcode telemetry."),
		b(BucketTranscodeLeases, TranscodeLeaseTTL,
			"Transcode task leases: created by the claiming worker, renewed with Update, expired by the server; the transcode controller writes cancel markers."),
		b(BucketUsenetConnections, 0,
			"Usenet connection grants per provider account; each grant carries its own expiry and every write is a compare-and-swap."),
		durable(b(BucketUsenetUsage, 0,
			"Bytes read per metered usenet provider account in its quota period, added to by every engine under compare-and-swap.")),
		durable(b(BucketEngineBudgets, 0,
			"Each usenet engine's bandwidth budget, written by the DownloadClient controller and watched by the engine.")),
		b(BucketImportList, 7*24*time.Hour, "Import list items, kept out of status."),
		b(BucketDedup, 24*time.Hour, "Import fingerprints for re-import no-ops."),
		b(BucketMaintenance, 0, "When the manager's periodic sweeps last ran, so a restart does not run them again."),
		// Not durable: the model controller writes every Model's state again
		// at its start, from the resources.
		b(BucketModels, 0, "Each served model's phase and address, written by the manager's model controller."),
	}
}

// defaultObjectStores is the object-store half of the topology, spec §B.2
// and ADR-0029: each store's index in NATS, its bytes in the BlobStore.
func defaultObjectStores() []ObjectStoreSpec {
	return []ObjectStoreSpec{
		{
			// Fingerprints of each file's start and end windows, by probe
			// hash: about 20 KB each, recomputed in seconds when expired.
			Name:        ObjectStoreFingerprints,
			Description: "Audio fingerprints for segment detection",
			Storage:     StorageFile,
			MaxBytes:    FingerprintsMaxBytes,
			MaxAge:      90 * 24 * time.Hour,
			Replicas:    3,
			Cache:       true,
			Metadata: map[string]string{
				BucketMetaKeyKeyScheme: FingerprintKeyScheme,
				ObjectMetaKeyVersion:   FingerprintMetaVersion,
			},
		},
		{
			Name:        BucketArtwork,
			Description: "Artwork originals and overlays",
			Storage:     StorageFile,
			MaxBytes:    ArtworkMaxBytes,
			Replicas:    3,
			Metadata: map[string]string{
				BucketMetaKeyKeyScheme: ArtworkKeyScheme,
				ArtworkMetaKeyVersion:  ArtworkMetaVersion,
			},
		},
		{
			// Live TV's playlists and guides: rebuilt from the provider at
			// the next fetch, so a lost bucket costs one fetch each.
			Name:        BucketLiveTV,
			Description: "Live TV playlists and guides",
			Storage:     StorageFile,
			MaxBytes:    LiveTVMaxBytes,
			Replicas:    3,
			Metadata: map[string]string{
				BucketMetaKeyKeyScheme: LiveTVKeyScheme,
				ObjectMetaKeyVersion:   LiveTVMetaVersion,
			},
		},
		{
			// The recommendation engine's ratings object and models
			// (ADR-0034). Not a cache: a ratings object put by hand on a
			// cluster with no way out cannot be fetched again.
			Name:        BucketRecommendModels,
			Description: "Public ratings and each library's recommendation model",
			Storage:     StorageFile,
			MaxBytes:    RecommendModelsMaxBytes,
			Replicas:    3,
			Metadata: map[string]string{
				BucketMetaKeyKeyScheme: RecommendModelsKeyScheme,
				ObjectMetaKeyVersion:   RecommendModelsMetaVersion,
			},
		},
		{
			// The .nzb bodies fetched for grabs: fetched again from the
			// indexer when lost, at the cost of a grab against it.
			Name:        BucketPayloads,
			Description: "Fetched .nzb bodies, so a release is fetched from its indexer once",
			Storage:     StorageFile,
			MaxBytes:    PayloadsMaxBytes,
			MaxAge:      PayloadsMaxAge,
			Replicas:    3,
			Cache:       true,
			Metadata: map[string]string{
				BucketMetaKeyKeyScheme: PayloadsKeyScheme,
				ObjectMetaKeyVersion:   PayloadsMetaVersion,
			},
		},
	}
}
