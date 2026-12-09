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

package direct

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mediactl/clustarr/app/grab/engine"
	"github.com/mediactl/clustarr/pkg/download"
	directclient "github.com/mediactl/clustarr/pkg/download/direct"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// Transfers is the direct engine's engine.Transfers: its embedded client,
// whose state documents carry each transfer's journal (download.Journaled,
// ADR-0019 §6.7).
type Transfers struct {
	Client   download.Client
	Resolver *Resolver
	// ResolveTimeout overrides DefaultResolveTimeout.
	ResolveTimeout time.Duration
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

var (
	_ engine.Transfers   = (*Transfers)(nil)
	_ engine.Finder      = (*Transfers)(nil)
	_ engine.NamedFinder = (*Transfers)(nil)
)

func (t *Transfers) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t *Transfers) journaled() (download.Journaled, error) {
	j, ok := t.Client.(download.Journaled)
	if !ok {
		return nil, errors.New("direct: the client keeps no journal")
	}
	return j, nil
}

func (t *Transfers) held(ctx context.Context, it download.Item) (engine.Held, error) {
	jc, err := t.journaled()
	if err != nil {
		return engine.Held{}, err
	}
	raw, err := jc.Journal(ctx, it.ID)
	if err != nil && !errors.Is(err, download.ErrNotFound) {
		return engine.Held{}, err
	}
	return engine.Held{Name: it.Name, Journal: engine.UnmarshalJournal(raw), Item: it, Found: true}, nil
}

// List implements engine.Transfers.
func (t *Transfers) List(ctx context.Context) ([]engine.Held, error) {
	items, err := t.Client.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]engine.Held, 0, len(items))
	for _, it := range items {
		h, err := t.held(ctx, it)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}

// Find implements engine.Finder: a transfer is added under its entry's id,
// so the transfer of that name is the entry's when its journal names it or
// names no entry yet.
func (t *Transfers) Find(ctx context.Context, entryUID, name string) (*engine.Held, error) {
	h, err := t.FindNamed(ctx, name)
	if err != nil || h == nil {
		return nil, err
	}
	if h.Journal.EntryUID != entryUID && h.Journal.EntryUID != "" {
		return nil, nil
	}
	return h, nil
}

// FindNamed implements engine.NamedFinder.
func (t *Transfers) FindNamed(ctx context.Context, name string) (*engine.Held, error) {
	it, err := t.Client.Get(ctx, name)
	if errors.Is(err, download.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	h, err := t.held(ctx, it)
	if err != nil {
		return nil, err
	}
	return &h, nil
}

// Apply implements engine.Transfers.
func (t *Transfers) Apply(ctx context.Context, cmd schema.EngineCommand, cur *engine.Held) (engine.Held, error) {
	switch cmd.Desired {
	case schema.EngineDesiredAbsent:
		var prev engine.Journal
		var item download.Item
		name := cmd.Entry.ID
		if cur != nil {
			prev, item, name = cur.Journal, cur.Item, cur.Name
			if err := t.RemoveByID(ctx, cur.Item.ID, cmd.RemoveData); err != nil && !errors.Is(err, download.ErrNotFound) {
				return engine.Held{}, err
			}
		}
		return engine.Held{Name: name, Journal: engine.NextJournal(prev, cmd, t.now()), Item: item, Found: false}, nil
	case schema.EngineDesiredPresent:
		var id string
		var prev engine.Journal
		if cur != nil && cur.Found {
			id, prev = cur.Item.ID, cur.Journal
		} else {
			added, err := t.add(ctx, cmd)
			if err != nil {
				return engine.Held{}, err
			}
			id = added
		}
		if err := t.update(ctx, cmd, id, prev); err != nil {
			return engine.Held{}, err
		}
		item, err := t.Client.Get(ctx, id)
		if err != nil {
			return engine.Held{}, fmt.Errorf("direct: get %s: %w", id, err)
		}
		return engine.Held{Name: item.Name, Journal: engine.NextJournal(prev, cmd, t.now()), Item: item, Found: true}, nil
	}
	return engine.Held{}, fmt.Errorf("direct: unknown desired state %q", cmd.Desired)
}

// add resolves the manifest and adds the transfer; one already running
// under the entry's id is adopted, not resolved again.
func (t *Transfers) add(ctx context.Context, cmd schema.EngineCommand) (string, error) {
	if it, err := t.Client.Get(ctx, cmd.Entry.ID); err == nil {
		return it.ID, nil
	}
	if cmd.Source == nil {
		return "", fmt.Errorf("%w: the command carries no source", engine.ErrPayloadUnavailable)
	}
	timeout := t.ResolveTimeout
	if timeout <= 0 {
		timeout = DefaultResolveTimeout
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	payload, err := t.Resolver.Resolve(rctx, cmd.Owner.Namespace, *cmd.Source)
	cancel()
	if err != nil {
		// A timed-out download RPC is not retried blindly (ADR-0020 §4):
		// another delivery of the command may have added the transfer.
		if events.ClassifyRequestError(err) == events.RequestTimeout {
			if it, ferr := t.Client.Get(ctx, cmd.Entry.ID); ferr == nil {
				return it.ID, nil
			}
		}
		return "", err
	}
	cat := cmd.Category
	if cat == "" {
		cat = strings.ToLower(cmd.Owner.Kind)
	}
	id, err := t.Client.Add(ctx, download.AddRequest{
		Name:     cmd.Entry.ID,
		Title:    cmd.Release.Title,
		Payload:  payload,
		Category: cat,
		Paused:   cmd.Paused,
		Priority: cmd.Priority,
		Imported: cmd.Imported,
	})
	if errors.Is(err, directclient.ErrInvalidManifest) {
		// A manifest the client refuses is refused at every asking.
		return "", fmt.Errorf("%w: %w", engine.ErrPayloadUnavailable, err)
	}
	return id, err
}

// update brings the transfer to the command's state -- priority, pause, the
// import -- and journals it.
func (t *Transfers) update(ctx context.Context, cmd schema.EngineCommand, id string, prev engine.Journal) error {
	if err := t.Client.SetPriority(ctx, id, cmd.Priority); err != nil {
		return err
	}
	item, err := t.Client.Get(ctx, id)
	if err != nil {
		return err
	}
	paused := item.Status == download.StatusPaused
	switch {
	case cmd.Paused && !paused:
		if err := t.Client.Pause(ctx, id); err != nil {
			return err
		}
	case !cmd.Paused && paused:
		if err := t.Client.Resume(ctx, id); err != nil {
			return err
		}
	}
	if cmd.Imported {
		if err := t.Client.MarkImported(ctx, id); err != nil && !errors.Is(err, download.ErrNotFound) {
			return err
		}
	}
	jc, err := t.journaled()
	if err != nil {
		return err
	}
	body, err := engine.MarshalJournal(engine.NextJournal(prev, cmd, t.now()))
	if err != nil {
		return err
	}
	return jc.SetJournal(ctx, id, body)
}

// RemoveByID implements engine.Transfers.
func (t *Transfers) RemoveByID(ctx context.Context, id string, removeData bool) error {
	err := t.Client.Remove(ctx, id, removeData)
	if err != nil && !errors.Is(err, download.ErrNotFound) {
		logging.FromContext(ctx).WarnContext(ctx, "direct: remove failed", "id", id, "err", err)
		return fmt.Errorf("direct: remove %s: %w", id, err)
	}
	return err
}
