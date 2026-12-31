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

package manager

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/mediactl/clustarr/app/autoscale"
	"github.com/mediactl/clustarr/app/autoscale/extmetrics"
	subtitleprofile "github.com/mediactl/clustarr/app/caption/controller/subtitleprofile"
	captionmanager "github.com/mediactl/clustarr/app/caption/manager"
	"github.com/mediactl/clustarr/app/catalog/backlog"
	catalogmanager "github.com/mediactl/clustarr/app/catalog/manager"
	"github.com/mediactl/clustarr/app/catalog/searchplan"
	historyworker "github.com/mediactl/clustarr/app/catalog/worker/history"
	"github.com/mediactl/clustarr/app/dataservice"
	"github.com/mediactl/clustarr/app/dispatch"
	"github.com/mediactl/clustarr/app/grab/controller/downloadclient"
	grabmanager "github.com/mediactl/clustarr/app/grab/manager"
	importmanager "github.com/mediactl/clustarr/app/import/manager"
	"github.com/mediactl/clustarr/app/import/manager/scanapply"
	indexermanager "github.com/mediactl/clustarr/app/indexer/manager"
	"github.com/mediactl/clustarr/app/intake"
	"github.com/mediactl/clustarr/app/intake/advisory"
	livetvmanager "github.com/mediactl/clustarr/app/livetv/manager"
	"github.com/mediactl/clustarr/app/maintenance"
	"github.com/mediactl/clustarr/app/remediation"
	remediationmanager "github.com/mediactl/clustarr/app/remediation/manager"
	metadatastage "github.com/mediactl/clustarr/app/remediation/metadata"
	"github.com/mediactl/clustarr/app/transcode/admission"
	transcodemanager "github.com/mediactl/clustarr/app/transcode/manager"
	"github.com/mediactl/clustarr/internal/cli/librarycli"
	"github.com/mediactl/clustarr/pkg/busconn"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/dubs"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/natsbus"
	"github.com/mediactl/clustarr/pkg/events/objindex"
	"github.com/mediactl/clustarr/pkg/events/s3blobs"
	"github.com/mediactl/clustarr/pkg/grouplang"
	"github.com/mediactl/clustarr/pkg/iptv/tables"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/lastrun"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ctrlwire"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/library/librelay"
	"github.com/mediactl/clustarr/pkg/library/queried"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/obs"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/presence"
	"github.com/mediactl/clustarr/pkg/release"
	"github.com/mediactl/clustarr/pkg/segments/fingerprintmeta"
	"github.com/mediactl/clustarr/pkg/version"
)

