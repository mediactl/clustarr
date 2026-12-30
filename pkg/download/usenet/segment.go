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

package usenet

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/javi11/rapidyenc"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	"github.com/mediactl/clustarr/pkg/download"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// bitset records which of a file's segments are already on disk, so a restart
// resumes instead of re-fetching a 50GB release from the first article.
//
// It is a []uint64 and not a []bool because it is checkpointed to disk on a
// timer: 140,000 segments is 17KB as bits and 140KB as bools, and the
// checkpoint is an fsops.AtomicWrite that fsyncs.
type bitset []uint64

func newBitset(n int) bitset {
	if n <= 0 {
		return nil
	}
	return make(bitset, (n+63)/64)
}

func (b bitset) set(i int) {
	if i < 0 || i/64 >= len(b) {
		return
	}
	b[i/64] |= 1 << (uint(i) % 64)
}

// clear unsets bit i.
func (b bitset) clear(i int) {
	if i/64 < len(b) {
		b[i/64] &^= 1 << (uint(i) % 64) //nolint:gosec // i is a segment index.
	}
}

func (b bitset) has(i int) bool {
	if i < 0 || i/64 >= len(b) {
		return false
	}
	return b[i/64]&(1<<(uint(i)%64)) != 0
}

func (b bitset) count() int {
	n := 0
	for _, w := range b {
		for ; w != 0; w &= w - 1 {
			n++
		}
	}
	return n
}

// rateMeter turns a monotonically increasing byte counter into a bytes/second
// rate over a sliding sample, without floating point reaching anything the API
// can see.
type rateMeter struct {
	mu     sync.Mutex
	anchor time.Time
	bytes  int64
	rate   int64
}

func (m *rateMeter) observe(total int64, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.anchor.IsZero() {
		m.anchor, m.bytes = now, total
		return
	}
	elapsed := now.Sub(m.anchor)
	if elapsed < time.Second {
		return
	}
	m.rate = (total - m.bytes) * int64(time.Second) / int64(elapsed)
	m.anchor, m.bytes = now, total
}

func (m *rateMeter) bps() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rate
}

// batch is one pipelined run of segments from a single file. Segments of one
// file are kept together because they land in one file handle and because a
// provider's cache is warmer for adjacent articles of the same post.
type batch struct {
	file int
	segs []int
}

// buildBatches groups every segment still missing into runs of at most depth,
// skipping the ones a previous run already wrote.
func (j *job) buildBatches(depth int) []batch {
	if depth < 1 {
		depth = 1
	}
	var out []batch
	for fi := range j.nzb.Files {
		cur := batch{file: fi}
		for si := range j.nzb.Files[fi].Segments {
			if j.done[fi].has(si) {
				continue
			}
			cur.segs = append(cur.segs, si)
			if len(cur.segs) == depth {
				out = append(out, cur)
				cur = batch{file: fi}
			}
		}
		if len(cur.segs) > 0 {
			out = append(out, cur)
		}
	}
	return out
}

// openTargets opens one file handle per NZB file. The transfer's first
// call creates the content directory and the files (create); a retry or a
// chase later in the transfer reopens the files it wrote and creates
// nothing, so a target gone by then is ErrScratchLost, never a file
// started over empty. On talos (2026-10-27) /data/usenet/incomplete/tv was
// removed from the NAS side mid-transfer; NFSv4 kept the open files
// writable, every article "landed", and the end-of-transfer chase
// recreated the job's twelve files empty, which the publish then moved
// into the data directory as a complete season pack.
//
// The part files are NOT written through fsops.AtomicWrite, and that is
// deliberate rather than an oversight: a 50GB release is assembled by random
// writes at yEnc offsets across hours, so there is no "complete content" to
// write atomically until the very end. Crash survival is carried instead by
// the manifest -- which IS an fsops.AtomicWrite -- plus the segment bitsets it
// holds, so a restart re-fetches only the articles that never landed. The one
// write that must be all-or-nothing is the publish, and that is a
// fsops.MoveAtomic.
func (j *job) openTargets(create bool) ([]*os.File, error) {
	flag := os.O_RDWR
	if create {
		if err := os.MkdirAll(j.contentDir(), 0o755); err != nil {
			return nil, fmt.Errorf("usenet: create %s: %w", j.contentDir(), err)
		}
		flag |= os.O_CREATE
	}
	files := make([]*os.File, len(j.nzb.Files))
	for i := range j.nzb.Files {
		p := filepath.Join(j.contentDir(), safeName(j.nzb.Files[i].Name))
		f, err := os.OpenFile(p, flag, 0o644)
		if err != nil {
			for _, open := range files {
				if open != nil {
					_ = open.Close()
				}
			}
			if !create && errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("%w: %w", ErrScratchLost, err)
			}
			return nil, fmt.Errorf("usenet: create %s: %w", p, err)
		}
		files[i] = f
	}
	return files, nil
}

// safeName reduces an NZB-supplied filename to a single path element. NZB
// subjects are attacker-controlled: "../../etc/cron.d/x" must become a file in
// the job directory, not a write outside it.
func safeName(name string) string {
	name = filepath.Base(filepath.Clean("/" + strings.ReplaceAll(name, "\\", "/")))
	if name == "." || name == string(filepath.Separator) || name == "" {
		return "unnamed"
	}
	return name
}

