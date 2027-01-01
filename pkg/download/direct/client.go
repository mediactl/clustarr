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

// Package direct is the direct engine's embedded client (ADR-0031): a
// [download.Client] whose transfer is one file fetched over HTTP(S) from the
// first of its sources that serves it whole. Its payload is a
// [manifest.Manifest], which names the file, its size and checksum and the
// sources in the order to try them; the client knows no site.
//
// # One transfer
//
// A transfer waits its turn (Config.MaxActive), then asks each source in
// order. A source that answers that it does not have the file -- 404, a
// page with no link, a body of another size or checksum, a page where the
// file should be -- is left for the next; one that fails in passing -- a
// timeout, a 5xx, a 429, a challenge -- is asked again in a later round.
// A source's page names the address the file is fetched from, so a mirror
// that is hostile, or whose domain has changed hands, could name one inside
// the cluster: the client's own HTTP client connects to public addresses
// only (Config.AllowPrivate), and an address that is not one is a source
// that does not have the file.
// When every source has answered that it does not have the file the
// transfer fails as payloadUnavailable, the release's fault; while any
// might still serve it the client keeps trying with a growing wait, and the
// manager's stall clock, which reads the last byte's time, decides when to
// give up on it.
//
// The file is written to the working area as "<name>.part", fsynced every
// [syncEvery] bytes so a slow network filesystem never holds more than that
// in dirty pages, and published with one move (fsops.MoveAtomic) as
// <PublishDir>/<category>/<transfer>/<name>. With a checksum the part is
// kept across sources and restarts and resumed with a Range request: the
// checksum of the whole proves the splice. Without one every attempt starts
// from the first byte.
//
// # State
//
// Each transfer's state document -- the manifest, the engine's journal
// ([download.Journaled]), the pause, the import, the outcome -- is a file
// beside its part, and New re-attaches every one it finds.
package direct

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // the catalogue's identity for a file, not a defence
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/download"
	"github.com/mediactl/clustarr/pkg/download/direct/manifest"
	"github.com/mediactl/clustarr/pkg/fsops"
	"github.com/mediactl/clustarr/pkg/redact"
)

// Defaults of a zero Config.
const (
	DefaultMaxActive     = 2
	DefaultMaxFileBytes  = 8 << 30
	DefaultSourceTimeout = 60 * time.Second
	DefaultUserAgent     = "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"
)

const (
	// maxPageBytes caps a source's page (Source.Link).
	maxPageBytes = 2 << 20
	// maxDrainBytes bounds what is discarded of a body before it is closed.
	maxDrainBytes = 64 << 10
	// syncEvery is how many bytes are written between fsyncs.
	syncEvery = 32 << 20
	// readChunk is one read of a body.
	readChunk = 1 << 20
	// retryFirst and retryMax bound the wait between rounds of sources.
	retryFirst = time.Minute
	retryMax   = 15 * time.Minute
	// stateFile is a transfer's state document in its working directory.
	stateFile = "state.json"
)

// ErrInvalidManifest is returned by Add for a payload that is no valid
// manifest: asked again, the indexer would answer the same.
var ErrInvalidManifest = errors.New("direct: the payload is not a valid manifest")

// Config is a client's settings.
type Config struct {
	// ScratchDir is the working area: one directory a transfer.
	ScratchDir string
	// PublishDir is where finished content is published, as
	// <PublishDir>/<category>/<transfer>/<file>.
	PublishDir string
	// MaxActive is how many transfers fetch at once; 0 is DefaultMaxActive.
	MaxActive int
	// MaxFileBytes is the largest file fetched; 0 is DefaultMaxFileBytes.
	MaxFileBytes int64
	// SourceTimeout is how long a source may send nothing before it is
	// left for the next; 0 is DefaultSourceTimeout.
	SourceTimeout time.Duration
	// HTTP is the client every request goes through; nil builds one with
	// no overall timeout (a file may take hours), SourceTimeout on the
	// dial, the handshake and the response headers, and connections to
	// public addresses only.
	HTTP *http.Client
	// AllowPrivate lets the client built for a nil HTTP connect to
	// loopback, private, link-local and shared (RFC 6598) addresses too.
	// The default refuses them: what is fetched is named by a third
	// party's page. Tests, whose mirrors are loopback servers, set it.
	AllowPrivate bool
	// UserAgent is sent on every request; "" is DefaultUserAgent.
	UserAgent string
	// Pace is the caller's rate limit: it is called with a request's host
	// before the request and returns when the request may go. nil paces
	// nothing.
	Pace func(ctx context.Context, host string) error
	// BaseContext bounds every transfer; nil is context.Background.
	BaseContext context.Context
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// RetryWait overrides the wait before round n (from 1) of sources; nil
	// doubles from retryFirst to retryMax.
	RetryWait func(round int) time.Duration
}

// Client is the direct engine's download.Client.
type Client struct {
	cfg  Config
	http *http.Client

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu     sync.Mutex
	jobs   map[string]*job
	closed bool

	// wire is every body byte read from a source since the process started.
	wire atomic.Int64
}

