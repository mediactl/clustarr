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

// Package usenet is the NNTP half of [download.Client]: it turns a .nzb body
// into finished content under a data directory, and reports the transfer the
// way grab's controllers expect.
//
// # What it owns end to end
//
// Parse the NZB, fetch every article over a bounded multi-provider connection
// pool, yEnc-decode each part straight to its authoritative offset, verify and
// repair with par2, unpack, clean up, and publish with one atomic rename. The
// stages surface as commonv1alpha1.DownloadStage values and the article
// accounting surfaces as [download.Item].Health, which is this client's alone
// to populate.
//
// # Why the connection pool is hand-written
//
// Plan ruling R9. github.com/javi11/nntppool/v4 would have supplied the pool,
// 430 failover, pipelining and quota accounting, but it is cgo-only --
// verified both ways -- and cmd/clustarr is a single binary built
// CGO_ENABLED=0 onto distroless/static, the same constraint ADR-0003 R8
// already settled for the SQLite driver. So pool.go and conn.go are ours. See
// conn.go for why github.com/Tensai75/nntp could not supply the one
// connection under it either.
//
// # What it deliberately does not do
//
// It does not seed, so [Client.SetSeedCriteria] is a no-op; the reasoning is
// on the interface. It reports nothing anywhere -- the engine runnable writes
// its transfer records -- and it never reads a Secret: the caller resolves
// provider credentials into [Provider].
package usenet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/time/rate"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	"github.com/mediactl/clustarr/pkg/download"
	"github.com/mediactl/clustarr/pkg/fsops"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// ErrUnsupportedPayload is returned by [Client.Add] for a magnet URI. A usenet
// client has no way to resolve one, and silently accepting it would strand the
// Download in Queued forever.
var ErrUnsupportedPayload = errors.New("usenet: a usenet client needs an nzb payload, not a magnet uri")

// Config configures one usenet client.
type Config struct {
	// Providers are the NNTP servers, credentials already resolved.
	Providers []Provider

	// ScratchDir is the node-local working area: part files, par2 volumes and
	// the _UNPACK_ directory live here. Research note §5 puts it on local NVMe
	// because assembly is heavy random I/O and NFS latency triples it.
	ScratchDir string

	// DataDir is the shared volume the importer reads, and the root the
	// free-space check and every removal are contained to. It must be the
	// volume the library is on, or the importer's hardlink degrades to a
	// copy.
	DataDir string

	// PublishDir is where finished content is published, as
	// <PublishDir>/<category>/<name>. Empty means DataDir. It must be on the
	// same filesystem as ScratchDir for the publish to be one rename;
	// fsops.MoveAtomic falls back to a copy across filesystems.
	PublishDir string

	// Repairer verifies and repairs par2 sets; nil means no repair (a set
	// that needs one fails with ErrPar2Unavailable). The engine installs a
	// LibraryRepairer that runs par2go in a child of the agent.
	Repairer Repairer

	// BaseContext carries the logger and tracer for the jobs New resumes
	// from disk, which have no caller's context to inherit; nil means
	// context.Background, and a resumed job then logs nowhere.
	BaseContext context.Context

	// PostProcess controls repair, unpacking and cleanup.
	PostProcess PostProcess

	// PropagationDelay is how long after posting a release may be started, so
	// articles have time to propagate. Zero disables the wait.
	PropagationDelay time.Duration

	// PreCheck STATs every article before committing disk and quota.
	PreCheck bool

	// AbortHealthPercent is the article-health floor. A download below it --
	// or below the NZB's own par2 critical health -- gets [Config.HealthAction].
	// Zero means the default (90), matching UsenetSpec's own default.
	AbortHealthPercent int32

	// HealthAction is what a breach of the health floor does
	// (UsenetSpec.healthAction). HealthActionDelete fails the job with
	// DownloadFailureMissingArticles, which blocklists the release.
	// HealthActionPause -- and the zero value, matching the CRD default --
	// holds the job paused for an operator, NZBGet's HealthCheck=pause:
	// [download.Item.HealthPaused] reports it, [Client.Resume] leaves it in
	// place, and [Client.Pause] followed by [Client.Resume] continues the job
	// with the health check off, which is what resuming a health-paused
	// download does in NZBGet (QueueCoordinator::CheckHealth skips a job
	// whose HealthPaused flag is already set).
	HealthAction downloadv1alpha1.HealthAction

	// PipelineDepth is how many commands one connection keeps in flight.
	PipelineDepth int

	// MaxArticleBytes caps one decoded article.
	MaxArticleBytes int64

	// MaxNZBBytes caps a .nzb payload.
	MaxNZBBytes int64

	// Workers is how many fetch goroutines a transfer runs. Zero means the
	// largest share one grant can carry (a primary's connections over
	// MaxActive); the grant's limiter bounds how many fetch at once, so
	// more workers than the grant only wait.
	Workers int

	ConnectTimeout time.Duration
	IOTimeout      time.Duration

	// DownloadTimeout bounds a whole job, measured from its first Add
	// (AddedAt, so a restart does not extend it) and including time spent
	// paused. A job still running at the deadline fails with
	// DownloadFailureTimeout (UsenetSpec.downloadTimeout). Zero means no
	// deadline.
	DownloadTimeout time.Duration

	// ProviderRetryDelay is how long a job waits before trying again when no
	// configured server could be asked for its articles
	// ([ErrProvidersUnavailable]). Zero means [defaultProviderRetryDelay].
	ProviderRetryDelay time.Duration

	// StallTimeout fails a transferring job that completes no article for
	// this long as stalled (blocklisted, like a stalled torrent). Paused
	// time and time waiting for an unaskable provider do not count. Zero
	// means never.
	StallTimeout time.Duration

	// FreeBytes reports the free bytes on a path, for the disk pre-flight
	// every job runs before its transfer. nil means fsops.FreeBytes.
	FreeBytes func(path string) (int64, error)

	// ArticleRetryDelay is how long the job waits before its one retry pass
	// over the articles every server said were missing, so a propagation
	// or sync gap has a chance to close. Zero means
	// [defaultArticleRetryDelay]; a negative value means no wait.
	ArticleRetryDelay time.Duration

	// MaxActive is how many jobs fetch articles at once; the rest wait
	// Queued for a transfer slot (priority.go), the best class first and
	// then the oldest. Zero means [defaultMaxActive].
	MaxActive int

	// Ledger is the shared record of connections in use per provider
	// account (spec 2026-10-16 §3); nil means a [LocalLedger] of this
	// process alone, which is exactly a one-pod install.
	Ledger Ledger

	// Holder prefixes every grant's holder ("<Holder>/<transfer id>"): the
	// engine's name. Empty means "usenet".
	Holder string

	// GrantRenewInterval is how often the client renews its grants in the
	// ledger. Zero means [defaultGrantRenewInterval].
	GrantRenewInterval time.Duration

	// MaxPostProcess is how many jobs verify, repair, unpack and publish
	// at once; a finished transfer waits Queued for its turn. Zero means
	// [defaultMaxPostProcess].
	MaxPostProcess int

	// MaxPublish is how many of the post-processing jobs copy their content
	// onto the data volume at once ([job.publish]); the others wait in
	// their post-processing slot. Zero means [defaultMaxPublish].
	MaxPublish int

	// GrowGrants makes a transfer's grant work-conserving (spec 2026-11-27
	// §10.5): it asks for the pod's whole budget on its server divided
	// among the transfers running there, and is resized at every renewal,
	// so a short queue uses the connections a full one would. Off, a
	// transfer holds its server's static share of a slot for its whole
	// life.
	GrowGrants bool

	// Limiter bounds the bytes per second the client reads from its
	// providers, every connection together: the engine's bandwidth budget
	// (spec 2026-11-27 §5.3). The caller owns it and may change its rate
	// while the client runs; nil is no bound.
	Limiter *rate.Limiter

	// ScratchBudget is the bytes of ScratchDir the started jobs may need at
	// once (scratch.go): a job starts its transfer only while its peak --
	// [job.scratchNeed], its articles and their unpacked copy plus headroom
	// -- fits beside every other started job's, and holds it until its files
	// leave ScratchDir. Zero is no budget, the free-space pre-flight alone.
	ScratchBudget int64
}

// defaultMaxActive is [Config.MaxActive]'s default. Without a cap every
// job ran at once -- each re-attached at start, each with a worker per
// connection of every provider -- and an engine resuming a dozen jobs
// with two archives unpacking ran out of its 8 GiB on every start,
// seventy times in six days (2026-10-14). SABnzbd and NZBGet fill their
// connections from the head of the queue; two jobs keep them busy while
// one finishes its tail.
const defaultMaxActive = 2

// defaultMaxPostProcess is [Config.MaxPostProcess]'s default: SABnzbd's
// and NZBGet's (PostStrategy=sequential) one job at a time, since repair
// and unpack are the engine's heaviest work.
const defaultMaxPostProcess = 1

// defaultMaxPublish is [Config.MaxPublish]'s default. With the working area
// on the node's own disk, a publish is a copy onto the NAS, and each copy
// keeps fsops' copyWriters chunks in flight on the node's one NFS
// connection. Eight at once (talos, 2026-10-28) queued up to 2 GiB there,
// of which the NAS took about 156 MB/s, and every other NFS call from the
// node waited behind it. The remediation loop's stats took 400 ms there
// and 3 ms from another node, so its I/O pool saturated and swaps waited
// minutes for their probes. Two copies carry what the NAS takes.
const defaultMaxPublish = 2

// defaultProviderRetryDelay is [Config.ProviderRetryDelay]'s default. It is
// the pool's own refused-connection penalty, so a retry lands just as a
// penalised provider becomes available again rather than finding it still
// sitting out.
const defaultProviderRetryDelay = penaltyRefused

// defaultArticleRetryDelay is [Config.ArticleRetryDelay]'s default: NZBGet's
// ArticleInterval.
const defaultArticleRetryDelay = 10 * time.Second

// PostProcess mirrors downloadv1alpha1.PostProcessSpec with its pointers
// resolved.
type PostProcess struct {
	Par2            bool
	Unpack          bool
	DeleteArchives  bool
	CleanupPatterns []string
}

