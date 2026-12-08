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

// Package preview is the cutover preview of ADR-0027: it sends cluster-plex
// what the manager's Plex poster would send at its first start in push
// mode, as dry runs, and summarizes the answers. It sends nothing that
// writes: every request is a dry run, and an answer that does not say it was
// one stops the run.
//
// What it sends comes from the poster's own code (plexlibrary.Poster.List,
// File and FirstItems), never a copy of it. The report names ids alone: no
// title, path or token is in it.
package preview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/mediactl/clustarr/app/catalog/controller/plexlibrary"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

// DefaultConcurrency is how many dry-run posts are in flight at once.
const DefaultConcurrency = 4

// examplesPerPlan is how many ids a distinct plan keeps.
const examplesPerPlan = 5

// progressEvery is how many dry-run posts pass between progress lines.
const progressEvery = 1000

// Source is what the poster builds the library from.
type Source interface {
	List(ctx context.Context, keepGoing bool) (*plexlibrary.Listing, error)
	File(ctx context.Context, ref plexlibrary.FileRef) (plexpush.File, plexlibrary.Unbuilt, error)
	FirstItems(ctx context.Context) ([]plexlibrary.FirstItem, error)
}

// Options are the preview's.
type Options struct {
	// Concurrency bounds the dry-run posts in flight; zero is
	// DefaultConcurrency.
	Concurrency int
	// Explain names files whose full dry-run plan is returned in
	// Report.Explained, beside the poster's document for each, cut down to
	// guids and numbers. Each is one more dry-run PutFile, outside the
	// histogram.
	Explain []string
}

// Explained is one file's plan as the receiver answered it, and what the
// poster's document says of its chain: type, number and guids, never a
// title, overview or path.
type Explained struct {
	File  string          `json:"explain"`
	Plan  json.RawMessage `json:"plan,omitempty"`
	Items []ExplainedItem `json:"items,omitempty"`
	// Error says why there is no plan: the file has no document, or the
	// request failed (a status, never the receiver's words).
	Error string `json:"error,omitempty"`
}

// ExplainedItem is one item a file is on.
type ExplainedItem struct {
	Chain []ExplainedNode `json:"chain"`
}

// ExplainedNode is one row of a chain.
type ExplainedNode struct {
	Type      string `json:"type"`
	Index     int32  `json:"index,omitempty"`
	GUID      string `json:"guid"`
	PriorGUID string `json:"priorGuid,omitempty"`
}

// Report is the summary printed as JSON.
type Report struct {
	DryRun bool       `json:"dryRun"`
	Files  FileCounts `json:"files"`
	Items  ItemCounts `json:"items"`
	// Verdicts is the histogram of what the receiver would do to each
	// item a file is on.
	Verdicts []VerdictCount `json:"verdicts"`
	// Totals sum the file plans.
	Totals Totals `json:"totals"`
	// Alarms are the changes (and item refreshes) that are not what the
	// cutover expects: zero is the expected outcome.
	Alarms Alarms `json:"alarms"`
	Errors Errors `json:"httpErrors"`
	Halted string `json:"halted,omitempty"`
	// Explained is Options.Explain's answers; the command prints each as a
	// line of its own, not in the report.
	Explained []Explained `json:"-"`
}

// FileCounts are the sync's.
type FileCounts struct {
	Listed int `json:"listed"`
	// Needed is what the receiver asked to be posted; Current what it holds
	// as listed; WouldDelete how many rows it would remove, WouldDeleteIDs
	// the first of them (up to 50).
	Needed         int      `json:"needed"`
	Current        int      `json:"current"`
	WouldDelete    int      `json:"wouldDelete"`
	WouldDeleteIDs []string `json:"wouldDeleteIds,omitempty"`
	// Unbuilt counts the listed files whose document could not be built,
	// by reason (plexlibrary.Unbuilt): they are listed without a version.
	Unbuilt map[string]int `json:"unbuilt"`
	// NeededUnbuilt is how many files the sync needs that have no document
	// to post: those, and any whose document could not be built when it
	// came to be posted.
	NeededUnbuilt int `json:"neededUnbuilt"`
	// Posted is how many dry-run PutFiles the receiver answered.
	Posted int `json:"posted"`
}