// Run starts the manager (spec §3.4.2, in order) and blocks until ctx is
// cancelled. A clean stop returns nil.
func Run(ctx context.Context, o Options) error {
	// 1. Validate before anything touches the cluster.
	if err := o.Validate(); err != nil {
		return err
	}

	// 2. Observability. Tracing's first caller wins, so this is the
	// process's one service name.
	to := o.Tracing
	to.ServiceName = "manager"
	ctx, shutdown, err := obs.Bootstrap(ctx, o.Logging, to)
	if err != nil {
		return err
	}
	defer shutdown()
	// The process's own lines, and every package that logs under the root
	// context (pkg/busconn, pkg/dubs, pkg/presence), name the process.
	ctx = logging.Subsystem(ctx, "manager")
	// The release groups' dual-audio languages (pkg/grouplang) on the root
	// context every runnable and reconciler inherits, for every reader of a
	// release's languages; the built-in table answers until the bucket is
	// read.
	groups := grouplang.NewIndex()
	ctx = release.WithGroupLanguages(ctx, groups)
	// The MAL-Dubs list (pkg/dubs) beside them: which anime have an English
	// dub, for the audio policy decision.ForDub makes of each item's
	// profile; every anime is Ungoverned until the bucket is read.
	dubIndex := dubs.NewIndex()
	ctx = dubs.WithIndex(ctx, dubIndex)
	log := logging.FromContext(ctx)

	// 3.
	k8s.RegisterRESTClientMetrics()

	// 4. The manager, on the one merged cache.
	cfg := o.RESTConfig
	if cfg == nil {
		if cfg, err = ctrl.GetConfig(); err != nil {
			return fmt.Errorf("manager: kubeconfig: %w", err)
		}
	}
	// The library store (ADR-0024): the manager alone creates its schema,
	// and its mapper, cache and client are pointed at it before it is built.
	store, err := librarycli.Open(ctx, o.Options, library.Options{Migrate: true, Scripted: o.PostgresInitSQL, MaxConns: library.ManagerMaxConns, UIRole: o.LibraryUIRole, ReadRole: o.LibraryReadRole, Name: "clustarr-manager"})
	// No ownership observer: the table (pkg/library/ownership) is held in
	// the test suites by the strict observer (test/librarytest); in
	// production it would cost every write inside its row lock (the
	// architect, 2026-12-01, with talos kept on the JSON storage).
	if err != nil {
		return fmt.Errorf("manager: %w", err)
	}
	defer func() { _ = store.Close() }()
	// Before any controller, collector or reaper exists: the five declared
	// kinds' tables must hold their copy while their CRDs are served.
	if err := checkDeclaredCopyFor(ctx, cfg, store, o.Namespace); err != nil {
		return fmt.Errorf("manager: %w", err)
	}
	// Live TV's playlists and guides as rows (the Live TV rows design,
	// 2026-12-03): the executor writes them, the data service pages them,
	// and the manager makes their schema, as it makes the library's.
	if store != nil {
		migrate := tables.Migrate
		if o.PostgresInitSQL {
			migrate = tables.Scripted
		}
		if err := migrate(ctx, store.DB(), o.LiveTVRole); err != nil {
			return fmt.Errorf("manager: %w", err)
		}
	}
	// The store's connection pool, as database/sql counts it (go_sql_*,
	// db_name="library"): connections in use and idle, and how often and
	// how long a caller waited for one. Sixteen pass workers, the feeds, the
	// collector and the apply memory share ManagerMaxConns, and a pass that
	// waits for a connection looks like a slow store (the Album passes of
	// the 14:50Z start, 2026-11-28).
	if err := ctrlmetrics.Registry.Register(collectors.NewDBStatsCollector(store.DB(), "library")); err != nil {
		var already prometheus.AlreadyRegisteredError
		if !errors.As(err, &already) {
			return fmt.Errorf("manager: the library store's pool metrics: %w", err)
		}
	}
	opts, query, err := queriedOptions(o, store)
	if err != nil {
		return fmt.Errorf("manager: %w", err)
	}
	built, err := ctrl.NewManager(cfg, k8s.WithBaseContext(opts, ctx))
	if err != nil {
		return fmt.Errorf("manager: %w", err)
	}
	mgr := ctrlwire.Manager(built, store)
	if err := queried.Add(mgr, store, query); err != nil {
		return fmt.Errorf("manager: %w", err)
	}
	if err := mgr.Add(k8s.LeaderOnly(func(ctx context.Context) error {
		return readwrite.TrimFeed(ctx, store)
	})); err != nil {
		return fmt.Errorf("manager: add the library feed's trimmer: %w", err)
	}
	// A library object's owner is a custom resource the apiserver's garbage
	// collector cannot follow into the store: the leader collects in its
	// place (design §3.4), from the owners' delete events and the cache the
	// manager already holds (ADR-0025, part 4).
	collector := newCollector(mgr, store, built.GetAPIReader(), &readwrite.Progress{DB: store.DB()})
	if err := mgr.Add(k8s.LeaderOnly(collector.Run)); err != nil {
		return fmt.Errorf("manager: add the library's collector: %w", err)
	}
	// What the catalog manager's status applies left on each item, kept in
	// the store: a start sends no item's unchanged declaration to learn it
	// is unchanged (ADR-0025, part 5).
	applied, err := newApplied(mgr, store, cfg)
	if err != nil {
		return err
	}
	o.applies = applied
	// The containers' child fan-out memo, kept in the store too: a Series
	// the last manager fanned out is not asked of the gateway again.
	childSync, err := newChildSync(mgr, store)
	if err != nil {
		return err
	}
	o.childSync = remediationmanager.ChildSyncStore(childSync)
	// What a start needs to know of what the loop did (ADR-0025, parts 1
	// to 3; the resumable-reconcile design's step 2.2): each key's next due
	// time, the keys owed a pass, each source's floor. Written under the
	// lease, behind the passes; nothing reads it yet.
	o.progress = &readwrite.Progress{DB: store.DB()}
	if err := mgr.Add(k8s.LeaderOnly(o.progress.Run)); err != nil {
		return fmt.Errorf("manager: add the loop's progress writer: %w", err)
	}
	o.lastWrites(ctx, mgr.GetAPIReader(), applied, childSync)
	o.libraryStore = store
	// The data service (ADR-0028): the manager's own client, byte cache
	// and index tables on gRPC, for the ui and any other workload, on every
	// replica.
	whyBuckets := &dataserver.Recommend{}
	// plex.tv for the service's SetPlexAvatar: the Plex users reconciler,
	// which addPlexUsers puts here before mgr.Start runs the service.
	o.plexAccounts = &dataserver.PlexAccounts{}
	uploads := &dataserver.Artwork{}
	if err := dataservice.Register(mgr, store, dataservice.Options{
		BindAddress: o.DataBindAddress, Token: os.Getenv(dataservice.EnvToken),
		Namespace: o.Namespace, Recommend: whyBuckets, PlexAccounts: o.plexAccounts, Artwork: uploads,
	}); err != nil {
		return fmt.Errorf("manager: %w", err)
	}

	// 5. The bus, and the S3 its object stores keep their bytes in
	// (ADR-0029): the manager ensures their buckets, so it does not start
	// without one.
	if _, ok := s3blobs.FromEnv(); !ok {
		return fmt.Errorf("manager: $%s is required: the object stores keep their bytes in S3 (ADR-0029)", s3blobs.EnvEndpoint)
	}
	bus, nc, err := busconn.Connect(o.NATSURL, "manager", busconn.WithHooks(obs.BusHooks()),
		busconn.WithLogger(logging.FromContext(ctx)))
	if err != nil {
		return err
	}
	// The bus drains last (ADR-0020 §1): this deferred call runs once
	// mgr.Start has returned, every runnable stopped, so the intake's acks
	// after a decision lands still reach the server. It spends what is left
	// of the graceful-shutdown timeout, then falls back to Close.
	defer busconn.ShutdownAfter(ctx, o.ShutdownTimeout(), bus, nc)()
	// The buckets the data service's Why reads (set before mgr.Start, which
	// runs the service).
	*whyBuckets = dataserver.Recommend{
		Memory: bus.KV(events.BucketRecommendMemory), Picks: bus.KV(events.BucketRecommend),
		Signals: bus.KV(events.BucketRecommendSignals), Catalog: bus.KV(events.BucketRecommendCatalog),
		Wants: bus.KV(events.BucketRecommendWants), Search: bus,
	}

	// Where the data service keeps the images a person uploads.
	uploads.Store = bus.ObjectStore(events.BucketArtwork)

	// 6. The manager is the only process that creates or updates the
	// topology (§5.9); the leader keeps it and backstops the dead letters.
	top := o.BusTopology()
	if err := busconn.EnsureTopology(ctx, bus, top); err != nil {
		return err
	}
	if err := mgr.Add(k8s.LeaderOnly(func(ctx context.Context) error {
		return busconn.KeepTopology(ctx, nc, bus, top)
	})); err != nil {
		return fmt.Errorf("manager: add the topology keeper: %w", err)
	}
	if err := mgr.Add(k8s.LeaderOnly(func(ctx context.Context) error {
		return busconn.WatchDeadLetters(ctx, bus, top)
	})); err != nil {
		return fmt.Errorf("manager: add the dead-letter watcher: %w", err)
	}
	// The leader also spreads the JetStream leaders over the NATS servers,
	// which nats-server never moves once elected (owner, 2026-11-03).
	if o.BalanceNATSLeaders && !o.BusSingleNode {
		if err := mgr.Add(k8s.LeaderOnly(func(ctx context.Context) error {
			return bus.BalanceLeaders(ctx, top, natsbus.DefaultLeaderBalance())
		})); err != nil {
			return fmt.Errorf("manager: add the NATS leader balancer: %w", err)
		}
	}
	// The library's change feed, relayed to the bus for what runs outside
	// the manager (the data service design's §5, phase 5); and the
	// database's notification queue, whose backlog behind a stalled
	// listener slows and then fails every library write.
	if o.LibraryRelay {
		relay := &librelay.Relay{Store: store, Positions: o.progress, Bus: bus, Source: "manager@" + version.String()}
		if err := mgr.Add(k8s.LeaderOnly(relay.Start)); err != nil {
			return fmt.Errorf("manager: add the library relay: %w", err)
		}
	}
	if err := addNotifier(mgr, bus, o); err != nil {
		return err
	}
	if err := mgr.Add(k8s.LeaderOnly(func(ctx context.Context) error {
		return readwrite.SampleNotifyQueue(ctx, store)
	})); err != nil {
		return fmt.Errorf("manager: add the notification queue's sampler: %w", err)
	}
	if err := mgr.Add(k8s.EveryReplica(func(ctx context.Context) error {
		return groups.Run(ctx, bus.KV(events.BucketReleaseGroups))
	})); err != nil {
		return fmt.Errorf("manager: add the release groups index: %w", err)
	}
	if err := mgr.Add(k8s.EveryReplica(func(ctx context.Context) error {
		return dubIndex.Run(ctx, bus.KV(events.BucketMALDubs))
	})); err != nil {
		return fmt.Errorf("manager: add the MAL-Dubs index: %w", err)
	}
	// The leader fetches the list once a day, conditionally on its ETag.
	if err := mgr.Add(k8s.LeaderOnly(func(ctx context.Context) error {
		r := &dubs.Refresher{KV: bus.KV(events.BucketMALDubs), HTTP: &http.Client{Timeout: time.Minute}}
		return r.Run(ctx)
	})); err != nil {
		return fmt.Errorf("manager: add the MAL-Dubs refresher: %w", err)
	}
	// Every replica reports whether it leads (control-plane placement design
	// §5.4). No kind is warmed on a standby: every item kind is a row of the
	// library store, with no informer to warm (ADR-0025 E5, ADR-0030).
	if err := mgr.Add(k8s.LeaderGauge(mgr.Elected(), metrics.ManagerLeader.WithLabelValues().Set)); err != nil {
		return fmt.Errorf("manager: add the leader gauge: %w", err)
	}

	// 7. Process-level checks.
	ready, live, err := processChecks(mgr, nc, bus)
	if err != nil {
		return err
	}

	// 8. Every component, in a fixed order.
	components, err := register(ctx, mgr, bus, o, dubIndex)
	if err != nil {
		return err
	}

	// 9. The one probe registration.
	if err := k8s.AddProbes(mgr, ready, live); err != nil {
		return err
	}

	// 10, 11.
	log.Info("starting", "components", components, "lease", LeaderElectionID, "leaderElection", o.LeaderElect)
	// What the loop recorded last is written by its writers before the
	// lease is released, never here: once Start has returned the next
	// leader may hold the lease, and a progress row written now could
	// replace the one it has written since (loopEnd).
	err = mgr.Start(ctx)
	if err != nil {
		return fmt.Errorf("manager: %w", err)
	}
	return nil
}