// Client is the usenet [download.Client].
type Client struct {
	cfg Config
	// freeBytes is Config.FreeBytes with its default applied.
	freeBytes func(path string) (int64, error)
	pool      *Pool
	repairer  Repairer
	// baseCtx is Config.BaseContext without its cancellation, for jobs
	// resumed from disk.
	baseCtx context.Context

	workers int

	// maxActive is how many jobs transfer at once: Config.MaxActive with
	// its default applied (maxActiveCap), or fewer under an engine budget
	// ([Client.SetBudget]); the client lock guards slots, the jobs holding
	// a transfer slot (priority.go).
	maxActive    atomic.Int32
	maxActiveCap int
	// shares is each primary's share per transfer ([primaryShares]) at
	// maxActive, and budgets what transfers may hold of it
	// ([transferBudgets]).
	shares  atomic.Pointer[map[string]int]
	budgets map[string]int
	// members is the pod's standing on its accounts, and rebalanceKick
	// asks the renewal loop to write it and resize the grants now
	// (fleet.go).
	members       membership
	rebalanceKick chan struct{}
	// parkCh is closed when a transfer gives connections back by
	// shrinking ([Client.parkSignal]).
	parkMu sync.Mutex
	parkCh chan struct{}
	// post holds one token per job verifying, repairing, unpacking or
	// publishing: Config.MaxPostProcess of them.
	post chan struct{}
	// publish holds one token per job copying its content onto the data
	// volume: Config.MaxPublish of them, taken inside a post token.
	// publishLarge holds one per large job among them, one fewer (never
	// under one): a large copy never takes the last token (waitToPublish).
	publish      chan struct{}
	publishLarge chan struct{}

	// ledger is Config.Ledger with its default applied, holder
	// Config.Holder's, and stopRenew ends renewLoop.
	ledger    Ledger
	holder    string
	stopRenew chan struct{}

	mu    sync.Mutex
	jobs  map[string]*job
	slots map[*job]struct{}
	// kick wakes the slot queue's loop when a waiting job may have its turn
	// ([Client.turnChanged]), and rank caches the highest class transferring
	// ([Client.outranked]); both spare the client lock (priority.go).
	kick chan struct{}
	// waiting, under mu, is each job waiting for a transfer slot and the
	// ticket the slot queue closes when it gives it one ([Client.wantSlot]);
	// stopQueue stops the queue's loop.
	waiting   map[*job]chan struct{}
	stopQueue chan struct{}
	// queueLooks counts the queued jobs the slot queue has looked at, for
	// tests: what waiting costs.
	queueLooks atomic.Int64
	rank       rankCache
	// scratch is each started job's scratch reservation and scratchHeld
	// their total (scratch.go), written under mu; scratchHeld is read
	// lock-free for a job's message.
	scratch     map[*job]int64
	scratchHeld atomic.Int64

	closeOnce sync.Once
	wg        sync.WaitGroup
}

var _ download.Client = (*Client)(nil)

// New builds a usenet client and re-attaches every job already in the scratch
// area.
//
// Re-attach happens here rather than lazily because an engine that reported
// ready before re-attaching would be handed work it is already doing -- plan
// ruling R4 -- and because [Client.Add] is idempotent on the id it returns,
// which it cannot be if a restart forgot the ids it had issued.
func New(cfg Config) (download.Client, error) {
	if len(cfg.Providers) == 0 {
		return nil, ErrNoProviders
	}
	if cfg.ScratchDir == "" || cfg.DataDir == "" {
		return nil, errors.New("usenet: ScratchDir and DataDir are required")
	}
	if cfg.PublishDir == "" {
		cfg.PublishDir = cfg.DataDir
	}
	if cfg.PipelineDepth <= 0 {
		cfg.PipelineDepth = defaultPipelineDepth
	}
	if cfg.MaxArticleBytes <= 0 {
		cfg.MaxArticleBytes = defaultMaxArticleBytes
	}
	if cfg.MaxNZBBytes <= 0 {
		cfg.MaxNZBBytes = defaultMaxNZBBytes
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = defaultConnectTimeout
	}
	if cfg.IOTimeout <= 0 {
		cfg.IOTimeout = defaultIOTimeout
	}
	if cfg.AbortHealthPercent <= 0 {
		cfg.AbortHealthPercent = 90
	}
	if cfg.ProviderRetryDelay <= 0 {
		cfg.ProviderRetryDelay = defaultProviderRetryDelay
	}
	switch {
	case cfg.ArticleRetryDelay == 0:
		cfg.ArticleRetryDelay = defaultArticleRetryDelay
	case cfg.ArticleRetryDelay < 0:
		cfg.ArticleRetryDelay = 0
	}

	pool, err := NewPool(cfg.Providers, cfg.PipelineDepth, cfg.ConnectTimeout, cfg.IOTimeout, cfg.MaxArticleBytes)
	if err != nil {
		return nil, err
	}

	for _, dir := range []string{cfg.ScratchDir, cfg.DataDir, cfg.PublishDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			pool.Close()
			return nil, fmt.Errorf("usenet: create %s: %w", dir, err)
		}
	}

	freeBytes := cfg.FreeBytes
	if freeBytes == nil {
		freeBytes = fsops.FreeBytes
	}
	maxActive := cfg.MaxActive
	if maxActive <= 0 {
		maxActive = defaultMaxActive
	}
	maxPost := cfg.MaxPostProcess
	if maxPost <= 0 {
		maxPost = defaultMaxPostProcess
	}
	maxPublish := cfg.MaxPublish
	if maxPublish <= 0 {
		maxPublish = defaultMaxPublish
	}
	if cfg.Ledger == nil {
		cfg.Ledger = NewLocalLedger()
	}
	if cfg.Holder == "" {
		cfg.Holder = "usenet"
	}
	if cfg.GrantRenewInterval <= 0 {
		cfg.GrantRenewInterval = defaultGrantRenewInterval
	}
	shares := primaryShares(cfg.Providers, maxActive)
	budgets := transferBudgets(cfg.Providers)
	workers := cfg.Workers
	if workers <= 0 {
		// One goroutine per connection the largest grant could carry; the
		// grant's limiter (grant.go) bounds how many fetch at once. A
		// grant that grows may carry a primary's whole budget.
		largest := shares
		if cfg.GrowGrants {
			largest = budgets
		}
		for _, n := range largest {
			workers = max(workers, n)
		}
		workers = max(workers, 1)
	}
	c := &Client{
		cfg:           cfg,
		freeBytes:     freeBytes,
		pool:          pool,
		repairer:      cfg.Repairer,
		baseCtx:       context.Background(),
		workers:       workers,
		maxActiveCap:  maxActive,
		budgets:       budgets,
		members:       membership{weight: defaultWeight, others: map[string]int64{}},
		rebalanceKick: make(chan struct{}, 1),
		post:          make(chan struct{}, maxPost),
		publish:       make(chan struct{}, maxPublish),
		publishLarge:  make(chan struct{}, max(1, maxPublish-1)),
		jobs:          map[string]*job{},
		slots:         map[*job]struct{}{},
		scratch:       map[*job]int64{},
		ledger:        cfg.Ledger,
		holder:        cfg.Holder,
		stopRenew:     make(chan struct{}),
		kick:          make(chan struct{}, 1),
		waiting:       map[*job]chan struct{}{},
		stopQueue:     make(chan struct{}),
	}
	c.maxActive.Store(int32(maxActive))
	c.shares.Store(&shares)
	for _, sp := range pool.servers {
		sp.limiter = cfg.Limiter
	}
	if c.repairer == nil {
		c.repairer = noRepairer{}
	}
	if cfg.BaseContext != nil {
		c.baseCtx = context.WithoutCancel(cfg.BaseContext)
	}
	// The quota counts every pod has written, before a job asks a metered
	// provider for anything.
	c.syncUsage(c.baseCtx)
	if err := c.reattach(); err != nil {
		pool.Close()
		return nil, err
	}
	c.wg.Add(2)
	go c.renewLoop(c.stopRenew)
	go c.queueLoop(c.stopQueue)
	return c, nil
}

// manifest is the crash-recovery record for one job. It is the only file in
// the scratch area written through fsops.AtomicWrite, because it is the only
// one that must be either wholly the old version or wholly the new: a torn
// manifest would lose every id the client had issued.
type manifest struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Title      string `json:"title,omitempty"`
	Category   string `json:"category"`
	Status     string `json:"status"`
	Stage      string `json:"stage"`
	Reason     string `json:"reason,omitempty"`
	Message    string `json:"message,omitempty"`
	OutputPath string `json:"outputPath,omitempty"`
	Imported   bool   `json:"imported,omitempty"`
	Encrypted  bool   `json:"encrypted,omitempty"`
	Paused     bool   `json:"paused,omitempty"`
	// Priority is the job's spec.priority class; see [job.getPriority].
	Priority string `json:"priority,omitempty"`
	// HealthPaused and HealthOverride are the health action's state; see
	// [job.healthPaused]. Persisted so a restart neither resumes a job an
	// operator has not looked at nor re-pauses one they told to carry on.
	HealthPaused   bool `json:"healthPaused,omitempty"`
	HealthOverride bool `json:"healthOverride,omitempty"`

	// Renames maps a file's on-the-wire name to the name it carries now,
	// after the par2 hash16k and magic-byte renames (rename.go).
	Renames map[string]string `json:"renames,omitempty"`
	// AddedAt is when the job was first added -- [download.Item.AddedAt],
	// which an orphan reaper ages the transfer by. A manifest written before
	// it existed decodes to zero, which the reaper reads as "unknown".
	AddedAt time.Time `json:"addedAt,omitzero"`
	Done    []bitset  `json:"done,omitempty"`
	Failed  []bitset  `json:"failed,omitempty"`
	// Sizes is each file's decoded size from its yEnc header (job.sizes);
	// a manifest from before it carries none, and such a file is not held
	// to a size at publish.
	Sizes []int64 `json:"sizes,omitempty"`
	// WireNames is each file's name from its yEnc header (job.wireNames);
	// a manifest from before it carries none.
	WireNames []string `json:"wireNames,omitempty"`
	// Journal is the engine's per-transfer journal (ADR-0019 §6.7), an
	// opaque document this client stores and never reads
	// ([download.Journaled]).
	Journal json.RawMessage `json:"journal,omitempty"`
}

const (
	manifestName = "manifest.json"
	nzbName      = "source.nzb"
)

