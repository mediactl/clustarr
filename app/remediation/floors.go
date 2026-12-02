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
package remediation

import (
	"container/heap"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// Floors (ADR-0025, parts 1 and 3; the resumable-reconcile design §3.3,
// step 2.2). An ordered source of events -- a library kind's versions, a
// record bucket's stream -- has a floor: every event at or below it has
// had its wakes passed, or written down as owed. A manager that starts
// replays each source from its floor and so passes only what it does not
// know to be passed.
//
// The wake table keeps, beside each queued key's triggers, the lowest
// sequence of each source that asked for it. A source's floor is one less
// than its lowest sequence still held by a key, or, when no key holds one,
// the highest sequence its watch has delivered and every one of its
// sources has dealt with. A key's holdings are released when its pass ends
// with nothing more owed at once, or when what it is owed is written down
// (a failed pass, one that asks to run again): the floor follows work that
// is not yet durable, and a key that keeps failing does not hold it.

// ProgressWriter is what the loop records as it works: the store's writer
// (pkg/library/readwrite.Progress, behind the manager's adapter). All of it
// is written behind the passes; a nil writer records nothing.
type ProgressWriter interface {
	// Begin is called as a pass of k begins; its answer goes to Passed.
	Begin(k Key) uint64
	// Passed records a pass of k that ended owing nothing at once.
	Passed(k Key, began uint64, pass Pass)
	// Owe records that trigger asked for keys in a way no floor replays.
	// It is called before the add it accompanies.
	Owe(trigger string, keys ...Key)
	// Handled records that the wakes of the event carrying the
	// resourceVersion rv of the custom resource kind/namespace/name are
	// durable; it is called after that event's Owe calls and adds.
	Handled(kind, namespace, name, rv string)
	// Named records the keys an object's event woke.
	Named(kind, namespace, name string, keys []Key)
	// Floor records a source's floor; created names the source's
	// incarnation ("" for a library kind, which has one).
	Floor(source, created string, floor int64)
	// Forget drops what is recorded of an object that is gone.
	Forget(kind, namespace, name string)
}

// Pass is what a pass that ended owing nothing leaves on its key's progress
// row (the ADR-0025 batch, C1).
type Pass struct {
	// UID is the object's, so a row can be told from one of an object made
	// again under its name.
	UID string
	// NextDue is when it is next due; zero is none.
	NextDue time.Time
	// Audited is a pass in one of the pacer's lanes (trigger pacer or
	// audit): its key's audited_at moves. A version-lane pass is a full pass
	// of the key, so it audits too.
	Audited bool
	// PlannersVersion is the code the pass ran (PlannersVersionOf its
	// kind): every pass that ends owing nothing stamps it, whatever woke it,
	// so the version lane skips a key an event already passed.
	PlannersVersion string
	// Parents are the keys the loop's watches wake for the object: a
	// MediaFile's items, an item's containers and dependants. A delete found
	// by an anti-join, with no body left to map, wakes these (A1-2).
	Parents []Key
}

// seqSlots is how many sources' sequences a key's entry holds in place; a
// key asked for by more holds the rest in the table's side map.
const seqSlots = 3

// srcSeq is the lowest sequence of one source that asked for a key.
type srcSeq struct {
	src uint8
	seq int64
}

// seqNote is what a key holds of the sources' sequences.
type seqNote struct {
	n uint8
	s [seqSlots]srcSeq
}

// floorSource is one ordered source: what its keys still hold, and how far
// its watch has been dealt with.
type floorSource struct {
	// name is the source as its cursor is stored ("kind/MediaFile",
	// "bucket/clustarr-probes"); created its incarnation, a bucket's
	// creation time: a bucket made again is another source here.
	name, created string
	// seen is the highest sequence the watch delivered and every source of
	// it dealt with. Initial-list events do not move it: what changed
	// while no manager ran is the start's replay, not the watch's.
	//
	// A bucket is watched by one waker a source that reads it (two read
	// clustarr-transfers), each on a consumer of its own: seenBy is how far
	// each has dealt with the bucket, and the source has seen what all of
	// them have. Nil for a kind, whose one watch sets seen.
	seen   int64
	seenBy map[string]int64
	// A list is delivered in key order, not version order, so from a relist
	// until every key of it has reached the kind's watch, seen is held
	// (lists.go): frozen says so, awaited is the list's keys not yet
	// arrived with the version each is listed at, listed whether the list
	// has been read whole, listVersion its version. first is the version of
	// the process's first list, to which seen is lifted once the start has
	// settled. restart holds seen at 0 for the life of the process: the
	// kind's versions went backwards and its cursor started over.
	//
	// open is whether a kind's seen may rise at all (a bucket's is always
	// so: its watch replays it in order, each woken key holding its
	// revision). The rows written while no manager ran reach a start in the
	// cache's first list, unheld, and wait in the start-up pass's queue; a
	// live event's version, or a relist's, lies above them, and a floor told
	// there would lose their wakes at a crash. So a kind's seen stays where
	// the store has it until the start's reckoning holds those rows' keys
	// (reckon), or a start that passed every key has settled
	// (settledFloors). A start that did neither never opens it. pending is
	// the highest version the watch delivered, and every source dealt with,
	// while it was closed: seen rises to it on opening, the keys those
	// events woke holding their versions as ever.
	open    bool
	pending int64
	// atZero is that a settled start has written the cursor of a kind
	// with no row ever written, at 0.
	atZero         bool
	frozen, listed bool
	awaited        map[rowName]int64
	listVersion    int64
	lists          int
	first          int64
	restart        bool
	// out counts the keys holding each sequence; low is a heap of the
	// sequences in out, cleaned as it is read.
	out  map[int64]int32
	low  seqHeap
	told int64
	// held is how many holds stand (the sum of out); the gauges are the
	// source's own (observe).
	held                int
	heldGauge, lagGauge prometheus.Gauge
}

type seqHeap []int64

func (h seqHeap) Len() int           { return len(h) }
func (h seqHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h seqHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *seqHeap) Push(x any)        { *h = append(*h, x.(int64)) }
func (h *seqHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

func (s *floorSource) hold(seq int64) {
	if s.out[seq] == 0 {
		heap.Push(&s.low, seq)
	}
	s.out[seq]++
	s.held++
}

func (s *floorSource) drop(seq int64) {
	n, ok := s.out[seq]
	if !ok {
		return
	}
	s.held--
	if n <= 1 {
		delete(s.out, seq)
	} else {
		s.out[seq] = n - 1
	}
}

// observe exports how the source's floor stands: the keys still holding
// it, and how far it is behind what the source has delivered. Long after
// a start has settled both read zero; a held count that stays up is a
// floor some key pins, and from step 2.4 the warning that a start would
// replay more than changed.
func (s *floorSource) observe(floor int64) {
	if s.heldGauge == nil {
		s.heldGauge = metrics.FloorHeldKeys.WithLabelValues(s.name)
		s.lagGauge = metrics.FloorLag.WithLabelValues(s.name)
	}
	head := max(s.seen, s.pending)
	for _, v := range s.seenBy {
		head = max(head, v)
	}
	s.heldGauge.Set(float64(s.held))
	s.lagGauge.Set(float64(max(head-floor, 0)))
}

// floor is the source's floor now: what every watcher of it has dealt
// with, and below the lowest sequence a key still holds. The first bound
// matters when a key holds a sequence above it -- a bucket's faster waker
// woke a key at a revision the slower one has not reached, or a kind's
// list is being delivered out of order: what lies between is not yet dealt
// with, and may wake keys of its own.
func (s *floorSource) floor() int64 {
	base := s.seen
	if s.seenBy != nil {
		any := false
		for _, v := range s.seenBy {
			if !any || v < base {
				base, any = v, true
			}
		}
		if !any {
			base = 0
		}
	}
	for len(s.low) > 0 {
		if _, held := s.out[s.low[0]]; held {
			return min(s.low[0]-1, base)
		}
		heap.Pop(&s.low)
	}
	return base
}

// source is name's index, given on first sight; w.mu is held or the table
// is not yet shared.
func (w *wakeTable) source(name string) uint8 {
	return w.sourceOf(name, "", nil)
}

// sourceOf is the index of one incarnation of a source; watchers, when
// given, are the wakers that read it.
func (w *wakeTable) sourceOf(name, created string, watchers []string) uint8 {
	id := name + "\x00" + created
	if i, ok := w.srcIndex[id]; ok {
		return i
	}
	i := uint8(len(w.sources)) //nolint:gosec // a library kind or a bucket's incarnation: tens
	s := &floorSource{name: name, created: created, out: map[int64]int32{}}
	if watchers != nil {
		s.seenBy = make(map[string]int64, len(watchers))
		for _, name := range watchers {
			s.seenBy[name] = 0
		}
	}
	w.sources = append(w.sources, s)
	w.srcIndex[id] = i
	return i
}

// bucketSource names a record bucket as an ordered source.
func bucketSource(bucket string) string { return "bucket/" + bucket }

// watching registers waker as one that reads bucket, before any of them
// starts: a bucket's floor waits on every waker that reads it, the ones
// that have not yet seen an entry among them.
func (w *wakeTable) watching(bucket, waker string) {
	w.mu.Lock()
	w.bucketWakers[bucket] = append(w.bucketWakers[bucket], waker)
	w.mu.Unlock()
}

// bucketAt is the source of bucket's incarnation created.
func (w *wakeTable) bucketAt(bucket, created string) uint8 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sourceOf(bucketSource(bucket), created, w.bucketWakers[bucket])
}

// seenBy records that waker has dealt with source src's entry seq.
func (w *wakeTable) seenBy(src uint8, waker string, seq int64) {
	w.mu.Lock()
	s := w.sources[src]
	if s.seenBy == nil {
		s.seenBy = map[string]int64{}
	}
	if seq > s.seenBy[waker] {
		s.seenBy[waker] = seq
	}
	told := w.tellLocked(map[uint8]struct{}{src: {}})
	progress := w.progress
	w.mu.Unlock()
	for _, t := range told {
		progress.Floor(t.name, t.created, t.floor)
	}
}

// holdLocked records that source src asked for k at seq, keeping the
// lowest; w.mu is held.
func (w *wakeTable) holdLocked(k Key, src uint8, seq int64) {
	s := w.sources[src]
	note := w.seqs[k]
	for i := range note.s[:note.n] {
		if note.s[i].src != src {
			continue
		}
		if seq < note.s[i].seq {
			s.drop(note.s[i].seq)
			s.hold(seq)
			note.s[i].seq = seq
			w.seqs[k] = note
		}
		return
	}
	for i, m := range w.moreSeqs[k] {
		if m.src != src {
			continue
		}
		if seq < m.seq {
			s.drop(m.seq)
			s.hold(seq)
			w.moreSeqs[k][i].seq = seq
		}
		return
	}
	s.hold(seq)
	if note.n < seqSlots {
		note.s[note.n] = srcSeq{src: src, seq: seq}
		note.n++
		w.seqs[k] = note
		return
	}
	w.moreSeqs[k] = append(w.moreSeqs[k], srcSeq{src: src, seq: seq})
}

// takeSeqsLocked moves what k holds to its running pass; w.mu is held.
func (w *wakeTable) takeSeqsLocked(k Key) {
	note, ok := w.seqs[k]
	more := w.moreSeqs[k]
	if !ok && len(more) == 0 {
		return
	}
	delete(w.seqs, k)
	delete(w.moreSeqs, k)
	held := append(w.flying[k], note.s[:note.n]...) // a pass's holdings, with any an earlier pass of k left
	w.flying[k] = append(held, more...)
}

// release drops what k's pass that just ended held, and tells the writer
// the floors that moved. It is called once what the pass leaves owed, if
// anything, has been told to the writer: a floor is told after what it
// stands on.
func (w *wakeTable) release(k Key) {
	if w == nil {
		return
	}
	w.mu.Lock()
	held := w.flying[k]
	delete(w.flying, k)
	moved := map[uint8]struct{}{}
	for _, h := range held {
		w.sources[h.src].drop(h.seq)
		moved[h.src] = struct{}{}
	}
	told := w.tellLocked(moved)
	progress := w.progress
	w.mu.Unlock()
	for _, t := range told {
		progress.Floor(t.name, t.created, t.floor)
	}
}

type toldFloor struct {
	name, created string
	floor         int64
}

// tellLocked is the floors of sources that moved forward since they were
// last told; w.mu is held.
func (w *wakeTable) tellLocked(sources map[uint8]struct{}) []toldFloor {
	if w.progress == nil {
		return nil
	}
	var out []toldFloor
	for i := range sources {
		s := w.sources[i]
		f := s.floor()
		s.observe(f)
		if f > s.told {
			s.told = f
			out = append(out, toldFloor{name: s.name, created: s.created, floor: f})
		}
	}
	return out
}

// seen records that source src's watch delivered seq and every source of
// it has dealt with it. While a list of the kind is being delivered, the
// kind has started over, or the kind is not yet open (floorSource.open), it
// moves nothing.
func (w *wakeTable) seen(src uint8, seq int64) {
	w.mu.Lock()
	s := w.sources[src]
	switch {
	case s.frozen || s.restart:
	case !s.open:
		s.pending = max(s.pending, seq)
	case seq > s.seen:
		s.seen = seq
	}
	told := w.tellLocked(map[uint8]struct{}{src: {}})
	progress := w.progress
	w.mu.Unlock()
	for _, t := range told {
		progress.Floor(t.name, t.created, t.floor)
	}
}

// writer is the table's progress writer; nil for none.
func (w *wakeTable) writer() ProgressWriter {
	if w == nil {
		return nil // a loop built without a table (a test's)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.progress
}

// passInfo is what a pass tells the loop of its key's object, for the
// progress the loop records when it ends.
type passInfo struct {
	uid     string
	parents []Key
	gone    bool
	// obj is the object the pass read, for the audit's index check (C4).
	obj client.Object
	// wrote is whether the pass changed anything: a status apply of it
	// moved its object's version, or it ran an effect (a record written, a
	// task published). An apply that was sent and left the version where
	// it was is not a write. by is what wrote first: the planner or stage
	// whose effect ran, a field manager's set, or the status itself.
	wrote bool
	by    string
	// pacedOnly is whether all the pass wrote was paced requests
	// (pacedWrite): such a pass did work that was waiting for its slot in
	// the record pacer, which a start empties.
	pacedOnly bool
	// fields names the top-level status fields the pass's own apply moved,
	// when it moved any (names, never values): what a miss is read by. An
	// item pass adds the fields its sets moved.
	fields []string
	// writers is every write's by, in order: the status, a set's manager,
	// a stage or planner whose effect ran unpaced, an event.
	writers []string
}

type passInfoKey struct{}

// notePassObject records the uid of the object a pass read.
func notePassObject(ctx context.Context, uid string) {
	if p, ok := ctx.Value(passInfoKey{}).(*passInfo); ok {
		p.uid = uid
	}
}

// notePassRead records the object a pass read.
func notePassRead(ctx context.Context, obj client.Object) {
	if p, ok := ctx.Value(passInfoKey{}).(*passInfo); ok {
		p.obj = obj
	}
}

// notePassParents records the keys the loop's watches wake for the object
// a pass read (Pass.Parents).
func notePassParents(ctx context.Context, keys []Key) {
	if p, ok := ctx.Value(passInfoKey{}).(*passInfo); ok {
		p.parents = keys
	}
}

// auditedPass is a pass in one of the pacer's lanes.
func auditedPass(triggers []string) bool {
	return slices.Contains(triggers, TriggerPacer) || slices.Contains(triggers, TriggerVersion) || slices.Contains(triggers, TriggerAudit)
}

// The leader-local books a start rebuilds from status: an effect that only
// tells one of them is no write, because the next manager has the book
// again without being told.
const (
	// bookDispatch is the dispatch ledger, rebuilt from the indexes of
	// dispatches in flight (dispatch.Ledger.Start).
	bookDispatch = "dispatch ledger"
	// bookAdmission is the admission ledger, rebuilt from lists by the
	// transcode and graft phases (admission's rebuild).
	bookAdmission = "admission ledger"
	// bookMetrics is the process's metrics: nothing a start owes anyone.
	bookMetrics = "metrics"
)

// rebuiltBooks is the books of that kind. A leader-local book that is not
// here is rebuilt by nothing -- the backlog's grants, the indexers' grab
// counts, the record pacer, the donor budget -- and an effect that tells
// one is a write: what it told is gone with the process.
var rebuiltBooks = map[string]bool{bookDispatch: true, bookAdmission: true, bookMetrics: true}

// toldBook is the leader-local book an effect tells and nothing else, ""
// for an effect that changes anything outside the process or tells no
// such book.
func toldBook(e any) string {
	switch e.(type) {
	case DispatchAnswered:
		return bookDispatch
	case LedgerConfirm, LedgerRelease:
		return bookAdmission
	case Observation:
		return bookMetrics
	}
	return ""
}

// leavesProcess reports whether an effect is a write: whether it changes
// anything a start that left its pass out would miss. All but one kind do
// -- a record, a message, an object, a file, a book nothing rebuilds. The
// exception is an effect that only tells a metric, or a leader-local book
// a start rebuilds from status (rebuiltBooks): being told again is no
// work. The artwork stage tells the dispatch ledger "answered" on every
// pass of an item with nothing to fetch; counted as writes, they were
// 9,192 of the 10,082 misses of the first armed start (talos, 2026-11-28).
func leavesProcess(e any) bool {
	return !rebuiltBooks[toldBook(e)]
}

// anyLeavesProcess reports whether any of a planner's effects does.
func anyLeavesProcess[E any](effects []E) bool {
	for _, e := range effects {
		if leavesProcess(e) {
			return true
		}
	}
	return false
}

// notePassWrote records that a pass changed something, and what did.
func notePassWrote(ctx context.Context, by string) {
	if p, ok := ctx.Value(passInfoKey{}).(*passInfo); ok {
		if !p.wrote || p.pacedOnly {
			p.by = by // what wrote first, a paced request giving way to anything else
		}
		p.wrote, p.pacedOnly = true, false
		if !slices.Contains(p.writers, by) {
			p.writers = append(p.writers, by)
		}
	}
}

// notePassSetFields adds the fields a set of an item pass moved.
func notePassSetFields(ctx context.Context, fields []string) {
	if p, ok := ctx.Value(passInfoKey{}).(*passInfo); ok {
		p.fields = append(p.fields, fields...)
	}
}

// notePassPaced records that a pass wrote a paced request and, so far,
// nothing else.
func notePassPaced(ctx context.Context, by string) {
	if p, ok := ctx.Value(passInfoKey{}).(*passInfo); ok && !p.wrote {
		p.wrote, p.by, p.pacedOnly = true, by, true
	}
}

// notePassFields records the status fields the pass's own apply moved.
func notePassFields(ctx context.Context, fields []string) {
	if p, ok := ctx.Value(passInfoKey{}).(*passInfo); ok {
		p.fields = fields
	}
}

// pacedWrite reports a request written through the record pacer: the
// planner reserved a slot for it, and returned the slot as its due time
// for as long as the slot was ahead (the probe's low lane, the markers'
// requests). The pacer is the leader's and starts empty, so a manager's
// start hands every such key a slot at once: the start-up pass writes
// early what a start that left the key alone writes at its stored due
// time. Deferred work brought forward, not work missed.
func pacedWrite(e any) bool {
	switch w := e.(type) {
	case RecordWrite:
		return w.Pace != ""
	case Publish:
		return w.Paced // the paced request's own task
	case DispatchPublish:
		return w.Paced // a live search through the namespace's pace
	}
	return false
}

// noteEffects records what a batch of effects that ran wrote: nothing when
// none leaves the process, a paced request when all that do are, else a
// write.
func noteEffects[E any](ctx context.Context, by string, effects []E) {
	wrote, unpaced := false, false
	for _, e := range effects {
		if !leavesProcess(e) {
			continue
		}
		wrote = true
		if !pacedWrite(e) {
			unpaced = true
		}
	}
	switch {
	case unpaced:
		notePassWrote(ctx, by)
	case wrote:
		notePassPaced(ctx, by)
	}
}

// pacedEffects reports whether any of effects left the process, and
// whether every one that did was a paced request (pacedWrite).
func pacedEffects[E any](effects []E) (left, all bool) {
	all = true
	for _, e := range effects {
		if !leavesProcess(e) {
			continue
		}
		left = true
		all = all && pacedWrite(e)
	}
	return left, all
}

// pacedFields are the status fields of the file planners that write paced
// requests: the blocks their records answer into (bucketFeeds).
var pacedFields = map[PlannerName]map[string]bool{
	PlannerProbe:     bucketFeeds["S16/clustarr-probes"],
	PlannerSubtitles: bucketFeeds["S19/clustarr-subtitles"],
	PlannerMarkers:   bucketFeeds["S20/clustarr-markers"],
}

// notePacedStatus notes a pass paced whose status apply was its only other
// write and moved only lastSeq and the fields of planners whose effects that
// pass were all paced requests (paced), no effect leaving the process
// unpaced (the architect's paced rule on set 17's kill start, 2026-12-01).
// A paced request moves status with it -- the subtitles block to Searching,
// the dispatch's lastSeq -- and that apply, noted first, hid its pacing from
// the start's judge: three wanted subtitles the last leader's pacer held
// for the next morning were dispatched at once by the empty pacer of the
// new one, brought forward, and read as misses. The judge still asks that
// the store holds the key's due time (judge's pacedOnly).
func notePacedStatus(ctx context.Context, paced []PlannerName, unpaced bool) {
	p, ok := ctx.Value(passInfoKey{}).(*passInfo)
	if !ok || unpaced || len(paced) == 0 || !p.wrote || p.pacedOnly || p.by != "status" || len(p.fields) == 0 {
		return
	}
	for _, f := range p.fields {
		name, _, _ := strings.Cut(f, "{")
		if name == "lastSeq" {
			continue
		}
		if !slices.ContainsFunc(paced, func(pl PlannerName) bool { return pacedFields[pl][name] }) {
			return
		}
	}
	p.by, p.pacedOnly = string(paced[0]), true
}

// notePacedItem is notePacedStatus for an item pass: noted paced when its
// only writes were sets (setManagers) whose moved fields (moved) all belong
// to stages whose effects that pass were all paced requests (paced; owner
// names each set field's stage), no effect leaving the process unpaced --
// the kind's own status, an event, a child written are writes of their own
// (the architect's paced rule, for items: a start's empty pacer releases
// the live searches the last leader's held, as it did the subtitles).
func notePacedItem(ctx context.Context, paced []ItemStageName, unpaced bool, setManagers map[string]bool, moved []string, owner map[string]ItemStageName) {
	p, ok := ctx.Value(passInfoKey{}).(*passInfo)
	if !ok || unpaced || len(paced) == 0 || !p.wrote || p.pacedOnly || len(moved) == 0 {
		return
	}
	for _, w := range p.writers {
		if !setManagers[w] {
			return
		}
	}
	for _, f := range moved {
		if !slices.Contains(paced, owner[f]) {
			return
		}
	}
	p.by, p.pacedOnly = string(paced[0]), true
}

// notePassGone records that a pass found its key's object gone.
func notePassGone(ctx context.Context) {
	if p, ok := ctx.Value(passInfoKey{}).(*passInfo); ok {
		p.gone = true
	}
}

// ended records what the pass of k that just ended leaves, and releases
// what it held: an error or a pass asked for again at once is written down
// as owed (so a key that keeps failing does not hold a floor, and its next
// pass is not lost with the process); a key whose object is gone is
// forgotten; any other pass records when the key is next due. The owe and
// the progress are told to the writer before the floors they free.
func (w *wakeTable) ended(ctx context.Context, k Key, began uint64, info *passInfo, res reconcileResult, err error, now time.Time) {
	if w == nil {
		return
	}
	retry := res.after > 0 && !res.timed
	explained := w.judge(ctx, k, Triggers(ctx), info, now)
	w.checkAnswer(ctx, k, info, Triggers(ctx), res, err, now)
	if res.timed && res.after > 0 && err == nil {
		w.shortDue(ctx, k, now.Add(res.after), now, Triggers(ctx))
		w.askedTimer(k, now.Add(res.after), explained)
	}
	switch {
	case err != nil:
		w.requeued(k, TriggerError)
	case retry:
		w.requeued(k, TriggerRetry)
	}
	if progress := w.writer(); progress != nil {
		switch {
		case err != nil:
			progress.Owe(TriggerError, k)
		case retry:
			progress.Owe(TriggerRetry, k)
		case info.gone:
			progress.Forget(string(k.Kind), k.Namespace, k.Name)
		default:
			var due time.Time
			if res.after > 0 {
				due = now.Add(res.after)
			}
			progress.Passed(k, began, Pass{UID: info.uid, NextDue: due, Audited: auditedPass(Triggers(ctx)), PlannersVersion: PlannersVersionOf(k.Kind), Parents: info.parents})
		}
	}
	w.release(k)
}

// reconcileResult is what the loop reads of a pass's result: how long
// until it asks to run again, and whether that is a due time (the timed
// priority) or a pass asked for at once.
type reconcileResult struct {
	after time.Duration
	timed bool
}
