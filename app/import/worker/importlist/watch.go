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
	"time"

	"k8s.io/apimachinery/pkg/types"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	pkgimportlist "github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/importlist/plex"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

const (
	// watchInterval is how often the Plex lists' watchlists are asked after
	// (owner, 2026-12-31: "every couple of minutes maybe"). An unchanged one
	// costs a request answered with no body.
	watchInterval = 2 * time.Minute
	// maxWatchWait is the longest a list whose look or sync keeps failing
	// waits before it is asked after again.
	maxWatchWait = 30 * time.Minute
	// lookTimeout bounds one list's look, watchSyncTimeout the sync it
	// starts: one list that hangs does not end the watch of the others.
	lookTimeout      = 30 * time.Second
	watchSyncTimeout = 5 * time.Minute
)

// watched is what the watch keeps of one list, in memory alone.
type watched struct {
	// settings is a digest of what watch was built from.
	settings [sha256.Size]byte
	watch    *plex.Watch
	// synced is the look the list's last good sync followed.
	synced   string
	failures int
	retryAt  time.Time
}

// Watch asks after the watchlists of every enabled Plex list each
// watchInterval until ctx ends, and syncs a list whose watchlists changed.
// The list's own schedule goes on beside it. The first look at a list after
// a start syncs it: what changed while no agent ran is not known.
func (w *Worker) Watch(ctx context.Context) error {
	seen := map[types.UID]*watched{}
	t := time.NewTicker(watchInterval)
	defer t.Stop()
	for {
		w.watchOnce(ctx, seen)
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// watchOnce is one round over the lists; seen is the watch's memory of them.
func (w *Worker) watchOnce(ctx context.Context, seen map[types.UID]*watched) {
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
		if il.Spec.Plex == nil || k8s.IsDeleting(il) || (il.Spec.Enabled != nil && !*il.Spec.Enabled) {
			continue
		}
		live[il.UID] = true
		s := seen[il.UID]
		if s == nil {
			s = &watched{}
			seen[il.UID] = s
		}
		if w.now().Before(s.retryAt) {
			continue
		}
		log := logging.FromContext(ctx).With("namespace", il.Namespace, "importList", il.Name)
		err := w.watchList(logging.NewContext(ctx, log), il, s)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			wait := min(watchInterval<<min(s.failures, 8), maxWatchWait)
			s.failures++
			// Half a round short, so that the round due then is not just early.
			s.retryAt = w.now().Add(wait - watchInterval/2)
			log.WarnContext(ctx, "importlist: a watchlist could not be followed; it is asked after again later",
				"err", err, "failures", s.failures, "wait", wait)
		default:
			s.failures, s.retryAt = 0, time.Time{}
		}
	}
	for uid := range seen {
		if !live[uid] {
			delete(seen, uid)
		}
	}
}

// watchList looks at il's watchlists and syncs the list when the look is not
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
		logging.FromContext(ctx).InfoContext(ctx, "importlist: a watchlist changed; syncing the list now")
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
	var opts []plex.Option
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