// lastWrites gives the loop's three writers -- its progress, the apply
// memory, the child fan-out memo -- their last write as the manager stops:
// after the loop's last pass and before the lease is released, and only by
// a manager that was asked to stop and still holds the lease
// (remediationmanager.LoopEnd). A pass still finishing told its writer
// after the writer's own last flush, and what it told -- a key owed, a
// pass's due time -- went with the process, and the next start would miss
// the wake (found reading talos' set 10 start, 2026-11-28). ctx is the
// process's; lease reads the manager's Lease from the apiserver.
func (o *Options) lastWrites(ctx context.Context, lease client.Reader, applied, childSync *readwrite.Applied) {
	o.loopEnd = &remediationmanager.LoopEnd{Process: ctx}
	if o.LeaderElect {
		o.loopEnd.Leads = k8s.HoldsLease(lease, o.LeaseNamespace(), LeaderElectionID, remediationmanager.LoopEndLeaseMargin)
	}
	for _, last := range []*func() bool{&o.progress.LastWrite, &applied.LastWrite, &childSync.LastWrite} {
		*last = o.loopEnd.LastWrite
	}
}

// processChecks is the manager's process-level probe set (spec §3.3):
// readiness on JetStream and the cache sync, and `bus` as the liveness check
// of split §3.3 as amended 2026-10-07 -- handlers that ignore their context
// have held a subscription's every slot past its budget, which only a
// restart cures. A nil bus (no NATS) adds no `bus` check.
func processChecks(mgr ctrl.Manager, nc *nats.Conn, bus *natsbus.Bus) (ready, live *k8s.Checks, err error) {
	ready, live = k8s.NewChecks(), k8s.NewChecks()
	if err := ready.Add("jetstream", busconn.ReadyChecker(nc, bus)); err != nil {
		return nil, nil, err
	}
	if bus != nil {
		if err := live.Add("bus", busconn.WedgeChecker(bus)); err != nil {
			return nil, nil, err
		}
	}
	cacheReady, err := k8s.CacheSyncChecker(mgr)
	if err != nil {
		return nil, nil, err
	}
	if err := ready.Add("cache", cacheReady); err != nil {
		return nil, nil, err
	}
	return ready, live, nil
}

