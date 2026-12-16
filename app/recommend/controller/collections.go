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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// LabelAccount is the plex.tv account a "Recommended for" collection is
// for: how the keeper finds a person's collections again.
const LabelAccount = "recommend.clustarr.io/account"

// rewatchAfter is how long the keeper waits to watch clustarr-recommend
// again after a watch ends without its context.
const rewatchAfter = 30 * time.Second

// Sections is what the keeper asks the Plex server: the title of the
// section holding an item, by the guid Plex knows it by.
type Sections interface {
	Section(ctx context.Context, guid string) (string, error)
}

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
	Plex      Sections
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

// shelf is one collection: a section's movies or shows.
type shelf struct {
	section  string
	itemType catalogv1.PlexItemType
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
	members := map[shelf][]*catalogac.PlexMemberApplyConfiguration{}
	var order []shelf
	for _, p := range picks.Picks {
		if !p.InLibrary || dismissed[p.Key()] {
			continue
		}
		at, name, err := c.locate(ctx, p)
		if err != nil {
			return err
		}
		if name == "" {
			continue
		}
		if _, ok := members[at]; !ok {
			order = append(order, at)
		}
		kind := "Movie"
		if at.itemType == catalogv1.PlexItemShow {
			kind = "Series"
		}
		members[at] = append(members[at], catalogac.PlexMember().WithKind(kind).WithName(name))
	}
	acct := recommend.AccountKey(account)
	keep := map[string]bool{}
	for _, at := range order {
		name := collectionName(acct, at)
		keep[name] = true
		if _, err := k8s.Apply(ctx, c.Client, k8s.ManagerCatalogRecommend, c.collection(name, acct, picks.Username, at, members[at])); err != nil {
			return fmt.Errorf("recommend: apply %s: %w", name, err)
		}
	}
	var have catalogv1.PlexCollectionList
	if err := c.Client.List(ctx, &have, client.InNamespace(c.Namespace),
		client.MatchingLabels{clustarrv1.LabelOrigin: clustarrv1.OriginRecommend, LabelAccount: acct}); err != nil {
		return fmt.Errorf("recommend: the collections of %s: %w", acct, err)
	}
	for i := range have.Items {
		pc := &have.Items[i]
		if keep[pc.Name] {
			continue
		}
		if err := c.Client.Delete(ctx, pc); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("recommend: delete %s: %w", pc.Name, err)
		}
	}
	logging.FromContext(ctx).InfoContext(ctx, "recommend: collections kept", "account", account, "collections", len(order))
	return nil
}

// accountOf is the plex.tv account a clustarr-recommend key names.
func accountOf(key string) (int64, bool) {
	account, err := strconv.ParseInt(key, 10, 64)
	return account, err == nil && account > 0
}

// locate is where pick p is in Plex, and the name of its library object;
// no name for a title the library no longer holds or Plex holds in no
// section.
func (c *Collections) locate(ctx context.Context, p recommend.Pick) (shelf, string, error) {
	var (
		list     client.ObjectList = &catalogv1.MovieList{}
		itemType                   = catalogv1.PlexItemMovie
	)
	if p.Kind == recommend.KindSeries {
		list, itemType = &catalogv1.SeriesList{}, catalogv1.PlexItemShow
	}
	obj, err := find(ctx, c.Client, c.Namespace, list, "tmdb", strconv.FormatInt(p.TmdbID, 10))
	if err != nil || obj == nil {
		return shelf{}, "", err
	}
	plexID := ""
	switch o := obj.(type) {
	case *catalogv1.Movie:
		if md := o.Status.Metadata; md != nil {
			plexID = md.ExternalIDs["plex"]
		}
	case *catalogv1.Series:
		if md := o.Status.Metadata; md != nil {
			plexID = md.ExternalIDs["plex"]
		}
	}
	if plexID == "" {
		return shelf{}, "", nil
	}
	section, err := c.Plex.Section(ctx, "plex://"+string(itemType)+"/"+plexID)
	if err != nil {
		return shelf{}, "", fmt.Errorf("recommend: the section of %s: %w", obj.GetName(), err)
	}
	if section == "" {
		return shelf{}, "", nil
	}
	return shelf{section: section, itemType: itemType}, obj.GetName(), nil
}

// collection is the whole declaration of one person's collection.
func (c *Collections) collection(name, account, username string, at shelf, members []*catalogac.PlexMemberApplyConfiguration) *catalogac.PlexCollectionApplyConfiguration {
	who := username
	if who == "" {
		who = "account " + account
	}
	v := c.Visibility
	return catalogac.PlexCollection(name, c.Namespace).
		WithLabels(map[string]string{clustarrv1.LabelOrigin: clustarrv1.OriginRecommend, LabelAccount: account}).
		WithSpec(catalogac.PlexCollectionSpec().
			WithLibrary(at.section).
			WithTitle("Recommended for " + who).
			WithItemType(at.itemType).
			WithMembers(catalogac.PlexMembers().WithItems(members...)).
			WithSummary("What " + who + " has not watched yet, chosen from what they watched. Refreshed daily.").
			WithVisibility(catalogac.PlexVisibility().
				WithLibraryRecommended(v.LibraryRecommended).WithHome(v.Home).WithFriendsHome(v.FriendsHome)))
}

// collectionName is the object name of account's collection at: its
// section is hashed, since a section title need not be a valid name.
func collectionName(account string, at shelf) string {
	sum := sha256.Sum256([]byte(at.section))
	return "recommended-" + account + "-" + string(at.itemType) + "-" + hex.EncodeToString(sum[:4])
}