// ItemCounts are the items' dry-run posts.
type ItemCounts struct {
	Listed int `json:"listed"`
	Posted int `json:"posted"`
	// RatingRows and Refreshes are summed over the answers; Refreshes is
	// 0 when the poster is answered as it should be, since it never
	// refreshes an item at first sight.
	RatingRows int `json:"ratingRows"`
	Refreshes  int `json:"refreshes"`
	// RatingsErased counts changes that take a rating from a value to
	// null, RatingsSet from null to a value.
	RatingsErased int `json:"ratingsErased"`
	RatingsSet    int `json:"ratingsSet"`
}

// Verdict is what the receiver would do to one item a file is on, cut down
// to the facts the cutover cares about: no id, hash or guid.
type Verdict struct {
	ItemState string `json:"itemState"`
	// ChainStates is the sorted set of the chain's states, comma-joined.
	ChainStates    string `json:"chainStates"`
	MediaState     string `json:"mediaState"`
	PathChanges    bool   `json:"pathChanges"`
	StreamsState   string `json:"streamsState"`
	StreamsWhy     string `json:"streamsWhy,omitempty"`
	StampChanges   bool   `json:"stampChanges"`
	ItemKeyMoves   bool   `json:"itemKeyMoves"`
	ProbeHashMoves bool   `json:"probeHashMoves"`
	Refresh        bool   `json:"refresh"`
	RetiresMedia   bool   `json:"retiresMedia"`
	Trashes        bool   `json:"trashesItems"`
	RemovesSuper   bool   `json:"removesSuperseded"`
	Current        bool   `json:"current"`
	// WouldRemove is the file's plan's wouldRemove > 0.
	WouldRemove bool `json:"wouldRemove"`
}

// VerdictCount is one distinct verdict, how many changes had it, and up to
// five ids of the files.
type VerdictCount struct {
	Verdict  Verdict  `json:"verdict"`
	Count    int      `json:"count"`
	Examples []string `json:"examples"`
}

// Totals sum the file plans.
type Totals struct {
	RefreshItems      int            `json:"refreshItems"`
	TrashesItems      int            `json:"trashesItems"`
	RemovesSuperseded int            `json:"removesSuperseded"`
	WouldRemove       int            `json:"wouldRemove"`
	ItemStates        map[string]int `json:"itemStates"`
	MediaStates       map[string]int `json:"mediaStates"`
	StreamsStates     map[string]int `json:"streamsStates"`
}

// Alarms count what is not expected, and name up to 20 file ids.
type Alarms struct {
	Count    int            `json:"count"`
	ByReason map[string]int `json:"byReason"`
	Examples []string       `json:"examples"`
}

const alarmExamples = 20

// Errors counts the requests that failed, by route and then by HTTP status;
// "transport" is a request that got no answer.
type Errors map[string]map[string]int