// planes are the manager's shared admission and intake planes (ADR-0019
// §5.4, §8.1), built once by register before any component and handed to
// the components that dispatch or decide.
type planes struct {
	// gate is the start gate the loop opens and the intake waits on (D3);
	// resetConsumers resets the consumers it holds, before it opens (D7).
	gate           *remediation.StartGate
	resetConsumers func(context.Context) error
	// states is the one 5 s consumer-state read path: the queue gauge, the
	// External Metrics API and the ledger share it.
	states *extmetrics.StateCache
	// ledger admits every task the manager publishes to an agent.
	ledger *dispatch.Ledger
	// inbox holds grab candidates for their owners' passes (S30).
	inbox *intake.Inbox
	// book is the leader-local nak and term record planners render
	// Dispatch.delivery from (R8); tasks is the intake that fills it.
	book  *dispatch.DeliveryBook
	tasks *advisory.Intake
	// projector is the one DLQ projector: the catalog step consumes
	// clustarr-dlq-projector with it, and the advisory intake's second net
	// annotates through it (§8.5).
	projector *historyworker.DLQProjector
	// artwork is the manager's objindex over clustarr-artwork, leader-only
	// (ADR-0019 §7.1, §8.1 S26): the item keys and the Artist and Author
	// reconcilers render status.artwork and status.overlay from it.
	artwork *objindex.Index
	// budget is the search planner's first-time live donor budget, a
	// token bucket per namespace that refills over time (§7.3; the
	// ADR-0025 batch, C6).
	budget *searchplan.DonorBudget
	// backlog is the BacklogSearch controller's grant book, which the
	// search stage reads and spends and whose wakes the loop enqueues.
	backlog *backlog.Book
	// dubs is the MAL-Dubs index on the root context, whose changes wake
	// the anime they move.
	dubs *dubs.Index
}

