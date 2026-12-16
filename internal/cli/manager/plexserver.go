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
	"errors"
	"fmt"
	"time"

	ctrl "sigs.k8s.io/controller-runtime"

	plexserver "github.com/mediactl/clustarr/app/catalog/controller/plex/server"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

// addPlexServer registers the PlexServer and PlexLibrary reconciler
// (ADR-0032): their declaration is put to --plex-library-url's
// /api/v1/config with --plex-token-secret's token, as the library is
// posted. Without --plex-library-url nothing is registered.
func addPlexServer(mgr ctrl.Manager, o Options) error {
	if o.PlexLibraryURL == "" {
		return nil
	}
	if o.PlexTokenSecret == "" {
		return errors.New("manager: reconciling the PlexServer needs the Plex token's Secret (--plex-token-secret)")
	}
	r := &plexserver.Reconciler{
		Client:      mgr.GetClient(),
		Receiver:    &plexpush.Client{BaseURL: o.PlexLibraryURL, Token: plexToken(mgr, o)},
		ProviderURL: o.PlexProviderURL,
		Now:         time.Now,
	}
	if err := r.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("manager: plexserver: %w", err)
	}
	return nil
}