// Run previews the first start's posts to recv, which must be a dry-run
// client. It returns the report even when it halts, with the error that
// halted it when that is not the receiver's refusal.
func Run(ctx context.Context, src Source, recv *plexpush.Client, o Options) (*Report, error) {
	rep := &Report{
		DryRun: true, Files: FileCounts{Unbuilt: map[string]int{}}, Verdicts: []VerdictCount{}, Errors: Errors{},
		Totals: Totals{ItemStates: map[string]int{}, MediaStates: map[string]int{}, StreamsStates: map[string]int{}},
		Alarms: Alarms{ByReason: map[string]int{}, Examples: []string{}},
	}
	if !recv.DryRun {
		return rep, errors.New("preview: the client is not a dry-run client")
	}
	n := o.Concurrency
	if n <= 0 {
		n = DefaultConcurrency
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	listing, err := src.List(ctx, true)
	if err != nil {
		return rep, fmt.Errorf("preview: list the library: %w", err)
	}
	rep.Files.Listed = len(listing.Files)
	for _, why := range listing.Unbuilt {
		rep.Files.Unbuilt[string(why)]++
	}
	items, err := src.FirstItems(ctx)
	if err != nil {
		return rep, fmt.Errorf("preview: build the items: %w", err)
	}
	rep.Items.Listed = len(items)

	r := &run{rep: rep, ctx: ctx, cancel: cancel, verdicts: map[Verdict]*VerdictCount{}}

	res, err := recv.Sync(ctx, listing.Files, false)
	if err != nil {
		if r.fatal(err) {
			return rep, r.err
		}
		r.count("sync", err)
		rep.Halted = "the dry-run sync was not answered: the posts that follow it were not sent"
		return rep, nil
	}
	rep.Files.Needed, rep.Files.Current = len(res.Needed), res.Current
	rep.Files.WouldDelete, rep.Files.WouldDeleteIDs = res.Deleted, res.WouldDelete

	var jobs []func()
	for _, id := range res.Needed {
		ref, ok := listing.Refs[id]
		if !ok || listing.Unbuilt[id] != "" {
			rep.Files.NeededUnbuilt++
			continue
		}
		jobs = append(jobs, func() { r.file(ctx, src, recv, id, ref) })
	}
	for _, it := range items {
		jobs = append(jobs, func() { r.item(ctx, recv, it) })
	}
	pool(ctx, n, jobs)
	if r.err != nil {
		return rep, r.err
	}
	for _, id := range o.Explain {
		rep.Explained = append(rep.Explained, explain(ctx, src, recv, listing, id))
	}
	rep.Verdicts = histogram(r.verdicts)
	return rep, nil
}

// run is the shared state of the posts in flight.
type run struct {
	mu       sync.Mutex
	rep      *Report
	ctx      context.Context
	cancel   context.CancelFunc
	err      error
	verdicts map[Verdict]*VerdictCount
}

// pool runs jobs on n workers, none after ctx ends.
func pool(ctx context.Context, n int, jobs []func()) {
	ch := make(chan func())
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			for j := range ch {
				j()
			}
		})
	}
	defer func() { close(ch); wg.Wait() }()
	for _, j := range jobs {
		select {
		case ch <- j:
		case <-ctx.Done():
			return
		}
	}
}

// fatal records an error that stops the preview -- a receiver that does not
// answer a dry run as one, or a token that cannot be had -- and says so.
func (r *run) fatal(err error) bool {
	if !errors.Is(err, plexpush.ErrNotDryRun) && !errors.Is(err, context.Canceled) && !errors.Is(err, plexpush.ErrToken) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err == nil {
		r.err = err
	}
	r.cancel()
	return true
}

