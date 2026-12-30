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

package k8s

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	crmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/mediactl/clustarr/pkg/busconn"
)

// Defaults for the flags every service shares.
const (
	// DefaultMetricsBindAddress is §13's secure metrics endpoint. It is
	// served over TLS behind the authentication/authorization filter, which
	// is what lets the ServiceMonitor scrape it with a bearer token.
	DefaultMetricsBindAddress = ":8443"

	// DefaultHealthProbeBindAddress serves /healthz and /readyz.
	DefaultHealthProbeBindAddress = ":8081"

	// DefaultNATSURL is the in-cluster address of the JetStream service the
	// umbrella chart installs: busconn.DefaultNATSURL.
	DefaultNATSURL = busconn.DefaultNATSURL

	// DefaultGracefulShutdownTimeout bounds how long the manager waits for
	// runnables to stop on SIGTERM. §12 ties a worker's drain to its AckWait,
	// so this has to be comfortably longer than the longest AckWait in the
	// default topology.
	DefaultGracefulShutdownTimeout = 60 * time.Second

	// DisabledBindAddress is controller-runtime's sentinel for "do not serve".
	DisabledBindAddress = "0"
)

// Options is the runtime configuration every `clustarr <service>` shares.
// A service embeds it in its own Options struct and adds its role and whatever
// else §6 gives it.
type Options struct {
	// MetricsBindAddress is where controller-runtime serves Prometheus
	// metrics. "0" disables the server.
	MetricsBindAddress string

	// MetricsSecure serves metrics over TLS. It is on by default; turning it
	// off (the chart's metrics.secure) serves plain HTTP, for a scraper that
	// cannot speak TLS to a pod, or for local debugging.
	MetricsSecure bool

	// MetricsFilterProvider wraps the metrics handler, and is how §13's
	// authentication/authorization filter gets installed.
	//
	// It is a field rather than a hard-wired call to
	// sigs.k8s.io/controller-runtime/pkg/metrics/filters because that package
	// pulls k8s.io/apiserver, k8s.io/component-base, OpenTelemetry and gRPC
	// into the module -- roughly twenty-five modules, into an image that is
	// meant to be distroless static. Wiring it is a one-line change in
	// cmd/clustarr once that cost is accepted.
	//
	// TODO(M1): set this to filters.WithAuthenticationAndAuthorization and
	// add the ServiceMonitor RBAC, per §13.
	MetricsFilterProvider func(c *rest.Config, httpClient *http.Client) (metricsserver.Filter, error)

	// HealthProbeBindAddress is where /healthz and /readyz are served. "0"
	// disables them, which also disables the Kubernetes probes, so leave it
	// set in a Deployment.
	HealthProbeBindAddress string

	// PprofBindAddress optionally serves net/http/pprof. Empty disables it.
	PprofBindAddress string

	// LeaderElect turns on leader election for the roles that run
	// controllers. Worker and engine roles ignore it: they are meant to run
	// on every replica.
	LeaderElect bool

	// LeaderElectionNamespace is where the Lease lives. Empty means the
	// namespace the process runs in, which is what an in-cluster Deployment
	// wants and what a kubeconfig-based local run has to override.
	LeaderElectionNamespace string

	// Namespace is the namespace the process itself runs in, from the
	// downward API. It is the default for the leader-election Lease and for
	// the objects a service creates for itself.
	Namespace string

	// WatchNamespaces restricts the cache, and therefore every controller, to
	// these namespaces. Empty means cluster-wide.
	WatchNamespaces []string

	// NATSURL is the JetStream endpoint. Empty disables the bus, which is
	// only valid for a role that does no queue work.
	NATSURL string

	// LibraryDSN is the library store's Postgres address (ADR-0024); empty
	// reads $CLUSTARR_LIBRARY_DSN (LibraryAddress).
	LibraryDSN string
	// LibraryDSNFile is a file holding that address, read for every
	// connection; empty reads $CLUSTARR_LIBRARY_DSN_FILE. LibraryDSN's
	// address stands while the file holds none.
	LibraryDSNFile string

	// BusSingleNode collapses the topology to one replica. §12 runs NATS R3
	// in a cluster and R1 on kind; a stream asking for three replicas on a
	// one-node server is rejected outright, so `clustarr all` and the kind
	// scripts set this.
	BusSingleNode bool

	// GracefulShutdownTimeout bounds the drain on SIGTERM.
	GracefulShutdownTimeout time.Duration

	// Scheme is the scheme the manager's client and cache use. Empty means
	// [NewScheme].
	Scheme *runtime.Scheme
}