// transfer fetches every missing article and writes it at its yEnc offset.
//
// Concurrency is the sum of the providers' connection allowances, but the
// ceiling that actually binds is each serverPool's own semaphore -- workers
// queue on it rather than opening a connection the provider would refuse.
func (j *job) transfer(ctx context.Context) error {
	ctx, span := tracing.Start(ctx, "usenet.job.transfer")
	defer span.End()

	log := logging.FromContext(ctx)

	// A pass after a provider outage transfers again, on a slot.
	j.offSlot.Store(false)
	// Honour a pause -- or a higher-priority transfer (priority.go) --
	// before the first article, not only between batches: a transfer added
	// paused must move no bytes at all, and fetchFirstArticles runs ahead of
	// the worker loop that does the per-batch check.
	if err := j.waitForTurn(ctx); err != nil {
		return err
	}
	if err := j.unlistedGate(ctx); err != nil {
		return err
	}
	if j.client.cfg.PreCheck {
		for {
			err := j.preCheck(ctx)
			if err == nil {
				break
			}
			if !errors.Is(err, errTurnLost) {
				return err
			}
			// Paused or outranked while the pre-check parked: yield, then
			// check again from the top.
			if err := j.waitForTurn(ctx); err != nil {
				return err
			}
		}
		j.setStage(commonv1alpha1.DownloadStageTransferring, download.StatusDownloading)
		// A health pause in the pre-check gave the slot and grant back.
		if err := j.waitForTurn(ctx); err != nil {
			return err
		}
	}

	targets, err := j.openTargets(true)
	if err != nil {
		return err
	}
	defer func() {
		for _, f := range targets {
			if f != nil {
				_ = f.Close()
			}
		}
	}()

	// First articles first. Learning each file's yEnc header before the bulk
	// transfer gives the authoritative decoded size -- the NZB only knows the
	// wire size -- so every file can be sized once instead of growing under
	// concurrent writes. It is also what NZBGet fetches first, for the same
	// reason par2 renaming needs it.
	for {
		err := j.fetchFirstArticles(ctx, targets)
		if err == nil {
			break
		}
		if !errors.Is(err, errGrantLost) {
			return err
		}
		if err := j.waitForTurn(ctx); err != nil {
			return err
		}
	}
	// With every file's first article here, a pack nothing names is known
	// for one before the rest of it is fetched (unnameable.go).
	if err := j.unnameableGate(); err != nil {
		return err
	}

	// A pass starts from what is not done: nothing waits from the last one.
	j.mu.Lock()
	j.requeue = nil
	j.mu.Unlock()
	batches := j.buildBatches(j.client.cfg.PipelineDepth)
	if len(batches) == 0 {
		return nil
	}

	work := make(chan batch)
	var wg sync.WaitGroup
	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		fatalOnce sync.Once
		fatal     error
	)
	fail := func(err error) {
		fatalOnce.Do(func() {
			fatal = err
			cancel()
		})
	}

	// inflight counts the batches handed to a worker and not yet answered:
	// a round is over when it is zero.
	var inflight sync.WaitGroup
	for range j.client.workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := range work {
				err := j.fetchUnderGrant(workerCtx, targets, b)
				inflight.Done()
				if err != nil {
					if !errors.Is(err, context.Canceled) {
						fail(err)
					}
					return
				}
			}
		}()
	}

	stop := j.startCheckpoint(ctx, fail)
	stopWatch := j.startStallWatch(workerCtx, fail)

	// Rounds: every batch once, then what a server the transfer left had
	// refused, asked of the next primary (leave.go), until none is left.
dispatch:
	for round := batches; len(round) > 0; round = j.takeRequeued(j.client.cfg.PipelineDepth) {
		for _, b := range round {
			inflight.Add(1)
			select {
			case work <- b:
			case <-workerCtx.Done():
				inflight.Done()
				break dispatch
			}
		}
		answered := make(chan struct{})
		go func() {
			inflight.Wait()
			close(answered)
		}()
		select {
		case <-answered:
		case <-workerCtx.Done():
			break dispatch
		}
	}
	close(work)
	wg.Wait()
	stopWatch()
	stop()

	if fatal != nil {
		return fatal
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	server := ""
	if servers := j.grantServer(); len(servers) > 0 {
		server = servers[0]
	}
	j.giveGrant(ctx)
	if j.failedListed() == 0 {
		return j.checkpoint()
	}
	// Every article has been asked for once. What is left -- the one retry
	// on this server after ArticleRetryDelay, then the chase through the
	// others -- asks for a handful of articles under small grants of its
	// own, so the slot goes back now and the next queued download starts
	// (owner, 2026-10-28: a job sat on its slot through the retry's sleep
	// and a walk of every server, and nothing new began meanwhile).
	j.offSlot.Store(true)
	j.client.releaseSlot(j)
	if err := j.retryOffSlot(ctx, server); err != nil {
		return err
	}
	for j.failedListed() > 0 {
		err := j.chase(ctx, server)
		if err == nil {
			break
		}
		if !errors.Is(err, errTurnLost) {
			return err
		}
		// Paused while the chase parked: wait the pause out, chase on.
		if err := j.waitWhilePaused(ctx); err != nil {
			return err
		}
	}
	if failed := j.failedArticles(); failed > 0 {
		log.WarnContext(ctx, "usenet transfer finished with missing articles",
			"download", j.id, "failed", failed, "total", j.nzb.TotalSegments)
	}
	return j.checkpoint()
}

// retryFailedLocked is the second chance every missing article gets: one
// more pass over the failed segments, on the transfer's server, after
// Config.ArticleRetryDelay. It runs once per job -- here, under the
// transfer's grant, from the health gate when a breach is imminent, else at
// the end of the transfer, off the slot (retryOffSlot) -- and clears
// whatever it recovers. SABnzbd gives this chance only on an operator's
// Retry; NZBGet's ArticleRetries gives it to every article. A 430 on a
// reseller is often a propagation or sync gap that has closed by the time
// the rest of the release is down (both grabs on 2026-09-24 lost 1-3% of
// their articles to a single provider). A provider outage during the pass
// is ErrProvidersUnavailable, which the caller waits out like any other.
// The caller holds retryMu.
func (j *job) retryFailedLocked(ctx context.Context) error {
	if j.retried {
		return nil
	}
	servers := j.grantServer()
	if servers == nil {
		// The grant went back meanwhile (a pause, an outranking): the
		// retry runs when the transfer has one again, never off-grant.
		return nil
	}
	failed, err := j.retryDue(ctx)
	if err != nil || len(failed) == 0 {
		return err
	}
	workers := 1
	j.mu.Lock()
	if j.grant != nil {
		workers = j.grant.Connections
	}
	j.mu.Unlock()
	return j.retryFetch(ctx, servers, workers, failed)
}

