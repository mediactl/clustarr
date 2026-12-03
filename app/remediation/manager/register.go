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

// Package manager is the remediation loop's manager-side registration (split
// spec §4.2.1's contract; loop spec §3.1): the loop, its indexes, its
// planners and actuators, under the manager's one lease.
package manager

import (
	"context"
	"errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/types"
	k8sevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	catalogartwork "github.com/mediactl/clustarr/app/catalog/artwork"
	"github.com/mediactl/clustarr/app/catalog/backlog"
	"github.com/mediactl/clustarr/app/catalog/controller/itempass"
	"github.com/mediactl/clustarr/app/catalog/controller/mediafile"
	"github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/app/catalog/history/replay"
	"github.com/mediactl/clustarr/app/catalog/searchplan"
	"github.com/mediactl/clustarr/app/dispatch"
	"github.com/mediactl/clustarr/app/import/mediafilespec/specwrite"
	"github.com/mediactl/clustarr/app/intake"
	"github.com/mediactl/clustarr/app/remediation"
	artworkstage "github.com/mediactl/clustarr/app/remediation/artwork"
	"github.com/mediactl/clustarr/app/remediation/childsync"
	"github.com/mediactl/clustarr/app/remediation/downloads"
	grabstage "github.com/mediactl/clustarr/app/remediation/grab"
	"github.com/mediactl/clustarr/app/remediation/graft"
	imagesetstage "github.com/mediactl/clustarr/app/remediation/imageset"
	markersplanner "github.com/mediactl/clustarr/app/remediation/markers"
	metadatastage "github.com/mediactl/clustarr/app/remediation/metadata"
	"github.com/mediactl/clustarr/app/remediation/naming"
	nfostage "github.com/mediactl/clustarr/app/remediation/nfo"
	"github.com/mediactl/clustarr/app/remediation/probe"
	"github.com/mediactl/clustarr/app/remediation/rename"
	replayactuator "github.com/mediactl/clustarr/app/remediation/replay"
	searchstage "github.com/mediactl/clustarr/app/remediation/search"
	"github.com/mediactl/clustarr/app/remediation/subtitles"
	trailersstage "github.com/mediactl/clustarr/app/remediation/trailers"
	"github.com/mediactl/clustarr/app/remediation/transcode"
	"github.com/mediactl/clustarr/app/transcode/admission"
	"github.com/mediactl/clustarr/app/transcode/controller/pool"
	"github.com/mediactl/clustarr/app/transcode/task"
	"github.com/mediactl/clustarr/app/transcode/transcodeplan"
	"github.com/mediactl/clustarr/pkg/dubs"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/objindex"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/probestore"
	"github.com/mediactl/clustarr/pkg/records"
	"github.com/mediactl/clustarr/pkg/subtitlestore"
)

