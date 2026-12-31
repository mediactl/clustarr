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
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/time/rate"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
	"github.com/mediactl/clustarr/pkg/recommend/train"
	"github.com/mediactl/clustarr/pkg/version"
)

// Ratings holds the public ratings dataset as an object (ADR-0034, design
// section 6.1): the handler of schema.RecommendRatingsTask.
type Ratings struct {
	// Store is events.BucketRecommendModels.
	Store events.ObjectStore
	// Dataset is the one the operator switched on; "" is off, and nothing is
	// ever fetched.
	Dataset string
	// Lookup finds a dataset by name; ratings.Lookup when nil.
	Lookup func(string) (ratings.Dataset, bool)
	// ScratchDir holds the archive and the compact object while they are
	// made: about 450 MB for MovieLens 32M.
	ScratchDir string
	// HTTP and Limiter are the fetch's.
	HTTP    *http.Client
	Limiter *rate.Limiter
}

// Fetch makes dataset's object unless it stands already: one put by hand, with
// no archive digest on it, stands.
func (r *Ratings) Fetch(ctx context.Context, dataset string) (err error) {
	ctx, span := tracing.Start(ctx, "recommend.agent.Ratings")
	defer func() {
		tracing.RecordError(span, err)
		span.End()
	}()
	log := logging.FromContext(ctx).With("dataset", dataset)
	if r.Dataset == "" || dataset != r.Dataset {
		log.InfoContext(ctx, "recommend: the ratings dataset is not switched on: nothing is fetched")
		return nil
	}
	lookup := r.Lookup
	if lookup == nil {
		lookup = ratings.Lookup
	}
	ds, ok := lookup(dataset)
	if !ok {
		return events.Discard("unknown ratings dataset", fmt.Errorf("dataset %q", dataset))
	}
	name := train.RatingsObject(ds.Name)
	info, err := r.Store.Info(ctx, name)
	switch {
	case err == nil:
		if have := info.Metadata[train.MetaDatasetVersion]; have == "" || have == ds.SHA256 {
			return nil
		}
	case !errors.Is(err, events.ErrObjectNotFound):
		return fmt.Errorf("recommend: the ratings object: %w", err)
	}
	dir, err := os.MkdirTemp(r.ScratchDir, "ratings-*")
	if err != nil {
		return fmt.Errorf("recommend: scratch space: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	started := time.Now()
	fetchCtx, fetchSpan := tracing.Start(ctx, "recommend.ratings.fetch")
	archive, err := ratings.Fetcher{HTTP: r.HTTP, Limiter: r.Limiter}.Fetch(fetchCtx, ds, dir)
	tracing.RecordError(fetchSpan, err)
	fetchSpan.End()
	if err != nil {
		return err
	}
	compact := filepath.Join(dir, ds.Name+".ratings")
	summary, err := compactInto(ctx, ds, archive, compact, dir)
	if err != nil {
		return err
	}
	// The archive is not needed past here, and the scratch volume is shared.
	_ = os.Remove(archive)
	f, err := os.Open(compact)
	if err != nil {
		return fmt.Errorf("recommend: the compact ratings: %w", err)
	}
	defer func() { _ = f.Close() }()
	putCtx, putSpan := tracing.Start(ctx, "recommend.ratings.put")
	_, err = r.Store.Put(putCtx, name, f, events.ObjectMeta{
		Metadata: train.RatingsMetadata(ds, summary, true, "agent-recommend@"+version.String()),
	})
	tracing.RecordError(putSpan, err)
	putSpan.End()
	if err != nil {
		return fmt.Errorf("recommend: put the ratings object: %w", err)
	}
	log.InfoContext(ctx, "recommend: the ratings are held", "people", summary.People, "ratings", summary.Ratings,
		"bytes", summary.Size(), "took", time.Since(started).Round(time.Second).String())
	return nil
}

func compactInto(ctx context.Context, ds ratings.Dataset, archive, out, scratch string) (sum ratings.Summary, err error) {
	ctx, span := tracing.Start(ctx, "recommend.ratings.compact")
	defer func() {
		tracing.RecordError(span, err)
		span.End()
	}()
	f, err := os.Create(out)
	if err != nil {
		return sum, fmt.Errorf("recommend: the compact ratings: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return ratings.Compact(ctx, ds, archive, f, ratings.CompactOptions{ScratchDir: scratch})
}