// retryOffSlot is the retry pass at the end of the transfer, which has given
// its slot and grant back: it asks server again under a grant of its own
// (holder suffix "/chase"), taken only once ArticleRetryDelay is over, so
// nothing is held through the wait. A pass the health gate already spent
// mid-transfer is not run again.
func (j *job) retryOffSlot(ctx context.Context, server string) error {
	j.retryMu.Lock()
	defer j.retryMu.Unlock()
	if j.retried || server == "" {
		return nil
	}
	failed, err := j.retryDue(ctx)
	if err != nil || len(failed) == 0 {
		return err
	}
	for {
		g, err := j.takeGrant(ctx, []string{server}, "/chase", 1)
		if errors.Is(err, errTurnLost) {
			// Paused while parked: wait the pause out, then ask again.
			if err := j.waitWhilePaused(ctx); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		err = j.retryFetch(ctx, []string{server}, g.Connections, failed)
		j.give(context.WithoutCancel(ctx), g)
		return err
	}
}

// retryDue spends the job's one retry and returns the segments it asks for
// again, once ArticleRetryDelay is over; none when nothing is missing or not
// one article of the release arrived. The caller holds retryMu.
func (j *job) retryDue(ctx context.Context) ([]seg, error) {
	j.retried = true

	j.mu.Lock()
	arrived := 0
	for _, b := range j.done {
		arrived += b.count()
	}
	j.mu.Unlock()
	if arrived == 0 {
		// Not one article of the release arrived: it has been taken down,
		// not caught in a gap, and asking again only delays the verdict
		// (three minutes on one connection for a 28 GB release, 2026-09-30).
		// A post too new to have propagated is waitForPropagation's case.
		return nil, nil
	}
	failed := j.missingSegs()
	if len(failed) == 0 {
		return nil, nil
	}
	logging.FromContext(ctx).InfoContext(ctx, "usenet: retrying missing articles once more",
		"download", j.id, "articles", len(failed), "delay", j.client.cfg.ArticleRetryDelay)
	if err := sleepCtx(ctx, j.client.cfg.ArticleRetryDelay); err != nil {
		return nil, err
	}
	return failed, nil
}

// retryFetch is the retry pass's fetch of failed from servers on workers
// connections, and its report.
func (j *job) retryFetch(ctx context.Context, servers []string, workers int, failed []seg) error {
	recovered, err := j.fetchMissing(ctx, servers, workers, failed)
	if err != nil {
		return err
	}
	j.mu.Lock()
	lastErr := j.lastError
	j.mu.Unlock()
	logging.FromContext(ctx).InfoContext(ctx, "usenet: missing-article retry finished",
		"download", j.id, "recovered", recovered, "stillMissing", len(failed)-recovered, "lastError", lastErr)
	return j.checkpoint()
}

// seg names one segment: file index, segment index.
type seg struct{ fi, si int }

// missingSegs lists the segments recorded as failed.
func (j *job) missingSegs() []seg {
	j.mu.Lock()
	defer j.mu.Unlock()
	var failed []seg
	for fi, b := range j.failedSegs {
		for si := range j.nzb.Files[fi].Segments {
			if b.has(si) {
				failed = append(failed, seg{fi, si})
			}
		}
	}
	return failed
}

// chaseable is missingSegs less the segments every server has already
// refused: what a chase asks the other servers for.
func (j *job) chaseable() []seg {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []seg
	for fi, b := range j.failedSegs {
		for si := range j.nzb.Files[fi].Segments {
			if b.has(si) && !j.exhausted[fi].has(si) {
				out = append(out, seg{fi, si})
			}
		}
	}
	return out
}

// stillChaseable is the part of asked that is still chaseable: neither
// recovered since nor refused by every server.
func (j *job) stillChaseable(asked []seg) []seg {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]seg, 0, len(asked))
	for _, sg := range asked {
		if j.failedSegs[sg.fi].has(sg.si) && !j.exhausted[sg.fi].has(sg.si) {
			out = append(out, sg)
		}
	}
	return out
}

// markExhausted records the segments of asked that are still missing as
// refused by every server: a chase asked each server for them.
func (j *job) markExhausted(asked []seg) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, sg := range asked {
		if j.failedSegs[sg.fi].has(sg.si) {
			j.exhausted[sg.fi].set(sg.si)
		}
	}
}

// exhaustedArticles counts the segments every server has refused, and the
// ones the NZB does not list, which none can be asked for.
func (j *job) exhaustedArticles() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	n := j.nzb.Unlisted
	for _, b := range j.exhausted {
		n += b.count()
	}
	return n
}

// exhaustedBytes is missingBytes over the segments every server has
// refused.
func (j *job) exhaustedBytes() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	total := j.nzb.UnlistedBytes
	for fi, b := range j.exhausted {
		f := &j.nzb.Files[fi]
		if f.Kind == kindPar2Index || f.Kind == kindPar2Volume {
			continue
		}
		for si := range f.Segments {
			if b.has(si) {
				total += f.Segments[si].Bytes
			}
		}
	}
	return total
}