func (r *run) count(route string, err error) {
	status := "transport"
	if se, ok := errors.AsType[*plexpush.StatusError](err); ok {
		status = strconv.Itoa(se.Status)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rep.Errors[route] == nil {
		r.rep.Errors[route] = map[string]int{}
	}
	r.rep.Errors[route][status]++
}

func (r *run) file(ctx context.Context, src Source, recv *plexpush.Client, id string, ref plexlibrary.FileRef) {
	doc, why, err := src.File(ctx, ref)
	if err != nil {
		why = plexlibrary.UnbuiltError
	}
	if why != "" {
		r.mu.Lock()
		r.rep.Files.NeededUnbuilt++
		r.mu.Unlock()
		return
	}
	res, err := recv.PutFile(ctx, id, doc)
	if err != nil {
		if !r.fatal(err) {
			r.count("files", err)
		}
		return
	}
	r.recordFile(id, res.Plan)
}

func (r *run) item(ctx context.Context, recv *plexpush.Client, it plexlibrary.FirstItem) {
	res, err := recv.PutItems(ctx, []plexpush.Item{it.Item})
	if err != nil {
		if !r.fatal(err) {
			r.count("items", err)
		}
		return
	}
	r.recordItem(it.ID, res)
}

// plan is the part of a file's plan the verdicts are read from.
type plan struct {
	WouldRemove int `json:"wouldRemove"`
	Changes     []struct {
		Current bool `json:"current"`
		Item    struct {
			State string `json:"state"`
			Chain []struct {
				State string `json:"state"`
			} `json:"chain"`
		} `json:"item"`
		Media struct {
			State       string `json:"state"`
			PathChanges bool   `json:"pathChanges"`
		} `json:"media"`
		Streams struct {
			State string `json:"state"`
			Why   string `json:"why"`
		} `json:"streams"`
		Stamp struct {
			Changes       bool            `json:"changes"`
			ItemKeyFrom   json.RawMessage `json:"itemKeyFrom"`
			ItemKeyTo     json.RawMessage `json:"itemKeyTo"`
			ProbeHashFrom json.RawMessage `json:"probeHashFrom"`
			ProbeHashTo   json.RawMessage `json:"probeHashTo"`
		} `json:"stamp"`
		Refresh           bool `json:"refresh"`
		RefreshItems      int  `json:"refreshItems"`
		RetiresMedia      bool `json:"retiresMedia"`
		TrashesItems      int  `json:"trashesItems"`
		RemovesSuperseded int  `json:"removesSuperseded"`
	} `json:"changes"`
}

func present(r json.RawMessage) bool { return len(r) > 0 && string(r) != "null" && string(r) != `""` }

// recordFile reads one answered file plan into the verdict histogram, the
// totals and the alarms.
func (r *run) recordFile(id string, raw json.RawMessage) {
	var p plan
	if err := json.Unmarshal(raw, &p); err != nil {
		r.count("files", errors.New("plan"))
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rep.Files.Posted++
	if r.rep.Files.Posted%progressEvery == 0 {
		logging.FromContext(r.ctx).Info("plex preview: files dry-run posted", "posted", r.rep.Files.Posted)
	}
	t := &r.rep.Totals
	t.WouldRemove += p.WouldRemove
	for _, c := range p.Changes {
		var chain []string
		for _, n := range c.Item.Chain {
			if !slices.Contains(chain, n.State) {
				chain = append(chain, n.State)
			}
		}
		slices.Sort(chain)
		v := Verdict{
			ItemState: c.Item.State, ChainStates: strings.Join(chain, ","),
			MediaState: c.Media.State, PathChanges: c.Media.PathChanges,
			StreamsState: c.Streams.State, StampChanges: c.Stamp.Changes,
			ItemKeyMoves:   string(c.Stamp.ItemKeyFrom) != string(c.Stamp.ItemKeyTo),
			ProbeHashMoves: present(c.Stamp.ProbeHashFrom) && present(c.Stamp.ProbeHashTo) && string(c.Stamp.ProbeHashFrom) != string(c.Stamp.ProbeHashTo),
			Refresh:        c.Refresh, RetiresMedia: c.RetiresMedia, Trashes: c.TrashesItems > 0,
			RemovesSuper: c.RemovesSuperseded > 0, Current: c.Current, WouldRemove: p.WouldRemove > 0,
		}
		if c.Streams.State == "replaced" {
			v.StreamsWhy = c.Streams.Why
		}
		t.RefreshItems += c.RefreshItems
		t.TrashesItems += c.TrashesItems
		t.RemovesSuperseded += c.RemovesSuperseded
		t.ItemStates[c.Item.State]++
		t.MediaStates[c.Media.State]++
		t.StreamsStates[c.Streams.State]++
		vc := r.verdicts[v]
		if vc == nil {
			vc = &VerdictCount{Verdict: v}
			r.verdicts[v] = vc
		}
		vc.Count++
		vc.Examples = addExample(vc.Examples, id, examplesPerPlan)
		r.alarm(id, map[string]bool{
			"itemMoved": v.ItemState == "moved", "streamsReplaced": v.StreamsState == "replaced", "refresh": v.Refresh,
			"retiresMedia": v.RetiresMedia, "trashesItems": v.Trashes, "removesSuperseded": v.RemovesSuper,
			"chainRekeyed": slices.Contains(chain, "rekeyed"), "chainRevived": slices.Contains(chain, "revived"),
			"mediaNotSame": v.MediaState != "same", "wouldRemove": p.WouldRemove > 0,
		})
	}
	if len(p.Changes) == 0 {
		r.alarm(id, map[string]bool{"wouldRemove": p.WouldRemove > 0})
	}
}

// alarm counts one change once if any reason holds, and each reason that
// does. The caller holds r.mu.
func (r *run) alarm(id string, reasons map[string]bool) {
	any := false
	for reason, hit := range reasons {
		if hit {
			any = true
			r.rep.Alarms.ByReason[reason]++
		}
	}
	if any {
		r.rep.Alarms.Count++
		r.rep.Alarms.Examples = addExample(r.rep.Alarms.Examples, id, alarmExamples)
	}
}

// recordItem reads one answered items post. Its rows carry titles, which
// were never decoded.
func (r *run) recordItem(id string, res plexpush.ItemsResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	it := &r.rep.Items
	it.Posted++
	if it.Posted%progressEvery == 0 {
		logging.FromContext(r.ctx).Info("plex preview: items dry-run posted", "posted", it.Posted)
	}
	it.RatingRows += int(res.RatingRows)
	it.Refreshes += res.Refreshes
	for _, c := range res.Changes {
		for _, m := range []plexpush.RatingMove{c.Rating, c.AudienceRating} {
			if m.Erased() {
				it.RatingsErased++
			}
			if m.Set() {
				it.RatingsSet++
			}
		}
	}
	if res.Refreshes > 0 {
		r.rep.Alarms.Count += res.Refreshes
		r.rep.Alarms.ByReason["itemRefreshes"] += res.Refreshes
		r.rep.Alarms.Examples = addExample(r.rep.Alarms.Examples, id, alarmExamples)
	}
}

// addExample keeps the n smallest distinct ids.
func addExample(ex []string, id string, n int) []string {
	if slices.Contains(ex, id) {
		return ex
	}
	ex = append(ex, id)
	slices.Sort(ex)
	if len(ex) > n {
		ex = ex[:n]
	}
	return ex
}

// histogram lists the distinct verdicts, the most common first.
func histogram(h map[Verdict]*VerdictCount) []VerdictCount {
	out := make([]VerdictCount, 0, len(h))
	for _, vc := range h {
		out = append(out, *vc)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		a, _ := json.Marshal(out[i].Verdict)
		b, _ := json.Marshal(out[j].Verdict)
		return string(a) < string(b)
	})
	return out
}

// explain sends one file's dry-run PutFile again and keeps its plan whole.
func explain(ctx context.Context, src Source, recv *plexpush.Client, listing *plexlibrary.Listing, id string) Explained {
	out := Explained{File: id}
	ref, ok := listing.Refs[id]
	if !ok {
		out.Error = "not a file of the library"
		return out
	}
	doc, why, err := src.File(ctx, ref)
	switch {
	case err != nil:
		out.Error = "the document could not be built"
		return out
	case why != "":
		out.Error = "no document: " + string(why)
		return out
	}
	for _, it := range doc.Items {
		var ei ExplainedItem
		for _, n := range it.Chain {
			ei.Chain = append(ei.Chain, ExplainedNode{Type: n.Type, Index: n.Index, GUID: n.GUID, PriorGUID: n.PriorGUID})
		}
		out.Items = append(out.Items, ei)
	}
	res, err := recv.PutFile(ctx, id, doc)
	if err != nil {
		out.Error = "the request failed"
		if se, ok := errors.AsType[*plexpush.StatusError](err); ok {
			out.Error += ": " + strconv.Itoa(se.Status)
		}
		return out
	}
	out.Plan = res.Plan
	return out
}
