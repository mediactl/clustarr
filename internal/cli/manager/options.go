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

// Package manager is cmd/manager's command tree (spec §3.4): every reconciler
// in one leader-elected process under the lease manager.clustarr.io.
package manager

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/itempass"
	"github.com/mediactl/clustarr/app/dataservice"
	"github.com/mediactl/clustarr/app/grab/controller/downloadclient"
	idxclients "github.com/mediactl/clustarr/app/indexer/clients"
	livetvmanager "github.com/mediactl/clustarr/app/livetv/manager"
	"github.com/mediactl/clustarr/app/notify"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/childsync"
	remediationmanager "github.com/mediactl/clustarr/app/remediation/manager"
	"github.com/mediactl/clustarr/app/transcode/controller/pool"
	"github.com/mediactl/clustarr/app/transcode/graftplan"
	transcodemanager "github.com/mediactl/clustarr/app/transcode/manager"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/cacheguard"
	"github.com/mediactl/clustarr/pkg/library/ctrlwire"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/library/queried"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/placement"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
	"github.com/mediactl/clustarr/pkg/records"
)

// LeaderElectionID is the one lease every reconciler runs under (spec §3.11):
// the six <svc>.clustarr.io leases became this one.
const LeaderElectionID = "manager.clustarr.io"

// DefaultPlexTokenSecret is the Secret cluster-plex keeps the server's
// plex.tv account token in (its chart's plex.clustarr.tokenSecret).
const DefaultPlexTokenSecret = "plex-token"

// DefaultFacadeAPIKeySecret is the Torznab facade's API-key Secret the
// manager creates when absent: the index agent's default name, so an
// unflagged pair agrees.
const DefaultFacadeAPIKeySecret = "index-facade"