// DefaultOptions returns the options a Deployment gets with no flags set.
func DefaultOptions() Options {
	return Options{
		MetricsBindAddress:      DefaultMetricsBindAddress,
		MetricsSecure:           true,
		HealthProbeBindAddress:  DefaultHealthProbeBindAddress,
		LeaderElect:             false,
		NATSURL:                 DefaultNATSURL,
		GracefulShutdownTimeout: DefaultGracefulShutdownTimeout,
	}
}

// Validate checks the options that would otherwise fail deep inside the
// manager, or not at all.
func (o Options) Validate() error {
	if o.GracefulShutdownTimeout < 0 {
		return fmt.Errorf("k8s: graceful-shutdown-timeout must not be negative")
	}
	for _, ns := range o.WatchNamespaces {
		if strings.TrimSpace(ns) == "" {
			return fmt.Errorf("k8s: watch-namespace contains an empty entry")
		}
	}
	if o.LeaderElect && o.LeaderElectionNamespace == "" && o.Namespace == "" {
		return fmt.Errorf(
			"k8s: leader election needs a namespace: set --leader-election-namespace, " +
				"or --namespace, or run in-cluster with the downward API")
	}
	return nil
}

// ShutdownTimeout is GracefulShutdownTimeout, DefaultGracefulShutdownTimeout
// when unset: the manager's wait for its runnables on SIGTERM, whose
// remainder pkg/busconn.Shutdown spends draining the bus (ADR-0020 §1).
func (o Options) ShutdownTimeout() time.Duration {
	if o.GracefulShutdownTimeout == 0 {
		return DefaultGracefulShutdownTimeout
	}
	return o.GracefulShutdownTimeout
}

// UsesBus reports whether a NATS endpoint was configured.
func (o Options) UsesBus() bool { return strings.TrimSpace(o.NATSURL) != "" }

// CacheSyncTimeout is how long a controller waits for its informers'
// initial List before the manager gives up and the process exits.
// controller-runtime's default is two minutes; on a real library (15,000
// Episodes, a 57 MB list that kubectl alone takes 40 s to fetch) that was
// not always enough while every service listed at once after an upgrade,
// and caption crash-looped on it (2026-09-24). Ten minutes covers a
// cold start under that load; a genuinely unreachable apiserver still
// fails the readiness probe long before this elapses.
const CacheSyncTimeout = 10 * time.Minute

// The leader-election lease timings, longer than controller-runtime's
// 15 s / 10 s / 2 s so a leader rides out an etcd stall instead of exiting.
// On kind-cluster-plex an image load into the node, which shares a disk with
// etcd, stalled its WAL fsync for up to 15 s (2026-09-30); controller-runtime
// times a lease request out at RenewDeadline/2 -- 5 s by default -- so every
// leader-elected service lost its lease at once and crash-looped. Renewing
// within 45 s gives each request 22.5 s. The cost is failover after a leader
// dies without releasing: up to LeaseDuration. A graceful shutdown releases
// at once (LeaderElectionReleaseOnCancel).
const (
	LeaseDuration = 60 * time.Second
	RenewDeadline = 45 * time.Second
	RetryPeriod   = 5 * time.Second
)

