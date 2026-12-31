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

// Package hold is how a caller has a served model awake while it asks it
// (model host design §5.3, §5.5). A caller takes a hold, waits for the
// model, asks it and lets go; the manager's model controller wakes a model
// in mode Auto for a hold and puts it to sleep once none has stood for its
// spec.sleepAfter. All of it goes over NATS: a caller reads no resource.
package hold

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/inference"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

const (
	// Interval is how often a hold is rewritten.
	Interval = 30 * time.Second
	// Stands is how long a hold counts after its last write: a caller that
	// died has let go by then, and two writes may be lost.
	Stands = 90 * time.Second
	// letGoTimeout bounds the delete of a hold that is let go.
	letGoTimeout = 5 * time.Second
)

// Why a model that is held does not answer. Each comes wrapped with the
// model's name and, where the manager gave one, its reason.
var (
	// ErrUnknown is a name no Model has.
	ErrUnknown = errors.New("no such model")
	// ErrAsleep is a Model set to stay asleep.
	ErrAsleep = errors.New("the model does not wake")
	// ErrFailed is a Model that did not become ready by its wake deadline,
	// or cannot be run.
	ErrFailed = errors.New("the model did not become ready")
)

// Client takes holds for one kind of caller.
type Client struct {
	// Holds is events.BucketProgress and States events.BucketModels.
	Holds, States events.KV
	// Namespace is the one models are served in, the manager's.
	Namespace string
	// Who is the kind of caller, as the Model's status shows it.
	Who string
	// Ahead marks the holds as taken before the work they are for.
	Ahead bool
	// Interval overrides the package's when above zero (tests).
	Interval time.Duration
}

// Hold is one need of a model. Release ends it, and so does the end of the
// context it was taken with.
type Hold struct {
	// ID names this hold and no other.
	ID    string
	Model string

	c    *Client
	stop context.CancelFunc
	done chan struct{}
}

// Acquire takes a hold on model and waits until the model answers for it,
// or ctx ends. The hold is let go when that fails; the caller lets it go
// otherwise. why is shown on the Model's status: it names no person and no
// title.
func (c *Client) Acquire(ctx context.Context, model, why string) (*Hold, inference.State, error) {
	h, err := c.Take(ctx, model, why)
	if err != nil {
		return nil, inference.State{}, err
	}
	st, err := h.Wait(ctx)
	if err != nil {
		h.Release()
		return nil, inference.State{}, err
	}
	return h, st, nil
}

// Take writes a hold on model and keeps it standing until it is released or
// ctx ends. It does not wait for the model.
func (c *Client) Take(ctx context.Context, model, why string) (*Hold, error) {
	var id [8]byte
	_, _ = rand.Read(id[:]) // never fails
	h := &Hold{ID: hex.EncodeToString(id[:]), Model: model, c: c, done: make(chan struct{})}
	key := events.HoldKey(model, h.ID)
	write := func(ctx context.Context) error {
		b, err := json.Marshal(schema.ModelHold{Model: model, ID: h.ID, Who: c.Who, Why: why, Ahead: c.Ahead, At: time.Now().UTC()})
		if err != nil {
			return err
		}
		_, err = c.Holds.Put(ctx, key, b)
		return err
	}
	letGo := func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), letGoTimeout)
		defer cancel()
		if err := c.Holds.Delete(dctx, key); err != nil {
			logging.FromContext(ctx).WarnContext(ctx, "a hold on a model could not be let go; it lapses by itself", "model", model, "err", err)
		}
	}
	if err := write(ctx); err != nil {
		// The write may have landed all the same.
		letGo()
		return nil, fmt.Errorf("hold model %q: %w", model, err)
	}
	every := c.Interval
	if every <= 0 {
		every = Interval
	}
	hctx, stop := context.WithCancel(ctx)
	h.stop = stop
	go func() {
		defer close(h.done)
		defer letGo()
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-hctx.Done():
				return
			case <-t.C:
				if err := write(hctx); err != nil && hctx.Err() == nil {
					logging.FromContext(ctx).WarnContext(ctx, "a hold on a model could not be rewritten", "model", model, "err", err)
				}
			}
		}
	}()
	return h, nil
}

// Release lets the model go. It may be called more than once.
func (h *Hold) Release() {
	h.stop()
	<-h.done
}

// Look is the model's state now, and whether it was decided with this hold
// counted: what it says of a model is believed only then, as Wait does.
func (h *Hold) Look(ctx context.Context) (st inference.State, counted bool, err error) {
	e, err := h.c.States.Get(ctx, inference.StateKey(h.c.Namespace, h.Model))
	if errors.Is(err, events.ErrKeyNotFound) {
		return st, false, fmt.Errorf("model %q: %w", h.Model, ErrUnknown)
	}
	if err != nil {
		return st, false, fmt.Errorf("model %q: read its state: %w", h.Model, err)
	}
	if err := json.Unmarshal(e.Value, &st); err != nil {
		return inference.State{}, false, fmt.Errorf("model %q: read its state: %w", h.Model, err)
	}
	return st, slices.Contains(st.Holders, h.ID), nil
}

// Wait returns the model's state once it is ready for this hold. It
// believes only a state that names the hold: one that does not may have
// been decided before the hold was counted, of a model that is being
// stopped, or that failed for a caller before.
func (h *Hold) Wait(ctx context.Context) (inference.State, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := h.c.States.Watch(ctx, inference.StateKey(h.c.Namespace, h.Model), events.WatchMarkSynced())
	if err != nil {
		return inference.State{}, fmt.Errorf("model %q: watch its state: %w", h.Model, err)
	}
	seen, why := false, "the manager has not answered the hold"
	for {
		var e events.Entry
		var ok bool
		select {
		case <-ctx.Done():
		case e, ok = <-ch:
		}
		if !ok {
			return inference.State{}, fmt.Errorf("model %q: %s: %w", h.Model, why, ended(ctx.Err()))
		}
		switch e.Operation {
		case events.KVSynced:
			if !seen {
				return inference.State{}, fmt.Errorf("model %q: %w", h.Model, ErrUnknown)
			}
			continue
		case events.KVDelete, events.KVPurge:
			return inference.State{}, fmt.Errorf("model %q: %w", h.Model, ErrUnknown)
		}
		seen = true
		var st inference.State
		if err := json.Unmarshal(e.Value, &st); err != nil {
			return inference.State{}, fmt.Errorf("model %q: read its state: %w", h.Model, err)
		}
		if !slices.Contains(st.Holders, h.ID) {
			continue
		}
		switch st.Phase {
		case inference.PhaseReady:
			return st, nil
		case inference.PhaseAsleep:
			return inference.State{}, fmt.Errorf("model %q: %w: %s", h.Model, ErrAsleep, st.Reason)
		case inference.PhaseFailed:
			return inference.State{}, fmt.Errorf("model %q: %w: %s", h.Model, ErrFailed, st.Reason)
		}
		why = "not ready: " + st.Reason
	}
}

// ended is why a wait ended: its context's end, or the bus's.
func ended(err error) error {
	if err == nil {
		return errors.New("the watch of its state ended")
	}
	return err
}
