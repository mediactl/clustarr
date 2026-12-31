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

package agent

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/linear/lead"
	"github.com/mediactl/clustarr/pkg/recommend/train"
)

const (
	// maxModel caps a model file read: three tables at 5,000 titles are
	// 16 MB.
	maxModel = 64 << 20
	// maxLeadsFile caps a leads file read: two tables of 100 neighbours for
	// 1,000 leads are 2 MB.
	maxLeadsFile = 16 << 20
	// watchAgain is the wait before a watch that ended is opened again.
	watchAgain = 10 * time.Second
)

// Holders keeps each library's current model and the leads beside it. Run
// follows the models' store: the watch replays what stands, so a start loads
// every model, and each training's Put swaps its library's. The list task and
// the wants read them.
type Holders struct {
	// Store is events.BucketRecommendModels.
	Store events.ObjectStore

	mu   sync.RWMutex
	held map[string]*holding
	// synced is closed once a watch has replayed what stands.
	synced chan struct{}
	isSync bool
}

// holding is one library's model and what its object said of it, swapped
// together.
type holding struct {
	holder linear.Holder
	model  *linear.Model
	meta   train.Meta
	// leads stands beside the model it was loaded against and no other.
	leads *lead.Leads
}

// Model is library's current model, nil with none. A caller takes it once and
// works on that one: a swap does not touch it.
func (h *Holders) Model(library string) *linear.Model {
	m, _ := h.Current(library)
	return m
}

// Current is library's current model and its object's metadata, a pair of one
// version; nil and zero with none.
func (h *Holders) Current(library string) (*linear.Model, train.Meta) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if held, ok := h.held[library]; ok {
		return held.model, held.meta
	}
	return nil, train.Meta{}
}

// HeldLeads is a film library's model and the leads of its build.
type HeldLeads struct {
	Library string
	Model   *linear.Model
	Meta    train.Meta
	Leads   *lead.Leads
}

// Leads are the film libraries that have a leads file of their current model,
// by name. A series library has none.
func (h *Holders) Leads() []HeldLeads {
	out, _ := h.Crowd()
	return out
}

// Crowd is Leads and, of the same moment, whether a film library is without
// its leads: its model has a table of what the public liked together and no
// leads file of its build is held, as between the two publishes of a training
// or after a leads step that failed. An empty leads file is held, and says
// there are none.
func (h *Holders) Crowd() (out []HeldLeads, lacking bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for library, held := range h.held {
		if held.model == nil || held.meta.Kind != string(recommend.KindMovie) {
			continue
		}
		if held.leads != nil && held.leads.Model() == held.model {
			out = append(out, HeldLeads{Library: library, Model: held.model, Meta: held.meta, Leads: held.leads})
			continue
		}
		_, easeTable := held.model.Table(linear.EASE)
		_, walkTable := held.model.Table(linear.Walk)
		lacking = lacking || easeTable || walkTable
	}
	slices.SortFunc(out, func(a, b HeldLeads) int { return cmp.Compare(a.Library, b.Library) })
	return out, lacking
}

// Wait returns once the models that stood when Run's watch opened are loaded,
// so that nothing is made as if a library had no model while its model is
// still being read. It returns ctx's error when ctx ends first.
func (h *Holders) Wait(ctx context.Context) error {
	select {
	case <-h.syncedCh():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Holders) syncedCh() chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.synced == nil {
		h.synced = make(chan struct{})
	}
	return h.synced
}

func (h *Holders) markSynced() {
	ch := h.syncedCh()
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.isSync {
		h.isSync = true
		close(ch)
	}
}

// Run follows the store until ctx ends.
func (h *Holders) Run(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "recommend.agent")
	for {
		if err := h.follow(ctx); err != nil && ctx.Err() == nil {
			logging.FromContext(ctx).WarnContext(ctx, "recommend: the models are not watched; trying again", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(watchAgain):
		}
	}
}

