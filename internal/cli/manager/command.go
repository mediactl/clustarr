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
	"fmt"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/mediactl/clustarr/app/dataservice"
	"github.com/mediactl/clustarr/app/remediation"
	transcodemanager "github.com/mediactl/clustarr/app/transcode/manager"
	"github.com/mediactl/clustarr/internal/cli"
	"github.com/mediactl/clustarr/internal/cli/ctrlflags"
	"github.com/mediactl/clustarr/pkg/placement"
)

// RunFunc starts the manager with parsed options. NewCommandWith takes one so
// cmd/manager's tests can record the options a command line produced without
// starting anything: an unexported variable here could not be stubbed from
// another package.
type RunFunc func(context.Context, Options) error

// NewCommand is `manager`, running Run.
func NewCommand() *cobra.Command { return NewCommandWith(Run) }

// NewCommandWith is `manager` with run in place of Run.
func NewCommandWith(run RunFunc) *cobra.Command {
	root, lo, to := cli.NewRoot("manager",
		"Every Clustarr reconciler in one leader-elected process",
		"manager runs every Clustarr reconciler -- catalog, import, index, grab, transcode and\n"+
			"caption -- plus the autoscaler, under one lease, manager.clustarr.io. It is the\n"+
			"only process that creates the JetStream topology; the domain agents wait for it.\n\n"+
			"It renders the download engines and the transcode pools, both from --native-image.")
	root.Args = cobra.NoArgs
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		if err := cli.ApplyUmask(cmd, args); err != nil {
			return err
		}
		if err := ctrlflags.RegisterMetrics(); err != nil {
			return fmt.Errorf("metrics: %w", err)
		}
		return nil
	}

	fs := root.Flags()
	common := ctrlflags.BindManager(fs)
	d := DefaultOptions()
	var slots, renderGroups, workerPlacement, videoLease, intelWorkLease string
	memoryLimitTorrent, memoryLimitUsenet := d.EngineMemoryLimitTorrent.String(), d.EngineMemoryLimitUsenet.String()

	fs.StringVar(&d.DataDir, "data-dir", d.DataDir,
		"RWX media volume, mounted read-write: renames, library deletes, "+
			"DownloadClient free-space checks and the MediaFile stat run here. Also the mount path "+
			"stamped onto the engines and the transcode pools.")
	fs.StringVar(&d.EngineScratchDir, "engine-scratch-dir", d.EngineScratchDir,
		"Scratch mount path the DownloadClient controller stamps onto the engines: the usenet engine's "+
			"working area for yEnc assembly, PAR2 repair and extraction.")
	fs.StringVar(&d.NativeImage, "native-image", cli.EnvOr(cli.EnvNativeImage, d.NativeImage),
		"Image the manager stamps onto the download engines and every transcode pool, nvidia's included "+
			"(the NVIDIA runtime injects the driver). Required. Defaults to $"+cli.EnvNativeImage+".")
	fs.StringVar(&d.LoggingConfigMap, "logging-configmap", d.LoggingConfigMap,
		"ConfigMap holding logging.yaml, which every engine, transcode pool and graft pod the manager "+
			"builds mounts optionally at /etc/clustarr, so a level set there reaches them. Empty mounts nothing.")
	fs.StringVar(&d.LibraryUIRole, "library-ui-role", cli.EnvOr("CLUSTARR_LIBRARY_UI_ROLE", d.LibraryUIRole),
		"Database role the ui connects to the library store as: granted an object's spec and metadata, "+
			"never its status. Empty grants nothing. Defaults to $CLUSTARR_LIBRARY_UI_ROLE.")
	fs.StringVar(&d.LibraryReadRole, "library-read-role", cli.EnvOr("CLUSTARR_LIBRARY_READ_ROLE", d.LibraryReadRole),
		"Database role the agents and cluster-plex connect to the library store as: granted reads alone. "+
			"Empty grants nothing. Defaults to $CLUSTARR_LIBRARY_READ_ROLE.")
	fs.StringVar(&d.LiveTVRole, "livetv-db-role", cli.EnvOr("CLUSTARR_LIVETV_DB_ROLE", d.LiveTVRole),
		"Database role the Live TV executor connects as to write its playlists' and guides' rows: granted the "+
			"livetv schema's writes. Empty grants nothing. Defaults to $CLUSTARR_LIVETV_DB_ROLE.")
	fs.BoolVar(&d.PostgresInitSQL, "postgres-init-sql", cli.EnvBoolOr("CLUSTARR_POSTGRES_INIT_SQL", d.PostgresInitSQL),
		"The database's schemas may have come with it, made by the init SQL its CloudNativePG Cluster ran "+
			"(`manager postgres declare`): a database that holds this build's schemas is sent no schema statement, only "+
			"the grants, and any other is migrated. Without it every start sends the migration. "+
			"Defaults to $CLUSTARR_POSTGRES_INIT_SQL.")
	fs.StringVar(&d.DataClaim, "data-claim", cli.EnvOr(cli.EnvDataClaim, d.DataClaim),
		"RWX PersistentVolumeClaim the engines and the transcode pools mount at --data-dir. "+
			"Defaults to $"+cli.EnvDataClaim+".")
	fs.StringVar(&d.EngineServiceAccount, "engine-service-account",
		cli.EnvOr(cli.EnvEngineServiceAccount, d.EngineServiceAccount),
		"ServiceAccount the engine pods run as; it must hold the engine's RBAC "+
			"(config/rbac/grab_engine_role.yaml). Defaults to $"+cli.EnvEngineServiceAccount+", then "+
			d.EngineServiceAccount+".")

	fs.StringVar(&memoryLimitTorrent, "engine-memory-limit-torrent", memoryLimitTorrent,
		"Memory limit of a torrent engine pod whose DownloadClient's spec.resources sets none; its Go memory limit is "+
			"90% of it, and it requests 512Mi (or the limit, if lower). A DownloadClient's own memory limit wins.")
	fs.StringVar(&memoryLimitUsenet, "engine-memory-limit-usenet", memoryLimitUsenet,
		"Memory limit of a usenet engine pod whose DownloadClient's spec.resources sets none; its Go memory limit is "+
			"90% of it, and it requests 512Mi. A DownloadClient's own memory limit wins.")

	fs.StringVar(&slots, "slots", transcodemanager.FormatSlots(d.Slots),
		"Concurrent transcode budget per hardware class, e.g. cpu=2,nvidia=1,intel=1. "+
			"A budget of 0 means that class is never admitted.")
	fs.StringVar(&videoLease, "video-transcode-lease", "",
		"<namespace>/<name> of cluster-plex's Lease counting the video conversions its GPU pool runs: while it "+
			"counts one, transcode admission admits no new file to intel, and running encodes finish. Empty yields to nothing.")
	fs.StringVar(&intelWorkLease, "intel-work-lease", "",
		"<namespace>/<name> of the Lease transcode admission publishes the intel class's work in hand and waiting in "+
			"(clustarr.io/intel-work), which cluster-plex reads to route Plex's conversions to its CPU pool; the manager's own "+
			"namespace. Empty publishes nothing.")
	fs.StringVar(&renderGroups, "intel-render-groups", cli.EnvOr(cli.EnvIntelRenderGroups, ""),
		"Comma-separated GIDs every Intel transcode pool's pod gets as supplementalGroups: the host group "+
			"owning /dev/dri/renderD* on the Intel GPU nodes, e.g. 109 or 44,109. It varies per host install, "+
			"so there is no default; empty relies on the container runtime's "+
			"device_ownership_from_security_context. Defaults to $"+cli.EnvIntelRenderGroups+".")
	fs.StringVar(&d.NodeLabelNVIDIA, "gpu-node-label-nvidia", cli.EnvOr(cli.EnvGPUNodeLabelNVIDIA, d.NodeLabelNVIDIA),
		"Node label that, set to \"true\", marks an NVIDIA GPU node; the NVIDIA GPU Operator's GPU Feature "+
			"Discovery sets the default. hardware: auto sends work to a profile's nvidia pool only while a Ready node "+
			"carries it with allocatable nvidia.com/gpu, and nvidia pools are held to it. Defaults to $"+
			cli.EnvGPUNodeLabelNVIDIA+".")
	fs.StringVar(&d.NodeLabelIntel, "gpu-node-label-intel", cli.EnvOr(cli.EnvGPUNodeLabelIntel, d.NodeLabelIntel),
		"Node label that, set to \"true\", marks an Intel GPU node; Node Feature Discovery's rules from the "+
			"Intel Device Plugins Operator set the default. hardware: auto sends work to a profile's intel pool only "+
			"while a Ready node carries it with allocatable gpu.intel.com/i915, and intel pools are held to it. "+
			"Defaults to $"+cli.EnvGPUNodeLabelIntel+".")
	fs.StringVar(&workerPlacement, "worker-placement", cli.EnvOr(cli.EnvWorkerPlacement, ""),
		"Placement profile, as JSON ({\"nodeAffinity\":[...],\"tolerations\":[...]}), every pod the manager builds "+
			"carries: its expressions join each required node-affinity term of the engines, the transcode pools and "+
			"the graft Jobs, and its tolerations are added. Empty places nothing. Defaults to $"+cli.EnvWorkerPlacement+".")
	fs.IntVar(&d.JobWindow, "job-window", d.JobWindow,
		"Most files per TranscodeProfile in a window phase (Pending, Planned, Queued, Running, Swapping); "+
			"0 is unlimited.")
	fs.IntVar(&d.GraftConcurrency, "graft-concurrency", d.GraftConcurrency,
		"Most standalone audio grafts (graft Jobs, each a CPU pod of a cpu pool's size) running at once per namespace: the admission ledger's graft slots.")

	fs.StringVar(&d.CardigannDefinitionsDir, "cardigann-definitions-dir",
		cli.EnvOr(cli.EnvCardigannDefinitionsDir, d.CardigannDefinitionsDir),
		"Directory of Cardigann definition files (what hack/sync-cardigann writes) to load as IndexerDefinitions "+
			"at startup, so an Indexer's spec.definition can name any of them. When set it replaces the embedded "+
			"corpus. Defaults to $"+cli.EnvCardigannDefinitionsDir+".")
	fs.BoolVar(&d.CardigannBundled, "cardigann-bundled", cli.EnvBoolOr(cli.EnvCardigannBundled, d.CardigannBundled),
		"Load the Cardigann definitions compiled into the binary as IndexerDefinitions when "+
			"--cardigann-definitions-dir is empty. Defaults to $"+cli.EnvCardigannBundled+", else true.")
	fs.StringVar(&d.FacadeAPIKeySecret, "facade-api-key-secret",
		cli.EnvOr(cli.EnvFacadeAPIKeySecret, d.FacadeAPIKeySecret),
		"Secret in --namespace the manager creates with one random API key for the index agent's Torznab "+
			"facade when it is absent; it never changes an existing one. Must name the Secret the agent's "+
			"--facade-api-key-secret reads. Empty creates none. Defaults to $"+cli.EnvFacadeAPIKeySecret+".")
	fs.StringVar(&d.PlexLibraryURL, "plex-library-url", d.PlexLibraryURL,
		"API of the Plex deployment the manager posts the library to (cluster-plex's manager port, "+
			"http://<name>-workers.<namespace>.svc:8080, with its plex.clustarr.source set to push): each file with "+
			"its tracks and the items it is on, items' ratings and refreshes, as the loop's passes over them end "+
			"(ADR-0027). Empty posts nothing.")
	fs.StringVar(&d.PlexTokenSecret, "plex-token-secret", d.PlexTokenSecret,
		"Secret in --namespace whose \"token\" key is the owner's Plex token: what --plex-library-url's receiver "+
			"and --plex-server-url check, and what the PlexUser reconciler calls plex.tv with (the Secret the Plex "+
			"watchlist import lists and the plex MetadataProvider name too).")
	fs.StringVar(&d.PlexAPIURL, "plex-api-url", d.PlexAPIURL, "Unread: plex.tv is called directly (--plex-tv-url).")
	_ = fs.MarkDeprecated("plex-api-url", "the PlexUser reconciler calls plex.tv itself (--plex-tv-url) since 2026-12-08; the flag does nothing")
	fs.StringVar(&d.PlexServerURL, "plex-server-url", d.PlexServerURL,
		"The Plex server (cluster-plex's Plex Service, http://<name>.<namespace>.svc:32400), asked for its "+
			"identity and its libraries' content ratings and labels by the PlexUser reconciler. Empty reconciles "+
			"no PlexUser or PlexSharing.")
	fs.StringVar(&d.PlexProviderURL, "plex-provider-url", d.PlexProviderURL,
		"The ui's address as Plex reaches it (http://<release>-ui.<namespace>.svc.cluster.local:8080): clustarr's "+
			"metadata providers are its /plex/movies and /plex/tv, which the PlexServer reconciler registers for "+
			"the PlexLibraries on clustarr's agent (ADR-0032). Empty leaves those libraries undeclared.")
	fs.StringVar(&d.ModelImage, "model-image", d.ModelImage,
		"Image of the engine every Model's pod runs (cmd/model, with llama.cpp's libraries; ADR-0035). Empty serves no model: "+
			"a Model is then left as it is declared.")
	fs.StringVar(&d.ModelService, "model-service", d.ModelService,
		"The headless Service in --namespace that selects every model's pod (app.kubernetes.io/component=model): "+
			"a model answers at model-<name>-0.<service>.<namespace>.svc:8080.")
	fs.StringVar(&d.ModelHubEndpoint, "model-hub-endpoint", d.ModelHubEndpoint,
		"The hub every Model's hf:// source is downloaded from, as the engine's HF_ENDPOINT (http or https). "+
			"Empty is huggingface.co.")
	fs.StringVar(&d.PlexTVURL, "plex-tv-url", d.PlexTVURL,
		"plex.tv, whose sharing API the PlexUser reconciler invites, shares and removes people through, with "+
			"--plex-token-secret's token.")
	fs.DurationVar(&d.RecommendEvery, "recommend-every", d.RecommendEvery,
		"How often the recommendation pass reads --plex-server-url's watch history and writes each person's "+
			"history for llm import lists and recommended PlexCollections, whose keeper it also runs. 0 runs "+
			"neither; it needs --plex-server-url.")
	fs.DurationVar(&d.RecommendCatalogEvery, "recommend-catalog-every", d.RecommendCatalogEvery,
		"How often the library's titles are written for the recommend agent to choose from: a title that came "+
			"since the last pass is no candidate until the next. 0 is every 10 minutes.")
	fs.StringVar(&d.RecommendRatingsDataset, "recommend-ratings-dataset", d.RecommendRatingsDataset,
		"Public ratings dataset the film libraries' recommendation models are trained from when its object is in "+
			"the store (movielens-32m); empty is none.")
	fs.BoolVar(&d.RecommendRatingsFetch, "recommend-ratings-fetch", d.RecommendRatingsFetch,
		"Have the recommend agent fetch --recommend-ratings-dataset itself; the dataset's terms bind whoever sets this.")
	fs.DurationVar(&d.RecommendModelTick, "recommend-model-tick", d.RecommendModelTick,
		"How often a due recommendation model is looked for.")
	fs.DurationVar(&d.RecommendModelFloor, "recommend-model-floor", d.RecommendModelFloor,
		"The least time between two trainings of one library's recommendation model.")
	fs.StringVar(&d.RecommendContentEncoder, "recommend-content-encoder", d.RecommendContentEncoder,
		"What makes a recommendation model's content table: auto, facts or cards. Auto is facts for a film library "+
			"and, with --recommend-content-embed-model, cards for the others. Empty is auto.")
	fs.StringVar(&d.RecommendModel, "recommend-model", d.RecommendModel,
		"Model clustarr serves, in --namespace, that a person's turn is held with: the recommend agent's --llm-model where it "+
			"has no --llm-url. It is woken before a turn is due, and the turn is published once it answers. Empty waits for none.")
	fs.StringVar(&d.RecommendContentEmbedModel, "recommend-content-embed-model", d.RecommendContentEmbedModel,
		"Embedding model of the recommend agent's --content-embed-url, the same as its --content-embed-model; "+
			"empty says no endpoint is set.")
	fs.StringVar(&d.NotifySecret, "notify-secret", d.NotifySecret,
		"Secret in --namespace whose --notify-secret-key holds the webhook address the notifier posts library "+
			"events to (a JSON body {kind, namespace, name, event, old, new, version, at}). Empty posts nothing.")
	fs.StringVar(&d.NotifySecretKey, "notify-secret-key", d.NotifySecretKey,
		"Key of the webhook's address in --notify-secret.")
	fs.StringArrayVar(&d.NotifyRules, "notify-rule", d.NotifyRules,
		"A library event to post, \"<kind>/<event>[=<new value>]\", e.g. MediaFile/transcode-phase=Failed; "+
			"without a value, any move of the column. Repeat for more. With no rule nothing is posted.")
	fs.StringVar(&d.TraktBaseURL, "trakt-base-url", cli.EnvOr(cli.EnvTraktBaseURL, d.TraktBaseURL),
		"Trakt API the ImportList controller's device-code flow reaches; the import agent's syncs must name "+
			"the same host. Empty is https://api.trakt.tv. Defaults to $"+cli.EnvTraktBaseURL+".")

	fs.IntVar(&d.RemediationConcurrency, "remediation-concurrency", d.RemediationConcurrency,
		"MediaFile remediation passes run at once (1 to 64): the loop's MaxConcurrentReconciles. A pass is "+
			"mostly cache reads; the /data calls run on --remediation-io-workers.")
	var startMode string
	fs.StringVar(&startMode, "remediation-start", cli.EnvOr("CLUSTARR_REMEDIATION_START", string(d.RemediationStart)),
		"How a start finds its work: full passes every key; resume runs the start sequence (the in-flight keys, "+
			"the owed keys, the floors' replay and the dues) and passes every key only when its reckoning falls back "+
			"(the chart's manager.remediation.start; $CLUSTARR_REMEDIATION_START).")
	fs.Int64Var(&d.LibraryCacheBytes, "library-cache-bytes", d.LibraryCacheBytes,
		"Bytes of library objects (their stored JSON, compressed) the manager keeps to answer a Get without a read of the "+
			"library store, least recently read first out; each kind's change feed keeps it current. 0 keeps none.")
	fs.DurationVar(&d.AuditPeriod, "audit-period", d.AuditPeriod,
		"How often the remediation pacer audits every key (at least an hour): the audit-age line is 1.5 periods. "+
			"Lengthened only by the owner's rule: at most doubling, after two whole periods with no unexplained "+
			"drift and a clean on-demand audit (the chart's manager.remediation.auditPeriod).")
	fs.IntVar(&d.RemediationBulkWritesPerSecond, "remediation-bulk-writes-per-second", d.RemediationBulkWritesPerSecond,
		"MediaFile status writes per second that no worker answer, admission grant, user intent or first probe "+
			"caused -- a profile edit, a ProbeVersion raise, a preset change -- paced so a library-wide change "+
			"does not flood the apiserver. 0 disables the limit.")
	fs.IntVar(&d.RemediationIOWorkers, "remediation-io-workers", d.RemediationIOWorkers,
		"Goroutines the remediation loop's /data calls (stat, readdir) run on (1 to 64), each with a deadline "+
			"and a mount-health breaker: a hung mount pins at most this many, never the loop's workers.")
	fs.IntVar(&d.SearchLivePerMinute, "search-live-per-minute", d.SearchLivePerMinute,
		"Live automatic searches the search planner dispatches per minute per namespace (1 or more): a pool of "+
			"searches is never fired at an indexer in one burst. Index-only searches, which ask no indexer, are not paced.")
	fs.BoolVar(&d.BalanceNATSLeaders, "nats-balance-leaders", d.BalanceNATSLeaders,
		"Spread the replicated JetStream streams' and durables' leaders over the NATS servers by measured load "+
			"(traffic, stored bytes and count), at the manager's start and once a NATS restart's leader elections "+
			"settle. Ignored with --nats-single-node.")

	fs.BoolVar(&d.LibraryRelay, "library-relay", d.LibraryRelay,
		"Relay the library store's change feed to the bus: the leader publishes each library change to the "+
			"CLUSTARR_LIBRARY stream (clustarr.library.<kind>) for consumers outside the manager. Off publishes nothing.")

	fs.BoolVar(&d.Autoscale, "autoscale", d.Autoscale,
		"Scale the autoscaled agent domains with HPAs the manager renders, fed by its own External Metrics API. "+
			"Needs --external-metrics-bind-address. With --autoscale=false the manager deletes the HPAs it labelled.")
	fs.StringVar(&d.ExternalMetricsBindAddress, "external-metrics-bind-address", d.ExternalMetricsBindAddress,
		`Address the External Metrics API (external.metrics.k8s.io/v1beta1) binds to. "0" disables it, and `+
			"--autoscale must then be false.")
	fs.StringVar(&d.ExternalMetricsService, "external-metrics-service",
		cli.EnvOr(cli.EnvExternalMetricsService, d.ExternalMetricsService),
		"Service fronting the External Metrics API: named in the serving certificate and in the APIService's "+
			"spec.service.name. Defaults to $"+cli.EnvExternalMetricsService+".")
	fs.StringVar(&d.ExternalMetricsSecret, "external-metrics-secret",
		cli.EnvOr(cli.EnvExternalMetricsSecret, d.ExternalMetricsSecret),
		"Secret holding the External Metrics API's self-generated CA and serving certificate. "+
			"Defaults to $"+cli.EnvExternalMetricsSecret+".")
	fs.BoolVar(&d.Trailers, "trailers", d.Trailers,
		"Ask the trailers agent for each Movie's and Series' own trailer: the remediation loop hands it one look at a time, "+
			"each carrying what the look reads of the item. Set it where the trailers domain runs.")
	fs.StringVar(&d.DataBindAddress, "data-bind-address", d.DataBindAddress,
		"Address the data service (ADR-0028: the manager's data layer on gRPC, clustarr.data.v1) binds to on every replica. "+
			`"0" serves none. Its callers carry the bearer token in $`+dataservice.EnvToken+`, when that is set.`)
	fs.StringVar(&d.LiveTVBindAddress, "livetv-bind-address", d.LiveTVBindAddress,
		`Address the Live TV tuner (HDHomeRun surface and stream relay) binds to on the leader. "0" disables Live TV.`)
	fs.StringVar(&d.LiveTVService, "livetv-service", d.LiveTVService,
		"The livetv Service in the manager's namespace that the installers render: where the Plex pods' proxies send each block's port.")

	root.RunE = func(cmd *cobra.Command, _ []string) error {
		o := d
		o.Options = *common
		o.Logging, o.Tracing = *lo, *to
		var err error
		if o.Slots, err = transcodemanager.ParseSlots(slots); err != nil {
			return fmt.Errorf("--slots: %w", err)
		}
		if o.VideoTranscodeLease, err = parseLeaseRef(videoLease); err != nil {
			return fmt.Errorf("--video-transcode-lease: %w", err)
		}
		if o.IntelWorkLease, err = parseLeaseRef(intelWorkLease); err != nil {
			return fmt.Errorf("--intel-work-lease: %w", err)
		}
		if o.WorkerPlacement, err = placement.Parse(workerPlacement); err != nil {
			return fmt.Errorf("--worker-placement: %w", err)
		}
		if o.IntelRenderGroups, err = ctrlflags.ParseGIDs(renderGroups); err != nil {
			return fmt.Errorf("--intel-render-groups: %w", err)
		}
		if o.EngineMemoryLimitTorrent, err = resource.ParseQuantity(memoryLimitTorrent); err != nil {
			return fmt.Errorf("--engine-memory-limit-torrent %q: %w", memoryLimitTorrent, err)
		}
		if o.EngineMemoryLimitUsenet, err = resource.ParseQuantity(memoryLimitUsenet); err != nil {
			return fmt.Errorf("--engine-memory-limit-usenet %q: %w", memoryLimitUsenet, err)
		}
		if o.RemediationStart, err = remediation.ParseStartMode(startMode); err != nil {
			return fmt.Errorf("--remediation-start: %w", err)
		}
		if err := o.Validate(); err != nil {
			return err
		}
		return run(cmd.Context(), o)
	}
	root.AddCommand(newLibraryCommand(), newPlexCommand(), newPostgresCommand(lo, to))
	return root
}
