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

// Package agent is the agent's import domain (spec §3.5.3): import-scan,
// import-fileimport, import-list and import-recycle (the
// recycle-bin sweep) on CLUSTARR_WORK_IMPORT, and import-probe-high and
// import-probe-low (the MediaFile probe queue, spec 2026-10-06 §6.6).
// Every replica consumes,
// and every replica needs a writable /data.
package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mediactl/clustarr/pkg/obs/logging"

	ctrl "sigs.k8s.io/controller-runtime"

	catalogagent "github.com/mediactl/clustarr/app/catalog/agent"
	"github.com/mediactl/clustarr/app/import/worker/fileimport"
	"github.com/mediactl/clustarr/app/import/worker/nfo"
	"github.com/mediactl/clustarr/app/import/worker/rescan"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// Options is what the import domain's Register takes.
type Options struct {
	k8s.Options
	// DataDir is where the RWX library volume is mounted (/data); the
	// import.data readiness check proves it writable.
	DataDir string
	// SampleMaxBytes is the video size floor both the rescan and the import
	// workers apply (fsops.IsSuspectedSample); 0 disables it.
	SampleMaxBytes int64
	// TraktBaseURL, PlexBaseURL and PlexTVBaseURL point the list worker's
	// providers elsewhere (--trakt-base-url, --plex-base-url,
	// --plex-tv-base-url).
	TraktBaseURL, PlexBaseURL, PlexTVBaseURL string
	// LLMURL and LLMModel are an llm list's default model (--llm-url,
	// --llm-model); empty leaves every llm list to name its own.
	LLMURL, LLMModel string
}

