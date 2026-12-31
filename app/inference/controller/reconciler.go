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

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	clustarrac "github.com/mediactl/clustarr/api/applyconfiguration/clustarr/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/inference"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

const (
	// DefaultWakeDeadline is spec.wakeDeadline for a Model that reached the
	// reconciler without the CRD's default.
	DefaultWakeDeadline = 10 * time.Minute
	// pollWaking is how often a model that is not ready yet is looked at
	// again: its StatefulSet's readiness wakes the reconciler, its pod's
	// reason for not being ready does not.
	pollWaking = 30 * time.Second
)

// Reconciler keeps each Model's workload and reports it.
type Reconciler struct {
	Client client.Client
	// Pods reads a model's pod by name, uncached: the manager keeps no
	// informer of pods.
	Pods client.Reader
	// States is events.BucketModels; nil publishes no state.
	States events.KV
	// Namespace is the manager's own, the only one a model is served in:
	// the chart's Service is there.
	Namespace string
	Runtime   Runtime
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Reconcile applies one Model's claim and StatefulSet, then its status and
// its state record.
func (r *Reconciler) Reconcile(ctx context.Context, req reconcile.Request) (ctrl.Result, error) {
	ctx = logging.Subsystem(ctx, "inference.model")
	ctx, span := tracing.Start(ctx, "model.Reconcile")
	defer span.End()
	log := logging.FromContext(ctx).With("model", req.NamespacedName)

	var m clustarrv1.Model
	if err := r.Client.Get(ctx, req.NamespacedName, &m); err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
		// The Model is gone, and its workload with it by its owner
		// reference: so is its state.
		if r.States != nil {
			if err := r.States.Delete(ctx, inference.StateKey(req.Namespace, req.Name)); err != nil {
				return ctrl.Result{}, fmt.Errorf("model: delete the state of %s: %w", req.NamespacedName, err)
			}
		}
		return ctrl.Result{}, nil
	}

	now := r.now()
	var obs observed
	src, err := ParseSource(m.Spec.Source)
	switch {
	case m.Namespace != r.Namespace:
		obs = observed{
			refused: clustarrv1.ReasonModelNamespace,
			message: fmt.Sprintf("models are served in the namespace %q only", r.Namespace),
		}
	case err != nil:
		obs = observed{refused: clustarrv1.ReasonModelNotReady, message: err.Error()}
	default:
		if obs, err = r.reconcileWorkload(ctx, &m, src); err != nil {
			log.ErrorContext(ctx, "reconcile the model's workload", "err", err)
			return ctrl.Result{}, err
		}
	}

	next := decide(&m, obs, now)
	if err := r.writeStatus(ctx, &m, next); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.writeState(ctx, &m, next); err != nil {
		// The status is written; the state follows on the retry.
		return ctrl.Result{}, err
	}
	switch next.phase {
	case clustarrv1.ModelPhaseWaking:
		return ctrl.Result{RequeueAfter: min(pollWaking, max(time.Second, next.deadline.Sub(now)))}, nil
	case clustarrv1.ModelPhaseFailed:
		if obs.refused == "" {
			return ctrl.Result{RequeueAfter: pollWaking}, nil
		}
	}
	return ctrl.Result{}, nil
}

// observed is what one reconcile found of a model's workload.
type observed struct {
	// refused, when set, is why no workload was applied at all.
	refused string
	// want is the replicas applied: one for a model that should be awake.
	want int32
	// ready is whether the one pod of the current template is ready.
	ready bool
	// node is the node the pod is on, "" with no pod or none scheduled.
	node string
	// reason and message say why a pod that is wanted is not ready.
	reason, message string
}

