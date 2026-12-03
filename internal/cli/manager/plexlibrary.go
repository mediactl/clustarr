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

package manager

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/mediactl/clustarr/app/catalog/controller/plexlibrary"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

// plexTokenKey is the key of the Plex token in --plex-token-secret, as
// cluster-plex writes it.
const plexTokenKey = "token"

// newPlexPoster is the poster of the library to Plex (ADR-0027), added to
// mgr under the lease with the indexes it reads; nil without
// --plex-library-url, when nothing is posted and no index is kept. The
// token is read from its Secret at each post, uncached, so a token
// cluster-plex rotates is the next post's.
func newPlexPoster(mgr ctrl.Manager, o Options) (*plexlibrary.Poster, error) {
	if o.PlexLibraryURL == "" {
		return nil, nil
	}
	if o.PlexTokenSecret == "" {
		return nil, errors.New("manager: posting the library to Plex needs the Plex token's Secret (--plex-token-secret)")
	}
	for _, fi := range plexlibrary.Indexes() {
		if err := mgr.GetFieldIndexer().IndexField(context.Background(), fi.Object, fi.Name, fi.Extract); err != nil {
			return nil, fmt.Errorf("manager: the Plex poster's index %s: %w", fi.Name, err)
		}
	}
	secrets := mgr.GetAPIReader()
	key := types.NamespacedName{Namespace: o.Namespace, Name: o.PlexTokenSecret}
	receiver := &plexpush.Client{
		BaseURL: o.PlexLibraryURL,
		Token: func(ctx context.Context) (string, error) {
			var s corev1.Secret
			if err := secrets.Get(ctx, key, &s); err != nil {
				return "", fmt.Errorf("the Plex token Secret %s: %w", key, err)
			}
			token := strings.TrimSpace(string(s.Data[plexTokenKey]))
			if token == "" {
				return "", fmt.Errorf("the Plex token Secret %s has no %q", key, plexTokenKey)
			}
			return token, nil
		},
	}
	p := plexlibrary.NewPoster(mgr.GetClient(), receiver, o.Namespace, time.Now)
	if err := mgr.Add(p); err != nil {
		return nil, fmt.Errorf("manager: add the Plex poster: %w", err)
	}
	return p, nil
}

// tellPlexPoster has the loop tell the poster of each pass that ended
// well, after whoever it already tells: a pass is where a MediaFile's, a
// Movie's, a Series' or an Episode's metadata is written, so it is when
// what Plex should hold of it may have moved. The poster only queues.
func tellPlexPoster(r *remediation.Reconciler, p *plexlibrary.Poster) {
	if p == nil {
		return
	}
	next := r.OnPassed
	r.OnPassed = func(k remediation.Key, began time.Time) {
		if next != nil {
			next(k, began)
		}
		p.Passed(string(k.Kind), k.Namespace, k.Name)
	}
}