// job is one transfer.
type job struct {
	client *Client

	id       string
	name     string
	category string
	dir      string
	// title is [download.AddRequest.Title], the release's title, which a
	// lone obfuscated file is published under ([job.publishName]).
	title string

	// nzb is the parsed payload. The payload itself is only on disk
	// (nzbName), which is what a restart re-parses: held here too, it was
	// read by nothing (180 MB across 204 jobs on talos, 2026-10-15).
	nzb *nzbJob

	abortHealth int32

	// prio is the job's spec.priority class, a commonv1alpha1.DownloadPriority.
	// [Client.SetPriority] changes it after the Add, and [Client.outranked]
	// reads it for other jobs under only the client lock, so it is atomic
	// rather than guarded by mu. See [job.getPriority].
	prio atomic.Value

	// waitingSlot is true while the job waits for a transfer slot or behind
	// a higher-priority transfer ([job.waitForTurn]), and waitingPost while
	// it waits for its turn to post-process ([job.waitToPostProcess]);
	// [download.Item.WaitingTurn] reports either. waitingPublish is true
	// while it waits for a publish token ([job.waitToPublish]).
	waitingSlot    atomic.Bool
	waitingPost    atomic.Bool
	waitingPublish atomic.Bool
	// holdsSlot mirrors the job's place in the client's slots, written under
	// the client lock, so the per-batch turn check reads it without that
	// lock. offSlot is set once the transfer gave its slot back for the
	// end-of-transfer retry and chase ([job.transfer]), and cleared when a
	// transfer starts.
	holdsSlot atomic.Bool
	offSlot   atomic.Bool
	// waitingSpace is true while it waits for its scratch reservation
	// ([Config.ScratchBudget]): a kind of waiting for a slot.
	waitingSpace atomic.Bool
	// waitingGrant is true while it is parked for connections
	// ([job.takeGrant]); grant, under mu, is the transfer's live grant and
	// limiter bounds the fetch workers to it (grant.go).
	waitingGrant atomic.Bool
	// wantsTransferGrant is true while the grant it is parked for is the
	// transfer's own, not a chase's: the pod's other transfers then give
	// way ([Client.rebalance]).
	wantsTransferGrant atomic.Bool
	grant              *grant
	limiter            *connLimiter
	// grantMu serialises ensureGrant, so workers that find no grant
	// together take one between them rather than one each.
	grantMu sync.Mutex
	// preferred, under mu, is the primary the transfer's grants are taken
	// on first (moveGrant), "" for the primaries' order.
	preferred string
	// chaseMu serialises the chase (segment.go): workers that breach
	// together run one between them, and the others fetch on meanwhile
	// ([job.healthGate]).
	chaseMu sync.Mutex

	// addedAt is fixed at the first Add and restored from the manifest on
	// re-attach, so it is read without mu too.
	addedAt time.Time

	// checkpointMu serialises checkpoint: one manifest write at a time, each
	// taking its snapshot inside the section, so the newest snapshot is
	// always the last one renamed into place. Without it two concurrent
	// checkpoints (a Resume beside the transfer's own progress write) raced on
	// fsops.AtomicWrite's single ".partial" name -- one rename moved the
	// other's file away and failed it -- and an older snapshot could land
	// after a newer one. It is separate from mu so a slow fsync still never
	// stalls the fetch workers.
	checkpointMu sync.Mutex

	mu      sync.Mutex
	status  download.Status
	stage   commonv1alpha1.DownloadStage
	reason  commonv1alpha1.DownloadFailureReason
	message string
	// grantMessage is the message a connection grant last set, cleared
	// with it when the transfer ends (clearGrantMessage).
	grantMessage string
	outputPath   string
	downloaded   int64
	lastProgress time.Time
	// stageStarted is when the job entered its current stage (setStage),
	// for the elapsed time postProcessMessageLocked reports.
	stageStarted time.Time
	// unpack counts what the extracting stage has written, and
	// archiveBytes is the size of the archives it is unpacking.
	unpack       *unpackProgress
	archiveBytes int64
	lastError    error
	encrypted    bool
	imported     bool

	// healthPaused is set when the health floor is breached under the pause
	// health action ([job.breach]); the job is paused with it, and only an
	// operator's Pause (which clears it and sets healthOverride) followed by
	// a Resume carries on. healthOverride turns the health check off for the
	// rest of the job, so the breach that paused it does not pause it again.
	healthPaused   bool
	healthOverride bool

	// retried is set once retryFailed has run; retryMu lets one of the
	// workers that reach it at the same time through the gate run it, and
	// the others fetch on.
	retryMu sync.Mutex
	retried bool

	// renames is the manifest's Renames, kept in step by renameObfuscated.
	renames map[string]string
	// journal is the manifest's Journal ([Client.SetJournal]).
	journal []byte
	// par2Names is every name the par2 set records, from renameObfuscated,
	// for adoptRepairedSet.
	par2Names []string
	// par2Sets is what renameObfuscated read of the job's par2 sets, for
	// repair to tell which set covers which file when there are several.
	par2Sets *par2Sets
	// damagedHead is set by renameObfuscated when a file's first 16 KiB are
	// not what the par2 set records for it, so repair's quick check, which
	// trusts the articles' CRCs, does not skip par2.
	damagedHead bool
	// splitParts are the files that are pieces of one file of the par2 set,
	// by index, with the name of that file (rename.go, splitPlan). Guarded
	// by mu; not kept in the manifest: a restart reads the set again.
	splitParts map[int]string

	done       []bitset
	failedSegs []bitset
	// sizes is each file's decoded size from its first article's yEnc
	// header (fetchFirstArticles), which the file is preallocated to and
	// verifyContent holds it to before anything is published; zero while
	// the first article has not arrived. Kept in the manifest.
	sizes []int64
	// wireNames is each file's name as its poster gave it: the name= of
	// its first article's yEnc header, "" until that article arrives, from
	// whichever server and by whichever fetch (writeSegment). The NZB's
	// subject is the indexer's account of the same file and can differ
	// (renameStrayVolumes). Kept in the manifest.
	wireNames []string
	// exhausted marks the failed segments every server has refused: what
	// the health verdict counts (segment.go, healthVerdict). A segment a
	// later fetch recovers leaves it.
	exhausted      []bitset
	publishedFiles []download.File
	// fromBackup counts the articles a backup server has supplied, and
	// backupWithheld the ones a chase did not ask a backup for because they
	// are more than a fill (segment.go, overBackupShare). Guarded by mu; not
	// kept in the manifest, so a restart counts again from none.
	fromBackup     int
	backupWithheld int
	// lacking are the primaries this transfer found not to hold its post,
	// askedOn and refusedOn what its workers asked each for and were
	// refused, and requeue the articles a server it left refused, which the
	// next primary is asked for (leave.go). leaveSpent is the judgement
	// forgotten for good: every primary was left and the transfer had
	// fetched more than it was refused. Guarded by mu; none is kept in the
	// manifest, so a restart judges again, once.
	lacking    map[string]bool
	askedOn    map[string]int
	refusedOn  map[string]int
	requeue    []seg
	leaveSpent bool

	paused atomic.Bool
	rate   rateMeter

	// cancel and running are guarded by mu. A job that was re-attached in a
	// terminal state is never started, so waiting on finished would block for
	// the whole grace period -- which is why "is it running" is tracked
	// rather than inferred from cancel being non-nil.
	cancel   context.CancelFunc
	running  bool
	finished chan struct{}
}

// stop cancels the job and returns a channel that closes when its goroutine
// has left, or nil when it was never started.
func (j *job) stop() <-chan struct{} {
	j.mu.Lock()
	cancel, running := j.cancel, j.running
	j.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if !running {
		return nil
	}
	return j.finished
}

func (j *job) downloadedBytes() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.downloaded
}

func (j *job) setStage(stage commonv1alpha1.DownloadStage, status download.Status) {
	j.mu.Lock()
	changed := stage != j.stage
	if changed {
		j.stageStarted = time.Now()
	}
	j.stage, j.status = stage, status
	j.mu.Unlock()
	if changed && j.client != nil {
		// A job entering or leaving its transfer moves who outranks whom.
		j.client.turnChanged()
	}
	_ = j.checkpoint()
}

func (j *job) fail(reason commonv1alpha1.DownloadFailureReason, err error) {
	j.mu.Lock()
	j.status = download.StatusFailed
	j.stage = commonv1alpha1.DownloadStageDone
	j.reason = reason
	if err != nil {
		j.message = err.Error()
		j.lastError = err
	}
	j.mu.Unlock()
	_ = j.checkpoint()
}

// checkpoint persists the manifest. The bitsets are copied under mu and
// written outside it, so a slow fsync does not stall every fetch worker;
// checkpointMu keeps two checkpoints from overlapping (see its doc).
func (j *job) checkpoint() error {
	j.checkpointMu.Lock()
	defer j.checkpointMu.Unlock()
	j.mu.Lock()
	m := manifest{
		ID:             j.id,
		Name:           j.name,
		Title:          j.title,
		Category:       j.category,
		Status:         string(j.status),
		Stage:          string(j.stage),
		Reason:         string(j.reason),
		Message:        j.message,
		OutputPath:     j.outputPath,
		Imported:       j.imported,
		Encrypted:      j.encrypted,
		Paused:         j.paused.Load(),
		Priority:       string(j.getPriority()),
		HealthPaused:   j.healthPaused,
		HealthOverride: j.healthOverride,
		Renames:        j.renames,
		AddedAt:        j.addedAt,
		Done:           cloneBitsets(j.done),
		Failed:         cloneBitsets(j.failedSegs),
		Sizes:          append([]int64(nil), j.sizes...),
		WireNames:      append([]string(nil), j.wireNames...),
		Journal:        append(json.RawMessage(nil), j.journal...),
	}
	j.mu.Unlock()

	buf, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("usenet: encode manifest: %w", err)
	}
	return fsops.AtomicWrite(filepath.Join(j.dir, manifestName), bytes.NewReader(buf), 0o644)
}

func cloneBitsets(in []bitset) []bitset {
	out := make([]bitset, len(in))
	for i, b := range in {
		out[i] = append(bitset(nil), b...)
	}
	return out
}

