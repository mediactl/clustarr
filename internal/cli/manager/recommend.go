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

	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

// addRecommend registers the recommendation pass (the recommendations
// design, 2026-12-16) on the lease holder: every --recommend-every it reads
// --plex-server-url's watch history with --plex-token-secret's token and
// queues each person's build. It reads Movies and Series by the data
// service's lookup indexes (pkg/data/lookup), so it needs the data service.
func addRecommend(mgr ctrl.Manager, bus events.Bus, o Options) error {
	if o.RecommendEvery <= 0 {
		return nil
	}
	if o.PlexServerURL == "" || o.PlexTokenSecret == "" {
		return errors.New("manager: --recommend-every needs --plex-server-url and --plex-token-secret")
	}
	if o.DataBindAddress == k8s.DisabledBindAddress {
		return errors.New("manager: --recommend-every reads by the data service's lookup indexes, which a disabled --data-bind-address does not register")
	}
	p := &controller.Pass{
		Plex:      &sharing.Server{BaseURL: o.PlexServerURL, Token: plexToken(mgr, o)},
		Reader:    mgr.GetClient(),
		Namespace: o.Namespace,
		Extended:  bus.KV(events.BucketMetadataExtended),
		Dismissed: bus.KV(events.BucketRecommendDismissed),
		Bus:       bus,
		Every:     o.RecommendEvery,
	}
	if err := mgr.Add(k8s.LeaderOnly(p.Run)); err != nil {
		return fmt.Errorf("manager: add the recommendation pass: %w", err)
	}
	return nil
}