// newPlanes builds the shared planes and adds the leader-only runnables
// among them to mgr.
func newPlanes(mgr ctrl.Manager, bus events.Bus, o Options) (planes, error) {
	admin, ok := bus.(events.StreamAdmin)
	if !ok {
		return planes{}, fmt.Errorf("manager: admission needs a bus that reports consumer state; %T does not", bus)
	}
	p := planes{
		states:  extmetrics.NewStateCache(admin),
		budget:  searchplan.NewDonorBudget(),
		backlog: backlog.NewBook(),
	}
	p.ledger = dispatch.New(dispatch.Options{
		Topology: o.BusTopology(),
		States:   p.states,
		Presence: &presence.Reader{KV: bus.KV(events.BucketProgress)},
		Reader:   mgr.GetClient(),
		Recorder: mgr.GetEventRecorder("clustarr-dispatch"),
		Pod:      types.NamespacedName{Namespace: os.Getenv("POD_NAMESPACE"), Name: os.Getenv("POD_NAME")},
	})
	if err := mgr.Add(p.ledger); err != nil {
		return planes{}, fmt.Errorf("manager: add the dispatch ledger: %w", err)
	}
	// Every request the manager makes feeds the ledger (ADR-0020 §4): a
	// verb that finds no responder reads as its serving domain's NoAgent.
	if o, ok := bus.(events.RequestObserver); ok {
		o.ObserveRequests(p.ledger.ObserveRequest)
	}
	// The intake (§4.3, §8.4): the candidate inbox, acked after the owner's
	// pass decides, and the scan intake with its applier (A6.1); both
	// leader-only, binding the durables EnsureTopology created.
	top := o.BusTopology()
	cand, _ := top.Consumer(events.ConsumerIntakeCandidate)
	p.inbox = intake.NewInbox(cand.MaxAckPending)
	// The start gate (the ADR-0025 batch, D3): under resume the intake
	// binds once the loop's start has queued its plan; under full it is
	// open at once.
	p.gate = remediation.NewStartGate()
	// Step 2 of a resumed start (D7, A3): the consumers the gate holds are
	// reset before it opens, so what the last leader held unacknowledged is
	// redelivered at once instead of after its AckWait.
	if jb, ok := bus.(interface{ JetStream() jetstream.JetStream }); ok {
		p.resetConsumers = func(ctx context.Context) error {
			var errs []error
			for _, name := range []string{events.ConsumerIntakeCandidate, events.ConsumerIntakeScan, events.ConsumerTaskEvents} {
				spec, ok := top.Consumer(name)
				if !ok {
					continue
				}
				if err := events.ResetConsumer(ctx, jb.JetStream(), spec.Stream, name); err != nil {
					errs = append(errs, err)
				}
			}
			return errors.Join(errs...)
		}
	}
	if err := mgr.Add(&intake.CandidateConsumer{Bus: bus, Inbox: p.inbox, Topology: top, Gate: p.gate}); err != nil {
		return planes{}, fmt.Errorf("manager: add the candidate intake: %w", err)
	}
	if err := mgr.Add(&intake.ScanConsumer{Bus: bus, Topology: top, Applier: newScanApplier(mgr, bus, o), Gate: p.gate}); err != nil {
		return planes{}, fmt.Errorf("manager: add the scan intake: %w", err)
	}
	// The task-events intake (§8.2): nak and term advisories of every
	// dispatched task into the delivery book, and ack sampling for metrics.
	// Its second net annotates through the DLQ projector the catalog step
	// consumes with (§8.5).
	p.projector = catalogmanager.NewDLQProjector(mgr, bus)
	// A metadata ask the stream gave up on frees its slot in the dispatch
	// ledger at once, ahead of its day-long lapse.
	p.projector.Deps.Release = metadatastage.ReleaseDeadLetters(p.ledger)
	p.book = dispatch.NewDeliveryBook()
	p.tasks = &advisory.Intake{
		Gate: p.gate, Bus: bus, Admin: admin, Book: p.book, Topology: top, Projector: p.projector,
		ByUID: advisory.CacheResolver{Reader: mgr.GetClient()},
	}
	if err := mgr.Add(p.tasks); err != nil {
		return planes{}, fmt.Errorf("manager: add the task-events intake: %w", err)
	}
	// The artwork index (D13): one watch of the bucket, its creation time
	// checked so a re-created bucket reads as no artwork at once, and
	// metadata-only changes (a backfill) reported too.
	p.artwork = objindex.New(bus.ObjectStore(events.BucketArtwork), objindex.WithMetadataChanges())
	if err := mgr.Add(k8s.LeaderOnly(p.artwork.Run)); err != nil {
		return planes{}, fmt.Errorf("manager: add the artwork index: %w", err)
	}
	return p, nil
}