// reattach rebuilds the job table from the scratch area: every job is read
// first, then all are put in the table and the unfinished started under the
// client lock, as Add does. The table is the lock's -- a started job asks
// for its turn at once, and outranked iterates the table -- and writing it
// bare while starting each job as it was read killed the usenet engine with
// "concurrent map iteration and map write" on talos, re-attaching about 200
// jobs over NFS (2026-10-15).
func (c *Client) reattach() error {
	entries, err := os.ReadDir(c.cfg.ScratchDir)
	if err != nil {
		return fmt.Errorf("usenet: read scratch: %w", err)
	}
	var loaded []*job
	for _, catDir := range entries {
		if !catDir.IsDir() {
			continue
		}
		jobs, err := os.ReadDir(filepath.Join(c.cfg.ScratchDir, catDir.Name()))
		if err != nil {
			return fmt.Errorf("usenet: read scratch category: %w", err)
		}
		for _, jd := range jobs {
			if !jd.IsDir() {
				continue
			}
			dir := filepath.Join(c.cfg.ScratchDir, catDir.Name(), jd.Name())
			j, err := c.loadJob(dir)
			if err != nil {
				// A job whose manifest is unreadable is left on disk and
				// skipped rather than deleted: the files may be most of a
				// 50GB transfer, and an operator can see why.
				continue
			}
			loaded = append(loaded, j)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, j := range loaded {
		c.jobs[j.id] = j
	}
	for _, j := range loaded {
		if j.status != download.StatusCompleted && j.downloaded > 0 {
			c.reserveScratchLocked(j, true) // its files are on disk already
		}
	}
	for _, j := range loaded {
		if j.status != download.StatusCompleted && j.status != download.StatusFailed {
			c.start(c.baseCtx, j)
		}
	}
	return nil
}

func (c *Client) loadJob(dir string) (*job, error) {
	raw, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	payload, err := os.ReadFile(filepath.Join(dir, nzbName))
	if err != nil {
		return nil, err
	}
	parsed, err := parseNZB(payload, c.cfg.MaxNZBBytes)
	if err != nil {
		return nil, err
	}
	j := c.newJob(m.ID, m.Name, m.Category, dir, parsed)
	j.title = m.Title
	j.status = download.Status(m.Status)
	j.stage = commonv1alpha1.DownloadStage(m.Stage)
	j.reason = commonv1alpha1.DownloadFailureReason(m.Reason)
	j.message = m.Message
	j.outputPath = m.OutputPath
	j.imported = m.Imported
	j.encrypted = m.Encrypted
	j.paused.Store(m.Paused)
	j.prio.Store(commonv1alpha1.DownloadPriority(m.Priority))
	j.healthPaused = m.HealthPaused
	j.healthOverride = m.HealthOverride
	j.renames = m.Renames
	applyRenames(j.nzb.Files, m.Renames)
	j.addedAt = m.AddedAt
	j.journal = append([]byte(nil), m.Journal...)
	restoreBitsets(j.done, m.Done)
	restoreBitsets(j.failedSegs, m.Failed)
	copy(j.sizes, m.Sizes)
	copy(j.wireNames, m.WireNames)
	for i := range j.done {
		j.downloaded += completedBytes(parsed.Files[i], j.done[i])
	}
	return j, nil
}

func restoreBitsets(dst, src []bitset) {
	for i := range dst {
		if i < len(src) && len(src[i]) == len(dst[i]) {
			copy(dst[i], src[i])
		}
	}
}

func completedBytes(f nzbFile, done bitset) int64 {
	var n int64
	for i := range f.Segments {
		if done.has(i) {
			n += f.Segments[i].Bytes
		}
	}
	return n
}

func (c *Client) newJob(id, name, category, dir string, parsed *nzbJob) *job {
	j := &job{
		client:      c,
		id:          id,
		name:        name,
		category:    category,
		dir:         dir,
		nzb:         parsed,
		abortHealth: c.cfg.AbortHealthPercent,
		status:      download.StatusQueued,
		stage:       commonv1alpha1.DownloadStageFetchingMetadata,
		reason:      commonv1alpha1.DownloadFailureNone,
		finished:    make(chan struct{}),
		limiter:     newConnLimiter(),
	}
	j.prio.Store(commonv1alpha1.DownloadPriority(""))
	j.done = make([]bitset, len(parsed.Files))
	j.failedSegs = make([]bitset, len(parsed.Files))
	j.exhausted = make([]bitset, len(parsed.Files))
	j.sizes = make([]int64, len(parsed.Files))
	j.wireNames = make([]string, len(parsed.Files))
	for i := range parsed.Files {
		j.done[i] = newBitset(len(parsed.Files[i].Segments))
		j.failedSegs[i] = newBitset(len(parsed.Files[i].Segments))
		j.exhausted[i] = newBitset(len(parsed.Files[i].Segments))
	}
	return j
}

// Info reports the client's own state.
func (c *Client) Info(_ context.Context) (download.Info, error) {
	free, err := fsops.FreeBytes(c.cfg.DataDir)
	if err != nil {
		// Zero means "not known", which the DownloadClient controller reports
		// as DiskSpaceOK=Unknown rather than as a full disk.
		free = 0
	}

	info := download.Info{
		Protocol:       commonv1alpha1.ProtocolUsenet,
		Implementation: "nntp",
		Version:        implementationVersion,
		FreeBytes:      free,
	}

	c.mu.Lock()
	jobs := make([]*job, 0, len(c.jobs))
	for _, j := range c.jobs {
		jobs = append(jobs, j)
	}
	c.mu.Unlock()

	for _, j := range jobs {
		switch j.snapshotStatus() {
		case download.StatusDownloading, download.StatusWarning:
			info.Active++
			info.DownloadRateBps += j.rate.bps()
		case download.StatusQueued, download.StatusPaused:
			info.Queued++
		case download.StatusCompleted, download.StatusFailed:
		}
	}
	// Seeding stays zero: a usenet transfer uploads nothing and has no swarm.
	return info, nil
}

// implementationVersion identifies this engine in status messages. It is not a
// metric label and nothing branches on it.
const implementationVersion = "clustarr-usenet/1"

// Add starts one transfer and returns the client's id for it.
//
// The id is a hash of the .nzb payload, which is what makes Add idempotent:
// the same payload added twice returns the same id and the running transfer,
// so a controller that did not observe the first Add cannot start a second
// copy of the same download.
//
// That holds for one Download. A payload already running under another name
// is another Download of the same release -- two library items that each took
// it -- and gets a transfer and an output folder of its own, under an id
// that carries its name (nameScopedID). Handed the first one's job, the
// second read "done" at an output folder the first's import had already
// emptied and removed, and its own import could never find a file: four
// issues of "Transmetropolitan" on talos, grabbed by five volumes of that
// title, were held for a person a day later (2026-12-14).
func (c *Client) Add(ctx context.Context, req download.AddRequest) (string, error) {
	ctx, span := tracing.Start(ctx, "usenet.client.add")
	defer span.End()

	if req.Magnet != "" {
		return "", fmt.Errorf("%w: %q", ErrUnsupportedPayload, req.Name)
	}
	if len(req.Payload) == 0 {
		return "", fmt.Errorf("%w: empty payload for %q", ErrUnsupportedPayload, req.Name)
	}

	parsed, err := parseNZB(req.Payload, c.cfg.MaxNZBBytes)
	if err != nil {
		return "", err
	}

	// Everything below runs under the client lock, including the two small
	// writes. Publishing a job into the map before it is started would let a
	// concurrent Remove find one with no goroutine behind it and then wait
	// out the whole grace period for a transfer that never began; Add is not
	// a hot path, and the lock is only contended by Get and List.
	c.mu.Lock()
	defer c.mu.Unlock()

	id := parsed.ID
	if existing, ok := c.jobs[id]; ok {
		if req.Name == "" || existing.name == "" || existing.name == req.Name {
			if req.Paused {
				existing.paused.Store(true)
			}
			return existing.id, nil
		}
		// Another Download's transfer of this payload: this one runs
		// beside it, unless it is already there (the name scan below).
		id = nameScopedID(parsed.ID, req.Name)
	}
	// The same Download, a different body. A newznab indexer serves a
	// slightly different .nzb on every fetch (nzbgeek varies the obfuscated
	// title and password metas), so the payload hash alone let a reconcile
	// that re-resolved after a failed status write add the release a second
	// time: two transfers of one Download, the first an orphan (2026-09-24).
	// A Download is one transfer; its name is the key that survives the
	// indexer's whims.
	if req.Name != "" {
		for _, existing := range c.jobs {
			if existing.name == req.Name {
				if req.Paused {
					existing.paused.Store(true)
				}
				return existing.id, nil
			}
		}
	}

	category := req.Category
	if category == "" {
		category = "default"
	}
	dir := filepath.Join(c.cfg.ScratchDir, safeName(category), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("usenet: create %s: %w", dir, err)
	}
	// The payload is stored before anything else: it is what a restart
	// re-parses, and an id issued for a payload that was never written is an
	// id no restart can honour.
	if err := fsops.AtomicWrite(filepath.Join(dir, nzbName), bytes.NewReader(req.Payload), 0o644); err != nil {
		return "", err
	}

	j := c.newJob(id, req.Name, category, dir, parsed)
	j.title = req.Title
	j.paused.Store(req.Paused)
	j.prio.Store(req.Priority)
	j.addedAt = req.AddedAt
	if j.addedAt.IsZero() {
		j.addedAt = time.Now()
	}
	if err := j.checkpoint(); err != nil {
		return "", err
	}

	c.start(ctx, j)
	c.jobs[id] = j
	return j.id, nil
}

func (c *Client) forget(id string) {
	c.mu.Lock()
	if j, ok := c.jobs[id]; ok {
		c.releaseScratchLocked(j) // Remove deletes its directory next
	}
	delete(c.jobs, id)
	c.mu.Unlock()
	c.turnChanged() // its slot and scratch may be free now
}

// start detaches the job from the caller's context. The reconcile that called
// Add returns long before a 50GB transfer finishes, so its cancellation must
// not reach the transfer -- but its logger and trace must, which is exactly
// what context.WithoutCancel preserves.
//
// A configured [Config.DownloadTimeout] becomes the run context's deadline,
// anchored at the job's AddedAt so a re-attached job keeps the deadline it
// was first given; [job.abort] reads its expiry as DownloadFailureTimeout.
func (c *Client) start(ctx context.Context, j *job) {
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if c.cfg.DownloadTimeout > 0 && !j.addedAt.IsZero() {
		cancel()
		runCtx, cancel = context.WithDeadline(context.WithoutCancel(ctx), j.addedAt.Add(c.cfg.DownloadTimeout))
	}
	j.mu.Lock()
	j.cancel = cancel
	j.running = true
	j.mu.Unlock()

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer cancel()
		defer close(j.finished)
		j.run(runCtx)
	}()
}

// run is the whole pipeline, in the order research note §2.6 settled on:
// propagation wait, optional pre-check, transfer, verify/repair, unpack,
// cleanup, publish.
func (j *job) run(ctx context.Context) {
	ctx = logging.With(ctx, "download", j.id, "protocol", "usenet")
	log := logging.FromContext(ctx)

	if err := j.waitForPropagation(ctx); err != nil {
		j.abort(ctx, err)
		return
	}
	if err := j.checkDiskSpace(); err != nil {
		j.abort(ctx, err)
		return
	}
	for {
		j.setStage(commonv1alpha1.DownloadStageTransferring, download.StatusDownloading)
		err := j.transfer(ctx)
		j.giveGrant(context.WithoutCancel(ctx))
		j.client.releaseSlot(j)
		if err == nil {
			break
		}
		if !errors.Is(err, ErrProvidersUnavailable) {
			j.abort(ctx, err)
			return
		}
		// No server could be asked: an outage or a credentials problem, not
		// the release. Wait and resume from the checkpointed segments; the
		// articles that were never asked for are neither done nor failed,
		// so the next pass fetches exactly those.
		if werr := j.waitForProviders(ctx, err); werr != nil {
			j.abort(ctx, werr)
			return
		}
	}

	j.clearGrantMessage()
	release, err := j.waitToPostProcess(ctx)
	if err != nil {
		j.abort(ctx, err)
		return
	}
	err = j.postProcess(ctx)
	release()
	if err != nil {
		j.abort(ctx, err)
		return
	}
	j.client.releaseScratch(j) // published: its files have left ScratchDir

	log.InfoContext(ctx, "usenet download complete",
		"output", j.snapshotOutputPath(), "articles", j.nzb.TotalSegments, "failed", j.failedArticles())
}

// waitForProviders reports cause on the job -- StatusWarning, the state
// [download.StatusWarning] documents for "a provider refusing articles" --
// and waits [Config.ProviderRetryDelay]. It returns the run context's error
// if the job is cancelled or reaches its deadline while waiting.
func (j *job) waitForProviders(ctx context.Context, cause error) error {
	j.mu.Lock()
	j.status = download.StatusWarning
	j.message = "waiting for a usenet provider: " + cause.Error()
	j.mu.Unlock()
	_ = j.checkpoint()
	logging.FromContext(ctx).WarnContext(ctx, "no usenet provider could be asked; waiting to retry",
		"download", j.id, "retryIn", j.client.cfg.ProviderRetryDelay, "err", cause)

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(j.client.cfg.ProviderRetryDelay):
	}
	j.mu.Lock()
	j.message = ""
	j.mu.Unlock()
	return nil
}

