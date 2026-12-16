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

	listcollection "github.com/mediactl/clustarr/app/import/controller/importlist/collection"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plex/collection"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

// addRecommend registers the recommendation pass and the recommended
// collections' keeper (the recommendations design, 2026-12-16, §14) on the
// lease holder: every --recommend-every the pass reads the Plex server's
// watch history and writes each person's history to
// clustarr-recommend-history, which llm import lists and the keeper read;
// the keeper asks the recommend agent to choose each recommended
// PlexCollection's members and applies its answer.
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
	plex := &sharing.Server{BaseURL: o.PlexServerURL, Token: plexToken(mgr, o)}
	p := &controller.Pass{
		Plex:      plex,
		Reader:    mgr.GetClient(),
		Namespace: o.Namespace,
		Extended:  bus.KV(events.BucketMetadataExtended),
		History:   bus.KV(events.BucketRecommendHistory),
		Every:     o.RecommendEvery,
	}
	if err := mgr.Add(k8s.LeaderOnly(p.Run)); err != nil {
		return fmt.Errorf("manager: add the recommendation pass: %w", err)
	}
	c := &controller.Collections{
		Client:    mgr.GetClient(),
		Namespace: o.Namespace,
		History:   bus.KV(events.BucketRecommendHistory),
		Picks:     bus.KV(events.BucketRecommend),
		Bus:       bus,
		Placer:    &collection.Placer{Plex: plex},
	}
	if err := mgr.Add(k8s.LeaderOnly(c.Run)); err != nil {
		return fmt.Errorf("manager: add the recommended collections: %w", err)
	}
	return nil
}

// addListCollections registers the keeper of every ImportList's
// spec.collection (the recommendations design, 2026-12-16, §12). Without
// --plex-server-url and --plex-token-secret it cannot place a title in a
// Plex section, keeps no collection and says so for each list that asks.
func addListCollections(mgr ctrl.Manager, bus events.Bus, o Options) error {
	r := &listcollection.Reconciler{Client: mgr.GetClient(), Items: bus.KV(events.BucketImportList)}
	if o.PlexServerURL != "" && o.PlexTokenSecret != "" {
		r.Placer = &collection.Placer{Plex: &sharing.Server{BaseURL: o.PlexServerURL, Token: plexToken(mgr, o)}}
	}
	if err := r.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("manager: add the import lists' collections: %w", err)
	}
	return nil
}
