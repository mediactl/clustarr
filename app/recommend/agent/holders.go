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
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/train"
)

const (
	// maxModel caps a model file read: three tables at 5,000 titles are
	// 16 MB.
	maxModel = 64 << 20
	// watchAgain is the wait before a watch that ended is opened again.
	watchAgain = 10 * time.Second
)

// Holders keeps each library's current model. Run follows the models' store:
// the watch replays what stands, so a start loads every model, and each
// training's Put swaps its library's. The list task reads them.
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
		switch {
		case event.Synced:
			h.markSynced()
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
	held.model, held.meta = m, train.ParseMeta(info.Metadata)
	h.mu.Unlock()
	log.InfoContext(ctx, "recommend: a model was loaded", "titles", m.Len(), "built", m.Built())
	return nil
}