// newScanApplier is the scan intake's applier (ADR-0019 §7.6, A6.1): the
// manager's writes of what a library scan observed, paced by a limiter at
// the remediation loop's bulk rate (--remediation-bulk-writes-per-second).
func newScanApplier(mgr ctrl.Manager, bus events.Bus, o Options) *scanapply.Applier {
	rate := o.RemediationBulkWritesPerSecond
	return &scanapply.Applier{
		Client: mgr.GetClient(), Reader: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Bus: bus,
		Limiter: remediation.NewWriteLimiter(rate, rate), Now: time.Now,
	}
}

// register adds every manager-side component in §3.4.2's fixed order and
// returns their names: catalog, import, index, grab, transcode, caption,
// remediation, livetv (Live TV spec 2026-10-07), then autoscale. The
// admission and intake planes come first: the components that dispatch
// take them.
func register(ctx context.Context, mgr ctrl.Manager, bus events.Bus, o Options, dubIndex *dubs.Index) ([]string, error) {
	p, err := newPlanes(mgr, bus, o)
	if err != nil {
		return nil, err
	}
	p.dubs = dubIndex
	// The object-store maintenance loop (ADR-0020 §5): leader-only, the
	// orphan purge over every object store of the topology on the artwork
	// reaper's cadence and grace.
	if err := mgr.Add(objectStoreMaintenance(bus, mgr.GetClient(), o)); err != nil {
		return nil, fmt.Errorf("manager: add the object-store maintenance loop: %w", err)
	}
	// The poster of the library to Plex (ADR-0027): the remediation step
	// has the loop tell it of each pass that ended well.
	plexPoster, err := newPlexPoster(mgr, o)
	if err != nil {
		return nil, err
	}
	// The Plex users and the server's sharing, through cluster-plex.
	if err := addPlexUsers(mgr, o); err != nil {
		return nil, err
	}
	// The Plex server's settings and libraries (ADR-0032), through
	// cluster-plex's /api/v1/config.
	if err := addPlexServer(mgr, o); err != nil {
		return nil, err
	}
	// The served models (ADR-0035): each Model's engine pod and its state.
	if err := addModels(mgr, bus, o); err != nil {
		return nil, err
	}
	// The recommendation pass, behind the lease.
	if err := addRecommend(mgr, bus, o); err != nil {
		return nil, err
	}
	// The import lists' collections, on the import lists' own cache.
	if err := addListCollections(mgr, bus, o); err != nil {
		return nil, err
	}
	type step struct {
		name string
		add  func() error
	}
	// The loop signals the slim SubtitleProfile reconciler through one Wake
	// (loop spec §2.13): caption registers it, the loop calls Signal.
	wake := subtitleprofile.NewWake(subtitleprofile.WakeDebounce)
	// The downloads stage wakes a DownloadClient's controller when the
	// grabs waiting for or holding its transfer slots change (the usenet
	// fleet, spec 2026-11-27 §13).
	clientWake := downloadclient.NewWake()
	// The transcode admission ledger (loop spec §5.5), built once: the loop
	// observes into it and takes grants from it, transcode-admission
	// rebuilds and passes it, and the slim TranscodeProfile reconciler
	// sizes the pools from it.
	ledger := admission.NewLedger(admission.Options{Slots: o.Slots, Window: o.JobWindow, GraftConcurrency: o.GraftConcurrency})
	steps := []step{
		{"catalog", func() error {
			return catalogmanager.Register(mgr, bus, catalogmanager.Options{
				Library: o.libraryStore,
				Options: o.Options, DLQProjector: p.projector, Artwork: p.artwork,
				Inbox:   p.inbox,
				Backlog: p.backlog,
			})
		}},
		{"import", func() error {
			return importmanager.Register(mgr, bus, importmanager.Options{Options: o.Options, TraktBaseURL: o.TraktBaseURL, Library: o.libraryStore})
		}},
		{"index", func() error {
			return indexermanager.Register(mgr, bus, indexermanager.Options{
				Options:                 o.Options,
				CardigannDefinitionsDir: o.CardigannDefinitionsDir, CardigannBundled: o.CardigannBundled,
				FacadeAPIKeySecret: o.FacadeAPIKeySecret,
			})
		}},
		{"grab", func() error {
			opts := grabOptions(o)
			opts.ClientWake = clientWake
			return grabmanager.Register(mgr, bus, opts)
		}},
		{"transcode", func() error {
			return transcodemanager.Register(mgr, bus, transcodeOptions(o, ledger))
		}},
		{"caption", func() error {
			return captionmanager.Register(mgr, bus, captionmanager.Options{Options: o.Options, ProfileWake: wake})
		}},
		// The MediaFile remediation loop (ADR-0016, loop spec §3.1), after
		// transcode and caption: the only writer of MediaFile status.
		{"remediation", func() error {
			return remediationmanager.Register(mgr, bus, remediationmanager.Options{
				Options: o.Options, DataDir: o.DataDir, Trailers: o.Trailers,
				Concurrency: o.RemediationConcurrency, BulkWritesPerSecond: o.RemediationBulkWritesPerSecond,
				AuditPeriod: o.AuditPeriod, StartMode: o.RemediationStart, StartGate: p.gate, ResetConsumers: p.resetConsumers,
				Library:    o.libraryStore,
				IndexCheck: remediationmanager.StoreIndexCheck(o.libraryStore, libindex.Default, mgr.GetScheme()),
				IOWorkers:  o.RemediationIOWorkers,
				// The planes the item stages admit, settle and wake through
				// (ADR-0019 A3.3; A2's hand-off).
				Dispatch: p.ledger, Inbox: p.inbox, DeliveryWakes: p.tasks.Wakes(), Book: p.book,
				Artwork: p.artwork,
				// The base status.artwork and status.overlay URLs name
				// (ADR-0029 as amended 2026-12-02); "" names none.
				ArtworkPublicURL: os.Getenv(s3blobs.EnvPublicURL),
				// The search planner's (A4.2).
				DonorBudget: p.budget, SearchLivePerMinute: o.SearchLivePerMinute,
				Backlog:             p.backlog,
				Dubs:                p.dubs,
				SubtitleProfileWake: wake.Signal,
				DownloadClientWake:  clientWake.Signal,
				Ledger:              ledger,
				Applies:             o.applies,
				ChildSync:           o.childSync,
				Progress:            remediationmanager.StoreProgress(o.progress),
				Start:               remediationmanager.StoreStart(o.progress, o.libraryStore),
				Triggers:            o.triggers,
				RawSources:          o.rawSources,
				Loop: func(r *remediation.Reconciler) {
					tellPlexPoster(r, plexPoster)
					if o.loopEnd != nil {
						o.loopEnd.Loop(r)
					}
					if o.loop != nil {
						o.loop(r)
					}
				},
				// A standalone graft Job runs on the cpu pool's pod template
				// (loop spec §4.12): the transcode manager's own.
				GraftPool: transcodemanager.PoolConfig(transcodeOptions(o, ledger)),
			})
		}},
		{"livetv", func() error {
			return livetvmanager.Register(mgr, bus, livetvmanager.Options{
				Options:     o.Options,
				BindAddress: o.LiveTVBindAddress, Service: o.LiveTVService,
			})
		}},
		// The autoscale step runs whatever --autoscale says (§9.4): QueueGauge
		// is always added, and with --autoscale=false Register's leader-only
		// pass deletes every HPA a previous release's manager labelled.
		// Enabled, not the presence of the step, is what turns the
		// reconciler, the External Metrics server, CertManager and
		// NamespaceGuard on (W4.74).
		{"autoscale", func() error {
			admin, ok := bus.(events.StreamAdmin)
			if !ok {
				return fmt.Errorf("manager: autoscaling needs a bus that reports consumer state; %T does not", bus)
			}
			return autoscale.Register(ctx, mgr, admin, autoscale.Options{
				Enabled:     o.Autoscale,
				Namespace:   o.Namespace,
				BindAddress: o.ExternalMetricsBindAddress,
				ServiceName: o.ExternalMetricsService,
				SecretName:  o.ExternalMetricsSecret,
				Cache:       p.states,
				Dispatch:    p.ledger,
			})
		}},
	}
	names := make([]string, 0, len(steps))
	for _, s := range steps {
		if err := s.add(); err != nil {
			return nil, fmt.Errorf("manager: register %s: %w", s.name, err)
		}
		names = append(names, s.name)
	}
	return names, nil
}