// WireBytes is every file byte the client has read from its sources since
// it was built: the engine record's rate and the download byte counter are
// its differences.
func (c *Client) WireBytes() int64 { return c.wire.Load() }

var (
	_ download.Client    = (*Client)(nil)
	_ download.Journaled = (*Client)(nil)
	_ download.ByName    = (*Client)(nil)
)

// state is a transfer's persisted document.
type state struct {
	ID       string                          `json:"id"`
	Title    string                          `json:"title,omitempty"`
	Category string                          `json:"category,omitempty"`
	Manifest manifest.Manifest               `json:"manifest"`
	Priority commonv1alpha1.DownloadPriority `json:"priority,omitempty"`
	Paused   bool                            `json:"paused,omitempty"`
	Imported bool                            `json:"imported,omitempty"`
	AddedAt  time.Time                       `json:"addedAt"`
	Journal  json.RawMessage                 `json:"journal,omitempty"`

	// OutputPath and SizeBytes are set once the file is published.
	OutputPath string `json:"outputPath,omitempty"`
	SizeBytes  int64  `json:"sizeBytes,omitempty"`

	// FailureReason and Message are set once the transfer has failed.
	FailureReason commonv1alpha1.DownloadFailureReason `json:"failureReason,omitempty"`
	Message       string                               `json:"message,omitempty"`
}

// job is one transfer.
type job struct {
	c *Client

	// running, cancel and done are the fetch goroutine's, under c.mu.
	running bool
	cancel  context.CancelFunc
	done    chan struct{}
	removed bool

	// persistMu keeps two writes of the state document from overlapping:
	// they share its one temporary name, and the later state must land last.
	// It is taken before mu.
	persistMu sync.Mutex

	mu           sync.Mutex
	st           state
	stage        commonv1alpha1.DownloadStage
	message      string
	total        int64
	downloaded   int64
	rate         int64
	lastProgress time.Time
}

// New builds a client over cfg and re-attaches every transfer its working
// area holds: a finished or failed one as it ended, any other back in the
// queue, its part kept.
func New(cfg Config) (*Client, error) {
	if cfg.ScratchDir == "" || cfg.PublishDir == "" {
		return nil, errors.New("direct: ScratchDir and PublishDir are required")
	}
	if cfg.MaxActive <= 0 {
		cfg.MaxActive = DefaultMaxActive
	}
	if cfg.MaxFileBytes <= 0 {
		cfg.MaxFileBytes = DefaultMaxFileBytes
	}
	if cfg.SourceTimeout <= 0 {
		cfg.SourceTimeout = DefaultSourceTimeout
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = DefaultUserAgent
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	base := cfg.BaseContext
	if base == nil {
		base = context.Background()
	}
	for _, dir := range []string{cfg.ScratchDir, cfg.PublishDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("direct: create %s: %w", dir, err)
		}
	}
	c := &Client{cfg: cfg, http: cfg.HTTP, jobs: map[string]*job{}}
	if c.http == nil {
		c.http = newHTTPClient(cfg.SourceTimeout, cfg.AllowPrivate)
	}
	c.ctx, c.cancel = context.WithCancel(base)
	if err := c.reattach(); err != nil {
		c.cancel()
		return nil, err
	}
	c.mu.Lock()
	c.schedule()
	c.mu.Unlock()
	return c, nil
}

// errNotPublic is the dial guard's refusal of an address that is not a
// public one.
var errNotPublic = errors.New("the address is not a public one")

// sharedSpace is RFC 6598's shared address space, a carrier's NAT and many
// a cluster's pod or service range.
var sharedSpace = netip.MustParsePrefix("100.64.0.0/10")

// publicOnly is a net.Dialer's Control: it sees the address a connection is
// about to be made to, after the name was resolved, and refuses one that is
// not a public unicast address. Checking the resolved address is what makes
// a name that resolves inside the cluster as refused as its number.
func publicOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %q does not parse", errNotPublic, address)
	}
	if ip := ap.Addr().Unmap(); !ip.IsGlobalUnicast() || ip.IsPrivate() || sharedSpace.Contains(ip) {
		return errNotPublic
	}
	return nil
}

// proxied reports an egress proxy in the environment: every connection
// then goes to the proxy, whose address is the operator's choice and whose
// rules decide what may be reached.
func proxied() bool {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if os.Getenv(k) != "" {
			return true
		}
	}
	return false
}

// newHTTPClient is the client of a Config with none: no overall timeout,
// timeout on each step that can hang before the first byte of a body, and
// connections to public addresses only unless allowPrivate.
func newHTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	if !allowPrivate && !proxied() {
		dialer.Control = publicOnly
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   timeout,
			ResponseHeaderTimeout: timeout,
			MaxIdleConnsPerHost:   2,
			IdleConnTimeout:       90 * time.Second,
			ForceAttemptHTTP2:     true,
		},
	}
}