// fetchMissing asks servers (a pool scope; nil is every one) for the
// failed segments, workers batches at a time, and writes what came back,
// clearing each recovered segment's failure. It returns
// ErrProvidersUnavailable when a server could not be asked at all.
func (j *job) fetchMissing(ctx context.Context, servers []string, workers int, failed []seg) (int, error) {
	targets, err := j.openTargets(false)
	if err != nil {
		return 0, err
	}
	defer func() {
		for _, f := range targets {
			if f != nil {
				_ = f.Close()
			}
		}
	}()

	depth := max(j.client.cfg.PipelineDepth, 1)
	chunks := make(chan []seg)
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		recovered int
		firstErr  error
	)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	fail := func(err error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		mu.Unlock()
	}
	for range max(workers, 1) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for chunk := range chunks {
				ids := make([]string, len(chunk))
				for i, sg := range chunk {
					ids[i] = j.nzb.Files[sg.fi].Segments[sg.si].ID
				}
				results, err := j.client.pool.fetchBatchOn(ctx, ids, servers, j.segmentCheck(chunk))
				if err != nil {
					fail(err)
					return
				}
				for i, r := range results {
					if errors.Is(r.Err, ErrProvidersUnavailable) {
						fail(r.Err)
						return
					}
					if r.Err != nil {
						continue
					}
					sg := chunk[i]
					if err := j.writeSegment(targets[sg.fi], sg.fi, sg.si, r); err != nil {
						fail(err)
						return
					}
					j.mu.Lock()
					j.failedSegs[sg.fi].clear(sg.si)
					j.exhausted[sg.fi].clear(sg.si)
					j.mu.Unlock()
					mu.Lock()
					recovered++
					mu.Unlock()
				}
			}
		}()
	}
dispatch:
	for start := 0; start < len(failed); start += depth {
		select {
		case chunks <- failed[start:min(start+depth, len(failed))]:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(chunks)
	wg.Wait()
	return recovered, firstErr
}

// chase fetches the still-missing articles from every server but skip
// (the one the transfer runs on), in pool order -- primaries by priority,
// then backups -- each under a grant of its own (holder suffix "/chase"),
// parking until it has room (spec 2026-10-16 §4.2). Within one chase a
// server is tried once it answered; one that cannot be asked now
// (penalised, over quota) is skipped and visited in one more pass. The
// tried set is the chase's own: a later breach finds other articles
// missing, and every server is asked for those again. It returns nil when
// nothing is missing or every server was tried: the verdict is then the
// health gate's, as it was for a pool walk that ended on a 430 everywhere.
// It never parks for a server already tried, so a single-server job fails
// as missing at once. A backup is asked for a fill only (overBackupShare):
// more than that, and the articles count as missing without it. Chases are serialised, so workers that breach
// together run one between them and nothing is fetched twice.
func (j *job) chase(ctx context.Context, skip string) error {
	j.chaseMu.Lock()
	defer j.chaseMu.Unlock()
	return j.chaseLocked(ctx, skip)
}

// chaseLocked is chase under chaseMu.
//
// A chase asks every server only for the articles it began with. One the
// primary's workers fail during the walk is the next chase's, which starts
// at the first server again: joining this walk would ask it only of the
// servers still ahead, which on talos (2026-10-26, A Sign of Affection) were
// the two that never hold what frugal lacks -- easynews had every article,
// and three quarters of each job's time went to asking frugal-bonus for
// ones it refused.
func (j *job) chaseLocked(ctx context.Context, skip string) error {
	asked := j.chaseable()
	if len(asked) == 0 {
		return nil
	}
	err := j.chaseServers(ctx, skip, asked)
	if err == nil {
		// The articles of this chase every server refused are missing
		// for good; ones the primary's workers failed meanwhile are the
		// next chase's, never this verdict's (Cyberpunk: Edgerunners,
		// talos 2026-10-22: easynews had every article frugal lacked, and
		// each job failed on the ones frugal failed during the chase).
		j.markExhausted(asked)
	}
	return err
}

// chaseServers is chase's walk of the servers for asked, under chaseMu.
func (j *job) chaseServers(ctx context.Context, skip string, asked []seg) error {
	log := logging.FromContext(ctx)
	tried := map[string]bool{skip: true}
	if len(asked) > lackSample {
		// A primary the transfer left for not holding the post is not asked
		// for much of it again; a few stray articles it may still have.
		for _, name := range j.lackingServers() {
			tried[name] = true
		}
	}
	for pass := 0; pass < 2; pass++ {
		skipped := false
		for _, p := range j.client.pool.Providers() {
			missing := j.stillChaseable(asked)
			if len(missing) == 0 {
				return nil
			}
			if tried[p.Name] {
				continue
			}
			if !j.client.pool.Available(p.Name, time.Now()) {
				skipped = true
				continue
			}
			if p.Backup && j.overBackupShare(len(missing)) {
				// A backup fills a few articles, never the bulk of a
				// download (overBackupShare). While a primary could not be
				// asked the verdict is not the release's: it is visited in
				// the next pass, and waited for after that.
				if skipped {
					if pass == 0 {
						continue
					}
					return fmt.Errorf("%w: a primary server could not be asked, and a backup is not asked for %d of the download's %d articles",
						ErrProvidersUnavailable, len(missing), j.nzb.TotalSegments)
				}
				tried[p.Name] = true
				j.mu.Lock()
				j.backupWithheld = len(missing)
				j.mu.Unlock()
				log.InfoContext(ctx, "usenet: a backup server is not asked for the bulk of a download; the articles count as missing",
					"download", j.id, "server", p.Name, "articles", len(missing), "total", j.nzb.TotalSegments,
					"limitPercent", 100-j.abortHealth)
				continue
			}
			g, err := j.takeGrant(ctx, []string{p.Name}, "/chase", 1)
			if err != nil {
				return err
			}
			log.InfoContext(ctx, "usenet: chasing missing articles on the next server",
				"download", j.id, "server", p.Name, "articles", len(missing), "connections", g.Connections)
			recovered, err := j.fetchMissing(ctx, []string{p.Name}, g.Connections, missing)
			j.give(context.WithoutCancel(ctx), g)
			switch {
			case errors.Is(err, ErrProvidersUnavailable):
				skipped = true
				continue
			case err != nil:
				return err
			}
			tried[p.Name] = true
			if p.Backup {
				j.mu.Lock()
				j.fromBackup += recovered
				j.mu.Unlock()
			}
			log.InfoContext(ctx, "usenet: chase on a server finished",
				"download", j.id, "server", p.Name, "recovered", recovered, "stillMissing", len(missing)-recovered)
			// More than the engine tolerates missing, and half or more of
			// what it was asked for: the post is on this primary.
			if !p.Backup && recovered > maxBadArticles && 2*recovered >= len(missing) {
				j.moveGrant(ctx, p.Name)
			}
			if err := j.checkpoint(); err != nil {
				return err
			}
		}
		if !skipped {
			return nil
		}
	}
	return nil
}

// overBackupShare reports a chase that would make a backup server carry
// more than a fill. A backup is asked for a few articles, never the bulk of
// a download (DownloadClient's providers[].backup), and a download that is
// not on the primaries is failed as missing there -- blocklisted, and the
// next release taken -- where it used to be fetched whole through the
// backup's chase share (owner, 2026-11-27: "ensure frugal bonus is reserved
// for downloads that have a *few* articles missing - **not** for the entire
// download. For downloads that will depend on frugal-bonus, blocklist and
// grab the next").
//
// With the n articles it is about to be asked for, the backups would have
// supplied more than maxBadArticles and either
//
//   - more than the share of the download the health floor lets go missing
//     (100 less abortHealthPercent: a tenth by default), or
//   - more than half of what the transfer has asked the primaries for so
//     far, once that is backupSample articles: a chase runs while the
//     transfer does, as soon as a breach is imminent, and a post the
//     primaries do not hold would otherwise be fed to the backup a batch at
//     a time until the first limit stopped it.
//
// On talos that day thirteen episodes of one poster, on none of the three
// primaries, each held a transfer slot and an idle primary grant while its
// chase asked every server for every article and then took the post from
// frugal-bonus on two connections (a share of its twenty), 1.3 MiB/s; ten
// other downloads waited, a 92 GB one a single article short.
func (j *job) overBackupShare(n int) bool {
	j.mu.Lock()
	asked := j.fromBackup + n
	attempted := 0
	for i := range j.done {
		attempted += j.done[i].count() + j.failedSegs[i].count()
	}
	j.mu.Unlock()
	if asked <= maxBadArticles || j.nzb.TotalSegments == 0 {
		return false
	}
	if asked*100 > int(100-j.abortHealth)*j.nzb.TotalSegments {
		return true
	}
	return attempted >= backupSample && asked*2 > attempted
}

// backupSample is how many articles a transfer has asked its primaries for
// before the share of them it lacks says the post is not there
// (overBackupShare).
const backupSample = 50

// missingBytes totals the failed segments of non-par2 files, SABnzbd's
// bytes_missing: par2 that is absent does not stop the job completing.
func (j *job) missingBytes() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	total := j.nzb.UnlistedBytes
	for fi, b := range j.failedSegs {
		f := &j.nzb.Files[fi]
		if f.Kind == kindPar2Index || f.Kind == kindPar2Volume {
			continue
		}
		for si := range f.Segments {
			if b.has(si) {
				total += f.Segments[si].Bytes
			}
		}
	}
	return total
}