// Options is everything cmd/manager's flags set (spec §3.4.1).
type Options struct {
	k8s.Options
	Logging logging.Options
	Tracing tracing.Options

	// DataDir is the RWX media volume: grab's, transcode's and
	// caption's --data-dir and import's --data-path, merged. It is
	// also the mount path stamped onto the engines and the pools.
	DataDir string
	// EngineScratchDir is the scratch mount the DownloadClient controller
	// stamps onto the engines: grab's controller --scratch-dir, renamed.
	EngineScratchDir string
	// NativeImage is the image the engines and the transcode pools run:
	// grab's --engine-image and transcode's --worker-image, merged
	// (§13 OD3).
	NativeImage string
	// DataClaim is the RWX claim the engines and the pools mount at DataDir.
	DataClaim string
	// LibraryUIRole and LibraryReadRole name the library store's database
	// roles the manager grants their share to when it migrates (ADR-0024):
	// the ui's, which may write an object's spec and metadata and never its
	// status, and the read-only one the agents and cluster-plex connect as.
	// Empty grants nothing: every process then shares the manager's role.
	LibraryUIRole, LibraryReadRole string
	// LiveTVRole is the Live TV executor's database role, which the manager
	// grants the livetv schema's writes when it migrates it (the Live TV rows
	// design, 2026-12-03). Empty grants nothing.
	LiveTVRole string
	// PostgresInitSQL says the schemas may have come with the database: made
	// by the init SQL its CloudNativePG Cluster ran when it created it
	// (`manager postgres declare`, ADR-0033). A start then sends no schema
	// statement to a database that holds this build's library and livetv
	// schemas, only the grants, and migrates one that does not: an older
	// build's, or a database made before the init SQL was declared.
	PostgresInitSQL bool
	// EngineServiceAccount is the ServiceAccount the engine pods run as.
	EngineServiceAccount string
	// EngineMemoryLimitTorrent and EngineMemoryLimitUsenet are the memory
	// limit an engine pod gets when its DownloadClient's spec.resources sets
	// none, which also bounds its Go memory limit (smoke finding O9).
	EngineMemoryLimitTorrent resource.Quantity
	EngineMemoryLimitUsenet  resource.Quantity
	// WorkerPlacement is --worker-placement: the workers profile every pod
	// the manager builds carries -- the engines, the transcode pools and the
	// graft Jobs (control-plane placement design §5.6). Zero places nothing.
	WorkerPlacement placement.Profile
	// LoggingConfigMap is --logging-configmap: the logging ConfigMap every
	// pod the manager builds -- the engines, the transcode pools and the
	// graft Jobs -- mounts optionally at /etc/clustarr, so a level set there
	// reaches them too (structured-logging design §6). Empty mounts nothing.
	LoggingConfigMap string

	Slots             map[string]int32
	IntelRenderGroups []int64
	NodeLabelNVIDIA   string
	NodeLabelIntel    string
	JobWindow         int
	GraftConcurrency  int
	// VideoTranscodeLease is --video-transcode-lease: cluster-plex's Lease
	// counting the video conversions its GPU pool runs, which transcode
	// admission yields the intel class to. Zero yields to nothing.
	VideoTranscodeLease types.NamespacedName
	// IntelWorkLease is --intel-work-lease: the Lease transcode admission
	// publishes the intel class's work in hand and waiting in, which
	// cluster-plex reads to route Plex's conversions to its CPU pool. It
	// lives in the manager's own namespace (checkIntelWorkLease). Zero
	// publishes nothing.
	IntelWorkLease types.NamespacedName

	// PlexLibraryURL is --plex-library-url: the API of the Plex deployment
	// the manager posts the library to (ADR-0027; cluster-plex's
	// /api/v1/library routes under its plex.clustarr.source: push). Empty
	// posts nothing. PlexTokenSecret is --plex-token-secret: the Secret in
	// --namespace whose "token" key is the Plex token the receiver checks.
	PlexLibraryURL  string
	PlexTokenSecret string
	// PlexServerURL is --plex-server-url: the Plex server itself
	// (cluster-plex's Plex Service), asked for its identity and libraries;
	// PlexTVURL is --plex-tv-url: plex.tv, whose sharing API the PlexUser
	// reconciler calls itself. Both with the owner's token in
	// PlexTokenSecret, the Secret the Plex watchlist import lists and the
	// plex MetadataProvider name too; without PlexServerURL no PlexUser or
	// PlexSharing is reconciled (the plex users design, amended 2026-12-03
	// and 2026-12-08). PlexAPIURL is --plex-api-url, cluster-plex's relay of
	// plex.tv the reconciler called before 2026-12-08: deprecated and
	// unread.
	PlexServerURL string
	PlexTVURL     string
	PlexAPIURL    string
	// PlexProviderURL is --plex-provider-url: the ui's address as Plex
	// reaches it, under whose /plex clustarr's metadata providers are
	// served. The PlexServer reconciler (ADR-0032) registers them there for
	// the PlexLibraries on clustarr's agent; empty leaves those libraries
	// out of the declaration.
	PlexProviderURL string

	// ModelImage is --model-image: the engine image every Model's pod runs
	// (cmd/model; ADR-0035). Empty registers no model controller.
	// ModelService is --model-service, the chart's headless Service in
	// --namespace a model's pod answers under.
	// ModelHubEndpoint is --model-hub-endpoint: the hub a Model's hf://
	// source is downloaded from; empty is huggingface.co.
	ModelImage       string
	ModelService     string
	ModelHubEndpoint string

	// RecommendEvery is --recommend-every: the period of the recommendation
	// pass (the recommendations design, 2026-12-16, §14), which reads
	// --plex-server-url's watch history with --plex-token-secret's token and
	// writes each person's history for llm lists and recommended
	// collections, whose keeper runs beside it. 0 runs neither.
	RecommendEvery time.Duration
	// RecommendCatalogEvery is --recommend-catalog-every: the period of the
	// pass that writes the library's titles for the recommend agent
	// (controller.CatalogEvery when zero). A title that came since the last
	// pass is no candidate until the next.
	RecommendCatalogEvery time.Duration
	// RecommendRatingsDataset is --recommend-ratings-dataset: the public
	// ratings dataset the recommendation engine's models are trained from
	// (ADR-0034), used when its object is in the store; "" is none.
	RecommendRatingsDataset string
	// RecommendRatingsFetch is --recommend-ratings-fetch: the recommend
	// agent is asked to fetch the dataset itself.
	RecommendRatingsFetch bool
	// RecommendModelTick is --recommend-model-tick and RecommendModelFloor
	// --recommend-model-floor: how often a due model is looked for and the
	// least time between two trainings of a library. 0 is 5m and 24h.
	RecommendModelTick, RecommendModelFloor time.Duration
	// RecommendContentEncoder is --recommend-content-encoder: auto, facts or
	// cards.
	RecommendContentEncoder string
	// RecommendModel is --recommend-model: the Model clustarr serves that the
	// recommend agent's turns are held with, woken before a turn is due (model
	// host design §5.6). Empty is a server clustarr does not run.
	RecommendModel string
	// RecommendContentEmbedModel is --recommend-content-embed-model: the model
	// of the embeddings endpoint the recommend agent has, "" with none. It
	// says a kind with no ratings dataset takes the cards encoder under auto.
	RecommendContentEmbedModel string

	// NotifySecret is --notify-secret: the Secret in --namespace whose
	// NotifySecretKey (--notify-secret-key) holds the webhook's address the
	// notifier posts library events to (app/notify). Empty, or with no
	// --notify-rule, posts nothing and no consumer reads the events.
	// NotifyRules are the --notify-rule values, "<kind>/<event>[=<new value>]".
	NotifySecret    string
	NotifySecretKey string
	NotifyRules     []string

	CardigannDefinitionsDir string
	CardigannBundled        bool
	TraktBaseURL            string
	// FacadeAPIKeySecret is the Torznab facade's API-key Secret, in
	// --namespace, which the manager creates when absent and the index
	// agent reads (ADR-0019 §7.5).
	FacadeAPIKeySecret string

	// The remediation loop's tuning (loop spec §3.1, §3.7, §3.17).
	RemediationConcurrency         int
	RemediationBulkWritesPerSecond int
	// AuditPeriod is the remediation pacer's audit period (the ADR-0025
	// batch, A1-14): every key once per period. Lengthened only by the
	// owner's rule (docs/superpowers/plans/2026-12-01-adr25-batch.md, C3).
	AuditPeriod time.Duration
	// RemediationStart is how a start finds its work (--remediation-start,
	// the ADR-0025 batch, D1): full, or resume.
	RemediationStart     remediation.StartMode
	RemediationIOWorkers int
	// LibraryCacheBytes bounds the manager's byte cache of library objects
	// (--library-cache-bytes, the ADR-0025 batch, E4); 0 holds nothing.
	LibraryCacheBytes int64
	// SearchLivePerMinute paces live automatic searches per namespace
	// (ADR-0019 §5.4, the Pacer's search class); index-only ones are not
	// paced.
	SearchLivePerMinute int

	// BalanceNATSLeaders spreads the replicated JetStream streams' and
	// durables' leaders over the NATS servers by measured load
	// (natsbus.Bus.BalanceLeaders); single-node NATS has none to spread.
	BalanceNATSLeaders bool
	// LibraryRelay relays the library store's change feed to the bus
	// (--library-relay, on by default; librelay): the leader publishes each
	// library change to events.StreamLibrary for what runs outside the
	// manager. Off, nothing is published and the stream stays empty.
	LibraryRelay bool

	Autoscale                  bool
	ExternalMetricsBindAddress string
	ExternalMetricsService     string
	ExternalMetricsSecret      string

	// LiveTVBindAddress is the Live TV tuner's listen address; "0" disables
	// Live TV. LiveTVService is the livetv Service the installers render,
	// on which Plex is given each block's path (the direct-tuners design
	// §3).
	LiveTVBindAddress string
	LiveTVService     string

	// DataBindAddress is the data service's listen address (ADR-0028); "0"
	// serves none.
	DataBindAddress string
	// Trailers has the manager ask the trailers agent for each Movie's and
	// Series' trailer (--trailers): on where that agent runs.
	Trailers bool

	// Test seams; production leaves them zero. RESTConfig nil reads the
	// kubeconfig; SkipNameValidation lets one test binary start the manager
	// twice (controller names are process-global).
	RESTConfig         *rest.Config
	SkipNameValidation bool

	// applies is the item path's memory of its catalog applies, which Run
	// builds on the library store; nil (a test's register) is a memory that
	// lives as long as the process.
	applies itempass.Applies
	// childSync keeps the containers' child fan-out memo in the library
	// store; nil keeps it in the process.
	childSync childsync.Store
	// progress is the loop's record of its passes, owed keys and cursors
	// in the library store, which Run builds; nil (a test's register)
	// records nothing.
	progress *readwrite.Progress
	// libraryStore is the store itself, for what a start reads of its rows.
	libraryStore *library.Store
	// plexAccounts is the data service's way to plex.tv, which the Plex
	// users reconciler fills when it is registered (addPlexUsers).
	plexAccounts *dataserver.PlexAccounts
	// triggers, when set, is told the remediation loop's registered trigger
	// names (a test's).
	triggers func([]string)
	// rawSources, when set, is told which of them are raw sources.
	rawSources func([]string)
	// loop, when set, is handed the remediation loop once it is set up.
	loop func(*remediation.Reconciler)
	// loopEnd decides the last write of the loop's writers as the manager
	// stops; Run sets it with the writers.
	loopEnd *remediationmanager.LoopEnd
}