// reattach loads every state document under the working area.
func (c *Client) reattach() error {
	entries, err := os.ReadDir(c.cfg.ScratchDir)
	if err != nil {
		return fmt.Errorf("direct: read %s: %w", c.cfg.ScratchDir, err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(c.cfg.ScratchDir, e.Name(), stateFile))
		if err != nil {
			// A directory with no state document is no transfer of this
			// client's: an Add that died before its first write, or
			// something else's. It is left alone.
			continue
		}
		var st state
		if err := json.Unmarshal(b, &st); err != nil || st.ID != e.Name() || st.Manifest.Validate() != nil {
			continue
		}
		j := &job{c: c, st: st, total: st.Manifest.SizeBytes}
		if st.OutputPath != "" {
			j.total, j.downloaded = st.SizeBytes, st.SizeBytes
		} else if fi, err := os.Stat(j.partPath()); err == nil {
			j.downloaded = fi.Size()
		}
		c.jobs[st.ID] = j
	}
	return nil
}

// Info implements download.Client.
func (c *Client) Info(_ context.Context) (download.Info, error) {
	info := download.Info{Protocol: commonv1alpha1.ProtocolDirect, Implementation: "http"}
	info.FreeBytes, _ = fsops.FreeBytes(c.cfg.PublishDir)
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, j := range c.jobs {
		it := j.item(j.running)
		switch it.Status {
		case download.StatusDownloading:
			info.Active++
			info.DownloadRateBps += it.DownRate
		case download.StatusQueued:
			info.Queued++
		}
	}
	return info, nil
}

// Add implements download.Client: req.Payload is an encoded manifest, and
// the transfer's id is req.Name.
func (c *Client) Add(_ context.Context, req download.AddRequest) (string, error) {
	if !pathElement(req.Name) {
		return "", fmt.Errorf("direct: transfer name %q is not one path element", req.Name)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return "", errors.New("direct: the client is closed")
	}
	if _, ok := c.jobs[req.Name]; ok {
		return req.Name, nil
	}
	m, err := manifest.Decode(req.Payload)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	if m.SizeBytes > c.cfg.MaxFileBytes {
		return "", fmt.Errorf("%w: the file is %d bytes, over the client's %d", ErrInvalidManifest, m.SizeBytes, c.cfg.MaxFileBytes)
	}
	added := req.AddedAt
	if added.IsZero() {
		added = c.cfg.Now()
	}
	j := &job{c: c, total: m.SizeBytes, st: state{
		ID: req.Name, Title: req.Title, Category: req.Category, Manifest: m,
		Priority: req.Priority, Paused: req.Paused, Imported: req.Imported, AddedAt: added,
	}}
	if err := os.MkdirAll(j.dir(), 0o755); err != nil {
		return "", fmt.Errorf("direct: create %s: %w", j.dir(), err)
	}
	if err := j.persist(); err != nil {
		return "", err
	}
	c.jobs[req.Name] = j
	c.schedule()
	return req.Name, nil
}

// Get implements download.Client.
func (c *Client) Get(_ context.Context, id string) (download.Item, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	j, ok := c.jobs[id]
	if !ok {
		return download.Item{}, download.ErrNotFound
	}
	return j.item(j.running), nil
}

// FindByName implements download.ByName: a transfer's id is its name.
func (c *Client) FindByName(ctx context.Context, name string) (download.Item, error) {
	return c.Get(ctx, name)
}

// List implements download.Client.
func (c *Client) List(_ context.Context) ([]download.Item, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]download.Item, 0, len(c.jobs))
	for _, j := range c.jobs {
		out = append(out, j.item(j.running))
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out, nil
}

// Pause implements download.Client: the fetch stops and the part is kept.
func (c *Client) Pause(_ context.Context, id string) error {
	c.mu.Lock()
	j, ok := c.jobs[id]
	if !ok {
		c.mu.Unlock()
		return download.ErrNotFound
	}
	err := j.update(func(st *state) { st.Paused = true })
	cancel, done := j.cancel, j.done
	c.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	return err
}

// Resume implements download.Client.
func (c *Client) Resume(_ context.Context, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	j, ok := c.jobs[id]
	if !ok {
		return download.ErrNotFound
	}
	err := j.update(func(st *state) { st.Paused = false })
	c.schedule()
	return err
}

// SetPriority implements download.Client: the class orders the queue.
func (c *Client) SetPriority(_ context.Context, id string, p commonv1alpha1.DownloadPriority) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	j, ok := c.jobs[id]
	if !ok {
		return download.ErrNotFound
	}
	j.mu.Lock()
	same := j.st.Priority == p
	j.mu.Unlock()
	if same {
		return nil
	}
	return j.update(func(st *state) { st.Priority = p })
}

// SetSeedCriteria implements download.Client: nothing seeds.
func (c *Client) SetSeedCriteria(_ context.Context, id string, _ commonv1alpha1.SeedCriteria) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.jobs[id]; !ok {
		return download.ErrNotFound
	}
	return nil
}