// breached reports whether the job's missing articles cross a floor: the
// operator's abortHealthPercent, or SABnzbd's hopelessness rule -- and only
// once more than maxBadArticles are missing, which SABnzbd tolerates
// outright so a plain RAR set unrar can verify is not abandoned for a few.
func (j *job) breached() bool {
	if j.failedArticles() <= maxBadArticles {
		return false
	}
	return j.healthPercent() < j.abortHealth || hopeless(j.nzb.TotalBytes, j.nzb.par2Bytes(), j.missingBytes())
}

// fetchFirstArticles fetches segment 1 of every file in one pipelined sweep.
func (j *job) fetchFirstArticles(ctx context.Context, targets []*os.File) error {
	ids := make([]string, 0, len(j.nzb.Files))
	idx := make([]int, 0, len(j.nzb.Files))
	for fi := range j.nzb.Files {
		if len(j.nzb.Files[fi].Segments) == 0 || j.done[fi].has(0) {
			continue
		}
		ids = append(ids, j.nzb.Files[fi].Segments[0].ID)
		idx = append(idx, fi)
	}
	if len(ids) == 0 {
		return nil
	}

	scope := j.grantServer()
	if scope == nil {
		return errGrantLost // never a fetch outside a grant
	}
	segs := make([]seg, len(idx))
	for i, fi := range idx {
		segs[i] = seg{fi, 0}
	}
	results, err := j.client.pool.fetchBatchOn(ctx, ids, scope, j.segmentCheck(segs))
	if err != nil {
		return err
	}
	var unavailable error
	for i, r := range results {
		fi := idx[i]
		if errors.Is(r.Err, ErrProvidersUnavailable) {
			// Not missing: nobody could be asked. Left neither done nor
			// failed, so the retry after the provider wait fetches it.
			unavailable = cmp.Or(unavailable, r.Err)
			continue
		}
		if r.Err != nil {
			j.recordFailure(fi, 0, r.Err)
			continue
		}
		if r.Meta.FileSize > 0 {
			if err := targets[fi].Truncate(r.Meta.FileSize); err != nil {
				return fmt.Errorf("usenet: size %s: %w", j.nzb.Files[fi].Name, err)
			}
			j.mu.Lock()
			j.sizes[fi] = r.Meta.FileSize
			j.mu.Unlock()
		}
		if err := j.writeSegment(targets[fi], fi, 0, r); err != nil {
			return err
		}
	}
	if err := j.checkpoint(); err != nil {
		return err
	}
	return unavailable
}

