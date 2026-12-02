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
	"net/http"
	"os"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/event"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/app/livetv/controller/iptvchannel"
	"github.com/mediactl/clustarr/app/livetv/controller/iptvprovider"
	"github.com/mediactl/clustarr/app/livetv/controller/lineup"
	"github.com/mediactl/clustarr/app/livetv/executor"
	"github.com/mediactl/clustarr/app/livetv/leaderendpoint"
	"github.com/mediactl/clustarr/app/livetv/statussource"
	"github.com/mediactl/clustarr/app/livetv/tuner"
	"github.com/mediactl/clustarr/app/livetv/tunerconfig"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/records"
	"github.com/mediactl/clustarr/pkg/version"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Options configures the livetv step.
type Options struct {
	k8s.Options
	// BindAddress is the tuner's listen address; k8s.DisabledBindAddress
	// ("0") registers nothing.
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

// Register adds the tuner and the three controllers to mgr.
func Register(mgr ctrl.Manager, bus events.Bus, o Options) error {
	if o.BindAddress == k8s.DisabledBindAddress {
		return nil
	}
	port, err := TargetPort(o.BindAddress)
	if err != nil {
		return err
	}
	providerEvents := make(chan event.GenericEvent, notifyBuffer)
	channelEvents := make(chan event.GenericEvent, notifyBuffer)
	// lineupEvents wakes the lineup controller at each snapshot change (a
	// playlist fetch among them); a full buffer drops a notice like the
	// others.
	lineupEvents := make(chan event.GenericEvent, notifyBuffer)
	pod := os.Getenv("POD_NAME")

	// What the tuner serves is the executor's to say (ADR-0025 part 8): the
	// controllers read each provider's status record, and the provider
	// controller writes each provider's plan. Until cmd/livetv holds it, the
	// executor's core runs here, over the tuner in this process.
	status := &statussource.Source{
		Status: bus.KV(events.BucketLiveTVStatus), Providers: providerEvents, Channels: channelEvents, Lineups: lineupEvents,
	}
	if err := mgr.Add(status); err != nil {
		return fmt.Errorf("livetv: status source: %w", err)
	}
	run := &executor.Runner{
		Plans:   bus.KV(events.BucketLiveTVPlans),
		Secrets: secretGetter(mgr.GetAPIReader()),
		Status:  &livetvstatus.Publisher{W: records.NewWriter(bus.KV(events.BucketLiveTVStatus), livetvstatus.Spec(), pod, version.String())},
	}
	tn := tuner.New(tuner.Options{
		BindAddress: o.BindAddress,
		Store:       bus.ObjectStore(events.BucketLiveTV),
		// No overall timeout: streams are long. A stream's headers must come
		// within streamHeaderTimeout, a playlist's or guide's within
		// fetchHeaderTimeout.
		HTTP:     &http.Client{Transport: transport(streamHeaderTimeout)},
		Fetch:    &http.Client{Transport: transport(fetchHeaderTimeout)},
		Now:      time.Now,
		Debounce: 2 * time.Second,
		// Every change the tuner says is a status record written, if it
		// moved; the status source tells a snapshot from a tuner count.
		Notify:        run.Changed,
		NotifyTuners:  run.Changed,
		OnAuthFailure: run.AuthFailed,
		// The guide's programme artwork is looked up through the metadata
		// gateway's search, the Add New search (tuner/artwork.go).
		Search: func(ctx context.Context, req schema.MetadataRequest) (schema.MetadataResponse, error) {
			var resp schema.MetadataResponse
			err := bus.Request(ctx, events.RPCMetadataSearch, req, &resp)
			return resp, events.DescribeRequestError(events.RPCMetadataSearch, err)
		},
	})
	run.Tuner = tn
	if err := mgr.Add(tn); err != nil {
		return fmt.Errorf("livetv: tuner: %w", err)
	}
	if err := mgr.Add(run); err != nil {
		return fmt.Errorf("livetv: executor: %w", err)
	}
	// The livetv Service has no selector: the leader publishes itself as its
	// endpoint once the tuner listens (control-plane placement design §5.4).
	if err := mgr.Add(&leaderendpoint.Publisher{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Tuner: tn, Service: o.Service, Namespace: o.Namespace,
		PodName: pod, PodIP: os.Getenv("POD_IP"), Port: port,
	}); err != nil {
		return fmt.Errorf("livetv: endpoint publisher: %w", err)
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
	// The lineup controller reads the playlist the tuner stores, and wakes
	// the provider controller after it writes the plan object: the object's
	// reader is the provider's status and blocks.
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

// secretGetter reads a Secret's data by name through r, the manager's
// uncached reader: the executor's read of the Secrets a plan names.
func secretGetter(r client.Reader) tunerconfig.SecretGetter {
	return func(ctx context.Context, namespace, name string) (map[string][]byte, error) {
		var s corev1.Secret
		err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &s)
		switch {
		case apierrors.IsNotFound(err):
			return nil, tunerconfig.ErrSecretNotFound
		case err != nil:
			return nil, err
		}
		return s.Data, nil
	}
}

const (
	// streamHeaderTimeout is how long a stream's upstream may take to answer.
	streamHeaderTimeout = 10 * time.Second
	// fetchHeaderTimeout is how long a playlist's or guide's may take. A
	// panel builds the whole file before it answers: from 18:01 UTC on
	// 2026-10-20 iptv.example took 13 s to start its 588 MB m3u_plus. Every
	// fetch failed against the stream's 10 s, and once the manager restarted
	// no channel had a stream to tune. The tuner's fetchTimeout bounds the
	// whole fetch.
	fetchHeaderTimeout = 2 * time.Minute
)

func transport(headers time.Duration) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = headers
	return t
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