// MarkImported implements download.Client.
func (c *Client) MarkImported(_ context.Context, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	j, ok := c.jobs[id]
	if !ok {
		return download.ErrNotFound
	}
	j.mu.Lock()
	done := j.st.Imported
	j.mu.Unlock()
	if done {
		return nil
	}
	return j.update(func(st *state) { st.Imported = true })
}

// Remove implements download.Client: the transfer stops and its working
// directory goes; with deleteData so does what it published.
func (c *Client) Remove(ctx context.Context, id string, deleteData bool) error {
	c.mu.Lock()
	j, ok := c.jobs[id]
	if !ok {
		c.mu.Unlock()
		return download.ErrNotFound
	}
	j.removed = true
	delete(c.jobs, id)
	cancel, done := j.cancel, j.done
	c.schedule()
	c.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	j.mu.Lock()
	out := j.st.OutputPath
	j.mu.Unlock()
	var errs []error
	if err := os.RemoveAll(j.dir()); err != nil {
		errs = append(errs, fmt.Errorf("direct: remove %s: %w", j.dir(), err))
	}
	if deleteData && out != "" {
		if err := fsops.SafeRemove(ctx, c.cfg.PublishDir, out); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// SetJournal implements download.Journaled.
func (c *Client) SetJournal(_ context.Context, id string, journal []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	j, ok := c.jobs[id]
	if !ok {
		return download.ErrNotFound
	}
	j.mu.Lock()
	same := bytes.Equal(j.st.Journal, journal)
	j.mu.Unlock()
	if same {
		return nil
	}
	return j.update(func(st *state) { st.Journal = append(json.RawMessage(nil), journal...) })
}

// Journal implements download.Journaled.
func (c *Client) Journal(_ context.Context, id string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	j, ok := c.jobs[id]
	if !ok {
		return nil, download.ErrNotFound
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]byte(nil), j.st.Journal...), nil
}

// Close implements download.Client: every fetch stops, its part kept.
func (c *Client) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.cancel()
	c.wg.Wait()
	if t, ok := c.http.Transport.(*http.Transport); ok {
		t.CloseIdleConnections()
	}
	return nil
}

// schedule starts waiting transfers while there are free slots, the best
// priority class first, then the oldest. c.mu is held.
func (c *Client) schedule() {
	if c.closed || c.ctx.Err() != nil {
		return
	}
	running := 0
	var waiting []*job
	for _, j := range c.jobs {
		switch {
		case j.running:
			running++
		case j.runnable():
			waiting = append(waiting, j)
		}
	}
	sort.Slice(waiting, func(a, b int) bool {
		ja, jb := waiting[a], waiting[b]
		ja.mu.Lock()
		pa, ta, ia := priorityRank(ja.st.Priority), ja.st.AddedAt, ja.st.ID
		ja.mu.Unlock()
		jb.mu.Lock()
		pb, tb, ib := priorityRank(jb.st.Priority), jb.st.AddedAt, jb.st.ID
		jb.mu.Unlock()
		switch {
		case pa != pb:
			return pa < pb
		case !ta.Equal(tb):
			return ta.Before(tb)
		}
		return ia < ib
	})
	for _, j := range waiting {
		if running >= c.cfg.MaxActive {
			return
		}
		running++
		ctx, cancel := context.WithCancel(c.ctx)
		j.running, j.cancel, j.done = true, cancel, make(chan struct{})
		j.mu.Lock()
		j.stage, j.message = commonv1alpha1.DownloadStageTransferring, ""
		j.lastProgress = c.cfg.Now()
		j.mu.Unlock()
		c.wg.Add(1)
		go func(j *job, done chan struct{}) {
			defer c.wg.Done()
			j.run(ctx)
			cancel()
			c.mu.Lock()
			j.running, j.cancel, j.done = false, nil, nil
			close(done)
			c.schedule()
			c.mu.Unlock()
		}(j, j.done)
	}
}

func priorityRank(p commonv1alpha1.DownloadPriority) int {
	switch p {
	case commonv1alpha1.DownloadPriorityHigh:
		return 0
	case commonv1alpha1.DownloadPriorityLow:
		return 2
	}
	return 1
}

// pathElement reports a name that is one plain path element.
func pathElement(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00") && filepath.Base(name) == name
}

func (j *job) dir() string { return filepath.Join(j.c.cfg.ScratchDir, j.st.ID) }

func (j *job) partPath() string { return filepath.Join(j.dir(), j.st.Manifest.Name+".part") }