// DefaultOptions is what an unflagged `manager` runs with.
func DefaultOptions() Options {
	o := Options{Options: k8s.DefaultOptions()}
	o.LeaderElect = true
	o.DataDir, o.EngineScratchDir = "/data", "/scratch"
	o.DataClaim, o.EngineServiceAccount = downloadclient.DefaultDataClaimName, downloadclient.DefaultEngineServiceAccount
	o.EngineMemoryLimitTorrent = resource.MustParse(downloadclient.DefaultTorrentMemoryLimit)
	o.EngineMemoryLimitUsenet = resource.MustParse(downloadclient.DefaultUsenetMemoryLimit)
	o.Slots = transcodemanager.DefaultSlots()
	o.NodeLabelNVIDIA, o.NodeLabelIntel = pool.DefaultNodeLabelNVIDIA, pool.DefaultNodeLabelIntel
	o.JobWindow = transcodemanager.DefaultJobWindow
	o.GraftConcurrency = graftplan.DefaultConcurrency
	o.RecommendModelTick, o.RecommendModelFloor = 5*time.Minute, 24*time.Hour
	o.CardigannBundled = true
	o.FacadeAPIKeySecret = DefaultFacadeAPIKeySecret
	o.PlexTokenSecret = DefaultPlexTokenSecret
	o.PlexTVURL = sharing.DefaultURL
	o.NotifySecretKey = DefaultNotifySecretKey
	o.RemediationConcurrency = remediation.DefaultConcurrency
	o.RemediationBulkWritesPerSecond = remediation.DefaultBulkWritesPerSecond
	o.AuditPeriod = remediation.DefaultAuditPeriod
	o.RemediationStart = remediation.StartFull
	o.LibraryCacheBytes = DefaultLibraryCacheBytes
	o.RemediationIOWorkers = remediation.DefaultIOWorkers
	o.SearchLivePerMinute = records.DefaultRates()[records.PaceSearch]
	o.BalanceNATSLeaders = true
	o.LibraryRelay = true
	o.Autoscale = true
	o.ExternalMetricsBindAddress, o.ExternalMetricsService, o.ExternalMetricsSecret = ":6443", "external-metrics", "external-metrics-tls"
	o.LiveTVBindAddress, o.LiveTVService = ":5004", "livetv"
	o.DataBindAddress = dataservice.DefaultBindAddress
	return o
}

