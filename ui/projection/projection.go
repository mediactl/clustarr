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

// Package projection is the process-wide pipeline projection loop (design
// plan docs/superpowers/plans/2026-09-22-phase-d3-ui.md, ruling R4).
//
// Before this package existed, ui/sse.go polled pkg/pipeline.Project on a
// ticker inside every /events/pipeline connection handler, so N open browser
// tabs relisted and re-projected the whole catalogue N times a tick.
// Projection.Run does it once, on its own ticker, and each Subscribe*
// stream fans the SAME computed slice out to every listener; a slow or gone
// listener drops a frame rather than stalling the loop for everyone else.
package projection

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/mirror"
)

// DefaultInterval is how often a Projection recomputes when cmd/clustarr
// does not choose its own.
const DefaultInterval = 5 * time.Second

// Projection computes the ui's whole-catalogue pages from its mirror of the
// data service (ADR-0028, the design's §6 item 4: list-and-watch in the
// ui, so the manager lists once and streams the changes): the Library
// page's []LibraryItem, the grab rows read off the items (one DownloadRow
// per entry, ADR-0019 §6.12), the Unmatched page's []UnmatchedEntry, the
// Import Lists page's []ImportListEntry and the Dashboard and Activity
// pages' summary, in one round (ruling R4). It broadcasts the library,
// unmatched and import-list slices to every current subscriber, so every
// stream comes from the one round rather than each running its own.
type Projection struct {
	mirror    *mirror.Mirror
	namespace string
	interval  time.Duration
	// progress reads a running transcode's percent; WithTranscodeProgress
	// sets it, and nil renders none.
	progress TranscodeProgressFunc
	// firstRound runs once, after the first round completes
	// (WithFirstRound); nil runs nothing.
	firstRound func()

	// projected is set once the first round has completed; see Projected.
	projected atomic.Bool

	// dirty is set by every change the mirror applies: a watched mirror
	// projects a round only when something changed since the last began.
	// An unwatched one is always dirty, and each round lists again.
	dirty atomic.Bool
	// round serialises rounds -- Run's ticks and a page read's on-demand
	// refresh -- and lastRound is when the newest completed one began.
	round     sync.Mutex
	lastRound atomic.Int64 // unix nanoseconds
	// rounds counts the completed rounds.
	rounds atomic.Int64

	// The grab rows and the dashboard are built from the mirror when a
	// reader asks for them, once per round: a round that only feeds the
	// library's streams builds neither. On talos (2026-12-03) the two were
	// 60% of a round's CPU, rebuilt every five seconds while a Library page
	// stayed open through an album metadata refresh. rowsRound and
	// dashRound are the rounds they were last built for.
	rowsMu    sync.Mutex
	rowsRound int64
	downloads []DownloadRow
	dashMu    sync.Mutex
	dashRound int64
	dashboard Dashboard

	mu             sync.Mutex
	library        []LibraryItem
	unmatched      []UnmatchedEntry
	importLists    []ImportListEntry
	librarySubs    map[chan []LibraryItem]struct{}
	unmatchedSubs  map[chan []UnmatchedEntry]struct{}
	importListSubs map[chan []ImportListEntry]struct{}
}

// The kinds the projection's mirror holds: the items, their files, the
// scans' unmatched files, the import lists and the root folders (a series
// under an anime root is carded on Anime, a folder is added as its root's
// kind).
var mirrored = []mirror.Kind{
	mirror.Movies, mirror.Series, mirror.Episodes, mirror.Artists, mirror.Albums, mirror.Authors,
	mirror.Books, mirror.Audiobooks, mirror.Comics, mirror.Issues, mirror.Files,
	mirror.LibraryScans, mirror.ImportLists, mirror.RootFolders,
}

// New builds a Projection over the data service c serves in namespace,
// recomputed every interval once [Run] is called. c may be nil -- a ui
// with no data service -- and then every round yields no rows. Nothing
// here starts anything; call [Run] to begin projecting.
func New(c *dataclient.Client, namespace string, interval time.Duration, opts ...Option) *Projection {
	p := &Projection{
		namespace:      namespace,
		interval:       interval,
		librarySubs:    make(map[chan []LibraryItem]struct{}),
		unmatchedSubs:  make(map[chan []UnmatchedEntry]struct{}),
		importListSubs: make(map[chan []ImportListEntry]struct{}),
	}
	if c != nil {
		p.mirror = mirror.New(c, func() { p.dirty.Store(true) }, mirrored...)
	}
	for _, o := range opts {
		o(p)
	}
	return p
}