// runnable reports a transfer that waits for a slot: not paused, not
// finished, not failed, not removed. c.mu is held.
func (j *job) runnable() bool {
	if j.removed {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return !j.st.Paused && j.st.OutputPath == "" && !j.st.FailureReason.IsFailure()
}

// update changes the persisted state and writes it.
func (j *job) update(change func(*state)) error {
	j.mu.Lock()
	change(&j.st)
	j.mu.Unlock()
	return j.persist()
}

// persist writes the state document.
func (j *job) persist() error {
	j.persistMu.Lock()
	defer j.persistMu.Unlock()
	j.mu.Lock()
	b, err := json.Marshal(j.st)
	j.mu.Unlock()
	if err != nil {
		return fmt.Errorf("direct: encode the state of %s: %w", j.st.ID, err)
	}
	if err := fsops.AtomicWrite(filepath.Join(j.dir(), stateFile), bytes.NewReader(b), 0o644); err != nil {
		return fmt.Errorf("direct: write the state of %s: %w", j.st.ID, err)
	}
	return nil
}

// item is the transfer as download.Item.
func (j *job) item(running bool) download.Item {
	j.mu.Lock()
	defer j.mu.Unlock()
	st := j.st
	it := download.Item{
		ID: st.ID, Name: st.ID, AddedAt: st.AddedAt,
		TotalBytes: j.total, DownloadedBytes: j.downloaded, Message: j.message,
	}
	if j.total > 0 {
		it.RemainingBytes = max(j.total-j.downloaded, 0)
		it.ProgressPercent = int32(min(j.downloaded*100/j.total, 100))
	}
	if !j.lastProgress.IsZero() {
		t := j.lastProgress
		it.LastProgressAt = &t
	}
	switch {
	case st.FailureReason.IsFailure():
		it.Status, it.Stage = download.StatusFailed, j.stage
		it.FailureReason, it.Message = st.FailureReason, st.Message
	case st.OutputPath != "":
		it.Status, it.Stage = download.StatusCompleted, commonv1alpha1.DownloadStageDone
		it.OutputPath, it.ContentRoot = st.OutputPath, st.OutputPath
		it.Files = []download.File{{Path: st.Manifest.Name, SizeBytes: st.SizeBytes}}
		it.TotalBytes, it.DownloadedBytes, it.RemainingBytes, it.ProgressPercent = st.SizeBytes, st.SizeBytes, 0, 100
		it.CanMoveFiles, it.CanBeRemoved = true, st.Imported
	case st.Paused:
		it.Status, it.Stage = download.StatusPaused, j.stage
	case running:
		it.Status, it.Stage = download.StatusDownloading, j.stage
		it.DownRate = j.rate
		if j.rate > 0 && it.RemainingBytes > 0 {
			eta := time.Duration(it.RemainingBytes/j.rate) * time.Second
			it.ETA = &eta
		}
	default:
		it.Status, it.Stage = download.StatusQueued, commonv1alpha1.DownloadStageFetchingMetadata
		it.WaitingTurn = true
	}
	return it
}

// outcome is how one source, or one round of them, ended.
type outcome int

const (
	// outcomeDone: the file is published.
	outcomeDone outcome = iota
	// outcomeAbsent: the source does not have the file, and will not.
	outcomeAbsent
	// outcomeLater: the source failed in passing.
	outcomeLater
	// outcomeLocal: this engine's own fault (its disk).
	outcomeLocal
	// outcomeCanceled: the transfer was paused, removed or shut down.
	outcomeCanceled
)

// sourceResult is one source's answer.
type sourceResult struct {
	outcome outcome
	reason  commonv1alpha1.DownloadFailureReason
	msg     string
}

func absent(format string, a ...any) sourceResult {
	return sourceResult{outcome: outcomeAbsent, msg: fmt.Sprintf(format, a...)}
}

func later(format string, a ...any) sourceResult {
	return sourceResult{outcome: outcomeLater, msg: fmt.Sprintf(format, a...)}
}

func local(err error) sourceResult {
	reason := commonv1alpha1.DownloadFailureWriteError
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) || errors.Is(err, fsops.ErrInsufficientSpace) {
		reason = commonv1alpha1.DownloadFailureDiskFull
	}
	return sourceResult{outcome: outcomeLocal, reason: reason, msg: err.Error()}
}