// Options is what the loop's registration takes.
type Options struct {
	k8s.Options
	// Trailers registers the trailers stage and the removal of gone items'
	// trailers (--trailers): set where the trailers agent runs, since a
	// look asked of no agent is a task nobody takes.
	Trailers bool
	// Progress, when set, is told what the loop does that a start needs to
	// know (the store's writer through StoreProgress): each pass's due
	// time, the keys owed, the cursors. Nil records nothing.
	Progress remediation.ProgressWriter
	// Start, when set with Progress, is what the last manager recorded
	// (StoreStart): the loop reckons a resumable start from it and holds
	// the start-up pass against that.
	Start remediation.StartReader
	// AuditPeriod is the pacer's audit period (--audit-period); zero is
	// remediation.DefaultAuditPeriod.
	AuditPeriod time.Duration
	// StartMode is how the start finds its work (--remediation-start, D1).
	StartMode remediation.StartMode
	// Library, when set, feeds the loop's library kinds from their change
	// feeds in place of informers (E2).
	Library *library.Store
	// StartGate is the start gate shared with the intake (D3); nil is the
	// loop's own. ResetConsumers resets the consumers it holds (D7).
	StartGate      *remediation.StartGate
	ResetConsumers func(context.Context) error
	// IndexCheck holds an audit pass's object to its index rows (C4).
	IndexCheck remediation.IndexChecker
	// Triggers, when set, is told the loop's registered trigger names once
	// its sources are set up (remediation.Reconciler.TriggerNames): the
	// guard test's seam.
	Triggers func([]string)
	// RawSources, when set, is told which of them are raw sources
	// (remediation.Reconciler.RawSourceNames): the same test's.
	RawSources func([]string)
	// Loop, when set, is handed the loop once it is set up (a test's: the
	// sources a replay dry-runs, and the dry run itself).
	Loop func(*remediation.Reconciler)
	// Applies remembers what the catalog apply last left on each item
	// (itemstatus.Apply sends none that would change nothing); nil is a
	// memory that lives as long as the process.
	Applies itempass.Applies
	// ChildSync keeps the containers' child fan-out memo beyond the process
	// (ChildSyncStore over the library store); nil keeps it in the process
	// alone, and each container asks the metadata gateway for its list
	// once per process.
	ChildSync           childsync.Store
	DataDir             string
	Concurrency         int // --remediation-concurrency
	BulkWritesPerSecond int // --remediation-bulk-writes-per-second
	IOWorkers           int // --remediation-io-workers

	// The manager's admission and intake planes (ADR-0019 §5.4, §8.1),
	// handed to the item stages (A3.3): the dispatch ledger, the candidate
	// inbox, the advisory intake's wakes and its delivery book. nil leaves
	// the item path without stages' admission, S30 or delivery wakes.
	Dispatch      *dispatch.Ledger
	Inbox         *intake.Inbox
	DeliveryWakes <-chan history.Target
	Book          *dispatch.DeliveryBook

	// Artwork is the manager's objindex over clustarr-artwork (ADR-0019
	// §7.1-§7.2, D13): the metadata stage renders status.artwork from it,
	// the artwork stages plan fetches and overlays against it, and its
	// changes wake the items (S26). Nil runs no artwork stage and keeps
	// every stored status.artwork.
	Artwork *objindex.Index
	// ArtworkPublicURL is the base the object store's public route serves
	// the artwork bucket under (CLUSTARR_S3_PUBLIC_URL, ADR-0029 as
	// amended 2026-12-02): status.artwork's and status.overlay's renditions
	// carry URLs under it. "" carries none, and readers ask the ui's /art.
	ArtworkPublicURL string
	// Dubs is the process's MAL-Dubs index, whose changes wake the anime
	// they move.
	Dubs                *dubs.Index
	DonorBudget         *searchplan.DonorBudget
	SearchLivePerMinute int
	// Backlog is the BacklogSearch controller's grant book: the search
	// stage reads and spends its grants, and its wakes enqueue the granted
	// keys. Nil grants and wakes nothing.
	Backlog *backlog.Book

	// Clock is the loop's pass clock; nil is time.Now (§5.17's fake-clock
	// envtests drive View.Now through it).
	Clock func() time.Time

	// Ledger is the transcode admission ledger the loop shares with
	// transcode-admission (loop spec §5.5): internal/cli/manager builds it
	// once and hands both the same one. Required.
	Ledger *admission.Ledger

	// SubtitleProfileWake is the slim SubtitleProfile reconciler's
	// subtitleProfileWake (loop spec §2.13): the loop calls it when a file's
	// subtitles profile or phase changes. internal/cli/manager hands the
	// caption manager the same Wake.
	SubtitleProfileWake func()
	// DownloadClientWake wakes a DownloadClient's controller (namespace,
	// name) when the grabs waiting for or holding its engines' transfer
	// slots change (downloads.Options.ClientWake); internal/cli/manager
	// passes the grab controller's Wake. nil wakes nothing.
	DownloadClientWake func(namespace, name string)

	// GraftPool is the cpu pool's pod template a standalone graft Job runs
	// on (loop spec §4.12): the transcode manager's pool configuration
	// (transcodemanager.PoolConfig), so a graft pod is the pool pod's twin.
	GraftPool pool.Config
}

// Deps is what Planners, Actuators and Stages build from.
type Deps struct {
	Env     *remediation.Env
	Options Options
	// Manager is the controller manager, for the stages that need its
	// clients and recorders.
	Manager ctrl.Manager
	// CaptionBacklog is §6.4.6's gate the subtitles planner reads; nil
	// keeps every scheduled subtitle dispatch waiting.
	CaptionBacklog *remediation.CaptionBacklog
}