// objectStoreMaintenance is the manager's object-store maintenance loop
// over o's topology; a bus that is not an ObjectStoreAdmin purges nothing.
// Its audits backfill each store's metadata (ADR-0021 §3): the artwork
// store's is the item keys' (ADR-0019 D13), the fingerprint store's is this
// loop's. Its fill check covers every store, and its one reap is the
// fingerprint store's: the fingerprints no MediaFile's probe hash names.
func objectStoreMaintenance(bus events.Bus, c client.Reader, o Options) *maintenance.ObjectStores {
	m := &maintenance.ObjectStores{
		Topology: o.BusTopology(),
		LastRun:  &lastrun.Mark{KV: bus.KV(events.BucketMaintenance), Key: "object-stores"},
		Stores:   bus.ObjectStore,
	}
	if admin, ok := bus.(events.ObjectStoreAdmin); ok {
		m.Admin = admin
	}
	fingerprints := bus.ObjectStore(events.ObjectStoreFingerprints)
	writtenBy := "manager@" + version.String()
	m.Audits = append(m.Audits, maintenance.Audit{
		Name: events.ObjectStoreFingerprints,
		Run: func(ctx context.Context) (int, error) {
			return fingerprintmeta.BackfillStore(ctx, fingerprints, writtenBy)
		},
	})
	m.Reaps = append(m.Reaps, maintenance.Reap{
		Name: events.ObjectStoreFingerprints,
		Run: func(ctx context.Context, grace time.Duration) (int, error) {
			return fingerprintmeta.ReapStore(ctx, fingerprints, fingerprintReferenced(c), grace, time.Now())
		},
	})
	return m
}

