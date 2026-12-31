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

package importlist

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/types"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	pkgimportlist "github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/importlist/custom"
	"github.com/mediactl/clustarr/pkg/importlist/plex"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

const (
	// watchTick is how often the watch looks for a list whose time has come;
	// it reads the cache and asks nobody.
	watchTick = 5 * time.Second
	// defaultWatchInterval is how often the watchlists of a Plex list, or a
	// Plex watchlist's feed, with no spec.refreshInterval are asked after (owner, 2026-12-31: "every
	// couple of minutes maybe"). An unchanged one costs a request answered
	// with no body.
	defaultWatchInterval = 2 * time.Minute
	// minWatchInterval is the shortest a spec.refreshInterval may be (owner,
	// 2026-12-31: "minimum poll should be 15s"). The CRD refuses a shorter
	// one; this holds for a list written before it did.
	minWatchInterval = 15 * time.Second
	// maxWatchWait is the longest a list whose look or sync keeps failing
	// waits before it is asked after again, unless its own interval is longer.
	maxWatchWait = 30 * time.Minute
	// lookTimeout bounds one list's look, watchSyncTimeout the sync it
	// starts: a source that hangs does not end the watch of its list.
	lookTimeout      = 30 * time.Second
	watchSyncTimeout = 5 * time.Minute
)

// watched is what the watch keeps of one list, in memory alone.
type watched struct {
	// settings is a digest of what watch was built from.
	settings [sha256.Size]byte
	watch    looker
	// synced is the look the list's last good sync followed.
	synced string
	// askedAt is when the list was last asked after, and failures how many
	// times in a row that has failed.
	askedAt  time.Time
	failures int
	// busy is true while the list is looked at or synced; what is above is
	// then that goroutine's.
	busy atomic.Bool
}

// looker asks a list's source whether it changed: the same digest means it
// has not.
type looker interface {
	Look(ctx context.Context) (string, error)
}

// watchInterval is how often il's source is asked whether it changed:
// spec.refreshInterval as it is written. 0 is a list the watch leaves to the
// controller's schedule: every provider but plex and custom, which cannot be
// asked for less than the whole list, and a custom feed with no interval that
// is not a Plex watchlist's.
func watchInterval(il *catalogv1alpha1.ImportList) time.Duration {
	if il.Spec.Plex == nil && il.Spec.Custom == nil {
		return 0
	}
	if every := il.Spec.RefreshInterval.Duration; every > 0 {
		return max(every, minWatchInterval)
	}
	if il.Spec.Plex != nil || custom.IsPlexFeed(il.Spec.Custom.URL) {
		return defaultWatchInterval
	}
	return 0
}

// wait is how long after s was last asked after it is asked after again: the
// list's interval, twice as long for each failure after the first.
func (s *watched) wait(interval time.Duration) time.Duration {
	wait := interval
	for range s.failures - 1 {
		if wait >= maxWatchWait {
			break
		}
		wait = min(wait*2, maxWatchWait)
	}
	return wait
}