// run fetches the transfer: rounds of its sources until one serves the
// file, every one has answered that it does not have it, or ctx ends.
func (j *job) run(ctx context.Context) {
	for round := 1; ; round++ {
		var notes []string
		allAbsent := true
		for _, src := range j.st.Manifest.Sources {
			res := j.fetch(ctx, src)
			if ctx.Err() != nil {
				return
			}
			switch res.outcome {
			case outcomeDone:
				return
			case outcomeLocal:
				j.fail(res.reason, res.msg)
				return
			case outcomeLater:
				allAbsent = false
			}
			notes = append(notes, redact.Host(src.URL)+": "+res.msg)
			j.note(strings.Join(notes, "; "))
		}
		summary := strings.Join(notes, "; ")
		if allAbsent {
			j.fail(commonv1alpha1.DownloadFailurePayloadUnavailable, "no source has the file: "+summary)
			return
		}
		wait := j.c.retryWait(round)
		j.note(fmt.Sprintf("no source served the file, asking again in %s: %s", wait, summary))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (c *Client) retryWait(round int) time.Duration {
	if c.cfg.RetryWait != nil {
		return c.cfg.RetryWait(round)
	}
	wait := retryFirst
	for i := 1; i < round && wait < retryMax; i++ {
		wait *= 2
	}
	return min(wait, retryMax)
}

func (j *job) note(msg string) {
	j.mu.Lock()
	j.message = download.ClampMessage(msg)
	j.mu.Unlock()
}

func (j *job) fail(reason commonv1alpha1.DownloadFailureReason, msg string) {
	_ = os.Remove(j.partPath())
	_ = j.update(func(st *state) { st.FailureReason, st.Message = reason, download.ClampMessage(msg) })
}

// fetch asks one source for the file and, when it serves it, publishes it.
func (j *job) fetch(ctx context.Context, src manifest.Source) sourceResult {
	target, referer := src.URL, src.Referer
	if src.Link != "" {
		link, res := j.resolve(ctx, src)
		if res != nil {
			return *res
		}
		if referer == "" {
			referer = src.URL
		}
		target = link
	}
	if res := j.transfer(ctx, target, referer); res.outcome != outcomeDone {
		return res
	}
	return j.publish(ctx)
}

// resolve reads a source's page and returns the file's address on it.
func (j *job) resolve(ctx context.Context, src manifest.Source) (string, *sourceResult) {
	re, err := regexp.Compile(src.Link)
	if err != nil {
		res := absent("the source's link pattern does not compile")
		return "", &res
	}
	ctx, cancel := context.WithTimeout(ctx, j.c.cfg.SourceTimeout)
	defer cancel()
	resp, res := j.get(ctx, src.URL, "", 0) //nolint:bodyclose // drain closes it
	if res != nil {
		return "", res
	}
	defer drain(resp.Body)
	if r := statusResult(resp.StatusCode); r != nil {
		return "", r
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPageBytes+1))
	if err != nil {
		res := later("reading its page: %s", describe(err))
		return "", &res
	}
	if len(body) > maxPageBytes {
		res := absent("its page is over %d bytes", maxPageBytes)
		return "", &res
	}
	m := re.FindSubmatch(body)
	if m == nil {
		res := absent("its page names no file")
		return "", &res
	}
	raw := string(m[0])
	if len(m) > 1 {
		raw = string(m[1])
	}
	ref, err := url.Parse(strings.ReplaceAll(strings.TrimSpace(raw), "&amp;", "&"))
	if err != nil {
		res := absent("its page names an address that does not parse")
		return "", &res
	}
	link := resp.Request.URL.ResolveReference(ref)
	if link.Scheme != "http" && link.Scheme != "https" {
		res := absent("its page names an address that is not http")
		return "", &res
	}
	return link.String(), nil
}

// get sends one GET, paced, with the client's User-Agent.
func (j *job) get(ctx context.Context, rawURL, referer string, offset int64) (*http.Response, *sourceResult) {
	host := redact.Host(rawURL)
	if pace := j.c.cfg.Pace; pace != nil {
		if err := pace(ctx, host); err != nil {
			res := later("waiting its turn: %s", describe(err))
			return nil, &res
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		res := absent("its address does not make a request")
		return nil, &res
	}
	req.Header.Set("User-Agent", j.c.cfg.UserAgent)
	req.Header.Set("Accept", "*/*")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	resp, err := j.c.http.Do(req)
	if err != nil {
		if errors.Is(err, errNotPublic) {
			// Asked again it would name the same place: this source does
			// not have the file.
			res := absent("it names an address that is not a public one")
			return nil, &res
		}
		res := later("%s", describe(err))
		return nil, &res
	}
	return resp, nil
}

// statusResult reads a response status that is not the file: 404 and 410
// and the other client errors say the source does not have it; a refusal,
// a challenge, a rate limit and every server error may pass.
func statusResult(code int) *sourceResult {
	var res sourceResult
	switch {
	case code == http.StatusOK || code == http.StatusPartialContent:
		return nil
	case code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusRequestTimeout ||
		code == http.StatusTooEarly || code == http.StatusTooManyRequests || code >= 500:
		res = later("status %d", code)
	default:
		res = absent("status %d", code)
	}
	return &res
}

// transfer writes the file at target to the transfer's part and checks it
// against the manifest.
func (j *job) transfer(ctx context.Context, target, referer string) sourceResult {
	m := j.st.Manifest
	part := j.partPath()

	// A part is resumed only under a checksum, which proves the whole.
	var offset int64
	if fi, err := os.Stat(part); err == nil {
		if m.MD5 != "" && (m.SizeBytes == 0 || fi.Size() <= m.SizeBytes) {
			offset = fi.Size()
		} else if err := os.Remove(part); err != nil {
			return local(err)
		}
	}
	if offset > 0 && offset == m.SizeBytes {
		// Every byte is here already: a restart between the last byte and
		// the publish.
		if res := j.verify(part, nil); res.outcome == outcomeDone {
			return res
		}
		offset = 0
	}
	if m.SizeBytes > 0 {
		if err := fsops.EnsureFreeSpace(j.dir(), m.SizeBytes-offset); err != nil {
			return local(err)
		}
	}

	// The watchdog ends the request when the source sends nothing for
	// SourceTimeout; every read moves it.
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	watchdog := time.AfterFunc(j.c.cfg.SourceTimeout, cancel)
	defer watchdog.Stop()
	idle := func(err error) sourceResult {
		if ctx.Err() != nil {
			return sourceResult{outcome: outcomeCanceled}
		}
		if sctx.Err() != nil {
			return later("sent nothing for %s", j.c.cfg.SourceTimeout)
		}
		return later("%s", describe(err))
	}

	resp, res := j.get(sctx, target, referer, offset) //nolint:bodyclose // drain closes it
	if res != nil {
		if sctx.Err() != nil {
			return idle(nil)
		}
		return *res
	}
	defer drain(resp.Body)
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0 {
		// The part is not a prefix of what this source serves.
		_ = os.Remove(part)
		return later("refused to resume at byte %d", offset)
	}
	if r := statusResult(resp.StatusCode); r != nil {
		return *r
	}
	if offset > 0 && (resp.StatusCode != http.StatusPartialContent || !rangeStartsAt(resp.Header.Get("Content-Range"), offset)) {
		// The source ignored the range and sends the whole file.
		if resp.StatusCode != http.StatusOK {
			_ = os.Remove(part)
			return later("answered another range than the one asked for")
		}
		offset = 0
	}
	if isPage(resp.Header.Get("Content-Type")) && !pageName(m.Name) {
		return absent("answered with a page where the file should be")
	}
	total := m.SizeBytes
	if resp.ContentLength >= 0 {
		served := offset + resp.ContentLength
		if total > 0 && served != total {
			return absent("serves %d bytes where the file is %d", served, total)
		}
		total = served
	}
	if total > j.c.cfg.MaxFileBytes {
		return absent("serves %d bytes, over the client's %d", total, j.c.cfg.MaxFileBytes)
	}

	sum := md5.New() //nolint:gosec // see the import
	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if offset > 0 {
		if err := hashFile(part, sum); err != nil {
			return local(err)
		}
		flags = os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return local(err)
	}
	j.mu.Lock()
	j.total, j.downloaded, j.rate = total, offset, 0
	j.stage = commonv1alpha1.DownloadStageTransferring
	j.mu.Unlock()

	written, werr, rerr := j.copyBody(f, resp.Body, sum, offset, watchdog)
	if err := f.Sync(); err != nil && werr == nil {
		werr = err
	}
	if err := f.Close(); err != nil && werr == nil {
		werr = err
	}
	switch {
	case werr != nil:
		return local(werr)
	case rerr != nil:
		if m.MD5 == "" {
			_ = os.Remove(part)
		}
		return idle(rerr)
	case written > j.c.cfg.MaxFileBytes:
		_ = os.Remove(part)
		return absent("serves more than the client's %d bytes", j.c.cfg.MaxFileBytes)
	}
	return j.verify(part, sum)
}

// copyBody appends body to f, counting and hashing it, fsyncing every
// syncEvery bytes and dropping what it wrote from the page cache. It stops
// one byte past the client's cap. werr is a write error, rerr a read error.
func (j *job) copyBody(f *os.File, body io.Reader, sum hash.Hash, offset int64, watchdog *time.Timer) (written int64, werr, rerr error) {
	buf := make([]byte, readChunk)
	written = offset
	var sinceSync, sinceRate int64
	rateAt := j.c.cfg.Now()
	for written <= j.c.cfg.MaxFileBytes {
		n, err := body.Read(buf)
		if n > 0 {
			watchdog.Reset(j.c.cfg.SourceTimeout)
			if _, werr := f.Write(buf[:n]); werr != nil {
				return written, werr, nil
			}
			_, _ = sum.Write(buf[:n])
			written += int64(n)
			sinceSync += int64(n)
			sinceRate += int64(n)
			j.c.wire.Add(int64(n))
			now := j.c.cfg.Now()
			j.mu.Lock()
			j.downloaded, j.lastProgress = written, now
			if el := now.Sub(rateAt); el >= time.Second {
				j.rate = int64(float64(sinceRate) / el.Seconds())
				sinceRate, rateAt = 0, now
			}
			j.mu.Unlock()
			if sinceSync >= syncEvery {
				if werr := f.Sync(); werr != nil {
					return written, werr, nil
				}
				_ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED)
				sinceSync = 0
			}
		}
		if errors.Is(err, io.EOF) {
			return written, nil, nil
		}
		if err != nil {
			return written, nil, err
		}
	}
	return written, nil, nil
}

// verify checks the part against the manifest's size and checksum; sum is
// the digest of what was written, nil to read the part.
func (j *job) verify(part string, sum hash.Hash) sourceResult {
	m := j.st.Manifest
	j.mu.Lock()
	j.stage = commonv1alpha1.DownloadStageVerifying
	j.mu.Unlock()
	fi, err := os.Stat(part)
	if err != nil {
		return local(err)
	}
	if m.SizeBytes > 0 && fi.Size() != m.SizeBytes {
		_ = os.Remove(part)
		return absent("served %d bytes where the file is %d", fi.Size(), m.SizeBytes)
	}
	if fi.Size() == 0 {
		_ = os.Remove(part)
		return absent("served an empty file")
	}
	if m.MD5 != "" {
		if sum == nil {
			sum = md5.New() //nolint:gosec // see the import
			if err := hashFile(part, sum); err != nil {
				return local(err)
			}
		}
		if got := hex.EncodeToString(sum.Sum(nil)); !strings.EqualFold(got, m.MD5) {
			_ = os.Remove(part)
			return absent("served a file of another checksum")
		}
		return sourceResult{outcome: outcomeDone}
	}
	// No checksum to hold it to: at least it must not be a page.
	if !pageName(m.Name) {
		head := make([]byte, 512)
		f, err := os.Open(part)
		if err != nil {
			return local(err)
		}
		n, _ := io.ReadFull(f, head)
		_ = f.Close()
		if looksLikePage(head[:n]) {
			_ = os.Remove(part)
			return absent("answered with a page where the file should be")
		}
	}
	return sourceResult{outcome: outcomeDone}
}

// publish moves the verified part into the publish directory under the
// file's own name, in a directory of the transfer's.
func (j *job) publish(ctx context.Context) sourceResult {
	j.mu.Lock()
	j.stage = commonv1alpha1.DownloadStagePublishing
	category, name := j.st.Category, j.st.Manifest.Name
	j.mu.Unlock()
	if !pathElement(category) {
		category = "direct"
	}
	content := filepath.Join(j.dir(), "content")
	if err := os.RemoveAll(content); err != nil {
		return local(err)
	}
	if err := os.MkdirAll(content, 0o755); err != nil {
		return local(err)
	}
	if err := os.Rename(j.partPath(), filepath.Join(content, name)); err != nil {
		return local(err)
	}
	fi, err := os.Stat(filepath.Join(content, name))
	if err != nil {
		return local(err)
	}
	dest := filepath.Join(j.c.cfg.PublishDir, category, j.st.ID)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return local(err)
	}
	// A publish that failed part-way may have left the destination behind:
	// it is removed, never merged into.
	if _, err := os.Lstat(dest); err == nil {
		if err := fsops.SafeRemove(ctx, j.c.cfg.PublishDir, dest); err != nil {
			return local(err)
		}
	}
	if err := fsops.MoveAtomic(content, dest); err != nil {
		return local(err)
	}
	if err := j.update(func(st *state) { st.OutputPath, st.SizeBytes = dest, fi.Size() }); err != nil {
		return local(err)
	}
	j.mu.Lock()
	j.total, j.downloaded, j.rate, j.message = fi.Size(), fi.Size(), 0, ""
	j.stage = commonv1alpha1.DownloadStageDone
	j.mu.Unlock()
	return sourceResult{outcome: outcomeDone}
}