// Register builds the domain's in-process prober, adds the four import
// consumers and the two probe lanes, declares the two MediaFile indexes they
// read, and returns the import.data readiness check and the process-level
// ffgo liveness check.
//
// The consumers are the work.import.* queues (amendment §A1.6): scan,
// fileimport, list and recycle. The list worker reports snapshots; the
// ImportList controller turns them into Movie and Series items only today,
// and fails a kind it can yield but has no catalog writer for on status,
// rather than skipping it.
//
// Both file-reading workers get o.SampleMaxBytes through [newScanWorker] and
// [newImportWorker]; see Options.SampleMaxBytes.
func Register(ctx context.Context, mgr ctrl.Manager, bus events.Bus, o Options) (catalogagent.Registration, error) {
	if bus == nil {
		return catalogagent.Registration{}, errors.New("import domain: Register needs the bus")
	}
	if strings.TrimSpace(o.DataDir) == "" {
		return catalogagent.Registration{}, errors.New("import domain: a data directory is required")
	}
	topo := o.BusTopology()
	c, api := mgr.GetClient(), mgr.GetAPIReader()
	lists := newListWorker(c, api, bus, o)
	// The import domain's one prober (spec 2026-10-06 §6.6): the probe
	// worker, the file-import worker and the rescan all read files through
	// it. It answers through the domain's one in-process prober
	// (registerProbe, spec §6.6), built before any worker subscribes: a
	// domain that cannot probe does not start.
	var live k8s.Checks
	prober, err := registerProbe(ctx, &live)
	if err != nil {
		return catalogagent.Registration{}, err
	}
	for _, cons := range []struct {
		durable string
		handle  events.Handler
		// subsystem names the consumer's unit on every delivery's records
		// (the 2026-11-10 logging design §5).
		subsystem string
	}{
		// The library rescan, on ConsumerImportScan ("import-scan"). Its
		// incremental fingerprint check reads the spec.path field index
		// (rescan.FieldIndexes), which the process registers before the
		// manager starts. It reports observations on CLUSTARR_INTAKE and
		// writes nothing (ADR-0019 §7.6).
		{events.ConsumerImportScan, newScanWorker(c, bus, prober, o).Handle, "import.rescan"},
		// The completed-download import worker (amendment §A1.2, §A1.6; plan
		// tasks D2-7/D2-8), on ConsumerImportFile ("import-fileimport",
		// R6). It reads the spec.mediaRef.target field index
		// (fileimport.FieldIndexes), which the process registers before the
		// manager starts.
		{events.ConsumerImportFile, newImportWorker(c, api, bus, prober, o).Handle, "import.fileimport"},
		// The import-list sync worker (amendment §A1.3, §A1.6; plan task G1-3),
		// on ConsumerImportList ("import-list"): fetch, resolve ids, and
		// report the listed set as a snapshot in clustarr-importlist, which
		// the ImportList controller (app/import/manager) diffs and applies
		// (ADR-0019 §7.6). It writes no Kubernetes object.
		{events.ConsumerImportList, lists.Handle, "import.importlist"},
		// The recycle-bin sweep (spec 2026-10-06 §3.5.3): the manager queues
		// one task every 6 h on import-recycle, so this domain has no
		// timer and can scale to zero. fileimport.RecycleSweeper (task X7a
		// built it) is the one consumer of RootFolder.spec.recycleBin.
		// cleanupDays, emptying each bin of the dated folders past
		// retention. It reads and deletes under /data, so it runs here in
		// the import domain, whose pods mount it. The same consumer moves the
		// files a recycle.files.* task names into their bin
		// (fileimport.RecycleFiles, ADR-0019 §7.6).
		{events.ConsumerImportRecycle, fileimport.RecycleHandler(fileimport.NewRecycleSweeper(c), fileimport.NewRecycleFiles(c)), "import.recycle"},
		// The NFO writes (2026-11-10 design §8.2), on ConsumerImportNFO
		// ("import-nfo"): the manager renders an item's artist.nfo or
		// album.nfo and names the images to copy beside it; this domain,
		// whose pods mount /data, writes the bytes atomically and answers
		// in clustarr-nfo. It writes no Kubernetes object.
		{events.ConsumerImportNFO, nfo.New(bus, o.DataDir, podName()).Handle, "import.nfo"},
	} {
		spec, ok := topo.Consumer(cons.durable)
		if !ok {
			return catalogagent.Registration{}, fmt.Errorf("import domain: consumer %s missing from topology", cons.durable)
		}
		sub, handle, subsystem := spec.Subscription(), cons.handle, cons.subsystem
		// k8s.EveryReplica, not manager.RunnableFunc: amendment §A1.6 runs
		// every work.import.* consumer on EVERY replica of import-worker,
		// and a bare RunnableFunc has no NeedLeaderElection method, so
		// controller-runtime puts it behind the leader lease. import-worker
		// does not run leader election, and with it disabled controller-runtime
		// treats the process as elected and starts those runnables anyway --
		// so the subscription did open there. The exposure is any import
		// replica that DOES elect: exactly one of them would have opened the
		// subscription.
		if err := mgr.Add(k8s.EveryReplica(func(ctx context.Context) error {
			stop, err := bus.Subscribe(logging.Subsystem(ctx, subsystem), sub, handle)
			if err != nil {
				return fmt.Errorf("import domain: subscribe %s: %w", sub.Durable, err)
			}
			defer stop()
			<-ctx.Done()
			return nil
		})); err != nil {
			return catalogagent.Registration{}, fmt.Errorf("import domain: add %s consumer: %w", cons.durable, err)
		}
	}
	// The watch of the Plex lists' watchlists: one that changed is synced at
	// once, by the worker its scheduled syncs run on. Two replicas would each
	// watch and report the same list, which the controller applies once.
	if err := mgr.Add(k8s.EveryReplica(func(ctx context.Context) error {
		return lists.Watch(logging.Subsystem(ctx, "import.watchlist"))
	})); err != nil {
		return catalogagent.Registration{}, fmt.Errorf("import domain: add the watchlist watch: %w", err)
	}
	// The MediaFile probe queue's two lanes (spec 2026-10-06 §6.6): the probe
	// worker answers catalog's probe tasks into clustarr-probes.
	if err := registerProbeWorkers(mgr.Add, bus, topo, newProbeWorker(bus, prober, o.DataDir)); err != nil {
		return catalogagent.Registration{}, err
	}
	// A scan or import worker that cannot write the library must not accept
	// work (amendment §A1.6).
	var ready k8s.Checks
	if err := ready.Add("import.data", k8s.DataReadyChecker(o.DataDir)); err != nil {
		return catalogagent.Registration{}, err
	}
	return catalogagent.Registration{
		Ready:   &ready,
		Live:    &live,
		Indexes: append(rescan.FieldIndexes(), fileimport.FieldIndexes()...),
	}, nil
}