// ManagerOptions renders ctrl.Options for a manager.
//
// leaderElectionID is §2's `<service>.clustarr.io`. leaderElect is passed
// separately from o.LeaderElect so a service can refuse leader election for a
// worker role no matter what the flag says: §3's topology runs controllers
// leader-only and workers on every replica, and a worker that waited for a
// lease would simply never start.
//
// It does not touch the cluster, so it is safe to call from a test.
func (o Options) ManagerOptions(leaderElectionID string, leaderElect bool) ctrl.Options {
	scheme := o.Scheme
	if scheme == nil {
		scheme = MustNewScheme()
	}

	shutdown := o.ShutdownTimeout()

	opts := ctrl.Options{
		Scheme:                        scheme,
		Metrics:                       o.metricsOptions(),
		HealthProbeBindAddress:        o.HealthProbeBindAddress,
		PprofBindAddress:              o.PprofBindAddress,
		LeaderElection:                leaderElect,
		LeaderElectionID:              leaderElectionID,
		LeaderElectionNamespace:       o.leaderElectionNamespace(),
		LeaderElectionReleaseOnCancel: true,
		LeaseDuration:                 new(LeaseDuration),
		RenewDeadline:                 new(RenewDeadline),
		RetryPeriod:                   new(RetryPeriod),
		GracefulShutdownTimeout:       &shutdown,
		Controller:                    config.Controller{CacheSyncTimeout: CacheSyncTimeout},
		// Every cache strips managedFields: on a real library they are a
		// third of the Episode list's bytes and no reconciler reads them
		// from a cached object -- the two readers of managedFields (the
		// grab worker, the artwork status paths) go through the API reader.
		// Read them through GetAPIReader, never the cached client.
		// CacheTransform also shares the Episode and MediaFile conditions'
		// strings, a value-preserving change (control-plane placement design
		// §5.4.1).
		//
		// SyncPeriod 0: no informer resyncs (the ADR-0025 batch, C7). The
		// default re-delivered every cached object about every ten hours,
		// which quietly brought back any timed work a reconciler forgot to
		// answer a due for; every one answers its own now
		// (docs/claude/resync-audit-2026-12.md), and a resync of the library
		// kinds would re-pass the whole library.
		Cache: cache.Options{DefaultTransform: CacheTransform, SyncPeriod: new(time.Duration(0))},
	}
	opts.Client.FieldOwner = DefaultFieldOwner

	if len(o.WatchNamespaces) > 0 {
		byNamespace := make(map[string]cache.Config, len(o.WatchNamespaces))
		for _, ns := range o.WatchNamespaces {
			byNamespace[ns] = cache.Config{}
		}
		opts.Cache.DefaultNamespaces = byNamespace
	}

	return opts
}

// AgentManagerOptions renders ctrl.Options for one agent domain (§3.5.2
// step 5): no lease, controllers declared non-leader, Secret and ConfigMap
// uncached, the pinned default field owner.
//
// An agent never elects. Its engine reconcilers run as declared non-leader
// controllers rather than leaning on controller-runtime's "not electing
// counts as elected" fallthrough, which would also run every
// NeedLeaderElection()==true runnable on every replica -- which is why every
// leader-only runnable lives in the manager (R9). No domain lists or watches
// a Secret or a ConfigMap: every read is a by-name Get, which its roles
// allow, where an informer would need list and watch grants no agent role
// holds.
//
// An agent never writes the Kubernetes API (ADR-0019 §9.2): the manager's
// client is wrapped in ReadOnly, so a write left in an agent fails with
// ErrAgentWrite and counts clustarr_agent_write_refused_total{verb}, even
// where an installer bound a role with a write verb. Its Event recorders
// discard: the agent wraps its manager in AgentManager.
func (o Options) AgentManagerOptions() ctrl.Options {
	opts := o.ManagerOptions("", false)
	opts.Controller.NeedLeaderElection = new(false)
	opts.Client.FieldOwner = string(DefaultFieldOwner)
	opts.Client.Cache = &client.CacheOptions{DisableFor: []client.Object{&corev1.Secret{}, &corev1.ConfigMap{}}}
	opts.NewClient = newReadOnlyClient
	return opts
}

// newReadOnlyClient is controller-runtime's default client.New, wrapped in
// ReadOnly: an agent manager's client (AgentManagerOptions).
func newReadOnlyClient(cfg *rest.Config, o client.Options) (client.Client, error) {
	c, err := client.New(cfg, o)
	if err != nil {
		return nil, err
	}
	return ReadOnly(c), nil
}