// Register adds the loop, its indexes and its sources: the file path's
// planners and actuators, and the item path's six item kinds (§3.12).
func Register(mgr ctrl.Manager, bus events.Bus, o Options) error {
	if bus == nil {
		return errors.New("remediation manager: Register needs the bus")
	}
	if o.Ledger == nil {
		return errors.New("remediation manager: Register needs the transcode admission ledger transcode-admission shares")
	}
	if err := remediation.RegisterIndexes(context.Background(), mgr.GetFieldIndexer()); err != nil {
		return fmt.Errorf("remediation: indexes: %w", err)
	}
	rates := records.DefaultRates()
	if o.SearchLivePerMinute > 0 {
		rates[records.PaceSearch] = o.SearchLivePerMinute
	}
	// One clock for the loop and what paces it: a test that moves the
	// pass's moment moves the pacer and the backlog gate with it.
	clock := o.Clock
	if clock == nil {
		clock = time.Now
	}
	env := &remediation.Env{
		Reader: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Bus: bus,
		IO:    remediation.NewIOExecutor(max(o.IOWorkers, 1)),
		Pacer: records.NewPacer(rates, clock), DataDir: o.DataDir,
		StartMode: o.StartMode, StartGate: o.StartGate,
	}
	if o.Dispatch != nil {
		// catalog-search-normal's outstanding searches, rebuilt from the
		// items' searchDispatch after a leader change (A4.2 step 4).
		o.Dispatch.Register(searchstage.LedgerSource{})
		// catalog-search-high's outstanding season tasks, rebuilt from
		// every Series' seasonSearch.dispatch (Wave S).
		o.Dispatch.Register(searchstage.SeasonLedgerSource{})
		// The metadata asks on record (status.metadataDispatch), whose
		// slots still lapse.
		o.Dispatch.Register(metadatastage.LedgerSource{})
	}
	admin, ok := bus.(events.StreamAdmin)
	if !ok {
		return errors.New("remediation: the subtitle backlog gate needs a bus with a StreamAdmin")
	}
	if o.Trailers {
		// A deleted item is passed by no stage: its trailer is found gone
		// by comparing the records with the library, once an hour.
		if err := mgr.Add(&trailersstage.Forgetter{Reader: mgr.GetClient(), Bus: bus, Namespace: o.Namespace, Now: clock}); err != nil {
			return fmt.Errorf("remediation: trailers of gone items: %w", err)
		}
	}
	backlog := remediation.NewCaptionBacklog(admin, clock)
	if err := mgr.Add(backlog); err != nil {
		return fmt.Errorf("remediation: subtitle backlog gate: %w", err)
	}
	d := Deps{Env: env, Options: o, Manager: mgr, CaptionBacklog: backlog}
	r, err := remediation.NewReconciler(mgr.GetClient(), env, mgr.GetEventRecorder(remediation.ControllerName),
		remediation.Config{Concurrency: o.Concurrency, BulkWritesPerSecond: o.BulkWritesPerSecond},
		Planners(d), Actuators(mgr, d)...)
	if err != nil {
		return err
	}
	r.SubtitleProfileWake = o.SubtitleProfileWake
	r.Ledger = o.Ledger
	if o.Clock != nil {
		r.Clock = o.Clock
	}
	// The memory of what the catalog apply last left on each item: the
	// manager's, kept in the library store (ADR-0025, part 5), else one that
	// lives as long as this process.
	var applies itempass.Applies = remediation.NewApplyMemo()
	if o.Applies != nil {
		applies = o.Applies
	}
	// mgr.GetEventRecorder returns controller-runtime's recorder.EventRecorder,
	// which embeds the events.k8s.io EventRecorder the item reconcilers hold.
	recorder := func(name string) k8sevents.EventRecorder { return mgr.GetEventRecorder(name) }
	r.Items = remediation.ItemReconciler{
		Items:    Items(mgr.GetClient(), mgr.GetScheme(), recorder, bus, env, o.ChildSync),
		Stages:   Stages(d),
		Env:      env,
		Dispatch: o.Dispatch, Book: o.Book, Inbox: o.Inbox, DeliveryWakes: o.DeliveryWakes,
		BacklogWakes: o.Backlog.Wakes(),
		Backlog:      o.Backlog,
		Dubs:         o.Dubs,
		Client:       mgr.GetClient(),
		Recorder:     recorder,
		// An item apply that would change nothing is not sent.
		Applies: applies,
		// The import materialisation's MediaFile spec writer (A3.8): the
		// manager-only specwrite, under import-worker.
		SpecWriter: specWriter,
	}
	r.Progress, r.Start, r.AuditPeriod, r.IndexCheck = o.Progress, o.Start, o.AuditPeriod, o.IndexCheck
	r.ResetConsumers = o.ResetConsumers
	r.Library = o.Library
	if o.Book != nil {
		// The loop's passes render the delivery book into status: an
		// advisory it recorded is acked once its object's pass has (D6).
		kinds := []string{string(remediation.KindMediaFile)}
		for _, k := range remediation.ItemKeyKinds() {
			kinds = append(kinds, string(k))
		}
		o.Book.SettleKinds(kinds...)
		r.OnPassed = func(k remediation.Key, began time.Time) { o.Book.Passed(string(k.Kind), k.Namespace, k.Name, began) }
	}
	if err := r.SetupWithManager(mgr); err != nil {
		return err
	}
	if o.Triggers != nil {
		o.Triggers(r.TriggerNames())
	}
	if o.RawSources != nil {
		o.RawSources(r.RawSourceNames())
	}
	if o.Loop != nil {
		o.Loop(r)
	}
	return nil
}

