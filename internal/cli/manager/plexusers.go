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

	plexusers "github.com/mediactl/clustarr/app/catalog/controller/plex/users"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

// plexToken reads the owner's Plex token from --plex-token-secret at each
// call, uncached, so a rotated token is the next call's.
func plexToken(mgr ctrl.Manager, o Options) func(context.Context) (string, error) {
	secrets := mgr.GetAPIReader()
	key := types.NamespacedName{Namespace: o.Namespace, Name: o.PlexTokenSecret}
	return func(ctx context.Context) (string, error) {
		var s corev1.Secret
		if err := secrets.Get(ctx, key, &s); err != nil {
			return "", fmt.Errorf("the Plex token Secret %s: %w", key, err)
		}
		token := strings.TrimSpace(string(s.Data[plexTokenKey]))
		if token == "" {
			return "", fmt.Errorf("the Plex token Secret %s has no %q", key, plexTokenKey)
		}
		return token, nil
	}
}

// addPlexUsers registers the PlexUser and PlexSharing reconciler (the plex
// users design, amended 2026-12-03 and 2026-12-08): plex.tv called directly
// at --plex-tv-url with the owner's token, the one --plex-token-secret holds
// for the Plex watchlist import lists and the plex MetadataProvider too; the
// server's libraries from --plex-server-url. Without the server nothing is
// registered, and every PlexUser reads Pending.
func addPlexUsers(mgr ctrl.Manager, o Options) error {
	if o.PlexServerURL == "" {
		return nil
	}
	if o.PlexTokenSecret == "" {
		return errors.New("manager: reconciling PlexUsers needs the Plex token's Secret (--plex-token-secret)")
	}
	token := plexToken(mgr, o)
	r := &plexusers.Reconciler{
		Client:   mgr.GetClient(),
		Reader:   mgr.GetAPIReader(),
		Server:   &sharing.Server{BaseURL: o.PlexServerURL, Token: token},
		TV:       &sharing.TV{BaseURL: strings.TrimRight(o.PlexTVURL, "/"), Token: token},
		Recorder: mgr.GetEventRecorder("plexusers"),
		Now:      time.Now,
	}
	if err := r.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("manager: plexusers: %w", err)
	}
	if o.plexAccounts != nil {
		// The data service's way to plex.tv (SetPlexAvatar): the
		// reconciler's, so the image's new address is read at once.
		o.plexAccounts.SetAvatar = r.SetAvatar
		o.plexAccounts.CreateManaged = r.CreateManaged
	}
	return nil
}