// Option configures a Projection.
type Option func(*Projection)

// TranscodeProgressFunc reads a file's running transcode progress, by the
// file's uid, from clustarr-progress (internal/cli/ui binds it over the
// ui's read-only bus).
type TranscodeProgressFunc func(ctx context.Context, fileUID string) (percent int32, ok bool, err error)

// WithTranscodeProgress gives running transcodes their percent.
func WithTranscodeProgress(f TranscodeProgressFunc) Option {
	return func(p *Projection) { p.progress = f }
}

// WithFirstRound runs f once, after the first round completes: the moment
// the start's listing of the whole library has been decoded and projected
// (cmd/ui returns what it freed to the OS there).
func WithFirstRound(f func()) Option {
	return func(p *Projection) { p.firstRound = f }
}

// errListing says the mirror is kept by its watch and not watched yet
// (being set up, listing under it, or opened again): the round waits for
// it rather than list the library a second time.
var errListing = errors.New("projection: the mirror's watch is not in place yet")

// Run computes the projection immediately and then, every interval, again
// when something changed and a stream is open (see tick), broadcasting each
// result to every current subscriber, until ctx is cancelled. It returns ctx.Err() once that happens. A List failure against
// the cluster during one tick is logged and that tick is skipped -- the
// previous snapshot keeps serving -- rather than tearing down every open
// page on one transient cluster hiccup; Run itself only stops via ctx.
func (p *Projection) Run(ctx context.Context) error {
	if p.mirror != nil {
		p.mirror.Start(ctx)
	}
	p.tick(ctx)

	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	// Until the first round is done -- it waits for the mirror's listing,
	// or for a service that is not up yet -- the round is tried again soon,
	// whatever the interval.
	starting := time.NewTicker(min(p.interval, 250*time.Millisecond))
	defer starting.Stop()
	startingC := starting.C
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			p.tick(ctx)
		case <-startingC:
			p.tick(ctx)
			if p.Projected() {
				starting.Stop()
				startingC = nil
			}
		}
	}
}

// tick runs a projection round when one is worth running: always until
// the first round has completed (ui's /readyz waits on [Projected], and a
// failed round must be retried with or without a subscriber), and after
// that only when something changed since the last round began AND a
// stream is open to receive the result. With no stream open a change
// waits for the next page read ([Projection.Library] and its siblings),
// which projects it on demand. Over the ui's cache an idle library is
// therefore never listed again, and a busy one only while someone watches.
func (p *Projection) tick(ctx context.Context) {
	if p.Projected() && (!p.isDirty() || !p.hasSubscribers()) {
		return
	}
	p.runRound(ctx, func() bool { return !p.Projected() || (p.isDirty() && p.hasSubscribers()) })
}

// refresh is a page read's on-demand round: once the first round has
// landed, a change older than one interval is projected before the read
// answers, so a page is never staler than one interval -- the bound every
// read had when each tick rebuilt -- although no tick rebuilt for it.
// Before the first round it does nothing: Run's own first round is in
// flight, and a read before it has always answered empty.
func (p *Projection) refresh(ctx context.Context) {
	due := func() bool {
		return p.Projected() && p.isDirty() &&
			time.Since(time.Unix(0, p.lastRound.Load())) >= p.interval
	}
	if due() {
		p.runRound(ctx, due)
	}
}

// isDirty reports whether a round could see something the last one did
// not: always while the mirror is not watched.
func (p *Projection) isDirty() bool {
	return p.mirror == nil || !p.mirror.Watched() || p.dirty.Load()
}

func (p *Projection) hasSubscribers() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.librarySubs)+len(p.unmatchedSubs)+len(p.importListSubs) > 0
}

