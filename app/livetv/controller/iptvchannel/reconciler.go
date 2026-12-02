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

package iptvchannel

import (
	"context"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	clustarrac "github.com/mediactl/clustarr/api/applyconfiguration/clustarr/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/app/livetv/index"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
	"github.com/mediactl/clustarr/pkg/iptv/plexguide"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// reasonPending is a channel whose provider the tuner has not rendered yet.
const reasonPending = "Pending"

// reasonKeep is place's answer for a channel whose status stands as it is.
const reasonKeep = ""

// Snapshots is what the Live TV executor's tuner says of a channel: the
// provider's latest status record (app/livetv/statussource).
type Snapshots interface {
	// Channel is one channel as the tuner last rendered it: one lookup per
	// reconcile, never a copy of the provider's whole snapshot.
	Channel(key types.NamespacedName, object string) (livetvstatus.ChannelView, bool)
}

// Reconciler reconciles IPTVChannel status.
type Reconciler struct {
	Client    client.Client
	Snapshots Snapshots
	// Synced waits until Snapshots holds the executor's records, false when
	// ctx ended first; nil does not wait.
	Synced func(context.Context) bool
	// Events carries the notices of a provider's status record moving, one
	// per provider; each wakes that provider's channels.
	Events <-chan event.GenericEvent
}

// Reconcile writes one channel's status when it changed.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	ctx = logging.Subsystem(ctx, "livetv.iptvchannel")
	if r.Synced != nil && !r.Synced(ctx) {
		return ctrl.Result{}, ctx.Err()
	}
	var ch clustarrv1.IPTVChannel
	if err := r.Client.Get(ctx, req.NamespacedName, &ch); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	reason, guide, pair := r.place(ctx, &ch)
	if reason == reasonKeep {
		return ctrl.Result{}, nil
	}
	plex := plexStatus(pair)
	status := metav1.ConditionFalse
	switch reason {
	case clustarrv1.ReasonActive:
		status = metav1.ConditionTrue
	case reasonPending:
		status = metav1.ConditionUnknown
	}
	conds := slices.Clone(ch.Status.Conditions)
	changed := meta.SetStatusCondition(&conds, metav1.Condition{
		Type: clustarrv1.ConditionReady, Status: status, Reason: reason,
		Message: message(reason), ObservedGeneration: ch.Generation,
	})
	if !changed && ch.Status.Guide == guide && ch.Status.ObservedGeneration == ch.Generation && equality.Semantic.DeepEqual(ch.Status.Plex, plex) {
		return ctrl.Result{}, nil
	}
	st := clustarrac.IPTVChannelStatus().WithObservedGeneration(ch.Generation)
	if guide != "" {
		st.WithGuide(guide)
	}
	if plex != nil {
		st.WithPlex(plexApply(plex))
	}
	for _, c := range conds {
		if c.Type == clustarrv1.ConditionReady {
			st.WithConditions(metav1ac.Condition().WithType(c.Type).WithStatus(c.Status).WithReason(c.Reason).
				WithMessage(c.Message).WithLastTransitionTime(c.LastTransitionTime).WithObservedGeneration(c.ObservedGeneration))
		}
	}
	_, err := k8s.PatchStatus(ctx, r.Client, k8s.ManagerLiveTVChannel, clustarrac.IPTVChannel(ch.Name, ch.Namespace).WithStatus(st))
	return ctrl.Result{}, err
}

// place is the channel's Ready reason, the guide it uses and its pairing
// with the provider's Plex lineup.
func (r *Reconciler) place(ctx context.Context, ch *clustarrv1.IPTVChannel) (string, string, *plexguide.Pairing) {
	key := types.NamespacedName{Namespace: ch.Namespace, Name: ch.Spec.ProviderRef}
	view, ok := r.Snapshots.Channel(key, ch.Name)
	if !ok {
		var p clustarrv1.IPTVProvider
		if err := r.Client.Get(ctx, key, &p); apierrors.IsNotFound(err) {
			return clustarrv1.ReasonProviderNotFound, "", nil
		} else if err != nil {
			logging.FromContext(ctx).Warn("livetv: read the channel's provider", "provider", key.String(), "err", err)
		}
		return reasonPending, "", nil
	}
	st, has := view.State, view.Listed
	switch {
	case !has && !view.PlaylistFetched && meta.FindStatusCondition(ch.Status.Conditions, clustarrv1.ConditionReady) != nil:
		// The tuner has not fetched since it (re)started: what the status
		// says is the best there is until it has.
		return reasonKeep, "", nil
	case !has:
		return reasonPending, "", nil
	case st.Missing:
		return clustarrv1.ReasonMissing, "", nil
	case st.Duplicate:
		return clustarrv1.ReasonDuplicateNumber, "", nil
	case ch.Spec.Active:
		return clustarrv1.ReasonActive, st.Guide, st.Plex
	}
	return clustarrv1.ReasonInactive, "", nil
}

