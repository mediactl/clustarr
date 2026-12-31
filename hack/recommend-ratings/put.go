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

package main

import (
	"context"
	"fmt"
	"os"

	"github.com/mediactl/clustarr/pkg/busconn"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
	"github.com/mediactl/clustarr/pkg/recommend/train"
	"github.com/mediactl/clustarr/pkg/version"
)

// put puts the compact object at path where the recommend agent reads it, over
// whatever stands. verified says the archive's SHA-256 was checked.
func put(ctx context.Context, store events.ObjectStore, ds ratings.Dataset, sum ratings.Summary, verified bool, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	name := train.RatingsObject(ds.Name)
	info, err := store.Put(ctx, name, f, events.ObjectMeta{
		Metadata: train.RatingsMetadata(ds, sum, verified, "recommend-ratings@"+version.String()),
	})
	if err != nil {
		return fmt.Errorf("put %s into %s: %w", name, events.BucketRecommendModels, err)
	}
	fmt.Printf("put %s into %s: %d bytes, %s\n", name, events.BucketRecommendModels, info.Size, info.Digest)
	return nil
}

// connectAndPut connects as the agent does -- busconn.Connect, which takes the
// object stores' S3 from CLUSTARR_S3_* -- and puts. The manager must have
// made the store.
func connectAndPut(ctx context.Context, url string, ds ratings.Dataset, sum ratings.Summary, verified bool, path string) error {
	bus, nc, err := busconn.Connect(url, "recommend-ratings")
	if err != nil {
		return err
	}
	// The put is answered before it returns: there is nothing to drain.
	defer nc.Close()
	return put(ctx, bus.ObjectStore(events.BucketRecommendModels), ds, sum, verified, path)
}
