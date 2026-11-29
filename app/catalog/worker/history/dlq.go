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

package history

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	k8sevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	cataloghistory "github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// dlqRetry is how long Handle waits before retrying a failed annotation
// apply. It is short: the apiserver call it retries is a single PATCH, and a
// failure here is far more likely a blip than a permanent condition.
const dlqRetry = 10 * time.Second

// DLQDeps is everything the DLQ projector needs from the process around it.
type DLQDeps struct {
	// Client applies the dead-lettered annotation. Only Patch is ever
	// called, and only on the main resource -- never Status().
	Client client.Client

	// Recorder writes events.k8s.io/v1 Events.
	Recorder k8sevents.EventRecorder

	// DLQ, when set, names the stream sequence of each dead letter, so the
	// annotation and the Event can say what to replay. Optional: nil (the
	// in-memory bus has no stream to read) just leaves the sequence out.
	DLQ cataloghistory.DLQReader

	// Release, when set, is told of every dead letter whose object resolves,
	// with the durable that gave up on it (Clustarr-DLQ-Consumer): a
	// dispatch ledger frees the task's slot by it. Every task a stream gives
	// up on lands here -- a handler's term copies it first, and a final
	// delivery that lapsed is copied from its MAX_DELIVERIES advisory -- so
	// it is the one place both are seen. Called again when Handle is
	// retried; a release is idempotent.
	Release func(consumer string, t cataloghistory.Target)

	// Owners resolves a grab entry to its owner (the manager's
	// remediation.item.download, ADR-0019 §8.5), so a Download-keyed dead
	// letter lands on the owner. nil resolves as before.
	Owners cataloghistory.EntryOwners

	// Now is a seam for tests; nil means time.Now.
	Now func() time.Time
}