// plexStatus is a pairing as status.plex records it; nil without one.
func plexStatus(p *plexguide.Pairing) *clustarrv1.ChannelPlexStatus {
	if p == nil {
		return nil
	}
	out := &clustarrv1.ChannelPlexStatus{Match: clustarrv1.PlexMatch(p.Match), TakenBy: p.TakenBy, Lineup: p.Lineup}
	if s := p.Station; s.GridKey != "" {
		out.Station, out.ID, out.CallSign, out.Title, out.VCN = s.GridKey, s.ID, s.CallSign, s.Title, s.VCN
	}
	for _, c := range p.Candidates {
		out.Candidates = append(out.Candidates, strings.TrimSpace(c.CallSign+" "+c.VCN+" "+c.Title))
	}
	if !p.MissingSince.IsZero() {
		t := metav1.NewTime(p.MissingSince.UTC().Truncate(time.Second))
		out.MissingSince = &t
	}
	return out
}

// plexApply is st as its apply configuration.
func plexApply(st *clustarrv1.ChannelPlexStatus) *clustarrac.ChannelPlexStatusApplyConfiguration {
	ac := clustarrac.ChannelPlexStatus().WithMatch(st.Match)
	if st.Station != "" {
		ac.WithStation(st.Station).WithID(st.ID).WithCallSign(st.CallSign).WithTitle(st.Title).WithVCN(st.VCN)
	}
	if st.Lineup != "" {
		ac.WithLineup(st.Lineup)
	}
	if st.TakenBy != "" {
		ac.WithTakenBy(st.TakenBy)
	}
	if len(st.Candidates) > 0 {
		ac.WithCandidates(st.Candidates...)
	}
	if st.MissingSince != nil {
		ac.WithMissingSince(*st.MissingSince)
	}
	return ac
}

func message(reason string) string {
	switch reason {
	case clustarrv1.ReasonActive:
		return "in the provider's lineup"
	case clustarrv1.ReasonInactive:
		return "spec.active is false"
	case clustarrv1.ReasonMissing:
		return "the key is not a candidate: gone from the playlist, or filtered out"
	case clustarrv1.ReasonDuplicateNumber:
		return "another active channel of the provider has this number"
	case clustarrv1.ReasonProviderNotFound:
		return "spec.providerRef names no IPTVProvider"
	}
	return "the tuner has not rendered the provider yet"
}

// SetupWithManager registers the controller and its watches: the channel,
// and the tuner's provider notices through the providerRef index.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := index.Register(context.Background(), mgr); err != nil {
		return err
	}
	c := mgr.GetClient()
	channelsOf := func(ctx context.Context, o client.Object) []reconcile.Request {
		chans, err := index.ChannelsOf(ctx, c, o.GetNamespace(), o.GetName())
		if err != nil {
			logging.FromContext(ctx).Warn("livetv: list a provider's channels", "provider", o.GetNamespace()+"/"+o.GetName(), "err", err)
			return nil
		}
		reqs := make([]reconcile.Request, 0, len(chans))
		for _, ch := range chans {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: ch.Namespace, Name: ch.Name}})
		}
		return reqs
	}
	b := ctrl.NewControllerManagedBy(mgr).
		Named("iptvchannel").
		For(&clustarrv1.IPTVChannel{}).
		// A channel's status reads the tuner and whether its provider
		// exists, not the provider's status, which changes with every tune.
		Watches(&clustarrv1.IPTVProvider{}, handler.EnqueueRequestsFromMapFunc(channelsOf),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}))
	if r.Events != nil {
		b = b.WatchesRawSource(source.Channel(r.Events, handler.EnqueueRequestsFromMapFunc(channelsOf)))
	}
	return b.Complete(r)
}