// abort maps a pipeline error onto the machine-readable reason the *arr
// failed-download contract keys off -- see [failureReason] -- and fails the
// job with it.
func (j *job) abort(ctx context.Context, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	reason := failureReason(ctx, err)
	if reason == commonv1alpha1.DownloadFailureEncrypted {
		j.mu.Lock()
		j.encrypted = true
		j.mu.Unlock()
	}
	j.fail(reason, err)
	logging.FromContext(ctx).ErrorContext(ctx, "usenet download failed", "reason", reason, "err", err)
}

// failureReason classifies a pipeline error. ctx is the job's run context:
// its deadline having passed makes the failure a timeout whatever shape the
// error took on the way out -- a par2 or unrar child killed by the deadline
// reports its own exit status, not context.DeadlineExceeded, and must not be
// read as a failed repair.
//
//   - timeout: the job's DownloadTimeout expired.
//   - encrypted: an archive needs a password.
//   - missingArticles: every server that was asked answered "no such
//     article" often enough that the health floor was crossed
//     ([ErrUnrecoverable], also the pre-check's verdict), or par2 ran and
//     could not repair the set ([ErrRepairFailed]).
//   - diskFull: the scratch or data volume is out of space (the statfs
//     guard's [fsops.ErrInsufficientSpace], or ENOSPC/EDQUOT from a write).
//   - writeError: anything else -- a filesystem error, and the local
//     configuration faults (no par2 library for a set that needs repair,
//     or par2 ending without a verdict, [ErrPar2Crashed]).
//
// The first three blocklist the release; diskFull and writeError do not
// (DownloadFailureReason.IsReleaseFault). An archive that fails to extract
// for a reason other than a password or a write is classed writeError, the
// conservative side: blocklisting needs evidence against the release. The
// articles no server gave are that evidence, when they are inside the
// archive and nothing made it whole (unpackFailure).
func failureReason(ctx context.Context, err error) commonv1alpha1.DownloadFailureReason {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
		return commonv1alpha1.DownloadFailureTimeout
	case errors.Is(err, ErrEncrypted):
		return commonv1alpha1.DownloadFailureEncrypted
	case errors.Is(err, ErrUnnameable):
		// The release's fault, and the import's verdict given early: the
		// files could not have been attributed.
		return commonv1alpha1.DownloadFailureImportRejected
	case errors.Is(err, ErrStalled):
		return commonv1alpha1.DownloadFailureStalled
	case errors.Is(err, ErrUnrecoverable), errors.Is(err, ErrArticleMissing), errors.Is(err, ErrRepairFailed):
		return commonv1alpha1.DownloadFailureMissingArticles
	case errors.Is(err, fsops.ErrInsufficientSpace), errors.Is(err, errPreflightSpace),
		errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return commonv1alpha1.DownloadFailureDiskFull
	default:
		return commonv1alpha1.DownloadFailureWriteError
	}
}

// unpackFailure is the error a failed unpack ends the download with.
//
// An archive that still lacks articles once every server has been asked,
// with no par2 set that made it whole, is opened all the same, for its own
// checksums to judge or, a few articles short, without them (postProcess).
// When the decoder then refuses it, that is the judgement, and the fault is
// the release's: [ErrUnrecoverable], which failureReason reads as
// missingArticles, so the release is blocklisted and the next one searched
// for. It ended as writeError with every other unpack failure, a local
// fault: no block, no search, and the same release free to be taken again
// when the hold on it ran out. On talos fourteen of the fifty decoder
// failures of thirty days were of this kind, "Picturing Elizabeth Her
// Life in Images" twice in forty minutes among them (2026-12-13, 23
// articles on no server, "rardecode: bad file checksum").
//
// Left as they were, since nothing there says the release is at fault: a
// failure that is the filesystem's (localUnpackFault), a stopped job, and
// any failure of an archive nothing is missing from, or that par2 found or
// made whole. The last is the decoder's account of an archive that was
// fetched entire, and says so ([download.ErrUnpackRefused]): its reason is
// writeError still, and until 2026-12-14 a person read "the files could not
// be written" for a set whose volumes were numbered wrongly.
func (j *job) unpackFailure(ctx context.Context, err error, whole bool) error {
	if ctx.Err() != nil || localUnpackFault(err) {
		return err
	}
	if whole || !j.failedInsideArchive() {
		return fmt.Errorf("%w: %w", download.ErrUnpackRefused, err)
	}
	return fmt.Errorf("%w: %d of %d articles are on no server asked, and the archive does not unpack without them: %w",
		ErrUnrecoverable, j.failedArticles(), j.nzb.TotalSegments, err)
}

// localUnpackFault reports an unpack failure that is not the decoder's
// account of the archive: the filesystem's (a write, a volume that is not
// where its name says, a full disk), or a password, which has its own
// reason.
func localUnpackFault(err error) bool {
	var (
		pathErr *fs.PathError
		linkErr *os.LinkError
		sysErr  *os.SyscallError
		errno   syscall.Errno
	)
	return errors.As(err, &pathErr) || errors.As(err, &linkErr) || errors.As(err, &sysErr) || errors.As(err, &errno) ||
		errors.Is(err, fsops.ErrInsufficientSpace) || errors.Is(err, ErrEncrypted)
}