func (d DLQDeps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=movies;series;artists;authors;comics;importlists;libraryscans,verbs=patch
// +kubebuilder:rbac:groups=index.clustarr.io,resources=indexers,verbs=patch
//
// namespaces get is here for one reason, and it is not a read: a dead letter
// whose kind cannot be resolved gets a Warning Event REGARDING its core/v1
// Namespace (Handle's second case), so this package names corev1.Namespace.
// Creating an Event needs no permission on the object it regards, and nothing
// here Gets, Lists or Watches a Namespace -- but cmd/clustarr's
// TestEveryBuiltinKindAControllerTouchesHasAnRBACMarker is deliberately
// syntactic (a type a package names is a type it may one day read), and
// `get` is the narrowest verb that answers it. Added by task G1-5.
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get

// DLQProjector is the clustarr-dlq-projector consumer. Per ruling R1 it
// applies one metadata annotation --
// [cataloghistory.AnnotationDeadLettered] -- to the CR a dead letter
// concerns, plus [cataloghistory.AnnotationDeadLetterSeq] when its DLQ
// reader can name the message's stream sequence, under
// k8s.ManagerDLQProjector, and emits a Warning Event saying how to replay
// it. It never patches a status subresource: every RBAC grant on a CR above
// is the main resource only, with the "patch" verb and nothing else -- no
// get, no list, no watch, because a merge PATCH needs none of them (the
// get/list/watch the replay handler needs are its own, in
// app/catalog/history/replay). dlq_envtest_test.go and
// app/catalog/history/replay's replay_envtest_test.go assert both halves of
// that against a real apiserver's managedFields, not just this comment.
type DLQProjector struct {
	Deps DLQDeps

	// seen reports the original Clustarr-Id of every dead letter Handle
	// processed, for the manager's advisory intake (Seen).
	seen chan string
}

// seenBuffer bounds Seen's channel; a full channel drops the report (the
// advisory intake then annotates through Annotate, which is idempotent).
const seenBuffer = 1024

// NewDLQProjector returns a DLQProjector over d.
func NewDLQProjector(d DLQDeps) *DLQProjector {
	return &DLQProjector{Deps: d, seen: make(chan string, seenBuffer)}
}

// Seen is the original Clustarr-Id (the dead letter's Clustarr-DLQ-Msg-Id)
// of every DLQ copy Handle processed: the advisory intake's proof that a
// terminated task's copy arrived (ADR-0019 §8.5). Reports never block
// Handle: with no reader, or a slow one, they are dropped.
func (p *DLQProjector) Seen() <-chan string { return p.seen }

// reportSeen sends id on Seen without blocking.
func (p *DLQProjector) reportSeen(id string) {
	if p.seen == nil || id == "" {
		return
	}
	select {
	case p.seen <- id:
	default:
	}
}

// Annotate is the second net for a terminated task with no DLQ copy
// (ADR-0019 §8.5, the research's M2 case): it applies the dead-lettered
// annotation to t, under k8s.ManagerDLQProjector, exactly as Handle does for
// a copy, naming the dispatch seq instead of the original subject, and
// records the same Warning Event. A t that no longer exists is nothing to
// mark; one whose kind is unknown is refused.
func (p *DLQProjector) Annotate(ctx context.Context, t cataloghistory.Target, seq int64) error {
	if !t.KindKnown() {
		return fmt.Errorf("dlqprojector: cannot annotate %s/%s: its kind is unknown", t.Namespace, t.Name)
	}
	origin := fmt.Sprintf("dispatch %d (terminated, no dead-letter copy)", seq)
	value := origin + "@" + p.Deps.now().UTC().Format(time.RFC3339)
	applied, err := p.applyAnnotation(ctx, t, value, 0)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.Deps.Recorder != nil {
		p.Deps.Recorder.Eventf(applied, nil, corev1.EventTypeWarning, "DeadLettered", origin,
			"a task about this object was terminated and no dead-letter copy arrived within a minute; "+
				"it cannot be replayed from CLUSTARR_DLQ")
	}
	return nil
}

// Subscription is the clustarr-dlq-projector durable consumer from §5's
// table (AckWait 30s, MaxDeliver 3, BackOff 5s/30s, 64 slots per pod;
// MaxAckPending = Slots x AutoscaleReplicaCeiling across replicas), read
// from events.Default() rather than restated.
func (p *DLQProjector) Subscription() events.Subscription {
	spec, ok := events.Default().Consumer(events.ConsumerDLQProjector)
	if !ok {
		// Unreachable: ConsumerDLQProjector is in defaultConsumers().
		return events.Subscription{}
	}
	return spec.Subscription()
}

// SetupLeaderOnly registers the subscription as a leader-only runnable of
// the manager (ADR-0019 §7.7, §8.5): the projector moved out of the agent's
// events domain into cmd/manager, same durable (clustarr-dlq-projector),
// same field manager, annotations and Events. The advisory intake reads its
// Seen reports and calls its Annotate (the second net).
func (p *DLQProjector) SetupLeaderOnly(mgr ctrl.Manager, bus events.Bus) error {
	return mgr.Add(k8s.LeaderOnly(func(ctx context.Context) error {
		stop, err := bus.Subscribe(logging.Subsystem(ctx, "catalog.history.dlq"), p.Subscription(), p.Handle)
		if err != nil {
			return fmt.Errorf("catalog: subscribe dlq-projector: %w", err)
		}
		defer stop()
		<-ctx.Done()
		return nil
	}))
}

// Handle annotates the CR a dead letter concerns, or -- when the kind cannot
// be resolved unambiguously -- emits a namespace-level Event and does
// nothing else, rather than guess. See app/catalog/history's resolvers
// (target.go) and this package's doc comment for what "cannot be resolved"
// covers: an unlisted schema, or a namespace-wide task with no single
// object (WantedScan).
func (p *DLQProjector) Handle(ctx context.Context, m events.Message) error {
	return p.handle(ctx, m)
}

// sequenceOf names the CLUSTARR_DLQ sequence of the dead letter just
// delivered on dlqSubject, or 0 when there is no reader or it cannot say.
// The delivered message does not carry its own sequence (events.Message has
// no such accessor), so this asks the stream for the newest message on the
// subject -- which ends in the envelope id, so it is this dead letter or a
// copy of the same message dead-lettered again. A failure here costs only
// the replay hint, never the annotation.
func (p *DLQProjector) sequenceOf(ctx context.Context, dlqSubject string) uint64 {
	if p.Deps.DLQ == nil || dlqSubject == "" {
		return 0
	}
	seq, err := p.Deps.DLQ.LastDeadLetterSeq(ctx, dlqSubject)
	if err != nil {
		logging.FromContext(ctx).Warn("dlqprojector: could not name the dead letter's sequence", "subject", dlqSubject, "err", err)
		return 0
	}
	return seq
}

func (p *DLQProjector) handle(ctx context.Context, m events.Message) error {
	env := m.Envelope()
	ctx = tracing.Extract(ctx, env)
	ctx, span := tracing.Start(ctx, "history.DLQProjector.Handle")
	defer span.End()
	log := logging.FromContext(ctx)

	origSubject := env.Header(events.HeaderDLQSubject)
	reason := env.Header(events.HeaderDLQReason)
	consumer := env.Header(events.HeaderDLQConsumer)
	attempts := env.Header(events.HeaderDLQAttempts)
	log = log.With("schema", env.Schema, "originalSubject", origSubject, "originalConsumer", consumer)

	target := cataloghistory.ResolveWith(ctx, env, p.Deps.Owners)
	value := origSubject
	if value == "" {
		// Every real dead letter carries Clustarr-DLQ-Subject (see
		// events.DeadLetter); this is only reachable for a hand-built test
		// envelope or a future producer that forgets the header, and the
		// message's own delivery subject -- clustarr.dlq.<service>.<task>.
		// <id> -- is still a meaningful fallback.
		value = m.Subject()
	}
	value += "@" + p.Deps.now().UTC().Format(time.RFC3339)
	note := fmt.Sprintf("dead-lettered by %s after %s attempts: %s", consumer, attempts, reason)
	seq := p.sequenceOf(ctx, m.Subject())

	// Before the outcome: a copy whose annotation fails is still a copy, so
	// the advisory intake must not annotate it a second way.
	p.reportSeen(env.Header(events.HeaderDLQMsgID))
	// Whatever becomes of the annotation (a deleted item has none), the
	// stream has given up on the task: its slot goes.
	if p.Deps.Release != nil && target.KindKnown() {
		p.Deps.Release(consumer, target)
	}

	switch {
	case target.KindKnown():
		applied, err := p.applyAnnotation(ctx, target, value, seq)
		if apierrors.IsNotFound(err) {
			// The item was deleted after its task was queued -- the usual
			// reason a task dead-letters as "target no longer exists" --
			// and there is nothing left to mark.
			log.Info("dlqprojector: the dead letter's item no longer exists; nothing to annotate",
				"kind", target.Kind, "name", target.Name, "namespace", target.Namespace)
			return nil
		}
		if err != nil {
			log.Error("dlqprojector: apply dead-letter annotation", "err", err)
			return events.Retry(dlqRetry, err)
		}
		if seq != 0 {
			note += fmt.Sprintf("; replay it with: kubectl annotate %s %s -n %s %s=%d",
				strings.ToLower(target.Kind), target.Name, target.Namespace, cataloghistory.AnnotationReplay, seq)
		}
		p.Deps.Recorder.Eventf(applied, nil, corev1.EventTypeWarning, "DeadLettered", origSubject, note)

	case target.HasNamespace():
		log.Warn("dlqprojector: could not resolve a specific object kind for this dead letter; " +
			"emitting a namespace-level event instead of guessing")
		// The Namespace object carries ITS OWN name as its namespace. A
		// Namespace is cluster-scoped, and the events.k8s.io recorder files
		// an Event about an object with no namespace under "default" -- so
		// every namespace-level dead letter used to land in default, not in
		// the namespace it was about. With the namespace set, the Event is
		// created in that namespace (`kubectl get events -n <ns>` shows it),
		// which the apiserver accepts because the Event's namespace and its
		// regarding.namespace agree.
		ns := &corev1.Namespace{
			TypeMeta:   metav1.TypeMeta{Kind: "Namespace", APIVersion: "v1"},
			ObjectMeta: metav1.ObjectMeta{Name: target.Namespace, Namespace: target.Namespace},
		}
		if seq != 0 {
			note += fmt.Sprintf("; CLUSTARR_DLQ sequence %d", seq)
		}
		p.Deps.Recorder.Eventf(ns, nil, corev1.EventTypeWarning, "DeadLettered", origSubject,
			note+" (object kind unresolved; see Clustarr-DLQ-Subject on the CLUSTARR_DLQ entry for the original subject)")

	default:
		log.Warn("dlqprojector: could not resolve even a namespace for this dead letter; logging only")
	}
	return nil
}

// applyAnnotation sets metadata.annotations[cataloghistory.AnnotationDeadLettered] and,
// when seq is known, metadata.annotations[cataloghistory.AnnotationDeadLetterSeq] -- or
// removes an older sequence when it is not, so a stale one never describes
// the wrong message -- under k8s.ManagerDLQProjector, and nothing else: the
// body names those two annotations only, so no other annotation, label,
// spec or status field can be touched.
//
// It is a JSON merge patch, not a server-side apply: an apply to an object
// that does not exist creates it, and a dead letter is often about an item
// deleted since its task was queued -- the apply recreated each one as an
// empty object that failed validation on every reconcile (50 Books on
// kind-cluster-plex, 2026-09-29). A merge patch of a missing object is
// NotFound, which the caller reads as "nothing to mark". It needs only
// the patch verb the apply did.
func (p *DLQProjector) applyAnnotation(ctx context.Context, t cataloghistory.Target, value string, seq uint64) (*unstructured.Unstructured, error) {
	if err := k8s.ManagerDLQProjector.Validate(); err != nil {
		return nil, err
	}
	u := t.Object()
	annotations := map[string]any{cataloghistory.AnnotationDeadLettered: value, cataloghistory.AnnotationDeadLetterSeq: nil}
	if seq != 0 {
		annotations[cataloghistory.AnnotationDeadLetterSeq] = strconv.FormatUint(seq, 10)
	}
	data, err := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": annotations}})
	if err != nil {
		return nil, fmt.Errorf("dlqprojector: marshal patch for %s %s/%s: %w", t.Kind, t.Namespace, t.Name, err)
	}
	if err := p.Deps.Client.Patch(ctx, u, client.RawPatch(types.MergePatchType, data),
		client.FieldOwner(k8s.ManagerDLQProjector.String()),
	); err != nil {
		return nil, fmt.Errorf("dlqprojector: annotate %s on %s %s/%s: %w",
			cataloghistory.AnnotationDeadLettered, t.Kind, t.Namespace, t.Name, err)
	}
	return u, nil
}