// WithBaseContext gives the manager's runnables ctx as their base context.
//
// controller-runtime derives every runnable's context -- and so every
// Reconcile's -- from Options.BaseContext, which defaults to a fresh
// context.Background; the context passed to mgr.Start only drives shutdown.
// So the logger and tracer obs.Bootstrap put on the service's context never
// reached a reconciler, a worker or an engine job: logging.FromContext fell
// back to its discard logger and every application-level log line in every
// service was silence, found when a 2 GB grab failed on the owner's cluster
// with nothing in the engine's log but the framework's own lines
// (2026-09-24). Every ctrl.NewManager call passes its options through here,
// held by cmd/clustarr's TestEveryServiceGivesTheManagerItsBaseContext.
func WithBaseContext(opts ctrl.Options, ctx context.Context) ctrl.Options {
	opts.BaseContext = func() context.Context { return ctx }
	return opts
}

func (o Options) leaderElectionNamespace() string {
	if o.LeaderElectionNamespace != "" {
		return o.LeaderElectionNamespace
	}
	return o.Namespace
}

func (o Options) metricsOptions() metricsserver.Options {
	addr := o.MetricsBindAddress
	if addr == "" {
		addr = DefaultMetricsBindAddress
	}
	m := metricsserver.Options{BindAddress: addr}
	if addr == DisabledBindAddress {
		return m
	}
	if o.MetricsSecure {
		m.SecureServing = true
	}
	if o.MetricsFilterProvider != nil {
		m.FilterProvider = o.MetricsFilterProvider
	}
	return m
}

var restClientMetricsOnce sync.Once

// RegisterRESTClientMetrics turns on the client-go REST metrics §13 asks for.
// It is safe to call from every service and from `clustarr all`; the
// underlying registration panics on a duplicate, so it is guarded.
func RegisterRESTClientMetrics() {
	restClientMetricsOnce.Do(func() {
		crmetrics.RegisterRESTClientMetrics(
			crmetrics.MetricRequestLatency,
			crmetrics.MetricRequestSize,
			crmetrics.MetricResponseSize,
			crmetrics.MetricRateLimiterLatency,
			crmetrics.MetricRequestRetry,
		)
	})
}

// AddProbes wires the manager's liveness and readiness endpoints.
//
// Liveness is a ping: the process answering at all is the whole claim, and a
// liveness probe that depends on an external system turns that system's outage
// into a cluster-wide restart loop. Readiness is where the dependencies go --
// §13 puts the JetStream ping on every service, the SQLite open on index
// and the engine re-attach on grab engines -- because an unready pod is
// taken out of Services and left alone.
//
// ready and live are added after ping, each in its set's order. Either may
// be nil. A set that names "ping" is refused: it is AddProbes' own. This is
// the only probe registrar (TestOnlyPkgK8sRegistersProbes); every component
// returns its checks instead of registering them (spec §3.3).
func AddProbes(mgr ctrl.Manager, ready, live *Checks) error {
	if err := mgr.AddHealthzCheck("ping", healthz.Ping); err != nil {
		return fmt.Errorf("k8s: add healthz check: %w", err)
	}
	if err := mgr.AddReadyzCheck("ping", healthz.Ping); err != nil {
		return fmt.Errorf("k8s: add readyz ping check: %w", err)
	}
	for _, set := range []struct {
		kind   string
		checks *Checks
		add    func(string, healthz.Checker) error
	}{
		{"readyz", ready, mgr.AddReadyzCheck},
		{"healthz", live, mgr.AddHealthzCheck},
	} {
		for _, name := range set.checks.Names() {
			if name == "ping" {
				return fmt.Errorf("k8s: %s check %q is AddProbes' own", set.kind, name)
			}
			if err := set.add(name, set.checks.Get(name)); err != nil {
				return fmt.Errorf("k8s: add %s check %q: %w", set.kind, name, err)
			}
		}
	}
	return nil
}