// waitForPropagation holds a release until its articles have had time to
// spread across the backbone. Starting too early looks exactly like a release
// with missing articles, which is how a perfectly good grab gets blocklisted.
func (j *job) waitForPropagation(ctx context.Context) error {
	delay := j.client.cfg.PropagationDelay
	if delay <= 0 || j.nzb.Posted.IsZero() {
		return nil
	}
	ready := j.nzb.Posted.Add(delay)
	wait := time.Until(ready)
	if wait <= 0 {
		return nil
	}
	j.setStage(commonv1alpha1.DownloadStageFetchingMetadata, download.StatusQueued)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

// preCheck STATs every article before committing disk and quota to a release
// that is already half gone.
func (j *job) preCheck(ctx context.Context) error {
	if !j.client.cfg.PreCheck {
		return nil
	}
	j.setStage(commonv1alpha1.DownloadStageVerifying, download.StatusQueued)

	ids := make([]string, 0, j.nzb.TotalSegments)
	for _, f := range j.nzb.Files {
		for _, s := range f.Segments {
			ids = append(ids, s.ID)
		}
	}
	// On the granted server first, then only the shortfall on each other
	// server under a one-connection grant (chaseExists): the pre-check runs
	// under the ledger like every fetch, and its verdict is still "missing
	// everywhere".
	missing, err := j.client.pool.ExistsOn(ctx, ids, j.grantServer(), j.grantConnections())
	if err == nil && len(missing) > 0 {
		missing, err = j.chaseExists(ctx, missing)
	}
	if errors.Is(err, ErrProvidersUnavailable) {
		// The pre-check is an optimisation; it cannot judge a release it
		// could not look at. The transfer waits for the providers instead.
		logging.FromContext(ctx).WarnContext(ctx, "usenet pre-check skipped: no provider could be asked",
			"download", j.id, "err", err)
		return nil
	}
	if err != nil {
		return err
	}
	if len(missing) == 0 {
		return nil
	}
	health := int32((len(ids) - len(missing)) * 100 / len(ids)) //nolint:gosec // bounded by 100.
	// The same tolerance and rule as the transfer's gate, on what STAT
	// reported: a few missing articles are left to par2 or unrar.
	var missingBytes int64
	if len(missing) > maxBadArticles {
		gone := make(map[string]bool, len(missing))
		for _, id := range missing {
			gone[id] = true
		}
		for _, f := range j.nzb.Files {
			if f.Kind == kindPar2Index || f.Kind == kindPar2Volume {
				continue
			}
			for _, sg := range f.Segments {
				if gone[sg.ID] {
					missingBytes += sg.Bytes
				}
			}
		}
	}
	if len(missing) > maxBadArticles &&
		(health < j.abortHealth || hopeless(j.nzb.TotalBytes, j.nzb.par2Bytes(), missingBytes)) {
		if err := j.breach(ctx, fmt.Sprintf("pre-check found %d of %d articles missing (health %d%%)",
			len(missing), len(ids), health), nil); err != nil {
			return err
		}
		// A health pause holds neither the slot nor the connections; the
		// transfer takes both back when the operator resumes.
		j.client.releaseSlot(j)
		j.giveGrant(ctx)
		return j.waitWhilePaused(ctx)
	}
	return nil
}

// chaseExists STATs missing on every server other than the transfer's,
// in pool order, each under a one-connection grant of its own, and returns
// the ids no server holds. A server that cannot be asked is skipped; when
// every one was, the result is ErrProvidersUnavailable, as Exists reports.
func (j *job) chaseExists(ctx context.Context, missing []string) ([]string, error) {
	mine := j.grantServer()
	unasked := false
	for _, p := range j.client.pool.Providers() {
		if len(missing) == 0 {
			break
		}
		if len(mine) > 0 && p.Name == mine[0] {
			continue
		}
		if !j.client.pool.Available(p.Name, time.Now()) {
			unasked = true
			continue
		}
		g, err := j.takeGrant(ctx, []string{p.Name}, "/chase", 1)
		if err != nil {
			return nil, err
		}
		still, err := j.client.pool.ExistsOn(ctx, missing, []string{p.Name}, g.Connections)
		j.give(context.WithoutCancel(ctx), g)
		if errors.Is(err, ErrProvidersUnavailable) {
			unasked = true
			continue
		}
		if err != nil {
			return nil, err
		}
		missing = still
	}
	if unasked && len(missing) > 0 {
		return missing, fmt.Errorf("%w: a server could not be asked in the pre-check", ErrProvidersUnavailable)
	}
	return missing, nil
}

// postProcess verifies, repairs, unpacks, cleans up and publishes.
func (j *job) postProcess(ctx context.Context) error {
	ctx, span := tracing.Start(ctx, "usenet.job.postProcess")
	defer span.End()

	// The job holds a post-processing slot from here, and the health checks
	// and the par2 rename that come before repair or unpack set no stage of
	// their own: without this it read "transferring" at 100% (or "verifying"
	// and Queued, from its wait for the slot) while it worked.
	j.setStage(commonv1alpha1.DownloadStageVerifying, download.StatusDownloading)
	if err := j.healthVerdict(ctx); err != nil {
		return err
	}
	if err := j.unverifiableGate(ctx); err != nil {
		return err
	}
	// The gate pauses rather than failing under the pause health action; the
	// transfer's workers wait that out between batches, but nothing else
	// would stop repair and unpack from running on a set the operator has
	// not yet decided about.
	if j.isHealthPaused() {
		if err := j.waitWhilePaused(ctx); err != nil {
			return err
		}
	}

	content := j.contentDir()
	j.renameObfuscated(ctx)
	// whole: par2 made the set whole, or an archive nothing is missing from
	// judges itself. Otherwise a download a handful of articles short is
	// assembled with its holes (fewMissing).
	whole := false
	if j.client.cfg.PostProcess.Par2 {
		err := j.repair(ctx)
		switch {
		case err == nil:
			whole = par2IndexFile(j.nzb.Files) != ""
		case errors.Is(err, ErrRepairFailed) && j.client.cfg.PostProcess.Unpack &&
			len(archiveEntryPoints(j.nzb.Files)) > 0 && !j.failedInsideArchive():
			// par2 could not repair, but if every missing article is outside
			// the archive set the archive is whole and its own checksums can
			// judge it: an nfo, a sample or a par2 volume with a hole is not
			// a reason to throw away 10 GB of intact rar (udl continues to
			// extraction on any repair failure; this is the safe form).
			whole = true
			logging.FromContext(ctx).WarnContext(ctx,
				"usenet: par2 could not repair, but no missing article is inside the archive set; letting the archive's checksums judge",
				"download", j.id, "err", err)
		case errors.Is(err, ErrRepairFailed) && j.fewMissing():
			// The set's recovery data does not cover a handful of missing
			// articles: assembled as it is, not thrown away.
			logging.FromContext(ctx).WarnContext(ctx,
				"usenet: par2 could not repair a download a few articles short; assembling it as it is",
				"download", j.id, "err", err)
		default:
			return err
		}
	}
	holed := !whole && j.fewMissing()
	if holed {
		// Nothing made the content whole and little of it is missing: it is
		// published with its holes, an archive is opened without its
		// checksums, and the importer's probe judges each file.
		logging.FromContext(ctx).WarnContext(ctx,
			"usenet: assembling with a few articles missing; the importer judges the files",
			"download", j.id, "missing", j.failedArticles(), "total", j.nzb.TotalSegments, "files", j.holedFiles())
		ctx = withHoles(ctx)
	}

	if err := j.verifyContent(); err != nil {
		return err
	}

	publishFrom := content
	if j.client.cfg.PostProcess.Unpack && len(archiveEntryPoints(j.nzb.Files)) > 0 {
		progress, archives := &unpackProgress{}, archiveBytes(j.nzb.Files)
		j.mu.Lock()
		j.unpack, j.archiveBytes = progress, archives
		j.mu.Unlock()
		j.setStage(commonv1alpha1.DownloadStageExtracting, download.StatusDownloading)
		log := logging.FromContext(ctx)
		log.InfoContext(ctx, "usenet: unpacking", "download", j.id, "archiveBytes", archives)
		started := time.Now()
		unpackDir := filepath.Join(j.dir, unpackDirName)
		res, err := unpackArchives(ctx, content, unpackDir, j.nzb.Password, j.nzb.Files, progress)
		if err != nil {
			return j.unpackFailure(ctx, err, whole)
		}
		if res.Encrypted {
			return fmt.Errorf("%w: %s", ErrEncrypted, j.name)
		}
		log.InfoContext(ctx, "usenet: unpacked", "download", j.id, "files", res.Extracted,
			"bytes", progress.Written(), "duration", time.Since(started).Round(time.Second))
		carried, err := carryPlainFiles(content, unpackDir)
		if err != nil {
			return err
		}
		if carried > 0 {
			log.InfoContext(ctx, "usenet: published the files posted outside the archives beside them",
				"download", j.id, "files", carried)
		}
		publishFrom = unpackDir
	}

	pp := j.client.cfg.PostProcess
	if publishFrom == content {
		// Nothing was unpacked, so the downloaded files ARE the content: only
		// the par2 volumes and the junk patterns go.
		if err := cleanupAfterUnpack(ctx, content, j.nzb.Files, false, pp.DeleteArchives, pp.CleanupPatterns); err != nil {
			return err
		}
	} else if len(pp.CleanupPatterns) > 0 {
		if err := cleanupAfterUnpack(ctx, publishFrom, nil, false, false, pp.CleanupPatterns); err != nil {
			return err
		}
	}

	j.finalNames(ctx, publishFrom)
	if err := j.publish(ctx, publishFrom); err != nil {
		return err
	}
	if publishFrom != content {
		// The archives have been extracted; the scratch copy can go whether
		// or not deleteArchives is set, because it is scratch and not the
		// published content.
		if err := fsops.SafeRemove(ctx, j.dir, content); err != nil {
			return err
		}
	}
	return nil
}

// contentDir is where articles are assembled.
//
// It is a SUBDIRECTORY of the job directory and not the job directory itself,
// because publishing is a rename of this path into the data directory: with
// the two collapsed, the manifest and the stored .nzb -- the two files that
// keep Add idempotent across a restart -- would be renamed into the library
// along with the content, and the next restart would have no record that this
// download ever happened.
func (j *job) contentDir() string { return filepath.Join(j.dir, "content") }

// verifyContent holds every file whose articles all arrived to the size its
// yEnc header declared (sizes), after repair and before anything is
// unpacked or published. The transfer preallocates each file to that size
// and writes its articles inside it, so a file of another size -- or none
// -- was altered from outside the engine: on talos (2026-10-27) the job
// directory was removed mid-transfer, the end-of-transfer chase recreated
// twelve empty files, and they were published as a complete pack and held
// at import as "not a playable media file". That is ErrScratchLost, a
// local fault. A file with articles still missing is par2's to judge (or
// the archive's checksums'), and one whose first article never arrived
// declared no size; the bytes themselves are the articles' CRCs' and the
// importer's probe's.
func (j *job) verifyContent() error {
	type want struct {
		name string
		size int64
	}
	j.mu.Lock()
	wants := make([]want, 0, len(j.sizes))
	for i, size := range j.sizes {
		if size <= 0 || j.failedSegs[i].count() > 0 || j.nzb.Files[i].Unlisted > 0 {
			continue
		}
		// A par2 file is the engine's own to remove once the content is
		// whole (cleanupAfterUnpack), and it is gone when a job that was
		// publishing is run again after a restart: the transfer recreates
		// it empty, and held to its size the job failed "...vol-01.par2 is
		// 0 bytes, its yEnc header declared 4716", six downloads at one
		// engine start (talos, 2026-11-28). What must be the size it
		// declared is the content.
		if k := j.nzb.Files[i].Kind; k == kindPar2Index || k == kindPar2Volume {
			continue
		}
		wants = append(wants, want{safeName(j.nzb.Files[i].Name), size})
	}
	j.mu.Unlock()
	for _, w := range wants {
		info, err := os.Stat(filepath.Join(j.contentDir(), w.name))
		if err != nil {
			return fmt.Errorf("%w: %w", ErrScratchLost, err)
		}
		if info.Size() != w.size {
			return fmt.Errorf("%w: %s is %d bytes, its yEnc header declared %d", ErrScratchLost, w.name, info.Size(), w.size)
		}
	}
	return nil
}

func (j *job) repair(ctx context.Context) error {
	index := par2IndexFile(j.nzb.Files)
	if index == "" {
		return nil
	}
	j.mu.Lock()
	damagedHead := j.damagedHead
	j.mu.Unlock()
	if j.failedArticles() == 0 && !damagedHead {
		// The quick check: every article arrived and its pcrc32 verified on
		// the way in, so the set is whole and par2 has nothing to do. A full
		// par2 verify reads every byte of the set -- 10 GB over NFS, since
		// the working area moved there -- to learn what the transfer already
		// proved. NZBGet's ParQuick and udl skip it the same way. A CRC
		// proves only that the server sent what it holds, so a file whose
		// start the par2 set does not recognise (damagedHead: another post's
		// article answered one of its message-IDs) is verified after all.
		logging.FromContext(ctx).InfoContext(ctx, "usenet: every article verified on receipt; skipping par2",
			"download", j.id)
		return nil
	}
	if !j.client.repairer.Available() {
		// No library and nothing missing: the quick-check equivalent. A set
		// with every article present and correct -- every part's pcrc32
		// verified on the way in -- does not need par2 at all, so a missing
		// library is only fatal when there is damage to repair.
		if j.failedArticles() == 0 {
			return nil
		}
		return fmt.Errorf("%w: %d articles missing and no par2 to repair them",
			ErrPar2Unavailable, j.failedArticles())
	}
	j.setStage(commonv1alpha1.DownloadStageRepairing, download.StatusDownloading)
	log := logging.FromContext(ctx)
	if runs := j.par2Runs(); len(runs) > 1 {
		// Several sets: each on its own files, and only those that hold a
		// file to repair (planPar2Runs).
		plan := j.planPar2Runs(runs, damagedHead)
		log.InfoContext(ctx, "usenet: the job carries several par2 sets; repairing those with a damaged file",
			"download", j.id, "sets", len(runs), "repairing", len(plan.runs), "whole", plan.skipped,
			"failedArticles", j.failedArticles())
		for _, run := range plan.runs {
			bytes := run.bytes
			if bytes == 0 {
				bytes = j.nzb.TotalBytes
			}
			candidates := append(append([]string(nil), run.volumes...), plan.unclaimed...)
			err := j.runPar2(ctx, run.index, bytes, func(ctx context.Context) (Par2Result, error) {
				return j.client.repairer.RepairSet(ctx, j.contentDir(), run.index, candidates)
			})
			if err != nil {
				return err
			}
		}
	} else if err := j.runPar2(ctx, safeName(index), j.nzb.TotalBytes, func(ctx context.Context) (Par2Result, error) {
		return j.client.repairer.Repair(ctx, j.contentDir(), safeName(index))
	}); err != nil {
		return err
	}
	if err := removePar2Backups(ctx, j.contentDir(), j.nzb.Files); err != nil {
		return err
	}
	if err := j.adoptRepairedSet(ctx); err != nil {
		return err
	}
	return j.dropJoinedPieces(ctx)
}

// runPar2 runs par2 on the set entered at index, bytes of content, under
// its deadline.
func (j *job) runPar2(ctx context.Context, index string, bytes int64, run func(context.Context) (Par2Result, error)) error {
	log := logging.FromContext(ctx)
	log.InfoContext(ctx, "usenet: par2 verifying and repairing", "download", j.id, "index", index,
		"failedArticles", j.failedArticles(), "setBytes", bytes)
	started := time.Now()
	// A deadline, so a par2 wedged on a slow volume is a failed job to retry
	// rather than a job stuck in Repairing for good: udl's 30 minutes plus a
	// budget for the set's size.
	repairCtx, cancel := context.WithTimeout(ctx, par2Deadline(bytes))
	defer cancel()
	if _, err := run(repairCtx); err != nil {
		if ctx.Err() != nil {
			// The job was stopped (engine shutdown, Remove) or hit its own
			// deadline: never a verdict on the release. A stopped par2 used
			// to come back as a failed repair ("signal: killed"), be
			// checkpointed missingArticles and blocklist a good release on
			// every engine roll (split spec §8.1). abort ignores
			// context.Canceled, so re-attach resumes the job; failureReason
			// reads DeadlineExceeded as timeout.
			return fmt.Errorf("usenet: par2 interrupted: %w", ctx.Err())
		}
		if repairCtx.Err() != nil {
			return fmt.Errorf("%w: par2 did not finish within %s", ErrPar2Timeout, par2Deadline(bytes))
		}
		return err
	}
	log.InfoContext(ctx, "usenet: par2 repaired", "download", j.id, "index", index, "duration", time.Since(started).Round(time.Second))
	return nil
}

// planPar2Runs is [planPar2Runs] over the job's own state: the content
// files that lost an article and what is in the content directory.
func (j *job) planPar2Runs(runs []par2Run, damagedHead bool) par2RunPlan {
	failed := map[string]bool{}
	j.mu.Lock()
	for i, f := range j.nzb.Files {
		if i < len(j.failedSegs) && j.failedSegs[i].count() > 0 {
			failed[safeName(f.Name)] = true
		}
	}
	j.mu.Unlock()
	onDisk := map[string]bool{}
	if entries, err := os.ReadDir(j.contentDir()); err == nil {
		for _, e := range entries {
			if st, err := e.Info(); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
				onDisk[e.Name()] = true
			}
		}
	}
	return planPar2Runs(runs, failed, onDisk, damagedHead)
}