// reconcileWorkload applies the Model's claim and StatefulSet and reads
// back what runs.
func (r *Reconciler) reconcileWorkload(ctx context.Context, m *clustarrv1.Model, src Source) (observed, error) {
	owner, err := k8s.OwnerReferenceAC(m, r.Client.Scheme())
	if err != nil {
		return observed{}, fmt.Errorf("model: owner reference: %w", err)
	}
	obs := observed{}
	if m.Spec.Mode == clustarrv1.ModelModeAwake {
		obs.want = 1
	}
	if src.HF != "" {
		if _, err := k8s.Apply(ctx, r.Client, k8s.ManagerModel, BuildClaim(m, owner)); err != nil {
			return observed{}, fmt.Errorf("model: apply the weights claim of %s: %w", m.Name, err)
		}
	}
	name := WorkloadName(m.Name)
	// The apply's answer is the StatefulSet as the apiserver holds it now,
	// its status with it: the cache would still show the generation before.
	sts, err := k8s.Apply(ctx, r.Client, k8s.ManagerModel, BuildStatefulSet(m, src, obs.want, r.Runtime, owner))
	if err != nil {
		return observed{}, fmt.Errorf("model: apply StatefulSet %s: %w", name, err)
	}
	if obs.want == 0 {
		return obs, nil
	}
	obs.ready = workloadReady(sts)

	var pod corev1.Pod
	switch err := r.Pods.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: PodName(m.Name)}, &pod); {
	case apierrors.IsNotFound(err):
		obs.reason, obs.message = clustarrv1.ReasonModelWaking, "the pod is being made"
	case err != nil:
		return observed{}, fmt.Errorf("model: get pod %s: %w", PodName(m.Name), err)
	default:
		obs.node = pod.Spec.NodeName
		obs.reason, obs.message = PodReason(&pod)
	}
	return obs, nil
}

// workloadReady reports whether the one pod of the StatefulSet's current
// template is ready, from the StatefulSet an apply answered with.
func workloadReady(sts *appsv1ac.StatefulSetApplyConfiguration) bool {
	st := sts.Status
	if st == nil || sts.Generation == nil || st.ObservedGeneration == nil || *st.ObservedGeneration < *sts.Generation {
		return false
	}
	deref := func(p *int32) int32 {
		if p == nil {
			return 0
		}
		return *p
	}
	sameRevision := st.CurrentRevision != nil && st.UpdateRevision != nil && *st.CurrentRevision == *st.UpdateRevision
	return deref(st.ReadyReplicas) >= 1 && deref(st.UpdatedReplicas) >= 1 && sameRevision
}

// PodReason says why a model's pod is not ready, in the scheduler's or the
// container's own words.
func PodReason(pod *corev1.Pod) (reason, message string) {
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
			return clustarrv1.ReasonModelUnschedulable, c.Message
		}
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if w := cs.State.Waiting; w != nil && w.Reason != "" && w.Reason != "ContainerCreating" && w.Reason != "PodInitializing" {
			msg := w.Message
			if t := cs.LastTerminationState.Terminated; t != nil {
				msg = fmt.Sprintf("the engine exited with code %d (%s) after %d restarts", t.ExitCode, t.Reason, cs.RestartCount)
			}
			return w.Reason, msg
		}
		if t := cs.State.Terminated; t != nil {
			return clustarrv1.ReasonModelNotReady, fmt.Sprintf("the engine exited with code %d (%s)", t.ExitCode, t.Reason)
		}
		if cs.State.Running != nil && !cs.Ready {
			return clustarrv1.ReasonModelWaking, "the engine is loading the model, or downloading it on a first start"
		}
	}
	return clustarrv1.ReasonModelWaking, "the pod is starting"
}

// decision is a Model's next status.
type decision struct {
	phase           clustarrv1.ModelPhase
	since           time.Time
	deadline        time.Time
	node            string
	reason, message string
}

// decide is the Model's next phase from what was observed. A model that
// passed its wake deadline is Failed until it is ready or its spec moves:
// it never turns back to Waking by the clock alone.
func decide(m *clustarrv1.Model, obs observed, now time.Time) decision {
	prev := m.Status.Phase
	since := now
	if m.Status.Since != nil {
		since = m.Status.Since.Time
	}
	d := decision{node: obs.node}
	switch {
	case obs.refused != "":
		d.phase, d.reason, d.message, d.node = clustarrv1.ModelPhaseFailed, obs.refused, obs.message, ""
	case obs.want == 0:
		d.phase, d.reason, d.message, d.node = clustarrv1.ModelPhaseAsleep, clustarrv1.ReasonModelAsleep, "the model is set to stay asleep", ""
	case obs.ready:
		d.phase, d.reason, d.message = clustarrv1.ModelPhaseReady, clustarrv1.ReasonModelReady, "the engine answers"
	default:
		d.reason, d.message = obs.reason, obs.message
		limit := DefaultWakeDeadline
		if m.Spec.WakeDeadline != nil && m.Spec.WakeDeadline.Duration > 0 {
			limit = m.Spec.WakeDeadline.Duration
		}
		ready := meta.FindStatusCondition(m.Status.Conditions, clustarrv1.ConditionReady)
		sameSpec := ready != nil && ready.ObservedGeneration == m.Generation
		late := fmt.Sprintf("not ready %s after it was woken: %s", limit, obs.message)
		switch {
		case prev == clustarrv1.ModelPhaseFailed && sameSpec:
			d.phase, d.message = clustarrv1.ModelPhaseFailed, late
		case prev == clustarrv1.ModelPhaseWaking && sameSpec && !now.Before(since.Add(limit)):
			d.phase, d.message = clustarrv1.ModelPhaseFailed, late
		case prev == clustarrv1.ModelPhaseWaking && sameSpec:
			d.phase, d.deadline = clustarrv1.ModelPhaseWaking, since.Add(limit)
		default:
			// Newly wanted, or its spec moved: the deadline starts now.
			d.phase, d.deadline, d.since = clustarrv1.ModelPhaseWaking, now.Add(limit), now
			return d
		}
	}
	if d.phase == prev {
		d.since = since
	} else {
		d.since = now
	}
	return d
}