// grabOptions is the grab manager's registration: the engines it renders
// and the runtime they get.
func grabOptions(o Options) grabmanager.Options {
	return grabmanager.Options{
		Options: o.Options, DataDir: o.DataDir,
		ScratchDir: o.EngineScratchDir, EngineImage: o.NativeImage, DataClaimName: o.DataClaim,
		EngineServiceAccount:     o.EngineServiceAccount,
		EngineMemoryLimitTorrent: o.EngineMemoryLimitTorrent, EngineMemoryLimitUsenet: o.EngineMemoryLimitUsenet,
		WorkerPlacement: o.WorkerPlacement, LoggingConfigMap: o.LoggingConfigMap,
	}
}

// transcodeOptions is the transcode manager's registration: its pools, the
// shared admission ledger and the graft slots it sizes. The remediation
// loop renders its graft Jobs from the same options' pool configuration.
func transcodeOptions(o Options, ledger *admission.Ledger) transcodemanager.Options {
	return transcodemanager.Options{
		Options: o.Options, Slots: o.Slots,
		DataDir: o.DataDir, WorkerImage: o.NativeImage, DataClaimName: o.DataClaim,
		IntelRenderGroups: o.IntelRenderGroups, NodeLabelNVIDIA: o.NodeLabelNVIDIA, NodeLabelIntel: o.NodeLabelIntel,
		WorkerPlacement: o.WorkerPlacement, LoggingConfigMap: o.LoggingConfigMap,
		JobWindow: o.JobWindow, GraftConcurrency: o.GraftConcurrency, Ledger: ledger,
		VideoLease: o.VideoTranscodeLease, IntelWorkLease: o.IntelWorkLease,
		Logging: o.Logging, Tracing: o.Tracing,
	}
}
