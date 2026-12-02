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

// Package manager is catalog's manager-side registration (spec §4.2.1):
// every catalog reconciler, the two seeding Bootstraps, the wanted sweep,
// the segment planner, and R9's two cluster singletons -- the
// clustarr.io/replay controllers and the artwork Reaper. Wave 5's
// cmd/manager calls Register under the one lease manager.clustarr.io.
package manager

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/mediactl/clustarr/app/catalog/artwork"
	"github.com/mediactl/clustarr/app/catalog/backlog"
	"github.com/mediactl/clustarr/app/catalog/controller/backlogsearch"
	"github.com/mediactl/clustarr/app/catalog/controller/delayprofile"
	"github.com/mediactl/clustarr/app/catalog/controller/metadataprovider"
	"github.com/mediactl/clustarr/app/catalog/controller/metadatarefresh"
	"github.com/mediactl/clustarr/app/catalog/controller/overlayprofile"
	"github.com/mediactl/clustarr/app/catalog/controller/plexitems"
	"github.com/mediactl/clustarr/app/catalog/controller/qualityprofile"
	"github.com/mediactl/clustarr/app/catalog/controller/rootfolder"
	searchctl "github.com/mediactl/clustarr/app/catalog/controller/search"
	"github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/app/catalog/history/replay"
	"github.com/mediactl/clustarr/app/catalog/identity"
	"github.com/mediactl/clustarr/app/catalog/segmentplan"
	historyworker "github.com/mediactl/clustarr/app/catalog/worker/history"
	"github.com/mediactl/clustarr/app/intake"
	"github.com/mediactl/clustarr/app/remediation/dlindex"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/objindex"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	pkgplexitems "github.com/mediactl/clustarr/pkg/plexitems"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
)

// Options is what the catalog manager registration takes: the namespace
// metadataprovider.Bootstrap seeds into and --watch-namespace for the
// wanted sweep, both from the embedded k8s.Options.
type Options struct {
	k8s.Options
	// Library, when set, feeds history replay and metadata refresh from the
	// library kinds' change feeds (the ADR-0025 batch, E3).
	Library *library.Store
	// DLQProjector is the manager's one DLQ projector, which cmd/manager
	// shares with its advisory intake (the second net, ADR-0019 §8.5); nil
	// builds one (NewDLQProjector).
	DLQProjector *historyworker.DLQProjector
	// Artwork is the manager's objindex over clustarr-artwork (ADR-0019
	// §7.1, D13). Nothing in the catalog manager reads it since the Artist
	// and the Author became remediation-loop item keys (2026-11-10 design
	// D2): the loop's metadata and artwork stages take the index through
	// app/remediation/manager.Options.Artwork. Kept so cmd/manager's call
	// keeps compiling until it drops the field.
	Artwork *objindex.Index
	// Backlog is the grant book the BacklogSearch controller grants into
	// and wakes through (backlog search design); nil registers no
	// BacklogSearch controller.
	Backlog *backlog.Book
	// Inbox is the candidate inbox, which the Search controller asks how
	// an owner settled a pick.
	Inbox *intake.Inbox
	// PlexItemsURL, when set, is the API of the Plex deployment the manager
	// tells what Plex holds of a Movie and a Series that no metadata agent
	// can set (ADR-0027), and PlexTokenSecret the Secret in Namespace whose
	// "token" key is the Plex token that API checks.
	PlexItemsURL    string
	PlexTokenSecret string
}

// Register adds every catalog reconciler and manager-side runnable.
func Register(mgr ctrl.Manager, bus events.Bus, o Options) error {
	if bus == nil {
		return errors.New("catalog manager: Register needs the bus")
	}
	if err := registerControllers(mgr, bus, o); err != nil {
		return err
	}
	if err := registerHistory(mgr, bus, o.DLQProjector); err != nil {
		return err
	}
	if err := registerRowIndexes(mgr); err != nil {
		return err
	}
	if err := registerPlexItems(mgr, o); err != nil {
		return err
	}
	return registerReplay(mgr, bus, o.Library)
}

// plexItemsSource names the manager's set of items at the receiver: a
// replace forgets only what this source told.
const plexItemsSource = "clustarr"

// plexTokenKey is the key of the Plex token in PlexTokenSecret, as
// cluster-plex writes it.
const plexTokenKey = "token"