// follow swaps in what one watch says until it ends.
func (h *Holders) follow(ctx context.Context) error {
	watch, cancel := context.WithCancel(ctx)
	defer cancel()
	changes, err := h.Store.Watch(watch)
	if err != nil {
		return err
	}
	for event := range changes {
		library, ok := strings.CutPrefix(event.Info.Name, train.ModelPrefix)
		leadsOf, isLeads := strings.CutPrefix(event.Info.Name, train.LeadsPrefix)
		switch {
		case event.Synced:
			h.markSynced()
		case isLeads && event.Deleted:
			h.mu.Lock()
			if held, ok := h.held[leadsOf]; ok {
				held.leads = nil
			}
			h.mu.Unlock()
		case isLeads:
			if err := h.loadLeads(ctx, leadsOf); err != nil {
				return err
			}
		case !ok:
		case event.Deleted:
			h.mu.Lock()
			delete(h.held, library)
			h.mu.Unlock()
		default:
			// A store that did not answer is asked again: the next watch
			// replays what stands.
			if err := h.load(ctx, library, event.Info); err != nil {
				return err
			}
		}
	}
	return errors.New("the watch ended")
}

// load swaps library's model for the object's, when it names another version.
// A file that fails its checks, or its digest, is never swapped in; the error
// is a store's that could not be read.
func (h *Holders) load(ctx context.Context, library string, info events.ObjectInfo) error {
	ctx, span := tracing.Start(ctx, "recommend.holder.load")
	defer span.End()
	log := logging.FromContext(ctx).With("library", library)
	if have := h.Model(library); have != nil && have.Built().Equal(train.ParseMeta(info.Metadata).Built) {
		return nil
	}
	h.mu.Lock()
	if h.held == nil {
		h.held = map[string]*holding{}
	}
	held, ok := h.held[library]
	if !ok {
		held = &holding{}
		h.held[library] = held
	}
	h.mu.Unlock()
	_, body, err := h.Store.Get(ctx, info.Name)
	switch {
	case errors.Is(err, events.ErrObjectNotFound):
		return nil // deleted since the event
	case err != nil:
		tracing.RecordError(span, err)
		return err
	}
	defer func() { _ = body.Close() }()
	// Swap reads to the end of the object, where the store's reader checks
	// the digest.
	m, err := held.holder.Swap(body, maxModel)
	if err != nil {
		tracing.RecordError(span, err)
		log.WarnContext(ctx, "recommend: a model was not loaded; the one that stood stays", "err", err)
		return nil
	}
	h.mu.Lock()
	held.model, held.meta, held.leads = m, train.ParseMeta(info.Metadata), nil
	h.mu.Unlock()
	log.InfoContext(ctx, "recommend: a model was loaded", "titles", m.Len(), "built", m.Built())
	// A replay may name the leads before their model.
	return h.loadLeads(ctx, library)
}

// loadLeads puts library's leads file beside its current model. With no model
// yet, or a file of another build, the library has no leads: the model's own
// event, or the file's next, asks again. The error is a store's that could not
// be read.
func (h *Holders) loadLeads(ctx context.Context, library string) error {
	m := h.Model(library)
	if m == nil {
		return nil
	}
	ctx, span := tracing.Start(ctx, "recommend.holder.leads")
	defer span.End()
	log := logging.FromContext(ctx).With("library", library)
	_, body, err := h.Store.Get(ctx, train.LeadsObject(library))
	switch {
	case errors.Is(err, events.ErrObjectNotFound):
		return nil
	case err != nil:
		tracing.RecordError(span, err)
		return err
	}
	defer func() { _ = body.Close() }()
	leads, err := lead.Load(body, maxLeadsFile, m)
	switch {
	case errors.Is(err, lead.ErrModel):
		log.DebugContext(ctx, "recommend: the leads are of another model and are not used", "err", err)
		return nil
	case err != nil:
		tracing.RecordError(span, err)
		log.WarnContext(ctx, "recommend: a leads file was not loaded", "err", err)
		return nil
	}
	h.mu.Lock()
	if held, ok := h.held[library]; ok && held.model == m {
		held.leads = leads
	}
	h.mu.Unlock()
	log.InfoContext(ctx, "recommend: the leads were loaded", "leads", leads.Len())
	return nil
}