// fetchUnderGrant runs one batch once the job has its turn and one of its
// grant's connections. A grant given back meanwhile (a pause, an
// outranking, a renewal that found it gone) sends the worker back through
// waitForTurn, which takes one again.
func (j *job) fetchUnderGrant(ctx context.Context, targets []*os.File, b batch) error {
	for {
		if err := j.waitForTurn(ctx); err != nil {
			return err
		}
		err := j.limiter.acquire(ctx)
		if errors.Is(err, errGrantLost) {
			continue
		}
		if err != nil {
			return err
		}
		err = j.runBatch(ctx, targets, b)
		j.limiter.release()
		if errors.Is(err, errGrantLost) {
			continue
		}
		return err
	}
}

// runBatch fetches one pipelined run and writes what came back.
func (j *job) runBatch(ctx context.Context, targets []*os.File, b batch) error {
	ids := make([]string, len(b.segs))
	segs := make([]seg, len(b.segs))
	for i, si := range b.segs {
		ids[i] = j.nzb.Files[b.file].Segments[si].ID
		segs[i] = seg{b.file, si}
	}
	scope := j.grantServer()
	if scope == nil {
		return errGrantLost // never a fetch outside a grant
	}
	results, err := j.client.pool.fetchBatchOn(ctx, ids, scope, j.segmentCheck(segs))
	if err != nil {
		return err
	}
	var unavailable error
	// A server the transfer has left (leave.go) answers for a batch that was
	// in flight: what it refuses is the next primary's to be asked for, not
	// a failure yet.
	server, left := scope[0], j.lacks(scope[0])
	asked, refused := 0, 0
	for i, r := range results {
		si := b.segs[i]
		if errors.Is(r.Err, ErrProvidersUnavailable) {
			// Not missing, and not counted against health: see
			// fetchFirstArticles.
			unavailable = cmp.Or(unavailable, r.Err)
			continue
		}
		asked++
		if r.Err != nil {
			refused++
			if left {
				j.requeueSeg(b.file, si, r.Err)
			} else {
				j.recordFailure(b.file, si, r.Err)
			}
			continue
		}
		if err := j.writeSegment(targets[b.file], b.file, si, r); err != nil {
			return err
		}
	}
	if unavailable != nil {
		return unavailable
	}
	if j.noteAnswers(server, asked, refused) {
		// The server does not hold the post: the transfer leaves it, and
		// the gate judges what the next one answers. A leave that forgot
		// the judgement (leave.go) left no server: the gate judges now.
		if err := j.leaveServer(ctx, server); err != nil || j.lacks(server) {
			return err
		}
	}
	err = j.healthGate(ctx)
	if errors.Is(err, errTurnLost) {
		// Paused or outranked while the gate's chase parked: the next
		// batch's waitForTurn yields, and the gate runs again after it.
		return nil
	}
	return err
}

// segmentCheck is fetchBatchOn's check for segs, the i'th id's segment.
func (j *job) segmentCheck(segs []seg) func(int, rapidyenc.Meta) error {
	return func(i int, m rapidyenc.Meta) error {
		f := &j.nzb.Files[segs[i].fi]
		return segmentMismatch(f.Highest, f.Bytes, f.Segments[segs[i].si], m)
	}
}

// writeSegment puts one decoded part at its authoritative offset, and keeps
// the name a file's first article gives it (job.wireNames).
//
// The name is kept here, whichever fetch brought the article in. It was
// kept by the first-article sweep alone, so a file whose first article the
// transfer's server refused had no wire name once the retry, the next
// primary or the chase fetched it, and a RAR volume its listing strands was
// left as listed (renameStrayVolumes): "Alaska State Troopers S07E11 Cliff
// Top Chaos 720p HDTV x264-DHD" failed "rardecode: unexpected end of
// archive" with every article in hand, 220 of its 2,311 fetched from the
// second server (talos, 2026-12-14). The size is still the sweep's: it sets
// the file's length before anything is written to it.
func (j *job) writeSegment(f *os.File, fi, si int, r Result) error {
	if _, err := f.WriteAt(r.Body, r.Meta.Offset); err != nil {
		return fmt.Errorf("usenet: write %s at %d: %w", j.nzb.Files[fi].Name, r.Meta.Offset, err)
	}
	j.mu.Lock()
	j.done[fi].set(si)
	if name := strings.TrimSpace(r.Meta.FileName); si == 0 && name != "" {
		j.wireNames[fi] = name
	}
	// Progress is counted in the NZB's own segment bytes, not in decoded
	// bytes. The two differ by yEnc's ~2-3% overhead, and TotalBytes is the
	// sum of the NZB's figures -- so counting decoded bytes here would make
	// every completed download report about 97%.
	j.downloaded += j.nzb.Files[fi].Segments[si].Bytes
	j.lastProgress = time.Now()
	j.mu.Unlock()
	return nil
}

func (j *job) recordFailure(fi, si int, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.failedSegs[fi].has(si) {
		return
	}
	j.failedSegs[fi].set(si)
	j.lastError = err
}

// failedArticles counts the segments that failed and the ones the NZB does
// not list (nzbFile.Unlisted).
func (j *job) failedArticles() int { return j.failedListed() + j.nzb.Unlisted }

// failedListed counts the listed segments that failed: what a retry or a
// chase can still ask a server for.
func (j *job) failedListed() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	n := 0
	for _, b := range j.failedSegs {
		n += b.count()
	}
	return n
}

// healthPercent is the share of articles fetched so far, 0-100.
func (j *job) healthPercent() int32 {
	if j.nzb.TotalSegments == 0 {
		return 100
	}
	failed := j.failedArticles()
	good := j.nzb.TotalSegments - failed
	return int32(good * 100 / j.nzb.TotalSegments) //nolint:gosec // bounded by 100.
}

// ErrUnrecoverable is returned when more articles are missing than the NZB's
// par2 volumes could ever replace, or than the configured health floor allows.
//
// It is a sentinel because it is the difference between a download worth
// continuing and one that should stop burning quota now: it maps to
// DownloadFailureMissingArticles, and the *arr contract on that is blocklist
// and re-search, not retry.
var ErrUnrecoverable = errors.New("usenet: too many articles missing to recover")

