/*
Copyright (C) 2026 The Clustarr Authors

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
	"fmt"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

const (
	// LabelEveryone is, on a person's collection, the UID of the
	// recommended collection that says everyone and so made it; LabelPerson
	// the person's plex.tv account.
	LabelEveryone = "clustarr.io/recommend-everyone"
	LabelPerson   = "clustarr.io/recommend-person"

	// namePlaceholder is read as the person's name in a collection for
	// everyone's title, sortTitle and summary.
	namePlaceholder = "{name}"
)

// forEveryone says whether pc is a declaration for each person
// (spec.recommended.everyone, the recommender design, 2026-12-16, §19):
// it holds no titles of its own and is nobody's collection.
func forEveryone(pc *catalogv1.PlexCollection) bool {
	return pc.Spec.Recommended != nil && pc.Spec.Recommended.Everyone
}

// everyone keeps a collection for each person of every recommended
// collection in list that says everyone: one for the server's owner and
// one for each managed person, named by the name the signals give them,
// each owned by the declaration and applied under
// ManagerCatalogRecommendPeople; and deletes the ones whose person is no
// longer given one. A person is not given one where a collection of the
// same library and item type names them alone already (the owner, when it
// names nobody): that one is theirs. Two people one name answers to are
// given none, as a collection that names them would be both's.
func (c *Collections) everyone(ctx context.Context, list []catalogv1.PlexCollection, people []signals.Record) error {
	names := map[string]int{}
	for _, p := range people {
		if p.Owner || p.Managed {
			names[strings.ToLower(strings.TrimSpace(p.Username))]++
		}
	}
	// own are the library, item type and account a collection somebody
	// declared for one person is for.
	type place struct {
		library, itemType string
		account           int64
	}
	own := map[place]bool{}
	made := map[string][]*catalogv1.PlexCollection{}
	declarations := map[string]bool{}
	for i := range list {
		pc := &list[i]
		if pc.Spec.Recommended == nil || pc.DeletionTimestamp != nil || forEveryone(pc) {
			continue
		}
		if uid := pc.Labels[LabelEveryone]; uid != "" {
			made[uid] = append(made[uid], pc)
			continue
		}
		if pc.Labels[LabelFamily] != "" {
			continue // a row of somebody's collection
		}
		if a := accountsOf(pc, people); len(a) == 1 {
			own[place{pc.Spec.Library, string(pc.Spec.ItemType), a[0]}] = true
		}
	}
	for i := range list {
		t := &list[i]
		if !forEveryone(t) || t.DeletionTimestamp != nil {
			continue
		}
		declarations[string(t.UID)] = true
		existing := map[string]*catalogv1.PlexCollection{}
		for _, pc := range made[string(t.UID)] {
			existing[pc.Name] = pc
		}
		for _, p := range people {
			name := strings.TrimSpace(p.Username)
			if (!p.Owner && !p.Managed) || name == "" || names[strings.ToLower(name)] != 1 ||
				own[place{t.Spec.Library, string(t.Spec.ItemType), p.Account}] {
				continue
			}
			child := t.Name + "-" + strconv.FormatInt(p.Account, 10)
			if err := c.keepPerson(ctx, t, existing[child], child, p, name); err != nil {
				return err
			}
			delete(existing, child)
		}
		for name, pc := range existing {
			if !ownedBy(pc, t) {
				continue
			}
			if err := c.Client.Delete(ctx, pc); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("recommend: delete %s, a person's collection of %s: %w", name, t.Name, err)
			}
			logging.FromContext(ctx).InfoContext(ctx, "recommend: a person's collection deleted", "collection", name, "everyone", t.Name)
		}
	}
	// A declaration that no longer says everyone is one person's own
	// collection again, and the ones it made go. (One that is deleted
	// takes them with it: it owns them.)
	for uid, pcs := range made {
		if declarations[uid] {
			continue
		}
		for _, pc := range pcs {
			if !controlledBy(pc, uid) || pc.DeletionTimestamp != nil {
				continue
			}
			if err := c.Client.Delete(ctx, pc); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("recommend: delete %s, a person's collection of a declaration that is none: %w", pc.Name, err)
			}
			logging.FromContext(ctx).InfoContext(ctx, "recommend: a person's collection deleted", "collection", pc.Name)
		}
	}
	return nil
}

// release takes from pc, a declaration for each person, what the keeper
// gave it while it was one person's collection: its members, its label,
// its content rating, its rows and their status. One that never was is left as it stands.
func (c *Collections) release(ctx context.Context, pc *catalogv1.PlexCollection) error {
	if _, err := c.apply(ctx, pc, nil); err != nil {
		return err
	}
	return c.children(ctx, pc, &recommend.Picks{}, "", nil, "")
}

// personSpec is the collection of t for the person named name: t's spec,
// naming them alone. One that is not the owner's is shown on the Home of
// the people the server is shared with and nowhere else, wherever t says:
// the owner's Home is the owner's, and the owner sees every collection, so
// a library's Recommended tab would show them everybody's.
func personSpec(t *catalogv1.PlexCollection, name string, owner bool) catalogv1.PlexCollectionSpec {
	named := func(s string) string { return strings.ReplaceAll(s, namePlaceholder, name) }
	r := *t.Spec.Recommended
	r.Everyone, r.Users = false, []string{name}
	spec := catalogv1.PlexCollectionSpec{
		Library:     t.Spec.Library,
		Title:       named(t.Spec.Title),
		ItemType:    t.Spec.ItemType,
		Recommended: &r,
		Poster:      t.Spec.Poster,
		Background:  t.Spec.Background,
		Settings:    t.Spec.Settings,
	}
	if t.Spec.Summary != nil {
		s := named(*t.Spec.Summary)
		spec.Summary = &s
	}
	if t.Spec.SortTitle != nil {
		s := named(*t.Spec.SortTitle)
		spec.SortTitle = &s
	}
	if v := t.Spec.Visibility; v != nil {
		vis := *v
		if !owner {
			vis = catalogv1.PlexVisibility{FriendsHome: vis.FriendsHome || vis.Home || vis.LibraryRecommended}
		}
		spec.Visibility = &vis
	}
	return spec
}

// keepPerson applies the collection of t for person, unless it already
// stands so. Its members, its label and its content rating are the
// keeper's other managers'.
func (c *Collections) keepPerson(ctx context.Context, t, have *catalogv1.PlexCollection, name string, person signals.Record, personName string) error {
	spec := personSpec(t, personName, person.Owner)
	account := strconv.FormatInt(person.Account, 10)
	if have != nil && have.DeletionTimestamp == nil && ownedBy(have, t) && have.Labels[LabelPerson] == account {
		got := have.Spec.DeepCopy()
		got.Members, got.Labels, got.ContentRating = nil, nil, nil
		if equality.Semantic.DeepEqual(*got, spec) {
			return nil
		}
	}
	acs, err := k8s.ApplyConfigurationsFrom[catalogac.PlexCollectionSpecApplyConfiguration]([]catalogv1.PlexCollectionSpec{spec})
	if err != nil {
		return err
	}
	ac := catalogac.PlexCollection(name, t.Namespace).
		WithLabels(map[string]string{
			clustarrv1.LabelOrigin: clustarrv1.OriginRecommend,
			LabelEveryone:          string(t.UID),
			LabelPerson:            account,
		}).
		WithOwnerReferences(metav1ac.OwnerReference().
			WithAPIVersion(catalogv1.GroupVersion.String()).WithKind("PlexCollection").
			WithName(t.Name).WithUID(t.UID).WithController(true).WithBlockOwnerDeletion(true)).
		WithSpec(acs[0])
	if _, err := k8s.Apply(ctx, c.Client, k8s.ManagerCatalogRecommendPeople, ac); err != nil {
		return fmt.Errorf("recommend: %s, a person's collection of %s: %w", name, t.Name, err)
	}
	logging.FromContext(ctx).InfoContext(ctx, "recommend: a person's collection kept", "collection", name, "everyone", t.Name, "account", person.Account)
	return nil
}