// publish moves the finished content into the data directory with one atomic
// rename, so the importer never sees a half-written release.
func (j *job) publish(ctx context.Context, content string) error {
	j.setStage(commonv1alpha1.DownloadStagePublishing, download.StatusDownloading)
	release, err := j.waitToPublish(ctx)
	if err != nil {
		return err
	}
	defer release()

	name := j.name
	if name == "" {
		name = j.nzb.Title
	}
	dest := filepath.Join(j.client.cfg.PublishDir, safeName(j.category), safeName(name))
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("usenet: create %s: %w", filepath.Dir(dest), err)
	}
	// A previous, failed publish may have left the destination behind. It is
	// removed rather than merged into: a half-published directory plus a new
	// one is how an importer picks up a file from a run that failed.
	if _, err := os.Lstat(dest); err == nil {
		if err := fsops.SafeRemove(ctx, j.client.cfg.PublishDir, dest); err != nil {
			return err
		}
	}
	if err := fsops.MoveAtomic(content, dest); err != nil {
		return err
	}

	files, err := listContent(dest)
	if err != nil {
		return err
	}

	j.mu.Lock()
	j.outputPath = dest
	j.publishedFiles = files
	j.status = download.StatusCompleted
	j.stage = commonv1alpha1.DownloadStageDone
	j.mu.Unlock()
	return j.checkpoint()
}

// listContent walks a published directory into [download.File] entries, whose
// Path is relative to it.
func listContent(root string) ([]download.File, error) {
	var out []download.File
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		out = append(out, download.File{Path: rel, SizeBytes: info.Size()})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("usenet: list %s: %w", root, err)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Path < out[b].Path })
	return out, nil
}

func (j *job) snapshotStatus() download.Status {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.pausedLocked() {
		return download.StatusPaused
	}
	return j.status
}

// pausedLocked reports whether the job reads as paused: a pause while it
// transfers, or a health pause at any point before it finishes -- the
// pre-check's included, which runs as Queued. The caller holds mu.
func (j *job) pausedLocked() bool {
	switch {
	case j.status == download.StatusCompleted || j.status == download.StatusFailed:
		return false
	case j.healthPaused:
		return true
	default:
		return j.paused.Load() && j.status == download.StatusDownloading
	}
}

func (j *job) isHealthPaused() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.healthPaused
}

func (j *job) snapshotOutputPath() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.outputPath
}

// item renders the transfer as the engine's view of it.
func (j *job) item() download.Item {
	// Before j.mu: outranked takes the client lock and then every other
	// job's lock, and nothing may take the client lock while holding a job's.
	outranked := j.client.outranked(j)

	j.mu.Lock()
	defer j.mu.Unlock()

	total := j.nzb.TotalBytes
	downloaded := min(j.downloaded, total)
	remaining := total - downloaded

	status := j.status
	message := j.message
	switch {
	case j.pausedLocked():
		status = download.StatusPaused
	case outranked && status == download.StatusDownloading:
		// Waiting its turn behind a higher-priority transfer: it moves no
		// bytes, which is what Queued means. Stage stays where the pipeline
		// is, since a transfer that already started keeps its partial files.
		status = download.StatusQueued
		message = "waiting for higher-priority transfers to finish"
	case j.waitingSpace.Load() && status == download.StatusDownloading:
		status = download.StatusQueued
		message = j.client.scratchWaitMessage(j)
	case j.waitingSlot.Load() && status == download.StatusDownloading:
		status = download.StatusQueued
		message = fmt.Sprintf("waiting for a free transfer slot (%d at once)", j.client.maxActive.Load())
	case j.waitingGrant.Load() && j.stage == commonv1alpha1.DownloadStageTransferring:
		// Parked for connections: takeGrant wrote the message.
		status = download.StatusQueued
	}

	var progress int32
	if total > 0 {
		progress = int32(downloaded * 100 / total) //nolint:gosec // bounded by 100.
	}
	if message == "" {
		message = j.postProcessMessageLocked(time.Now())
	}
	// The download rate is the transfer's: once it ends, the meter's last
	// sample would stand for as long as post-processing runs.
	var rate int64
	if j.stage == commonv1alpha1.DownloadStageTransferring {
		rate = j.rate.bps()
	}

	failed := j.nzb.Unlisted
	for _, b := range j.failedSegs {
		failed += b.count()
	}
	health := int32(100)
	if j.nzb.TotalSegments > 0 {
		health = int32((j.nzb.TotalSegments - failed) * 100 / j.nzb.TotalSegments) //nolint:gosec // bounded by 100.
	}

	it := download.Item{
		Name:            j.name,
		ID:              j.id,
		Status:          status,
		Stage:           j.stage,
		FailureReason:   j.reason,
		TotalBytes:      total,
		RemainingBytes:  remaining,
		DownloadedBytes: downloaded,
		DownRate:        rate,
		ProgressPercent: progress,
		OutputPath:      j.outputPath,
		IsEncrypted:     j.encrypted,
		HealthPaused:    j.healthPaused && j.pausedLocked(),
		WaitingTurn: !j.pausedLocked() && (j.waitingSlot.Load() || j.waitingPost.Load() || j.waitingPublish.Load() || j.waitingGrant.Load() ||
			(outranked && j.status == download.StatusDownloading)),
		Message: message,
		AddedAt: j.addedAt,
		Health: &download.Health{
			HealthPercent:         health,
			CriticalHealthPercent: j.nzb.criticalHealthPercent(),
			FailedArticles:        int32(failed),              //nolint:gosec // bounded by the NZB.
			TotalArticles:         int32(j.nzb.TotalSegments), //nolint:gosec // bounded by the NZB.
		},
	}

	if j.grant != nil {
		it.Grant = &download.Grant{Server: j.grant.Server, Connections: int32(j.grant.Connections)} //nolint:gosec // a plan's connection count.
	}
	if j.outputPath != "" {
		it.ContentRoot = j.outputPath
		it.Files = append([]download.File(nil), j.publishedFiles...)
	} else {
		it.ContentRoot = j.contentDir()
		for _, f := range j.nzb.Files {
			it.Files = append(it.Files, download.File{Path: safeName(f.Name), SizeBytes: f.Bytes})
		}
	}

	// A usenet transfer publishes with an atomic rename, so the moment it is
	// Completed the files are final and the importer may move them. That is
	// the *arr invariant (research note §3: "usenet files move immediately
	// upon completion"), and it is why CanMoveFiles is not gated on anything
	// further.
	it.CanMoveFiles = j.status == download.StatusCompleted && j.outputPath != ""
	// Nothing keeps a finished usenet transfer alive: there is no seeding, so
	// once the import is done -- or the transfer has failed -- the engine has
	// no reason to hold it.
	it.CanBeRemoved = j.imported || j.status == download.StatusFailed

	if !j.lastProgress.IsZero() {
		at := j.lastProgress
		it.LastProgressAt = &at
	}
	if rate > 0 && remaining > 0 {
		eta := time.Duration(remaining/rate) * time.Second
		it.ETA = &eta
	}
	return it
}

