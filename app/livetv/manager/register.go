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

// Package manager registers Live TV in cmd/manager (spec 2026-10-07 §5,
// §6): the tuner, a leader-only runnable serving every provider on one
// port, the IPTVProvider and IPTVChannel controllers that feed it and
// write status from its snapshot, and the lineup controller that numbers a
// provider's channels from its spec.lineup (custom guides design §5.2).
package manager

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/event"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/app/livetv/controller/iptvchannel"
	"github.com/mediactl/clustarr/app/livetv/controller/iptvprovider"
	"github.com/mediactl/clustarr/app/livetv/controller/lineup"
	"github.com/mediactl/clustarr/app/livetv/statussource"
	"github.com/mediactl/clustarr/app/livetv/tunerconfig"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/records"
	"github.com/mediactl/clustarr/pkg/version"
)

// Options configures the livetv step.
type Options struct {
	k8s.Options
	// BindAddress is k8s.DisabledBindAddress ("0") for a manager with Live
	// TV off, which registers nothing. Any other value is on: the manager
	// binds nothing, the tuner's address being the executor's
	// (--livetv-bind-address stays for the installers that render it).
	BindAddress string
	// Service names the livetv Service the installers render, in the
	// manager's namespace: Plex is given each block at a path on it.
	Service string
}

// ServiceAddress is the livetv Service's address as status.address and every
// block's URI name it: its cluster FQDN, so a PMS on another cluster's DNS
// search path resolves it too, on port 80.
func ServiceAddress(service, namespace string) string {
	return service + "." + namespace + ".svc.cluster.local:80"
}

// notifyBuffer bounds each controller's pending tuner notices. A full
// channel drops a notice: the next snapshot change notifies again.
const notifyBuffer = 256

// TargetPort is the port of a bind address such as ":5004".
func TargetPort(bind string) (int32, error) {
	_, port, err := net.SplitHostPort(bind)
	if err != nil {
		return 0, fmt.Errorf("livetv: bind address %q: %w", bind, err)
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("livetv: bind address %q names no port", bind)
	}
	return int32(n), nil
}

// Register adds the three IPTV controllers to mgr, and what they read and
// write of the Live TV executor (ADR-0025 part 8): the tuner runs in
// cmd/livetv, so the manager holds no tuner, binds no port and publishes no
// endpoint. The provider controller writes each provider's plan; all three
// read the executor's status records.
func Register(mgr ctrl.Manager, bus events.Bus, o Options) error {
	if o.BindAddress == k8s.DisabledBindAddress {
		return nil
	}
	providerEvents := make(chan event.GenericEvent, notifyBuffer)
	channelEvents := make(chan event.GenericEvent, notifyBuffer)
	// lineupEvents wakes the lineup controller at each snapshot change (a
	// playlist fetch among them); a full buffer drops a notice like the
	// others.
	lineupEvents := make(chan event.GenericEvent, notifyBuffer)
	pod := os.Getenv("POD_NAME")

	status := &statussource.Source{
		Status: bus.KV(events.BucketLiveTVStatus), Providers: providerEvents, Channels: channelEvents, Lineups: lineupEvents,
	}
	if err := mgr.Add(status); err != nil {
		return fmt.Errorf("livetv: status source: %w", err)
	}
	provider := &iptvprovider.Reconciler{
		Client: mgr.GetClient(), SecretReader: mgr.GetAPIReader(), Tuner: status, Synced: status.WaitForSync,
		Plans: &tunerconfig.Planner{
			W:         records.NewWriter(bus.KV(events.BucketLiveTVPlans), tunerconfig.PlanSpec(), pod, version.String()),
			OnWritten: planWritten,
		},
		Address: ServiceAddress(o.Service, o.Namespace), Events: providerEvents,
		ExecutorService: o.Service, ExecutorNamespace: o.Namespace,
		PlanReader: readLineupPlan(bus.ObjectStore(events.BucketLiveTV)),
	}
	if err := provider.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("livetv: iptvprovider: %w", err)
	}
	channel := &iptvchannel.Reconciler{Client: mgr.GetClient(), Snapshots: status, Synced: status.WaitForSync, Events: channelEvents}
	if err := channel.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("livetv: iptvchannel: %w", err)
	}
	// The lineup controller reads the playlist the executor's tuner stores,
	// and wakes the provider controller after it writes the plan object: the
	// object's reader is the provider's status and blocks.
	lineups := &lineup.Reconciler{
		Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Store: bus.ObjectStore(events.BucketLiveTV),
		Events: lineupEvents, Now: time.Now, Wake: wake(providerEvents),
	}
	if err := lineups.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("livetv: lineup: %w", err)
	}
	return nil
}

// planWritten records a plan's size (clustarr_livetv_plan_bytes) and warns
// once it passes three quarters of what a record may hold: a plan over the
// limit is refused whole, and a provider must not grow into that unseen.
func planWritten(ctx context.Context, provider schema.Ref, bytes int) {
	label := provider.Namespace + "/" + provider.Name
	metrics.LiveTVPlanBytes.WithLabelValues(label).Set(float64(bytes))
	if bytes*4 >= tunerconfig.MaxPlanValue*3 {
		logging.FromContext(ctx).Warn("livetv: a provider's plan is near the size a plan record may be; past it the plan is refused and the provider keeps the plan before",
			"provider", label, "bytes", bytes, "limit", tunerconfig.MaxPlanValue)
	}
}

// wake tells the provider controller of a provider. A full channel drops
// the notice: the next change notifies again.
func wake(providers chan<- event.GenericEvent) func(types.NamespacedName) {
	return func(key types.NamespacedName) {
		ev := event.GenericEvent{Object: &clustarrv1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}}}
		select {
		case providers <- ev:
		default:
		}
	}
}

// planReadTimeout bounds a lineup plan's read from the store.
const planReadTimeout = 10 * time.Second

// readLineupPlan reads a provider's stored lineup plan; a missing object is
// (nil, false, nil).
func readLineupPlan(store events.ObjectStore) func(ctx context.Context, key types.NamespacedName) (*livetvstore.LineupPlan, bool, error) {
	return func(ctx context.Context, key types.NamespacedName) (*livetvstore.LineupPlan, bool, error) {
		ctx, cancel := context.WithTimeout(ctx, planReadTimeout)
		defer cancel()
		_, rc, err := store.Get(ctx, livetvstore.LineupPlanObject(key))
		if errors.Is(err, events.ErrObjectNotFound) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, fmt.Errorf("livetv: read lineup plan: %w", err)
		}
		defer func() { _ = rc.Close() }()
		var plan livetvstore.LineupPlan
		if err := livetvstore.Decode(rc, &plan); err != nil {
			return nil, false, fmt.Errorf("livetv: decode lineup plan: %w", err)
		}
		return &plan, true, nil
	}
}
