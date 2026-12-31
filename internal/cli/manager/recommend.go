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
	"log/slog"

	ctrl "sigs.k8s.io/controller-runtime"

	listcollection "github.com/mediactl/clustarr/app/import/controller/importlist/collection"
	"github.com/mediactl/clustarr/app/inference/ahead"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/inference/hold"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plex/collection"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
	"github.com/mediactl/clustarr/pkg/plexpush"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/train"
)

// addRecommend registers the manager's half of recommendations (the
// recommender design, 2026-12-16, §8 and §13) on the lease holder: the feed
// that keeps each person's signals in step with Plex's own tables, read
// through the Plex deployment's activity route; the catalog of the
// library's titles as the recommend agent reads them; the scheduler that
// publishes a person's turn with the model once they are quiet; the keeper
// that applies the agent's picks as the recommended PlexCollections'
// members and rows; and, every --recommend-every, the pass that writes each
// person's history to clustarr-recommend-history for the import lists that
// ask the model.
func addRecommend(mgr ctrl.Manager, bus events.Bus, o Options) error {
	if o.RecommendEvery <= 0 {
		return nil
	}
	if o.PlexServerURL == "" || o.PlexTokenSecret == "" {
		return errors.New("manager: --recommend-every needs --plex-server-url and --plex-token-secret")
	}
	if o.PlexLibraryURL == "" {
		return errors.New("manager: --recommend-every needs --plex-library-url: what people watched is read from the Plex deployment's activity route")
	}
	if o.DataBindAddress == k8s.DisabledBindAddress {
		return errors.New("manager: --recommend-every reads by the data service's lookup indexes, which a disabled --data-bind-address does not register")
	}
	encoder, err := train.Encoder(o.RecommendContentEncoder)
	if err != nil {
		return fmt.Errorf("manager: --recommend-content-encoder: %w", err)
	}
	if encoder == train.EncoderCards && o.RecommendContentEmbedModel == "" {
		slog.Warn("manager: the cards content encoder has no embeddings endpoint: facts is used")
	}
	if o.RecommendModelTick < 0 || o.RecommendModelFloor < 0 {
		return errors.New("manager: --recommend-model-tick and --recommend-model-floor are not negative")
	}
	if o.RecommendModel != "" && (o.ModelImage == "" || o.Namespace == "") {
		return errors.New("manager: --recommend-model is a Model clustarr serves, and needs --model-image and --namespace")
	}
	if o.RecommendRatingsFetch && o.RecommendRatingsDataset == "" {
		return errors.New("manager: --recommend-ratings-fetch needs --recommend-ratings-dataset")
	}
	if o.RecommendRatingsDataset != "" {
		if _, ok := ratings.Lookup(o.RecommendRatingsDataset); !ok {
			return fmt.Errorf("manager: --recommend-ratings-dataset: unknown dataset %q", o.RecommendRatingsDataset)
		}
	}
	var (
		sig      = bus.KV(events.BucketRecommendSignals)
		extended = bus.KV(events.BucketMetadataExtended)
	)
	keeper := &controller.Collections{
		Client:    mgr.GetClient(),
		Namespace: o.Namespace,
		Signals:   sig,
		Picks:     bus.KV(events.BucketRecommend),
		Catalog:   bus.KV(events.BucketRecommendCatalog),
	}
	catalog := &controller.Catalog{
		Reader:    mgr.GetClient(),
		Namespace: o.Namespace,
		Extended:  extended,
		Catalog:   bus.KV(events.BucketRecommendCatalog),
		Placer:    &collection.Placer{Plex: &sharing.Server{BaseURL: o.PlexServerURL, Token: plexToken(mgr, o)}},
		Every:     o.RecommendCatalogEvery,
	}
	keeper.Library = catalog
	due := &controller.Due{Bus: bus, Signals: sig, Collections: keeper, Keeper: keeper, Ready: catalog.Ready, Arrived: catalog.Arrived}
	feed := &controller.Feed{
		Plex:      &plexpush.Client{BaseURL: o.PlexLibraryURL, Token: plexToken(mgr, o)},
		Reader:    mgr.GetClient(),
		Namespace: o.Namespace,
		Signals:   sig,
		Lists:     bus.KV(events.BucketImportList),
		Notify:    []func(context.Context, int64, []signals.Event){due.Note},
	}
	pass := &controller.Pass{
		Reader:    mgr.GetClient(),
		Namespace: o.Namespace,
		Signals:   sig,
		Extended:  extended,
		History:   bus.KV(events.BucketRecommendHistory),
		Every:     o.RecommendEvery,
	}
	models := &controller.Models{
		Bus:       bus,
		Signals:   sig,
		Store:     bus.ObjectStore(events.BucketRecommendModels),
		Libraries: catalog.Libraries,
		Dataset:   o.RecommendRatingsDataset,
		Fetch:     o.RecommendRatingsFetch,
		Every:     o.RecommendModelTick,
		Floor:     o.RecommendModelFloor,
		Encoder:   encoder, EmbedModel: o.RecommendContentEmbedModel,
	}
	due.Lists, due.Written = models.Stamps, bus.KV(events.BucketRecommendLists)
	if o.RecommendModel != "" {
		due.Model = &ahead.Model{
			Reader: mgr.GetClient(),
			Holds: &hold.Client{
				Holds: bus.KV(events.BucketProgress), States: bus.KV(events.BucketModels),
				Namespace: o.Namespace, Who: "manager", Ahead: true,
			},
			Name: o.RecommendModel, Why: "a recommendation turn is due",
		}
	}
	for _, r := range []struct {
		what string
		run  func(context.Context) error
	}{
		{"activity feed", feed.Run},
		{"recommender's catalog", catalog.Run},
		{"recommender's scheduler", due.Run},
		{"recommended collections", keeper.Run},
		{"recommender's model scheduler", models.Run},
		{"recommendation pass", pass.Run},
	} {
		if err := mgr.Add(k8s.LeaderOnly(r.run)); err != nil {
			return fmt.Errorf("manager: add the %s: %w", r.what, err)
		}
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