// Get returns one transfer by id.
func (c *Client) Get(_ context.Context, id string) (download.Item, error) {
	j, err := c.lookup(id)
	if err != nil {
		return download.Item{}, err
	}
	return j.item(), nil
}

// List returns every transfer the client holds, re-attached ones included.
// FindByName implements [download.ByName]: the transfer added under name,
// or [download.ErrNotFound].
func (c *Client) FindByName(_ context.Context, name string) (download.Item, error) {
	if name == "" {
		return download.Item{}, download.ErrNotFound
	}
	c.mu.Lock()
	var found *job
	for _, j := range c.jobs {
		if j.name == name {
			found = j
			break
		}
	}
	c.mu.Unlock()
	if found == nil {
		return download.Item{}, download.ErrNotFound
	}
	return found.item(), nil
}

func (c *Client) List(_ context.Context) ([]download.Item, error) {
	c.mu.Lock()
	jobs := make([]*job, 0, len(c.jobs))
	for _, j := range c.jobs {
		jobs = append(jobs, j)
	}
	c.mu.Unlock()

	out := make([]download.Item, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, j.item())
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out, nil
}

func (c *Client) lookup(id string) (*job, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	j, ok := c.jobs[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", download.ErrNotFound, id)
	}
	return j, nil
}

// Pause suspends a transfer. The partial files stay in the scratch area, so
// resuming re-fetches only the articles that never landed.
//
// Pausing a health-paused job is the operator acknowledging the breach: the
// health pause becomes an ordinary pause, and the health check is off for the
// rest of the job, so the Resume that follows carries on rather than pausing
// again at the next batch ([Config.HealthAction]).
func (c *Client) Pause(_ context.Context, id string) error {
	j, err := c.lookup(id)
	if err != nil {
		return err
	}
	j.mu.Lock()
	if j.healthPaused {
		j.healthPaused = false
		j.healthOverride = true
		j.message = ""
	}
	j.mu.Unlock()
	j.paused.Store(true)
	c.turnChanged()
	return j.checkpoint()
}

// Resume undoes Pause. Resuming a transfer that is not paused is a no-op
// returning nil, because the controller calls it from a level-driven reconcile
// that cannot know the client's current state.
//
// It is also a no-op on a health-paused job. The engine resumes whenever
// spec.paused is false, which it is for a job the health action paused, so a
// Resume that lifted the health pause would undo it on the next poll; the
// operator lifts it with a Pause first ([Client.Pause]).
func (c *Client) Resume(_ context.Context, id string) error {
	j, err := c.lookup(id)
	if err != nil {
		return err
	}
	if j.isHealthPaused() {
		return nil
	}
	j.paused.Store(false)
	c.turnChanged()
	return j.checkpoint()
}

// SetPriority changes the job's priority class. The class only gates the
// transfer ([Client.outranked]), so the change takes effect at the next batch
// boundary; the same class again is a no-op and writes nothing.
func (c *Client) SetPriority(_ context.Context, id string, priority commonv1alpha1.DownloadPriority) error {
	j, err := c.lookup(id)
	if err != nil {
		return err
	}
	if !j.setPriority(priority) {
		return nil
	}
	c.turnChanged()
	return j.checkpoint()
}

// SetSeedCriteria is a no-op returning nil.
//
// A usenet transfer never seeds, so "stop when this goal is met" is vacuously
// already met. [download.Client] spells the reasoning out: returning an error
// instead would force the Download controller to branch on protocol for a call
// whose outcome it does not use.
//
// It returns nil even for an unknown id. download.ErrNotFound's own doc lists
// SetSeedCriteria among the methods that report it, and the tension is real,
// but the controller reads ErrNotFound as "this engine has not re-attached
// yet, retry" -- so reporting it here would schedule retries of a call that
// can never do anything, for a protocol that has no seeding at all.
func (c *Client) SetSeedCriteria(_ context.Context, _ string, _ commonv1alpha1.SeedCriteria) error {
	return nil
}

// SetJournal implements [download.Journaled]: the engine's journal is
// checkpointed with the manifest.
func (c *Client) SetJournal(_ context.Context, id string, journal []byte) error {
	j, err := c.lookup(id)
	if err != nil {
		return err
	}
	j.mu.Lock()
	j.journal = append([]byte(nil), journal...)
	j.mu.Unlock()
	return j.checkpoint()
}

// Journal implements [download.Journaled].
func (c *Client) Journal(_ context.Context, id string) ([]byte, error) {
	j, err := c.lookup(id)
	if err != nil {
		return nil, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.journal) == 0 {
		return nil, nil
	}
	return append([]byte(nil), j.journal...), nil
}

var _ download.Journaled = (*Client)(nil)

// MarkImported tells the client the content is in the library, so the scratch
// area may go.
func (c *Client) MarkImported(ctx context.Context, id string) error {
	j, err := c.lookup(id)
	if err != nil {
		return err
	}
	j.mu.Lock()
	j.imported = true
	j.mu.Unlock()
	if err := j.checkpoint(); err != nil {
		return err
	}
	// The scratch area is per-job and node-local; the published content lives
	// in the data directory and is untouched. Hardlinks the importer made
	// survive either way -- a hard link is not a copy.
	return j.cleanScratch(ctx)
}

// cleanScratch removes everything in the job directory except the manifest and
// the stored NZB, which are what keep [Client.Add] idempotent across restarts.
func (j *job) cleanScratch(ctx context.Context) error {
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("usenet: read %s: %w", j.dir, err)
	}
	for _, e := range entries {
		if e.Name() == manifestName || e.Name() == nzbName {
			continue
		}
		if err := fsops.SafeRemove(ctx, j.dir, e.Name()); err != nil {
			return err
		}
	}
	return nil
}

// Remove stops a transfer and forgets it.
//
// Forgetting is durable: the job's scratch directory -- manifest, stored
// NZB and any partial content -- goes on every Remove, deleteData or not
// ([download.Client.Remove]). Keeping the manifest would let the next
// restart re-attach the job this call forgot, which is how a reaped orphan
// (the reapers always pass deleteData=false) came back after every restart.
// The scratch area is this engine's private working space, not the
// downloaded data; deleteData governs only the published content in
// DataDir.
//
// Removing an unknown id reports [download.ErrNotFound], which a finalizer
// treats as success -- that is what makes Remove idempotent.
func (c *Client) Remove(ctx context.Context, id string, deleteData bool) error {
	j, err := c.lookup(id)
	if err != nil {
		return err
	}

	if finished := j.stop(); finished != nil {
		select {
		case <-finished:
		case <-time.After(30 * time.Second):
			// The transfer is wedged on a provider that will not answer.
			// Forget it anyway: holding the Download object hostage to a hung
			// socket is worse than leaking one goroutine that its own
			// deadline will end.
		}
	}

	c.forget(id)
	j.giveGrant(ctx)

	// A scratch directory already gone -- removed from outside the engine,
	// as /data/usenet/incomplete/tv was on talos (2026-10-27) -- is nothing
	// to remove; returning the error kept the manager retrying the absent
	// command until another job recreated the category directory.
	if err := fsops.SafeRemove(ctx, c.cfg.ScratchDir, j.dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	out := j.snapshotOutputPath()
	if out == "" {
		return nil
	}
	if deleteData {
		return fsops.SafeRemove(ctx, c.cfg.PublishDir, out)
	}
	// Keeping the data keeps the files, which the importer may have
	// hard-linked into the library; a published folder the importer has
	// emptied is not data, and one of them per import accumulated under
	// the publish area on the owner's cluster (2026-09-24).
	if entries, err := os.ReadDir(out); err == nil && len(entries) == 0 {
		return fsops.SafeRemove(ctx, c.cfg.PublishDir, out)
	}
	return nil
}

// Close stops every transfer and releases the pool's connections. It blocks
// until in-flight work has stopped, so the process can exit without leaving a
// half-written file behind.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		jobs := make([]*job, 0, len(c.jobs))
		for _, j := range c.jobs {
			jobs = append(jobs, j)
		}
		c.mu.Unlock()
		for _, j := range jobs {
			j.stop()
		}
		close(c.stopRenew)
		close(c.stopQueue)
		c.wg.Wait()
		ctx, cancel := context.WithTimeout(c.baseCtx, 5*time.Second)
		defer cancel()
		for _, j := range jobs {
			j.giveGrant(ctx)
		}
		// What was read since the last renewal counts against the quotas.
		c.syncUsage(ctx)
		c.pool.Close()
	})
	return nil
}

// ProviderFromSpec flattens a CRD provider plus its resolved credentials into
// a [Provider]. It lives here so the engine runnable does not restate the
// defaulting the CRD already documents.
func ProviderFromSpec(p downloadv1alpha1.NNTPProvider, username, password string) Provider {
	tls := true
	if p.TLS != nil {
		tls = *p.TLS
	}
	port := int(p.Port)
	if port == 0 {
		if tls {
			port = 563
		} else {
			port = 119
		}
	}
	conns := int(p.Connections)
	if conns <= 0 {
		conns = 8
	}
	prov := Provider{
		Name:        p.Name,
		Host:        strings.TrimSpace(p.Host),
		Port:        port,
		TLS:         tls,
		Username:    username,
		Password:    password,
		Connections: conns,
		Backup:      p.Backup,
		Priority:    p.Priority,
	}
	if p.QuotaBytes != nil {
		prov.QuotaBytes = *p.QuotaBytes
	}
	prov.QuotaPeriod = QuotaPeriod(p.QuotaPeriod)
	return prov
}

// PooledProviderFromSpec is [ProviderFromSpec] for a provider of us, with
// its connection pool resolved: a provider naming a pool shares the pool's
// connections, and its own connections, when unset, are the whole pool.
func PooledProviderFromSpec(us *downloadv1alpha1.UsenetSpec, p downloadv1alpha1.NNTPProvider, username, password string) Provider {
	prov := ProviderFromSpec(p, username, password)
	if p.Pool == "" {
		return prov
	}
	for _, cp := range us.ConnectionPools {
		if cp.Name != p.Pool {
			continue
		}
		prov.Pool, prov.PoolConnections = cp.Name, int(cp.Connections)
		if p.Connections <= 0 || int(p.Connections) > prov.PoolConnections {
			prov.Connections = prov.PoolConnections
		}
	}
	return prov
}
