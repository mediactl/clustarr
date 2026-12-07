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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"

	"github.com/mediactl/clustarr/app/catalog/controller/plexlibrary"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

// DefaultConcurrency is how many dry-run posts are in flight at once.
const DefaultConcurrency = 4

// examplesPerPlan is how many ids a distinct plan keeps.
const examplesPerPlan = 5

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
}

// Report is the summary printed as JSON.
type Report struct {
	DryRun bool       `json:"dryRun"`
	Files  FileCounts `json:"files"`
	Items  ItemCounts `json:"items"`
	Plans  Plans      `json:"plans"`
	Errors Errors     `json:"httpErrors"`
	Halted string     `json:"halted,omitempty"`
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
}

// Plans are the histograms of the plans the receiver answered.
type Plans struct {
	Files []PlanCount `json:"files"`
	Items []PlanCount `json:"items"`
}

// PlanCount is one distinct plan, as canonical JSON, and how many posts
// were answered with it, with up to five ids of them.
type PlanCount struct {
	Plan     json.RawMessage `json:"plan"`
	Count    int             `json:"count"`
	Examples []string        `json:"examples"`
}

// Errors counts the requests that failed, by route and then by HTTP status;
// "transport" is a request that got no answer.
type Errors map[string]map[string]int

// Run previews the first start's posts to recv, which must be a dry-run
// client. It returns the report even when it halts, with the error that
// halted it when that is not the receiver's refusal.
func Run(ctx context.Context, src Source, recv *plexpush.Client, o Options) (*Report, error) {
	rep := &Report{DryRun: true, Files: FileCounts{Unbuilt: map[string]int{}}, Plans: Plans{Files: []PlanCount{}, Items: []PlanCount{}}, Errors: Errors{}}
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

	r := &run{rep: rep, cancel: cancel, plans: map[string]*PlanCount{}, itemPlans: map[string]*PlanCount{}}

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
	rep.Plans.Files, rep.Plans.Items = histogram(r.plans), histogram(r.itemPlans)
	return rep, nil
}

// run is the shared state of the posts in flight.
type run struct {
	mu        sync.Mutex
	rep       *Report
	cancel    context.CancelFunc
	err       error
	plans     map[string]*PlanCount
	itemPlans map[string]*PlanCount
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
	r.record(r.plans, id, res.Plan, &r.rep.Files.Posted)
}

func (r *run) item(ctx context.Context, recv *plexpush.Client, it plexlibrary.FirstItem) {
	res, err := recv.PutItems(ctx, []plexpush.Item{it.Item})
	if err != nil {
		if !r.fatal(err) {
			r.count("items", err)
		}
		return
	}
	r.record(r.itemPlans, it.ID, res.Plan, &r.rep.Items.Posted)
}

// record adds one answered post to a histogram, keyed by its plan's
// canonical JSON (sorted keys), keeping the smallest five ids of each.
func (r *run) record(h map[string]*PlanCount, id string, plan json.RawMessage, posted *int) {
	key := canonical(plan)
	r.mu.Lock()
	defer r.mu.Unlock()
	*posted++
	pc := h[key]
	if pc == nil {
		pc = &PlanCount{Plan: json.RawMessage(key)}
		h[key] = pc
	}
	pc.Count++
	pc.Examples = append(pc.Examples, id)
	sort.Strings(pc.Examples)
	if len(pc.Examples) > examplesPerPlan {
		pc.Examples = pc.Examples[:examplesPerPlan]
	}
}

// canonical is a JSON value written with its object keys sorted at every
// depth and its numbers as they came.
func canonical(raw json.RawMessage) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return string(raw)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(b)
}

// histogram lists the distinct plans, the most common first.
func histogram(h map[string]*PlanCount) []PlanCount {
	out := make([]PlanCount, 0, len(h))
	for _, pc := range h {
		out = append(out, *pc)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return string(out[i].Plan) < string(out[j].Plan)
	})
	return out
}