// specWriter applies a placed file's MediaFile spec through
// specwrite.ApplyFacts, the one render of import-worker's set.
func specWriter(ctx context.Context, c client.Client, e remediation.ApplyMediaFileSpec) error {
	_, err := specwrite.ApplyFacts(ctx, c, e.Namespace, e.Name, e.RV, e.Ref, e.Path, e.SizeBytes, e.ModTime, e.Frozen)
	return err
}

// Stages is every item stage the loop runs around the kinds' rollups
// (ADR-0019 A3.3, ruling R5): A3.5 adds the downloads stage, A4 grab and
// search, A5 metadata, artwork and overlay. The loop orders them by
// remediation.StageOrder.
func Stages(d Deps) []remediation.ItemStage {
	if d.Manager == nil {
		return nil
	}
	recorder := func(name string) k8sevents.EventRecorder { return d.Manager.GetEventRecorder(name) }
	stages := []remediation.ItemStage{
		// The grab decision is the owner key's (ADR-0019 §6.6, A4.1).
		grabstage.New(grabstage.Options{Reader: d.Manager.GetClient(), Bus: d.Env.Bus, Inbox: d.Options.Inbox}),
		downloads.New(downloads.Options{
			Reader: d.Manager.GetClient(), APIReader: d.Manager.GetAPIReader(), Bus: d.Env.Bus,
			Dispatch: d.Options.Dispatch, Book: d.Options.Book, Recorder: recorder,
			ClientWake: d.Options.DownloadClientWake,
		}),
		// The search planner (ADR-0019 §7.3, A4.2).
		searchstage.New(searchstage.Options{
			Reader: d.Manager.GetClient(), Bus: d.Env.Bus,
			Dispatch: d.Options.Dispatch, Book: d.Options.Book, Budget: d.Options.DonorBudget,
			Backlog: d.Options.Backlog,
		}),
	}
	meta := metadatastage.Options{Bus: d.Env.Bus}
	if idx := d.Options.Artwork; idx != nil {
		meta.Artwork = func(obj client.Object) ([]catalogv1alpha1.ArtworkEntry, bool) {
			return catalogartwork.Entries(idx, obj, d.Options.ArtworkPublicURL)
		}
	}
	stages = append(stages, metadatastage.New(meta))
	// The image-set stage (spec 2026-10-22): MediUX's choice into
	// status.imageSet, through the metadata agent.
	stages = append(stages, imagesetstage.New(imagesetstage.Options{
		Reader: d.Manager.GetClient(), Bus: d.Env.Bus, Dispatch: d.Options.Dispatch,
	}))
	if d.Options.Artwork != nil {
		art := artworkstage.Options{Bus: d.Env.Bus, Index: d.Options.Artwork, Dispatch: d.Options.Dispatch, PublicURL: d.Options.ArtworkPublicURL}
		stages = append(stages, artworkstage.New(art), artworkstage.NewOverlay(art))
	}
	// The nfo stage (2026-11-10 design §8.2): an album's or audiobook's
	// artist.nfo/album.nfo and images, written by the import agent.
	stages = append(stages, nfostage.New(nfostage.Options{
		Reader: d.Manager.GetClient(), Bus: d.Env.Bus, Dispatch: d.Options.Dispatch,
	}))
	// The trailers stage (ADR-0028, the data service design §7.2): the
	// look a Movie or Series is owed, handed to the trailers agent with
	// what it reads of the item.
	if d.Options.Trailers {
		stages = append(stages, trailersstage.New(trailersstage.Options{
			Reader: d.Manager.GetClient(), Bus: d.Env.Bus, Dispatch: d.Options.Dispatch,
		}))
	}
	return stages
}