// runRound computes one projection round -- one round of List calls -- and
// publishes every result (the pipeline entries and, per ruling R4, the
// downloads, library, unmatched and import-list slices gathered in the same
// round) to every subscriber of each. Rounds are serialised, and still runs
// only if due still holds once this caller has the round to itself, so a
// page read that waited on a tick's round does not repeat it.
//
// dirty is cleared before the first List, not after the last: a change
// landing while the round lists re-marks it, and the next round projects
// it. A failed round marks it again.
func (p *Projection) runRound(ctx context.Context, due func() bool) {
	p.round.Lock()
	defer p.round.Unlock()
	if !due() {
		return
	}
	started := time.Now()
	p.dirty.Store(false)
	library, unmatched, importLists, err := p.project(ctx)
	if err != nil {
		p.dirty.Store(true)
		if !errors.Is(err, errListing) {
			logging.FromContext(ctx).Error("compute the projection", "err", err)
		}
		return
	}
	p.lastRound.Store(started.UnixNano())
	p.rounds.Add(1)

	if !p.projected.Load() && p.firstRound != nil {
		defer p.firstRound()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	defer p.projected.Store(true)
	p.library = library
	p.unmatched = unmatched
	p.importLists = importLists
	for ch := range p.librarySubs {
		publish(ch, library)
	}
	for ch := range p.unmatchedSubs {
		publish(ch, unmatched)
	}
	for ch := range p.importListSubs {
		publish(ch, importLists)
	}
}

// Projected reports whether a projection round has completed, so every
// page and stream has something to serve. ui's /readyz gates on it
// (ui.Options.Projected): a cache that has synced is not yet a page with
// rows, and before this gate a fresh ui pod reported Ready and served empty
// pages until its first round landed. A round that fails does not count --
// the previous snapshot, if any, keeps serving -- and with a nil reader the
// first round completes at once, with no rows, so a ui with no cluster
// still becomes Ready.
func (p *Projection) Projected() bool { return p.projected.Load() }

// publish delivers v to ch without blocking. A slow subscriber -- an SSE
// connection whose client stopped reading -- gets its stale, buffered frame
// replaced by the newest one instead of stalling the whole projection loop:
// "a slow consumer drops frames rather than blocking the loop; the newest
// projection is the only one worth delivering" (design plan, Task D3-1).
// It is generic over the payload so both the pipeline broadcast ([]pipeline.
// Entry) and the downloads broadcast ([]DownloadRow)
// share the one implementation.
func publish[T any](ch chan T, v T) {
	select {
	case ch <- v:
		return
	default:
	}
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- v:
	default:
	}
}

// Downloads returns the most recently computed grab rows. It never blocks
// on the data service: [Run] populates it in the background, and a
// Projection that has not ticked yet (or has no data service) returns nil,
// which every caller treats as "no rows". A read may first project a change
// the ticks left for it (see refresh), from the mirror. The other accessors
// below do the same.
func (p *Projection) Downloads(ctx context.Context) []DownloadRow {
	p.refresh(ctx)
	return p.rowsFor(p.rounds.Load())
}

// rowsFor is the grab rows as of round, built from the mirror by the first
// reader after it.
func (p *Projection) rowsFor(round int64) []DownloadRow {
	p.rowsMu.Lock()
	defer p.rowsMu.Unlock()
	if round == 0 || p.mirror == nil {
		return nil
	}
	if p.rowsRound != round {
		p.downloads = rowsOf(p.mirror, p.namespace)
		p.rowsRound = round
	}
	return p.downloads
}

// Dashboard returns the dashboard summary as of the most recent round:
// every MediaFile's transcode and every grab entry's download, counted by
// state (buildDashboard), built by the first reader after the round. Like
// [Downloads] it never blocks on the data service.
func (p *Projection) Dashboard(ctx context.Context) Dashboard {
	p.refresh(ctx)
	round := p.rounds.Load()
	p.dashMu.Lock()
	defer p.dashMu.Unlock()
	if round == 0 || p.mirror == nil {
		return Dashboard{}
	}
	if p.dashRound != round {
		// Kept for every reader of this round: one reader's cancelled
		// request must not leave it without the running transcodes' percent.
		files := mirror.All[*pb.MediaFile](p.mirror, mirror.Files)
		p.dashboard = buildDashboard(context.WithoutCancel(ctx), p.namespace, files, p.rowsFor(round), p.progress)
		p.dashRound = round
	}
	return p.dashboard
}