// Watch asks after the watchlists of every enabled Plex list and the feed of
// every custom list with an interval, each at its own spec.refreshInterval
// and beside the others, until ctx ends, and syncs a list that changed. The controller's full sync, every 6 h at the most often, goes on
// beside it. The first look at a list after
// a start syncs it: what changed while no agent ran is not known. One
// replica watches at a time (claimWatch); the others wait to take over.
func (w *Worker) Watch(ctx context.Context) error {
	seen := map[types.UID]*watched{}
	var running sync.WaitGroup
	defer running.Wait()
	var held claim
	defer func() { w.releaseWatch(ctx, held) }()
	t := time.NewTicker(watchTick)
	defer t.Stop()
	for {
		if w.claimWatch(ctx, &held) {
			w.watchOnce(ctx, seen, &running)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// watchOnce starts, on running, a look at each list whose time has come; seen
// is the watch's memory of them. A slow list holds up no other.
func (w *Worker) watchOnce(ctx context.Context, seen map[types.UID]*watched, running *sync.WaitGroup) {
	ctx, span := tracing.Start(ctx, "importlist.Worker.watch")
	defer span.End()

	var lists catalogv1alpha1.ImportListList
	if err := w.Client.List(ctx, &lists); err != nil {
		if ctx.Err() == nil {
			tracing.RecordError(span, err)
			logging.FromContext(ctx).WarnContext(ctx, "importlist: could not list the import lists to watch", "err", err)
		}
		return
	}
	live := map[types.UID]bool{}
	for i := range lists.Items {
		il := &lists.Items[i]
		every := watchInterval(il)
		if every == 0 || k8s.IsDeleting(il) || (il.Spec.Enabled != nil && !*il.Spec.Enabled) {
			continue
		}
		live[il.UID] = true
		s := seen[il.UID]
		if s == nil {
			s = &watched{}
			seen[il.UID] = s
		}
		if s.busy.Load() {
			continue
		}
		now, wait := w.now(), s.wait(every)
		// Half a tick early, so that a tick a moment short is not a tick lost.
		if !s.askedAt.IsZero() && now.Sub(s.askedAt) < wait-watchTick/2 {
			continue
		}
		s.askedAt = now
		s.busy.Store(true)
		running.Go(func() {
			defer s.busy.Store(false)
			log := logging.FromContext(ctx).With("namespace", il.Namespace, "importList", il.Name)
			err := w.watchList(logging.NewContext(ctx, log), il, s)
			switch {
			case ctx.Err() != nil:
			case err != nil:
				s.failures++
				log.WarnContext(ctx, "importlist: a list could not be followed; it is asked after again later",
					"err", err, "failures", s.failures, "wait", s.wait(every))
			default:
				s.failures = 0
			}
		})
	}
	for uid := range seen {
		if !live[uid] {
			delete(seen, uid)
		}
	}
}

// watchList looks at il's source and syncs the list when the look is not
// the one its last good sync followed.
func (w *Worker) watchList(ctx context.Context, il *catalogv1alpha1.ImportList, s *watched) error {
	lookCtx, cancel := context.WithTimeout(ctx, lookTimeout)
	defer cancel()
	if err := w.buildWatch(lookCtx, il, s); err != nil {
		return err
	}
	look, err := s.watch.Look(lookCtx)
	if err != nil {
		return err
	}
	if look == s.synced {
		return nil
	}
	if s.synced != "" {
		logging.FromContext(ctx).InfoContext(ctx, "importlist: a list changed; syncing it now")
	}
	syncCtx, cancelSync := context.WithTimeout(ctx, watchSyncTimeout)
	defer cancelSync()
	snap, err := w.sync(syncCtx, nil, il)
	if err != nil {
		return err
	}
	if snap.Error != "" {
		return errors.New(snap.Error)
	}
	s.synced = look
	return nil
}

// buildWatch gives s the watch of il, a new one when the list's settings or
// its Secret changed. The Secret is read as a sync reads it.
func (w *Worker) buildWatch(ctx context.Context, il *catalogv1alpha1.ImportList, s *watched) error {
	if il.Spec.Custom != nil {
		settings := sha256.Sum256(fmt.Appendf(nil, "%q %q", il.Spec.Custom.URL, il.Spec.Custom.Format))
		if s.watch == nil || s.settings != settings {
			var opts []custom.Option
			if w.HTTPClient != nil {
				opts = append(opts, custom.WithHTTPClient(w.HTTPClient))
			}
			s.watch, s.settings = custom.NewWatch(pkgimportlist.CustomConfig{
				URL: il.Spec.Custom.URL, Format: pkgimportlist.CustomListFormat(il.Spec.Custom.Format),
			}, opts...), settings
		}
		return nil
	}
	secret, err := readSecret(ctx, w.reader(), il.Namespace, il.Spec.SecretRef)
	if err != nil {
		return err
	}
	token := string(secret["token"])
	if token == "" {
		return errors.New("importlist: plex requires spec.secretRef with a token key")
	}
	managed := il.Spec.Plex.Accounts == catalogv1alpha1.PlexAccountsManaged
	settings := sha256.Sum256(fmt.Appendf(nil, "%q %q %q %t %q",
		token, secret["clientID"], secret["pins"], managed, il.Spec.Plex.Members))
	if s.watch != nil && s.settings == settings {
		return nil
	}
	cfg := pkgimportlist.PlexConfig{Managed: managed}
	if managed {
		cfg.Members = slices.Clone(il.Spec.Plex.Members)
		if cfg.PINs, err = plex.ParsePINs(string(secret["pins"])); err != nil {
			return err
		}
	}
	opts := []plex.Option{plex.WithTokens(&w.plexTokens)}
	if w.HTTPClient != nil {
		opts = append(opts, plex.WithHTTPClient(w.HTTPClient))
	}
	if w.PlexBaseURL != "" {
		opts = append(opts, plex.WithBaseURL(w.PlexBaseURL))
	}
	if w.PlexTVBaseURL != "" {
		opts = append(opts, plex.WithTVBaseURL(w.PlexTVBaseURL))
	}
	s.watch, s.settings = plex.NewWatch(cfg, token, string(secret["clientID"]), opts...), settings
	return nil
}