// healthGate stops a hopeless download early. SABnzbd calls it "abort jobs
// that cannot be completed" and NZBGet calls it critical health; both exist
// because finishing a 50GB transfer that par2 cannot repair wastes the whole
// transfer. What "stops" means is the health action's ([job.breach]).
//
// One worker spends the retry or runs a chase; the others keep fetching on
// the grant. A worker that finds either already running goes on to its
// next batch, whose gate looks again, and the verdict is the chasing
// worker's. Every worker used to wait its turn for the chase, so a primary
// lacking a quarter of a post moved nothing while a backup was asked: on
// talos (2026-10-26) each job spent nine tenths of its time chasing, and
// the two transfer slots took turns moving bytes.
func (j *job) healthGate(ctx context.Context) error {
	if !j.breached() {
		return nil
	}
	// Imminent breach: spend the second chance first, chase the rest
	// through the other servers, then judge again.
	if !j.retryMu.TryLock() {
		return nil
	}
	err := j.retryFailedLocked(ctx)
	j.retryMu.Unlock()
	if err != nil {
		return err
	}
	if !j.breached() {
		return nil
	}
	// The transfer grant stays held through a mid-transfer chase: the
	// other workers are still fetching on it.
	server := ""
	if servers := j.grantServer(); len(servers) > 0 {
		server = servers[0]
	}
	if !j.chaseMu.TryLock() {
		return nil
	}
	err = j.chaseLocked(ctx, server)
	j.chaseMu.Unlock()
	if err != nil {
		return err
	}
	return j.healthVerdict(ctx)
}

// healthVerdict is the gate's judgement alone -- no retry, no chase --
// for post-processing, when the transfer and its chase are over.
func (j *job) healthVerdict(ctx context.Context) error {
	if !j.verdictBreached() {
		return nil
	}
	j.mu.Lock()
	last := j.lastError
	j.mu.Unlock()
	exhausted := j.exhaustedArticles()
	health := int32(100)
	if j.nzb.TotalSegments > 0 {
		health = int32((j.nzb.TotalSegments - exhausted) * 100 / j.nzb.TotalSegments) //nolint:gosec // bounded by 100.
	}
	j.mu.Lock()
	withheld := j.backupWithheld
	j.mu.Unlock()
	where := "on every server"
	if withheld > 0 {
		where = fmt.Sprintf("on every primary server (a backup is not asked for %d: it fills a few articles, never the bulk of a download)", withheld)
	}
	return j.breach(ctx, fmt.Sprintf("health %d%% is below the floor (abort %d%%, critical %d%%): %d of %d articles missing %s%s",
		health, j.abortHealth, j.nzb.criticalHealthPercent(), exhausted, j.nzb.TotalSegments, where, j.nzb.unlistedNote()), last)
}

// unlistedGate judges an NZB that does not list every article of its post
// before the first byte moves: what it lacks is known from the parse, so a
// post par2 cannot complete, or bare content nothing can verify, is not
// fetched to find that out. A health pause gives the slot and the grant
// back, as the pre-check's does.
func (j *job) unlistedGate(ctx context.Context) error {
	if j.nzb.Unlisted == 0 {
		return nil
	}
	var err error
	switch {
	case j.verdictBreached():
		err = j.healthVerdict(ctx)
	case j.nzb.par2Bytes() == 0 && len(archiveEntryPoints(j.nzb.Files)) == 0:
		err = j.unverifiableGate(ctx)
	default:
		return nil
	}
	if err != nil {
		return err
	}
	j.client.releaseSlot(j)
	j.giveGrant(ctx)
	if err := j.waitWhilePaused(ctx); err != nil {
		return err
	}
	return j.waitForTurn(ctx)
}

// verdictBreached is breached over the articles every server has refused:
// an article the primary lacks is not missing until the chase has asked the
// rest, so a verdict never counts what a worker failed during the chase.
func (j *job) verdictBreached() bool {
	exhausted := j.exhaustedArticles()
	if exhausted <= maxBadArticles {
		return false
	}
	if j.nzb.TotalSegments == 0 {
		return false
	}
	health := int32((j.nzb.TotalSegments - exhausted) * 100 / j.nzb.TotalSegments) //nolint:gosec // bounded by 100.
	return health < j.abortHealth || hopeless(j.nzb.TotalBytes, j.nzb.par2Bytes(), j.exhaustedBytes())
}

// unverifiableGate is the post-process rule SABnzbd does not have and the
// importer needs: articles still missing after the retry pass are only
// acceptable when par2 can repair them or an archive's own checksums will
// judge the result. Bare content with holes would otherwise be published
// as if whole, and the library would keep a damaged file.
//
// A handful of them is let through (fewMissing): the download is assembled
// and published with its holes, and the importer's probe judges each file,
// which forgives a second or two missing from a long one and refuses a file
// it cannot play. On talos (2026-11-27) a 76 GB season of 49 episodes was
// failed and blocked for one article of 103,312, and a 79 GB one for four of
// 107,066, every server and the backup asked; owner: "For a few missing
// articles, we can likely force assembly and unpack anyway with 99.9%
// success."
func (j *job) unverifiableGate(ctx context.Context) error {
	failed := j.failedArticles()
	if failed == 0 || j.nzb.par2Bytes() > 0 || len(archiveEntryPoints(j.nzb.Files)) > 0 {
		return nil
	}
	if j.fewMissing() {
		return nil
	}
	j.mu.Lock()
	last := j.lastError
	j.mu.Unlock()
	return j.breach(ctx, fmt.Sprintf("health %d%%: %d of %d articles missing, with no par2 to repair them and no archive to verify the result%s",
		j.healthPercent(), failed, j.nzb.TotalSegments, j.nzb.unlistedNote()), last)
}

