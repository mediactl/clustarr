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

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/plex/collection"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// LabelAccount is the plex.tv account a "Recommended for" collection is
// for: how the keeper finds a person's collections again.
const LabelAccount = "recommend.clustarr.io/account"

// rewatchAfter is how long the keeper waits to watch clustarr-recommend
// again after a watch ends without its context.
const rewatchAfter = 30 * time.Second

// Collections keeps each person's "Recommended for <name>" PlexCollections
// (the recommendations design, 2026-12-16): the picks the model made for
// them from the library, one normal collection for each Plex section and
// item type those are in, applied whenever the recommend agent writes the
// person's picks. A collection their picks no longer fill is deleted.
// cluster-plex makes each one in Plex and resolves its members by the
// provider's members route; every user of a section sees every
// collection in it, so each is titled for the person it is for.
type Collections struct {
	// Client applies, lists and deletes PlexCollections, and reads Movies
	// and Series by the data service's lookup.External index.
	Client    client.Client
	Namespace string
	// Picks is clustarr-recommend; Dismissed is
	// clustarr-recommend-dismissed, whose titles leave a collection too.
	Picks     events.KV
	Dismissed events.KV
	// Placer finds the Plex section of each title.
	Placer *collection.Placer
	// Visibility is where each collection is promoted.
	Visibility catalogv1.PlexVisibility
}

// Run keeps every person's collections until ctx ends: the watch replays
// every person's picks first, so a start settles them all.
func (c *Collections) Run(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "recommend.controller")
	log := logging.FromContext(ctx)
	for {
		ch, err := c.Picks.Watch(ctx, ">")
		if err != nil {
			log.WarnContext(ctx, "recommend: cannot watch the picks; collections wait", "err", err)
		} else {
			for e := range ch {
				if err := c.Keep(ctx, e); err != nil && ctx.Err() == nil {
					log.WarnContext(ctx, "recommend: a person's collections were not kept", "key", e.Key, "err", err)
				}
			}
		}
		t := time.NewTimer(rewatchAfter)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-t.C:
		}
		log.WarnContext(ctx, "recommend: the picks watch ended; watching again")
	}
}

// Keep applies the collections of the person e is the picks of, and
// deletes those of theirs it no longer names. A picks entry deleted is no
// picks. A section that cannot be read fails the whole person before any
// deletion, so a Plex outage never empties a collection.
func (c *Collections) Keep(ctx context.Context, e events.Entry) (err error) {
	ctx, span := tracing.Start(ctx, "recommend.collections.Keep")
	defer func() {
		tracing.RecordError(span, err)
		span.End()
	}()
	account, ok := accountOf(e.Key)
	if !ok {
		return nil
	}
	var picks recommend.Picks
	if e.Value != nil {
		if err := json.Unmarshal(e.Value, &picks); err != nil {
			logging.FromContext(ctx).WarnContext(ctx, "recommend: undecodable picks", "key", e.Key, "err", err)
			return nil
		}
	}
	dismissed, err := dismissedOf(ctx, c.Dismissed, account)
	if err != nil {
		return err
	}
	var group collection.Group
	for _, p := range picks.Picks {
		if !p.InLibrary || dismissed[p.Key()] {
			continue
		}
		obj, err := c.find(ctx, p)
		if err != nil {
			return err
		}
		if obj == nil {
			continue
		}
		at, err := c.Placer.Place(ctx, obj)
		if err != nil {
			return fmt.Errorf("recommend: %w", err)
		}
		if at.Section == "" {
			continue
		}
		group.Add(at, obj)
	}
	acct := recommend.AccountKey(account)
	var want []*catalogac.PlexCollectionApplyConfiguration
	for _, at := range group.Shelves() {
		want = append(want, c.collection(collection.Name("recommended-"+acct, at), acct, picks.Username, at, group.Members(at)))
	}
	set := collection.Set{
		Client: c.Client, Namespace: c.Namespace, Manager: k8s.ManagerCatalogRecommend,
		Labels: map[string]string{clustarrv1.LabelOrigin: clustarrv1.OriginRecommend, LabelAccount: acct},
	}
	if err := set.Keep(ctx, want); err != nil {
		return fmt.Errorf("recommend: the collections of %s: %w", acct, err)
	}
	logging.FromContext(ctx).InfoContext(ctx, "recommend: collections kept", "account", account, "collections", len(want))
	return nil
}

// accountOf is the plex.tv account a clustarr-recommend key names.
func accountOf(key string) (int64, bool) {
	account, err := strconv.ParseInt(key, 10, 64)
	return account, err == nil && account > 0
}

// find is the Movie or Series pick p names in the library; nil when the
// library no longer holds it.
func (c *Collections) find(ctx context.Context, p recommend.Pick) (client.Object, error) {
	var list client.ObjectList = &catalogv1.MovieList{}
	if p.Kind == recommend.KindSeries {
		list = &catalogv1.SeriesList{}
	}
	return find(ctx, c.Client, c.Namespace, list, "tmdb", strconv.FormatInt(p.TmdbID, 10))
}

// collection is the whole declaration of one person's collection.
func (c *Collections) collection(name, account, username string, at collection.Shelf, members *catalogac.PlexMembersApplyConfiguration) *catalogac.PlexCollectionApplyConfiguration {
	who := username
	if who == "" {
		who = "account " + account
	}
	v := c.Visibility
	return catalogac.PlexCollection(name, c.Namespace).
		WithSpec(catalogac.PlexCollectionSpec().
			WithLibrary(at.Section).
			WithTitle("Recommended for " + who).
			WithItemType(at.ItemType).
			WithMembers(members).
			WithSummary("What " + who + " has not watched yet, chosen from what they watched. Refreshed daily.").
			WithVisibility(catalogac.PlexVisibility().
				WithLibraryRecommended(v.LibraryRecommended).WithHome(v.Home).WithFriendsHome(v.FriendsHome)))
}