// parseLeaseRef reads a Lease flag's <namespace>/<name>
// (--video-transcode-lease, --intel-work-lease); empty is none.
func parseLeaseRef(s string) (types.NamespacedName, error) {
	if s == "" {
		return types.NamespacedName{}, nil
	}
	ns, name, ok := strings.Cut(s, "/")
	if !ok || strings.Contains(name, "/") {
		return types.NamespacedName{}, fmt.Errorf("%q: want <namespace>/<name>", s)
	}
	if msgs := validation.IsDNS1123Label(ns); len(msgs) > 0 {
		return types.NamespacedName{}, fmt.Errorf("namespace %q: %s", ns, strings.Join(msgs, "; "))
	}
	if msgs := validation.IsDNS1123Subdomain(name); len(msgs) > 0 {
		return types.NamespacedName{}, fmt.Errorf("name %q: %s", name, strings.Join(msgs, "; "))
	}
	return types.NamespacedName{Namespace: ns, Name: name}, nil
}

// Validate is §3.4.1's check, run before anything touches the cluster.
func (o Options) Validate() error {
	var errs []error
	for _, req := range []struct{ flag, value string }{
		{"--nats-url", o.NATSURL},
		{"--native-image", o.NativeImage},
		{"--data-claim", o.DataClaim},
		{"--engine-service-account", o.EngineServiceAccount},
		{"--data-dir", o.DataDir},
	} {
		if strings.TrimSpace(req.value) == "" {
			errs = append(errs, fmt.Errorf("%s is required", req.flag))
		}
	}
	if _, err := notify.ParseRules(o.NotifyRules); err != nil {
		errs = append(errs, fmt.Errorf("--notify-rule: %w", err))
	}
	if o.NotifySecret != "" && strings.TrimSpace(o.NotifySecretKey) == "" {
		errs = append(errs, errors.New("--notify-secret-key is required with --notify-secret"))
	}
	if o.ModelHubEndpoint != "" {
		if u, err := url.Parse(o.ModelHubEndpoint); err != nil {
			errs = append(errs, fmt.Errorf("--model-hub-endpoint: %w", err))
		} else if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			errs = append(errs, fmt.Errorf("--model-hub-endpoint %q: must be an http or https URL with a host", o.ModelHubEndpoint))
		}
	}
	for _, l := range []struct{ flag, key string }{
		{"--gpu-node-label-nvidia", o.NodeLabelNVIDIA}, {"--gpu-node-label-intel", o.NodeLabelIntel},
	} {
		if msgs := validation.IsQualifiedName(l.key); len(msgs) > 0 {
			errs = append(errs, fmt.Errorf("%s %q: %s", l.flag, l.key, strings.Join(msgs, "; ")))
		}
	}
	for _, l := range []struct {
		flag  string
		limit resource.Quantity
	}{{"--engine-memory-limit-torrent", o.EngineMemoryLimitTorrent}, {"--engine-memory-limit-usenet", o.EngineMemoryLimitUsenet}} {
		if l.limit.Sign() <= 0 {
			errs = append(errs, fmt.Errorf("%s %s: must be a positive quantity, e.g. 8Gi", l.flag, l.limit.String()))
		}
	}
	if l := o.VideoTranscodeLease; l.Name != "" && len(o.WatchNamespaces) > 0 && !slices.Contains(o.WatchNamespaces, l.Namespace) {
		errs = append(errs, fmt.Errorf("--video-transcode-lease %s: its namespace is not one --watch-namespace names, so the cache never holds it", l))
	}
	if l := o.IntelWorkLease; l.Name != "" {
		// The leader-election Role grants Lease writes in the leader-election
		// namespace alone, so a Lease anywhere else would be refused at the
		// first pass; outside a pod (no namespace known) nothing is checked.
		ns := o.LeaderElectionNamespace
		if ns == "" {
			ns = o.Namespace
		}
		if ns != "" && l.Namespace != ns {
			errs = append(errs, fmt.Errorf("--intel-work-lease %s: the Lease must be in the manager's leader-election namespace %s (its Role grants Lease writes there)", l, ns))
		}
		if len(o.WatchNamespaces) > 0 && !slices.Contains(o.WatchNamespaces, l.Namespace) {
			errs = append(errs, fmt.Errorf("--intel-work-lease %s: its namespace is not one --watch-namespace names, so the cache never holds it", l))
		}
	}
	if o.RemediationConcurrency < 1 || o.RemediationConcurrency > 64 {
		errs = append(errs, fmt.Errorf("--remediation-concurrency %d: must be 1 to 64", o.RemediationConcurrency))
	}
	if o.RemediationIOWorkers < 1 || o.RemediationIOWorkers > 64 {
		errs = append(errs, fmt.Errorf("--remediation-io-workers %d: must be 1 to 64", o.RemediationIOWorkers))
	}
	if o.SearchLivePerMinute < 1 {
		errs = append(errs, fmt.Errorf("--search-live-per-minute %d: must be 1 or more", o.SearchLivePerMinute))
	}
	if _, err := remediation.ParseStartMode(string(o.RemediationStart)); err != nil {
		errs = append(errs, fmt.Errorf("--remediation-start: %w", err))
	}
	if o.DataBindAddress != k8s.DisabledBindAddress {
		if _, _, err := net.SplitHostPort(o.DataBindAddress); err != nil {
			errs = append(errs, fmt.Errorf("--data-bind-address %q: %w", o.DataBindAddress, err))
		}
	}
	if o.LibraryCacheBytes < 0 {
		errs = append(errs, fmt.Errorf("--library-cache-bytes %d: must be 0 (no cache) or more", o.LibraryCacheBytes))
	}
	if o.AuditPeriod < time.Hour {
		errs = append(errs, fmt.Errorf("--audit-period %s: must be an hour or more", o.AuditPeriod))
	}
	if o.RemediationBulkWritesPerSecond < 0 {
		errs = append(errs, fmt.Errorf("--remediation-bulk-writes-per-second %d: must be 0 (off) or more", o.RemediationBulkWritesPerSecond))
	}
	if o.Autoscale && (o.ExternalMetricsBindAddress == "" || o.ExternalMetricsBindAddress == k8s.DisabledBindAddress) {
		errs = append(errs, errors.New("--autoscale needs --external-metrics-bind-address; pass --autoscale=false to run without the External Metrics API"))
	}
	if err := o.validateLiveTV(); err != nil {
		errs = append(errs, err)
	}
	if err := o.Options.Validate(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// libraryKinds are the kinds the manager's cache never holds (the ADR-0025
// batch, E5): its client reads them from the library store (the client's
// Query) and its controllers follow them by their change feeds, so no
// informer holds the whole kind in memory.
var libraryKinds = []client.Object{
	&catalogv1alpha1.Album{},
	&catalogv1alpha1.Audiobook{},
	&catalogv1alpha1.Book{},
	&catalogv1alpha1.Episode{},
	&catalogv1alpha1.Issue{},
	&catalogv1alpha1.MediaFile{},
}

// managerOptions is §5.6's one merged cache: the lease manager.clustarr.io,
// the pinned default field owner, Secret and ConfigMap never cached (every
// read is a by-name Get; Wave 4e's Trakt token compare-and-swap reads the
// Secret live) nor the library kinds (E5), the pool Jobs selected by
// transcode's managed-by label, and no MediaFile status.mediaInfo strip (the
// manager reads it). queriedOptions guards the cache once the library store
// is wired.
func managerOptions(o Options) ctrl.Options {
	opts := o.ManagerOptions(LeaderElectionID, o.LeaderElect)
	opts.Client.FieldOwner = string(k8s.DefaultFieldOwner)
	opts.Client.Cache = &client.CacheOptions{DisableFor: append([]client.Object{&corev1.Secret{}, &corev1.ConfigMap{}}, libraryKinds...)}
	opts.Cache.ByObject = map[client.Object]cache.ByObject{
		&batchv1.Job{}: pool.PoolJobCache(o.Namespace),
		// 4.9 of the 5.7 MB of talos's 750 definitions is spec.yaml, which
		// the manager reads through its API reader alone.
		&indexv1alpha1.IndexerDefinition{}: {Transform: func(obj any) (any, error) {
			obj, err := k8s.CacheTransform(obj)
			if err != nil {
				return obj, err
			}
			return idxclients.StripDefinitionYAML(obj)
		}},
	}
	if o.LiveTVBindAddress != k8s.DisabledBindAddress && o.LiveTVService != "" {
		// The provider controller reads whether the Live TV executor is
		// reachable from the livetv Service's EndpointSlices (ADR-0025 part
		// 8): those slices alone are cached, never the cluster's.
		opts.Cache.ByObject[&discoveryv1.EndpointSlice{}] = cache.ByObject{
			Namespaces: map[string]cache.Config{o.Namespace: {}},
			Label:      labels.SelectorFromSet(labels.Set{discoveryv1.LabelServiceName: o.LiveTVService}),
		}
	}
	if o.SkipNameValidation {
		opts.Controller.SkipNameValidation = new(true)
	}
	return opts
}

// libraryOptions is managerOptions pointed at the library store (ADR-0024):
// the mapper, the client and every informer of a library kind, the row
// informers included -- the cache constructor is rebuilt with the wiring's
// source, since it builds those itself. Run and the package's envtests
// build their manager from this, so a test runs the cache production runs.
func libraryOptions(o Options, store *library.Store) (ctrl.Options, error) {
	opts, _, err := queriedOptions(o, store)
	return opts, err
}

// DefaultLibraryCacheBytes is --library-cache-bytes' default: 32 MiB. The
// cache compresses what it holds (about 5x) and counts each entry's own
// cost, so 32 MiB holds about half of talos's library (some 35,000
// objects) where 64 MiB of uncompressed JSON held about 20,000 and cost
// about 71 MiB of heap (2026-12-02).
const DefaultLibraryCacheBytes = 32 << 20

// queriedOptions is libraryOptions and the manager client's Query (the
// ADR-0025 batch, E4): its reads of the library kinds go to the store,
// a Get through the byte cache and a MatchingFields on a registered index
// through the kind's index table. Run sets the Query's Ready from the
// leader's indexer, and follows the feeds that keep the byte cache.
func queriedOptions(o Options, store *library.Store) (ctrl.Options, *library.Query, error) {
	opts := managerOptions(o)
	// No cache here holds managedFields (ManagerOptions' CacheTransform), so
	// the store never reads them for one.
	wiring := readwrite.Wiring(store, opts.Scheme)
	wiring.OmitManagedFields = true
	wiring.Query = queried.New(o.LibraryCacheBytes)
	if err := ctrlwire.Apply(wiring, &opts); err != nil {
		return opts, nil, err
	}
	// Every field index a controller registers on a library kind is
	// registered with the leader's indexer alone, which keeps its rows in
	// the library's index tables (the ADR-0025 batch, B3), and the client's
	// MatchingFields on a library kind are answered from them (E4); the
	// cache refuses every informer of a library kind (E5), whose watches
	// follow the change feeds.
	schemas := store.Schemas()
	opts.NewCache = libindex.NewCache(cacheguard.Guarded(opts.NewCache, schemas, opts.Scheme), opts.Scheme,
		func(gvk schema.GroupVersionKind) bool { return schemas.For(gvk) != nil }, libindex.Default)
	return opts, wiring.Query, nil
}

// validateLiveTV checks the Live TV flags unless Live TV is disabled.
func (o Options) validateLiveTV() error {
	if o.LiveTVBindAddress == k8s.DisabledBindAddress {
		return nil
	}
	if _, err := livetvmanager.TargetPort(o.LiveTVBindAddress); err != nil {
		return fmt.Errorf("--livetv-bind-address: %w", err)
	}
	if strings.TrimSpace(o.LiveTVService) == "" {
		return errors.New("--livetv-service is required unless --livetv-bind-address is 0")
	}
	return nil
}