// fewMissing reports a download that ended a handful of articles short:
// some, no more than maxBadArticles -- the count the health verdict already
// ignores -- and no more than one in a thousand of the download, since five
// articles are nothing of a season and most of a sample. Such a download is
// assembled as it is when nothing can make it whole -- no par2, or par2 that
// could not repair it -- rather than thrown away (unverifiableGate,
// postProcess).
func (j *job) fewMissing() bool {
	n := j.failedArticles()
	return n > 0 && n <= maxBadArticles && n*fewMissingShare <= j.nzb.TotalSegments
}

// fewMissingShare is the share of a download fewMissing lets go missing, as
// one article in this many.
const fewMissingShare = 1000

// holedFiles names the files that still lack an article, for the line a
// download published with holes leaves.
func (j *job) holedFiles() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []string
	for i := range j.failedSegs {
		if j.failedSegs[i].count() > 0 || j.nzb.Files[i].Unlisted > 0 {
			out = append(out, j.nzb.Files[i].Name)
		}
	}
	return out
}

// breach applies [Config.HealthAction] to a health-floor breach described by
// detail, with cause the last article error if there is one.
//
// Under delete it returns [ErrUnrecoverable], which fails the job as
// missingArticles. Under pause it pauses the job -- once; the report and the
// checkpoint are written on the first breach only -- and returns nil, and
// the caller waits the pause out the way it waits out any other. After an
// operator has acknowledged a health pause (healthOverride) it returns nil
// and does nothing: NZBGet does not health-check a job it has already
// health-paused once.
func (j *job) breach(ctx context.Context, detail string, cause error) error {
	if j.client.cfg.HealthAction == downloadv1alpha1.HealthActionDelete {
		if cause != nil {
			return fmt.Errorf("%w: %s; last article error: %w", ErrUnrecoverable, detail, cause)
		}
		return fmt.Errorf("%w: %s", ErrUnrecoverable, detail)
	}

	j.mu.Lock()
	if j.healthOverride || j.healthPaused {
		j.mu.Unlock()
		return nil
	}
	j.healthPaused = true
	j.paused.Store(true)
	j.message = "article " + detail + ": paused by healthAction pause; " +
		"set spec.paused to true and back to false to continue without the health check, " +
		"or delete or blocklist the Download"
	j.mu.Unlock()
	j.client.turnChanged()
	if err := j.checkpoint(); err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "usenet checkpoint failed", "download", j.id, "err", err)
	}
	logging.FromContext(ctx).WarnContext(ctx, "usenet download paused by its health action",
		"download", j.id, "detail", detail)
	return nil
}

// ErrStalled is returned when a transferring job completed no article for
// Config.StallTimeout: the counterpart of the torrent engine's stall, and
// like it a verdict on the release (blocklisted). A provider that cannot be
// asked is ErrProvidersUnavailable instead, and is waited out, not judged.
var ErrStalled = errors.New("usenet: no article completed within the stall timeout")

// ErrScratchLost is a transfer whose scratch files went from under it: the
// job directory missing at a checkpoint, a target missing when a retry
// reopens it, or a file at publish time not the size its yEnc header
// declared (job.verifyContent). It judges nothing about the release --
// failureReason classes it writeError, a local fault -- and nothing of the
// transfer is published.
var ErrScratchLost = errors.New("usenet: the transfer's scratch files are gone or altered")

// startStallWatch fails the transfer through fail when no article has
// completed for Config.StallTimeout, measured from the later of the watch's
// start and the last completed article, and not while paused. It returns a
// stop func. Zero timeout means no watch.
func (j *job) startStallWatch(ctx context.Context, fail func(error)) func() {
	timeout := j.client.cfg.StallTimeout
	if timeout <= 0 {
		return func() {}
	}
	done := make(chan struct{})
	quit := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(done)
		tick := min(timeout/4, 30*time.Second)
		if tick <= 0 {
			tick = time.Millisecond
		}
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-quit:
				return
			case now := <-t.C:
				if j.paused.Load() || j.waitingGrant.Load() {
					start = now // a pause is the operator's time, a park the ledger's, not the release's
					continue
				}
				j.mu.Lock()
				last := j.lastProgress
				j.mu.Unlock()
				if last.Before(start) {
					last = start
				}
				if idle := now.Sub(last); idle >= timeout {
					fail(fmt.Errorf("%w: %s without a completed article (timeout %s)", ErrStalled, idle.Truncate(time.Second), timeout))
					return
				}
			}
		}
	}()
	return func() {
		close(quit)
		<-done
	}
}

// startCheckpoint persists the bitsets on a timer and returns a stop func.
//
// The interval is a trade between fsyncs and re-fetched articles after a
// crash: two seconds costs one small atomic write per two seconds and bounds
// the loss to whatever landed in that window.
// startCheckpoint writes the manifest every two seconds while the transfer
// runs. A checkpoint that finds the job directory gone (os.ErrNotExist)
// ends the transfer through fail as ErrScratchLost: the manifest is what a
// restart resumes from, the files beside it went with it, and on talos
// (2026-10-27) a transfer wrote 26 GB into unlinked files for nine minutes,
// warning every two seconds, and then published empty ones. Any other
// error is logged and the next tick tries again.
func (j *job) startCheckpoint(ctx context.Context, fail func(error)) func() {
	done := make(chan struct{})
	quit := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-quit:
				return
			case now := <-t.C:
				j.rate.observe(j.downloadedBytes(), now)
				if err := j.checkpoint(); err != nil {
					if errors.Is(err, os.ErrNotExist) {
						fail(fmt.Errorf("%w: %w", ErrScratchLost, err))
						return
					}
					logging.FromContext(ctx).WarnContext(ctx, "usenet checkpoint failed",
						"download", j.id, "err", err)
				}
			}
		}
	}()
	// The stop func closes quit rather than relying on ctx: the transfer
	// finishing is not the same event as the job being cancelled, and waiting
	// on ctx here would hang every transfer that simply succeeded.
	return func() {
		close(quit)
		<-done
	}
}