// EveryReplica adapts fn into a [manager.Runnable] that controller-runtime
// starts on EVERY replica, leader or not.
//
// It exists because manager.RunnableFunc does not: it is a bare func type with
// no NeedLeaderElection method, so controller-runtime's runnables.Add falls
// through its type switch to `default: r.LeaderElection.Add(fn, nil)`
// (pkg/manager/runnable_group.go) and silently puts it behind the lease. On a
// service that elects -- catalog's controller,worker,history Deployment and
// import's controller Deployment -- a plain RunnableFunc therefore never
// starts on a non-leader replica, and nothing says so: it simply never runs.
// (A service that does NOT elect is unaffected: controller-runtime treats a
// non-electing process as elected and starts those runnables anyway. That is
// why this stayed invisible.)
//
// That is a readiness deadlock when the runnable gates a probe and a
// correctness hole when it consumes queue work (§3 runs the queue workers on
// every replica, not only the leader). Use this for anything that must run per
// replica, and a type with NeedLeaderElection() == true for anything that must
// be a cluster singleton.
type EveryReplica func(ctx context.Context) error

// Start implements manager.Runnable.
func (f EveryReplica) Start(ctx context.Context) error { return f(ctx) }

// NeedLeaderElection implements manager.LeaderElectionRunnable. Returning
// false is this type's entire reason to exist.
func (EveryReplica) NeedLeaderElection() bool { return false }

// LeaderOnly adapts fn into a manager.Runnable that controller-runtime starts
// only on the replica holding the lease: a cluster singleton that states so,
// as EveryReplica states the opposite (spec §3.4.3). The manager's R9
// runnables (the Cardigann bundle loader, artwork.Reaper) and its topology
// keepers use it. No agent domain adds one: an agent never elects.
type LeaderOnly func(ctx context.Context) error

// Start implements manager.Runnable.
func (f LeaderOnly) Start(ctx context.Context) error { return f(ctx) }

// NeedLeaderElection implements manager.LeaderElectionRunnable.
func (LeaderOnly) NeedLeaderElection() bool { return true }

// CacheSyncChecker returns a readiness check that fails until every informer
// the manager's cache backs has completed its initial List, and adds the
// Runnable that flips it.
//
// §13 names only the JetStream ping, which is the bus half of "can this pod
// serve". The Kubernetes half is this one, and it matters more: controllers
// read exclusively through the manager's cache, so a pod whose informers have
// not synced does not fail loudly -- it sees an EMPTY cluster. Every List
// returns nothing, which reads as "no work to do" rather than "not ready",
// and the pod happily reports Ready while reconciling an imaginary, empty
// catalog. Endpoints would route to it and a rolling update would march on.
//
// It must be called before [AddProbes] and before mgr.Start: both the readyz
// registration and mgr.Add are rejected once the manager is running.
//
// The Runnable is an [EveryReplica] and not a manager.RunnableFunc, and that
// is load-bearing rather than stylistic. A RunnableFunc goes behind the leader
// lease (see EveryReplica), so on a non-leader replica `synced` would never be
// set and /readyz would fail forever. With the chart's default RollingUpdate
// at replicas 1 (maxSurge 1, maxUnavailable 0) the surge pod can never go
// Ready while the outgoing pod still holds the lease, and the outgoing pod is
// never terminated: every rollout deadlocks. Being a non-leader runnable also
// puts it in the "Others" group, which controller-runtime starts only after
// the caches have started and synced -- so WaitForCacheSync returns
// immediately in the normal case and the check is a memory read, not a poll.
func CacheSyncChecker(mgr ctrl.Manager) (healthz.Checker, error) {
	var synced atomic.Bool
	if err := mgr.Add(EveryReplica(func(ctx context.Context) error {
		if !mgr.GetCache().WaitForCacheSync(ctx) {
			// Only reachable when ctx is already done, i.e. the manager is
			// shutting down. Returning an error would take the whole
			// manager down with it during a graceful stop.
			return nil
		}
		synced.Store(true)
		<-ctx.Done()
		return nil
	})); err != nil {
		return nil, fmt.Errorf("k8s: add cache-sync runnable: %w", err)
	}
	return func(*http.Request) error {
		if !synced.Load() {
			return fmt.Errorf("informer caches have not synced")
		}
		return nil
	}, nil
}