// writeStatus applies the Model's whole status when it differs.
func (r *Reconciler) writeStatus(ctx context.Context, m *clustarrv1.Model, d decision) error {
	url := URL(m.Name, m.Namespace, r.Runtime.Service)
	status := metav1.ConditionFalse
	if d.phase == clustarrv1.ModelPhaseReady {
		status = metav1.ConditionTrue
	}
	conds := slices.Clone(m.Status.Conditions)
	changed := meta.SetStatusCondition(&conds, metav1.Condition{
		Type: clustarrv1.ConditionReady, Status: status, Reason: d.reason,
		Message: d.message, ObservedGeneration: m.Generation,
	})
	have := m.Status
	if !changed && have.Phase == d.phase && have.URL == url && have.Node == d.node &&
		have.Since != nil && have.Since.Time.Equal(d.since.Truncate(time.Second)) {
		return nil
	}
	st := clustarrac.ModelStatus().
		WithPhase(d.phase).
		WithSince(metav1.NewTime(d.since)).
		WithURL(url)
	if d.node != "" {
		st.WithNode(d.node)
	}
	for _, c := range conds {
		if c.Type == clustarrv1.ConditionReady {
			st.WithConditions(k8s.ConditionAC(c))
		}
	}
	if _, err := k8s.PatchStatus(ctx, r.Client, k8s.ManagerModel, clustarrac.Model(m.Name, m.Namespace).WithStatus(st)); err != nil {
		return fmt.Errorf("model: status of %s: %w", m.Name, err)
	}
	return nil
}

// writeState publishes the Model's state for agents, when it differs from
// what the bucket holds.
func (r *Reconciler) writeState(ctx context.Context, m *clustarrv1.Model, d decision) error {
	if r.States == nil {
		return nil
	}
	want := inference.State{
		Namespace: m.Namespace, Name: m.Name, Generation: m.Generation,
		Phase: string(d.phase), URL: URL(m.Name, m.Namespace, r.Runtime.Service),
		ContextTokens: m.Spec.ContextTokens, Since: d.since.UTC().Truncate(time.Second),
	}
	if d.phase != clustarrv1.ModelPhaseReady {
		want.Reason = d.message
	}
	key := inference.StateKey(m.Namespace, m.Name)
	e, err := r.States.Get(ctx, key)
	switch {
	case errors.Is(err, events.ErrKeyNotFound):
	case err != nil:
		return fmt.Errorf("model: read the state of %s: %w", m.Name, err)
	default:
		var have inference.State
		if json.Unmarshal(e.Value, &have) == nil && have.Equal(want) {
			return nil
		}
	}
	b, err := json.Marshal(want)
	if err != nil {
		return fmt.Errorf("model: encode the state of %s: %w", m.Name, err)
	}
	if _, err := r.States.Put(ctx, key, b); err != nil {
		return fmt.Errorf("model: write the state of %s: %w", m.Name, err)
	}
	return nil
}

// SetupWithManager registers the reconciler: a Model's spec and its
// StatefulSet's status wake it.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("model").
		For(&clustarrv1.Model{}, builder.WithPredicates(k8s.GenerationChanged())).
		Owns(&appsv1.StatefulSet{}).
		Complete(r)
}
