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

package search

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jonboulle/clockwork"
	"golang.org/x/time/rate"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/recommend/content/embed"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
)

const (
	// embedTimeout bounds one request of sixteen plots, a slow CPU's
	// included.
	embedTimeout = 2 * time.Minute
	// embedEvery paces the first pass's requests; a search waits its turn in
	// it, so burst leaves room for one.
	embedEvery = 100 * time.Millisecond
	embedBurst = 4
)

// Options is the search's half of the recommend domain.
type Options struct {
	// Mode is ModeOff, which registers nothing, ModeWords or ModeVectors.
	Mode string
	// EmbedURL and EmbedModel are the embeddings server's, for ModeVectors.
	EmbedURL, EmbedModel string
}

// Register adds the searcher to the recommend agent.
func Register(mgr ctrl.Manager, bus events.Bus, o Options) error {
	if o.Mode == ModeOff || o.Mode == "" {
		return nil
	}
	s := &Searcher{
		Catalog: &profile.Loader{Catalog: bus.KV(events.BucketRecommendCatalog)},
		Store:   bus.ObjectStore(events.BucketRecommendModels),
		Clock:   clockwork.NewRealClock(),
	}
	switch o.Mode {
	case ModeWords:
	case ModeVectors:
		if o.EmbedURL == "" || o.EmbedModel == "" {
			return errors.New("recommend search: vectors need an embeddings server and its model")
		}
		if err := embed.CheckURL(o.EmbedURL); err != nil {
			return fmt.Errorf("recommend search: --content-embed-url: %w", err)
		}
		s.Model = o.EmbedModel
		s.Embed = &embed.Client{
			BaseURL: o.EmbedURL, Model: o.EmbedModel, HTTP: &http.Client{Timeout: embedTimeout},
			Limiter: rate.NewLimiter(rate.Every(embedEvery), embedBurst),
		}
	default:
		return fmt.Errorf("recommend search: unknown mode %q", o.Mode)
	}
	for _, run := range []func(context.Context) error{s.Run, func(ctx context.Context) error { return s.Serve(ctx, bus) }} {
		if err := mgr.Add(k8s.EveryReplica(run)); err != nil {
			return fmt.Errorf("recommend search: add to the agent: %w", err)
		}
	}
	return nil
}
