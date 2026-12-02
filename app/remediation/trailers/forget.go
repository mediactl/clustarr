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

package trailers

import (
	"context"
	"fmt"
	"slices"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/trailerplan"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	pkgtrailers "github.com/mediactl/clustarr/pkg/trailers"
)

// ForgetEvery is how often the records of gone items are looked for.
const ForgetEvery = time.Hour

// Forgetter asks the trailers agent to remove the trailer and the record of
// every Movie and Series that is gone: an item that is deleted is passed by
// no stage, so the records are compared with the library, once an hour, by
// the leader.
type Forgetter struct {
	// Reader is the manager's cache.
	Reader    client.Reader
	Bus       events.Bus
	Namespace string
	// Every is the interval; ForgetEvery when zero. Now is the loop's
	// clock: required.
	Every time.Duration
	Now   func() time.Time
}

// NeedLeaderElection implements manager.LeaderElectionRunnable: one
// process asks.
func (f *Forgetter) NeedLeaderElection() bool { return true }

// Start implements manager.Runnable.
func (f *Forgetter) Start(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "remediation.trailers")
	every := f.Every
	if every <= 0 {
		every = ForgetEvery
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			if n, err := f.Pass(ctx); err != nil {
				logging.FromContext(ctx).WarnContext(ctx, "trailers: looking for gone items' records failed", "err", err)
			} else if n > 0 {
				logging.FromContext(ctx).InfoContext(ctx, "trailers: gone items' trailers are being removed", "items", n)
			}
		}
	}
}

// Pass asks for the removal of every record whose item is gone, and
// answers how many it asked for.
func (f *Forgetter) Pass(ctx context.Context) (int, error) {
	live := map[string]bool{}
	var movies catalogv1alpha1.MovieList
	if err := f.Reader.List(ctx, &movies, client.InNamespace(f.Namespace), client.UnsafeDisableDeepCopy); err != nil {
		return 0, fmt.Errorf("list movies: %w", err)
	}
	for i := range movies.Items {
		live[pkgtrailers.Key(pkgtrailers.KindMovie, string(movies.Items[i].UID))] = true
	}
	var series catalogv1alpha1.SeriesList
	if err := f.Reader.List(ctx, &series, client.InNamespace(f.Namespace), client.UnsafeDisableDeepCopy); err != nil {
		return 0, fmt.Errorf("list series: %w", err)
	}
	for i := range series.Items {
		live[pkgtrailers.Key(pkgtrailers.KindSeries, string(series.Items[i].UID))] = true
	}
	keys, err := f.Bus.KV(events.BucketTrailers).Keys(ctx)
	if err != nil {
		return 0, fmt.Errorf("list the trailer records: %w", err)
	}
	gone := trailerplan.Gone(keys, live)
	if len(gone) == 0 {
		return 0, nil
	}
	var folders catalogv1alpha1.RootFolderList
	if err := f.Reader.List(ctx, &folders, client.InNamespace(f.Namespace), client.UnsafeDisableDeepCopy); err != nil {
		return 0, fmt.Errorf("list root folders: %w", err)
	}
	var roots []string
	for i := range folders.Items {
		roots = append(roots, folders.Items[i].Spec.Path)
	}
	slices.Sort(roots)
	asked := 0
	for _, key := range gone {
		subject, id, env, err := trailerplan.ForgetMessage(key, roots, f.Now())
		if err != nil {
			return asked, err
		}
		if _, err := f.Bus.Publish(ctx, subject, env, events.WithMsgID(id), events.WithExpectStream(events.StreamWorkCatalog)); err != nil {
			return asked, fmt.Errorf("ask for %s to be removed: %w", key, err)
		}
		asked++
	}
	return asked, nil
}