// registerPlexItems adds the push of item documents to Plex (ADR-0027):
// the Movie and the Series controller over one Pusher, under the manager's
// lease. Without a URL nothing is told. The token is read from its Secret
// at each push, uncached, so a token cluster-plex rotates is the next
// push's.
func registerPlexItems(mgr ctrl.Manager, o Options) error {
	if o.PlexItemsURL == "" {
		return nil
	}
	if o.PlexTokenSecret == "" {
		return errors.New("catalog: the Plex items push needs the Plex token's Secret (--plex-token-secret)")
	}
	secrets := mgr.GetAPIReader()
	key := types.NamespacedName{Namespace: o.Namespace, Name: o.PlexTokenSecret}
	receiver := &pkgplexitems.Client{
		BaseURL: o.PlexItemsURL, Source: plexItemsSource,
		Token: func(ctx context.Context) (string, error) {
			var s corev1.Secret
			if err := secrets.Get(ctx, key, &s); err != nil {
				return "", fmt.Errorf("the Plex token Secret %s: %w", key, err)
			}
			token := strings.TrimSpace(string(s.Data[plexTokenKey]))
			if token == "" {
				return "", fmt.Errorf("the Plex token Secret %s has no %q", key, plexTokenKey)
			}
			return token, nil
		},
	}
	if err := plexitems.Setup(mgr, &plexitems.Pusher{Reader: mgr.GetClient(), Namespace: o.Namespace, Receiver: receiver, Now: time.Now}); err != nil {
		return fmt.Errorf("catalog: plex items: %w", err)
	}
	return nil
}

// NewDLQProjector is the manager's DLQ projector: recorder
// clustarr-dlq-projector, the manager's client, and the DLQ reader on a
// JetStream bus (none on membus, which leaves the sequence out).
func NewDLQProjector(mgr ctrl.Manager, bus events.Bus) *historyworker.DLQProjector {
	reader, _ := history.DLQReaderFor(bus)
	c := mgr.GetClient()
	return historyworker.NewDLQProjector(historyworker.DLQDeps{
		Client: c, Recorder: mgr.GetEventRecorder("clustarr-dlq-projector"), DLQ: reader,
		// A Download-keyed dead letter resolves to the owner holding the
		// entry (ADR-0019 §8.5).
		Owners: func(ctx context.Context, namespace, idOrUID string) (schema.ItemRef, bool) {
			o, ok, err := dlindex.OwnerOf(ctx, c, namespace, idOrUID)
			return o, ok && err == nil
		},
	})
}

// registerHistory registers the history sink (catalog-history, recorder
// catalog-history) and the DLQ projector (clustarr-dlq-projector)
// leader-only (ADR-0019 §7.7, §8.1, §8.5): they moved out of the agent's
// events domain, same durables, field manager and recorders (R7), and a new
// leader binds the same durables, so whatever the old one had not acked is
// redelivered.
func registerHistory(mgr ctrl.Manager, bus events.Bus, proj *historyworker.DLQProjector) error {
	sink := historyworker.NewSink(historyworker.SinkDeps{Recorder: mgr.GetEventRecorder("catalog-history")})
	if err := sink.SetupLeaderOnly(mgr, bus); err != nil {
		return fmt.Errorf("catalog: history sink: %w", err)
	}
	if proj == nil {
		proj = NewDLQProjector(mgr, bus)
	}
	if err := proj.SetupLeaderOnly(mgr, bus); err != nil {
		return fmt.Errorf("catalog: dlq projector: %w", err)
	}
	return nil
}

// registerReplay registers the clustarr.io/replay handler (design §5) behind
// the lease (R9): a metadata-only controller per annotatable kind that reads
// a dead letter back off CLUSTARR_DLQ and republishes it. Without a
// JetStream DLQ reader nothing is registered.
// registerRowIndexes registers the agents' indexes of library kinds
// (identity.RowIndexes: the RSS matcher's and the search worker's): an agent
// lists by them from the kinds' index tables, whose rows the leader's
// indexer keeps with the extractors the manager registers.
func registerRowIndexes(mgr ctrl.Manager) error {
	for _, fi := range identity.RowIndexes() {
		if err := mgr.GetFieldIndexer().IndexField(context.Background(), fi.Object, fi.Name, fi.Extract); err != nil {
			return fmt.Errorf("catalog: the agents' index %s: %w", fi.Name, err)
		}
	}
	return nil
}