// hashFile writes path's bytes to sum.
func hashFile(path string, sum hash.Hash) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.Copy(sum, f)
	return err
}

// rangeStartsAt reports a Content-Range that starts at offset
// ("bytes 1024-2047/2048").
func rangeStartsAt(header string, offset int64) bool {
	rest, ok := strings.CutPrefix(strings.TrimSpace(header), "bytes ")
	if !ok {
		return false
	}
	first, _, ok := strings.Cut(rest, "-")
	if !ok {
		return false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(first), 10, 64)
	return err == nil && n == offset
}

// isPage reports a Content-Type of a web page.
func isPage(contentType string) bool {
	ct := strings.ToLower(contentType)
	return strings.HasPrefix(ct, "text/html") || strings.HasPrefix(ct, "application/xhtml")
}

// pageName reports a file that is itself a web page.
func pageName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html", ".htm", ".xhtml":
		return true
	}
	return false
}

// looksLikePage reports a body that opens as a web page does.
func looksLikePage(head []byte) bool {
	h := bytes.ToLower(bytes.TrimLeft(bytes.TrimPrefix(head, []byte("\xef\xbb\xbf")), " \t\r\n"))
	return bytes.HasPrefix(h, []byte("<!doctype html")) || bytes.HasPrefix(h, []byte("<html"))
}

// drain discards a little of a body and closes it, so its connection may be
// used again.
func drain(body io.ReadCloser) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, maxDrainBytes))
	_ = body.Close()
}

// describe is an error's text with no more of any address than its host: a
// mirror's file address carries a key.
func describe(err error) string {
	if err == nil {
		return ""
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timed out"
	}
	return redact.ErrHost(err).Error()
}