// Planners is every planner the loop binds; the loop sorts them by Order.
func Planners(d Deps) []remediation.Bound {
	probes := probestore.New(d.Env.Bus, probestore.WithErrors(func(op string) {
		metrics.RecordErrorsTotal.WithLabelValues("probe", op).Inc()
	}))
	subs := subtitles.Options{Bus: d.Env.Bus, Store: subtitlestore.New(d.Env.Bus, ""), DataDir: d.Env.DataDir}
	if d.CaptionBacklog != nil {
		subs.BacklogOpen = d.CaptionBacklog.Open
	}
	return []remediation.Bound{
		remediation.Bind[mediafile.ProbeInput](probe.New(probe.Options{Bus: d.Env.Bus, Probes: probes})),
		// The transcode planner (loop spec §5.8-§5.11).
		remediation.Bind[transcode.In](transcode.New(transcodeOptions(d))),
		// The graft planner (loop spec §4.12, §5.13): after transcode, whose
		// dispatch decides a join.
		remediation.Bind[graft.In](graft.New(d.Env.Bus, graft.Options{Pool: d.Options.GraftPool, Ledger: graftLedger(d)})),
		remediation.Bind[naming.Input](naming.New(naming.Options{})),
		// The subtitles planner (loop spec §6.4); its adapter is also the
		// Withdrawer of the withdrawals it emits.
		remediation.Bind[subtitles.In](subtitles.New(subs)),
		remediation.Bind[markersplanner.Input](markersplanner.New(markersplanner.Options{Bus: d.Env.Bus})),
	}
}

// Actuators is every actuator; the loop orders them, replay before rename
// (§3.4 step 10). Replay needs a bus that reads dead letters back.
func Actuators(mgr ctrl.Manager, d Deps) []remediation.Actuator {
	acts := []remediation.Actuator{rename.New(rename.Options{Recorder: mgr.GetEventRecorder("rename")})}
	if reader, ok := history.DLQReaderFor(d.Env.Bus); ok {
		acts = append(acts, replayactuator.New(replay.NewReplayer(replay.ReplayDeps{
			Client: mgr.GetClient(), Bus: d.Env.Bus, DLQ: reader, Recorder: mgr.GetEventRecorder("clustarr-replay"),
		})))
	}
	return acts
}

// graftLedger is the ledger the graft planner takes its graft-slot grants
// from; nil (no ledger) grants none.
func graftLedger(d Deps) transcodeplan.Admission {
	if d.Options.Ledger == nil {
		return nil
	}
	return d.Options.Ledger
}

// transcodeOptions is the transcode planner's: the ledger it takes grants
// from (through transcodeplan.Admission) and S22, admission's wake of the
// loop's queue.
func transcodeOptions(d Deps) transcode.Options {
	o := transcode.Options{
		Bus:     d.Env.Bus,
		Records: task.Requests(d.Env.Bus.KV(events.BucketTranscodes)), Leases: d.Env.Bus.KV(events.BucketTranscodeLeases),
	}
	if admin, ok := d.Env.Bus.(events.StreamAdmin); ok {
		o.Admin = admin
		o.Withdrawal = task.Withdrawal{Records: o.Records, Leases: o.Leases, Admin: admin}
	}
	if l := d.Options.Ledger; l != nil {
		o.Ledger = l
		o.LoopSource = admission.LoopSource(l, func(nn types.NamespacedName) remediation.Key {
			return remediation.Key{Kind: remediation.KindMediaFile, Namespace: nn.Namespace, Name: nn.Name}
		})
	}
	return o
}