func registerReplay(mgr ctrl.Manager, bus events.Bus, lib *library.Store) error {
	// The replay index is the manager's whatever its bus: every manager
	// keeps the same index rows (the extractors' golden), a bus with no
	// dead-letter reader (membus) included.
	if err := replay.RegisterIndexes(context.Background(), mgr.GetFieldIndexer()); err != nil {
		return fmt.Errorf("catalog: dlq replay: %w", err)
	}
	reader, replayable := history.DLQReaderFor(bus)
	if !replayable {
		return nil
	}
	if err := replay.NewReplayer(replay.ReplayDeps{
		Client: mgr.GetClient(), Bus: bus, DLQ: reader, Recorder: mgr.GetEventRecorder("clustarr-replay"), Library: lib,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("catalog: dlq replay: %w", err)
	}
	return nil
}

// metadataProbeClient is the outbound client the MetadataProvider reconciler
// probes with: a named value, not http.DefaultClient, so a misbehaving
// provider cannot hang a reconcile for the manager's whole
// ReconciliationTimeout.
var metadataProbeClient = &http.Client{Timeout: metadataProbeTimeout}

// metadataProbeTimeout bounds one MetadataProvider credential probe.
const metadataProbeTimeout = 30 * time.Second

// registerControllers registers every catalog reconciler (§6.1, §16 M1 and M6),
// plus the wantedcron sweep, which is a manager.Runnable rather than a
// reconciler because it reconciles nothing -- only a clock. Every catalog
// item kind -- Movie, Series, Episode, Artist, Album, Author, Book,
// Audiobook, Comic and Issue -- is the remediation loop's item key
// (app/remediation/manager, loop spec §3.12), not a controller here.
//
// The seven non-video reconcilers (plan tasks G2-2 and G2-3 built them, G2-5
// wires them) sat in their own packages, tested and registered nowhere, until
// this function named them: every Artist, Album, Author, Book, Audiobook,
// Comic and Issue a user created was accepted by the apiserver and then
// never reconciled -- no metadata task, no fan-out, no phase -- with nothing
// in the logs to say so. Each has since moved to the loop (ADR-0019 A3.2,
// then the 2026-11-10 design D2 for Artist and Author).
//
// The importer, importlist and importexclusion controllers are NOT here:
// amendment §A1.2/§A1.3 moved them to import, whose run.go registers them.
// Building them here would break the MediaFile single-writer split (import
// owns what it observed, catalog owns what it decided).
//
// One recorder convention: every reconciler here takes a
// k8s.io/client-go/tools/events.EventRecorder from mgr.GetEventRecorder, and
// that writes events.k8s.io/v1 -- the API §13 asks for. The deprecated
// mgr.GetEventRecorderFor, which returns a
// k8s.io/client-go/tools/record.EventRecorder and writes core/v1 Events, is
// gone from this tree, so no package needs a groups="" events rule and the
// generated Role grants events only in events.k8s.io.
//
// One core-group events rule survives and must: controller-runtime's own
// leader election still calls GetEventRecorderFor internally
// (pkg/leaderelection/leader_election.go) and writes core/v1 Events for
// acquire/renew. That rule lives in the hand-written leader-election Role
// (config/rbac/leader_election_role.yaml and the chart's copy), not in the
// marker-generated manager ClusterRole, so deleting it because "nothing
// writes core events any more" would break leader election.
//
// The tree arrived at one convention the hard way, and the lesson outlives
// the split. Until Task C12a the wave 1 controllers (movie, series, episode,
// mediafile, search, and import's rootfolderschedule) declared
// events.k8s.io while still writing core/v1 through the deprecated recorder,
// so the generated Role granted a group nobody wrote and omitted the one they
// did: on a real cluster every one of their events would have been denied,
// and no envtest could see it, because envtest does not enforce RBAC. C12a
// made the markers honest by moving them back to ""; this task moved the
// recorders instead, and moved each marker in the same commit. The rule that
// falls out of both: the RBAC marker and the recorder type are one change. A
// marker that disagrees with the recorder beside it passes every test in this
// repo and fails only in production.
func registerControllers(mgr ctrl.Manager, bus events.Bus, o Options) error {
	c := mgr.GetClient()

	// The Series is the remediation loop's item key now (ADR-0019 A3.2,
	// app/remediation/manager), as are the Movie, Episode and every
	// non-video item: Album, Book, Audiobook, Issue, Comic and, since the
	// 2026-11-10 design (D2), Artist and Author, whose standalone
	// reconcilers registered here until then.

	if err := rootfolder.NewReconciler(c, mgr.GetEventRecorder("rootfolder")).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("catalog: rootfolder: %w", err)
	}

	cat := catalogue.LoadedCatalogue()
	if err := qualityprofile.NewReconciler(c, cat,
		mgr.GetEventRecorder("qualityprofile")).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("catalog: qualityprofile: %w", err)
	}

	// The 13 built-in TRaSH profiles. Without this the reconciler has nothing
	// to reconcile on a fresh cluster: every Movie's and Series'
	// spec.qualityProfileRef resolves to "not found", so the grab Sink and the
	// RSS matcher both refuse every release and the whole decision path is
	// inert while looking healthy. Leader-elected by its own
	// NeedLeaderElection -- seeding is a cluster singleton, not per replica.
	if err := mgr.Add(&qualityprofile.Bootstrap{Client: c, Catalogue: cat}); err != nil {
		return fmt.Errorf("catalog: qualityprofile bootstrap: %w", err)
	}

	if err := delayprofile.NewReconciler(c, mgr.GetEventRecorder("delayprofile")).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("catalog: delayprofile: %w", err)
	}

	if err := metadataprovider.NewReconciler(c, mgr.GetEventRecorder("metadataprovider"),
		metadataProbeClient).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("catalog: metadataprovider: %w", err)
	}

	// The providers that need no key (MusicBrainz, Open Library, Cover Art
	// Archive and the rest), so music, book and anime metadata work on a
	// fresh install. Create-only; leader-elected like the profile seed.
	if err := mgr.Add(&metadataprovider.Bootstrap{Client: c, Namespace: o.Namespace}); err != nil {
		return fmt.Errorf("catalog: metadataprovider bootstrap: %w", err)
	}

	// The Search controller incorporates the search agent's answers and
	// sends picks to their owners as candidates (ADR-0019 §7.4, §6.6); the
	// candidate inbox tells it how an owner settled one.
	sr := searchctl.NewReconciler(c, bus, mgr.GetEventRecorder("search"))
	sr.Inbox = o.Inbox
	if err := sr.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("catalog: search: %w", err)
	}

	// Spec §C.4: which items each OverlayProfile badges, and the render
	// tasks a selection change calls for. The renderer they reach is the
	// catalog agent domain's (app/catalog/agent/catalog).
	if err := (&overlayprofile.Reconciler{Client: c, Bus: bus}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("catalog: overlayprofile: %w", err)
	}

	// The operator's forced metadata refresh (clustarr.io/refresh-metadata):
	// one metadata-only controller per kind with metadata of its own, beside
	// the reconcilers that publish the scheduled refreshes.
	if err := metadatarefresh.NewRefresher(metadatarefresh.RefreshDeps{
		Client: c, Bus: bus, Recorder: mgr.GetEventRecorder("metadata-refresh"), Library: o.Library,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("catalog: metadata refresh: %w", err)
	}

	// The BacklogSearch controller (backlog search design): a few live
	// searches of the namespace's backlog a cycle, granted in the leader's
	// book, which the search stage reads.
	if o.Backlog != nil {
		if err := (&backlogsearch.Reconciler{Client: c, Book: o.Backlog, Library: o.Library}).SetupWithManager(mgr); err != nil {
			return fmt.Errorf("catalog: backlogsearch: %w", err)
		}
	}

	// R9 (spec §5.13): the orphan sweep is a cluster singleton behind this
	// role's lease. It used to run in the metadata gateway's process, which
	// is pinned to one replica by its Deployment, not by a lease. The
	// 30-minute grace (artwork.DefaultReapGrace) covers the gateway's Puts
	// from another process.
	//
	// It purges no chunks itself (no Admin): the manager's maintenance loop
	// (app/maintenance.ObjectStores) purges the orphaned chunks of every
	// object store of the topology, this bucket included, on this
	// reaper's cadence and grace (ADR-0020 §5). Its status audit retired
	// with ADR-0019 A5.2: the item keys render status.artwork and
	// status.overlay from the bucket and repair what is missing on every
	// pass.
	// The delete is the event (the ADR-0025 batch, E7): the custom
	// resources' from their informers and a start check, the library
	// kinds' from their change feeds, each held through its grace.
	reaper := &artwork.Reaper{
		Store:     bus.ObjectStore(events.BucketArtwork),
		Client:    mgr.GetAPIReader(),
		Cache:     c,
		Informers: mgr.GetCache(),
	}
	if o.Library != nil {
		reaper.Library, reaper.Positions = o.Library, &readwrite.Progress{DB: o.Library.DB()}
	}
	if err := mgr.Add(reaper); err != nil {
		return fmt.Errorf("catalog: add the artwork reaper: %w", err)
	}

	// The segment analysis planner reads a season's episodes and files
	// through this role's cache and its field indexes (segmentplan.Planner).
	if err := mgr.Add(k8s.EveryReplica(func(ctx context.Context) error {
		stop, err := segmentplan.Setup(ctx, segmentplan.Options{Bus: bus, Reader: c})
		if err != nil {
			return fmt.Errorf("catalog: segment planner: %w", err)
		}
		defer stop()
		<-ctx.Done()
		return nil
	})); err != nil {
		return fmt.Errorf("catalog: add the segment planner: %w", err)
	}

	// The clustarr-segments records (loop spec §4.11): the bucket's TTL is
	// 0, so a file's record is deleted here, behind the lease, at the file's
	// delete from the MediaFiles' change feed (the ADR-0025 batch, E7). Its
	// first start's whole sweep reads mfindex.UID, which the remediation
	// step registers in this same manager.
	if o.Library != nil {
		sweeper := &segmentplan.Sweeper{KV: bus.KV(events.BucketSegments), Reader: c,
			Library: o.Library, Positions: &readwrite.Progress{DB: o.Library.DB()}}
		if err := mgr.Add(k8s.LeaderOnly(sweeper.Run)); err != nil {
			return fmt.Errorf("catalog: segments sweeper: %w", err)
		}
	}

	return nil
}