// Library returns the most recently computed library slice -- the Task
// G3-3 analogue of [Downloads] for the Library page, for the same reasons: it
// never blocks on the data service, and a Projection that has not ticked yet (or
// was built over no data service) returns nil.
func (p *Projection) Library(ctx context.Context) []LibraryItem {
	p.refresh(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.library
}

// Unmatched returns the most recently computed unmatched-files slice -- the
// Task G3-3 analogue of [Downloads] for the Unmatched page, for the same
// reasons: it never blocks on the data service, and a Projection that has not
// ticked yet (or was built over no data service) returns nil.
func (p *Projection) Unmatched(ctx context.Context) []UnmatchedEntry {
	p.refresh(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.unmatched
}

// ImportLists returns the most recently computed import-list slice -- the
// Task G3-4 analogue of [Downloads] for the Import Lists page, for the same
// reasons: it never blocks on the data service, and a Projection that has not
// ticked yet (or was built over no data service) returns nil.
func (p *Projection) ImportLists(ctx context.Context) []ImportListEntry {
	p.refresh(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.importLists
}

// SubscribeLibrary registers a listener for the Library page (Task G3-3)
// and returns a channel that receives the current rows immediately, and
// again every time [Run] recomputes them, plus a func that unsubscribes. The
// caller must call that func exactly once when done (typically deferred), or
// the channel and its slot leak for the life of the Projection. The rows
// come from the catalog items each round already lists -- ruling R4's "one
// list round feeds every stream" -- not a List call of their own.
func (p *Projection) SubscribeLibrary() (<-chan []LibraryItem, func()) {
	ch := make(chan []LibraryItem, 1)

	p.mu.Lock()
	ch <- p.library
	p.librarySubs[ch] = struct{}{}
	p.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			p.mu.Lock()
			delete(p.librarySubs, ch)
			p.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

// SubscribeUnmatched is [SubscribeLibrary]'s Unmatched-page counterpart
// (Task G3-3): same immediate-then-on-change delivery, same single-call
// unsubscribe, fed from the one additional LibraryScan List call [project]
// adds to the shared tick.
func (p *Projection) SubscribeUnmatched() (<-chan []UnmatchedEntry, func()) {
	ch := make(chan []UnmatchedEntry, 1)

	p.mu.Lock()
	ch <- p.unmatched
	p.unmatchedSubs[ch] = struct{}{}
	p.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			p.mu.Lock()
			delete(p.unmatchedSubs, ch)
			p.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

// SubscribeImportLists is [SubscribeLibrary]'s Import Lists page counterpart
// (Task G3-4): same immediate-then-on-change delivery, same single-call
// unsubscribe, fed from the one additional ImportList List call [project]
// adds to the shared tick.
func (p *Projection) SubscribeImportLists() (<-chan []ImportListEntry, func()) {
	ch := make(chan []ImportListEntry, 1)

	p.mu.Lock()
	ch <- p.importLists
	p.importListSubs[ch] = struct{}{}
	p.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			p.mu.Lock()
			delete(p.importListSubs, ch)
			p.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

// project computes one round from the mirror: the library's cards, the
// unmatched files and the import lists, what the streams are sent. The grab
// rows and the dashboard are built when read (Downloads, Dashboard). An
// unwatched mirror is listed first; with no data service the round has no
// rows.
func (p *Projection) project(ctx context.Context) ([]LibraryItem, []UnmatchedEntry, []ImportListEntry, error) {
	m := p.mirror
	if m == nil {
		return nil, nil, nil, nil
	}
	if !m.Watched() {
		// The mirror's own loop lists under its watch: one listing at a
		// time (two would hold two decoded copies of the library and ask
		// the manager for both). With no watch to be had, the round lists.
		if m.Following() {
			return nil, nil, nil, errListing
		}
		if err := m.Refresh(ctx); err != nil {
			return nil, nil, nil, err
		}
	}
	files := indexFiles(mirror.All[*pb.MediaFile](m, mirror.Files))
	animeRoots := map[string]bool{}
	for _, rf := range mirror.All[*pb.RootFolder](m, mirror.RootFolders) {
		if AnimeRootOf(rf) {
			animeRoots[rf.GetId()] = true
		}
	}
	library := libraryOf(m, p.namespace, files, animeRoots)
	unmatched := unmatchedOf(m, p.namespace)
	importLists := importListsOf(m, p.namespace)
	return library, unmatched, importLists, nil
}

// Mirror is the projection's mirror of the data service, nil without one:
// what a page that reads the whole catalogue (the Downloads page's rows)
// reads too.
func (p *Projection) Mirror() *mirror.Mirror { return p.mirror }
