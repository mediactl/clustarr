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
	"cmp"
	"context"
	"fmt"
	"slices"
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
// longer given one. A person is given none of a library that is not shared
// with them. A person is not given one where a collection of the
// same library and item type names them alone already (the owner, when it
// names nobody): that one is theirs. Two people one name answers to are
// given none, as a collection that names them would be both's.
func (c *Collections) everyone(ctx context.Context, list []catalogv1.PlexCollection, people []signals.Record, g *gate) (map[string]bool, error) {
	// deleted are the names of the collections deleted here: the list the
	// caller holds still has them.
	deleted := map[string]bool{}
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
		// A person is given a collection when they have a list: the
		// evidence gate (the personal collections design, §4.1). While the
		// catalog has not been through the library, or the reading of the
		// people is not whole, the gate is unknown, and nothing is made
		// and nothing deleted: evidence read from no index reads as none,
		// and a manager restart would delete everyone's.
		known := g != nil && g.known
		var standing []catalogv1.PlexRecommendedPerson
		for _, p := range people {
			name := strings.TrimSpace(p.Username)
			if (!p.Owner && !p.Managed) || name == "" || names[strings.ToLower(name)] != 1 ||
				own[place{t.Spec.Library, string(t.Spec.ItemType), p.Account}] {
				continue
			}
			if !p.Access.Shares(t.Spec.Library) {
				// The library is not shared with them: nothing of it plays
				// for them, so no title of it can be chosen, whatever they
				// watched there once or say they like. They are no person
				// of this declaration, and a collection made while the
				// library was theirs goes with the rest of existing.
				continue
			}
			child := t.Name + "-" + strconv.FormatInt(p.Account, 10)
			evidence, liked, listed, gate := g.listed(p, t.Spec.Library, t.Spec.ItemType)
			if gate && !listed {
				// Waiting: what they have is not made, and what stood goes
				// with the rest of existing.
				standing = append(standing, catalogv1.PlexRecommendedPerson{
					Name: name, Account: p.Account, State: catalogv1.PlexRecommendedWaiting, Evidence: evidence, Liked: liked,
				})
				continue
			}
			if !gate && existing[child] == nil {
				continue
			}
			if err := c.keepPerson(ctx, t, existing[child], child, p, name); err != nil {
				return deleted, err
			}
			if gate {
				var picks int32
				if have := existing[child]; have != nil && have.Spec.Members != nil {
					picks = int32(len(have.Spec.Members.Items)) //nolint:gosec // at most the collection's limit
				}
				standing = append(standing, catalogv1.PlexRecommendedPerson{
					Name: name, Account: p.Account, State: catalogv1.PlexRecommendedListed, Evidence: evidence, Liked: liked,
					Picks: picks, Collection: child,
				})
			}
			delete(existing, child)
		}
		if !known {
			continue
		}
		for name, pc := range existing {
			if !ownedBy(pc, t) {
				continue
			}
			if err := c.Client.Delete(ctx, pc); err != nil && !apierrors.IsNotFound(err) {
				return deleted, fmt.Errorf("recommend: delete %s, a person's collection of %s: %w", name, t.Name, err)
			}
			deleted[name] = true
			logging.FromContext(ctx).InfoContext(ctx, "recommend: a person's collection deleted", "collection", name, "everyone", t.Name)
		}
		if err := c.writePeople(ctx, t, standing); err != nil {
			return deleted, err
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
				return deleted, fmt.Errorf("recommend: delete %s, a person's collection of a declaration that is none: %w", pc.Name, err)
			}
			deleted[pc.Name] = true
			logging.FromContext(ctx).InfoContext(ctx, "recommend: a person's collection deleted", "collection", pc.Name)
		}
	}
	return deleted, nil
}

// standing is where each person a collection names stands (the personal
// collections design, §4.1), and whether any of them has a list; known is
// false when the reading cannot say it of every one of them, and then the
// collection is kept as it would be were all of them listed and nothing
// is said of its people.
func (g *gate) standing(pc *catalogv1.PlexCollection, people []signals.Record, accounts []int64) (out []catalogv1.PlexRecommendedPerson, anyListed, known bool) {
	if g == nil || !g.known {
		return nil, false, false
	}
	for _, a := range accounts {
		p := recordOf(people, a)
		evidence, liked, listed, sure := g.listed(p, pc.Spec.Library, pc.Spec.ItemType)
		if !sure {
			return nil, false, false
		}
		st := catalogv1.PlexRecommendedPerson{Name: strings.TrimSpace(p.Username), Account: a, State: catalogv1.PlexRecommendedWaiting, Evidence: evidence, Liked: liked}
		if listed {
			st.State, anyListed = catalogv1.PlexRecommendedListed, true
		}
		out = append(out, st)
	}
	return out, anyListed, true
}

// peopleStatus writes the standing of the people a collection that names
// them is for, each Listed one holding picks titles. A collection that is
// a person's own, made by a declaration for everyone, says nothing: the
// declaration says it.
func (c *Collections) peopleStatus(ctx context.Context, pc *catalogv1.PlexCollection, standing []catalogv1.PlexRecommendedPerson, known bool, picks int) error {
	if pc.Labels[LabelEveryone] != "" || !known {
		return nil
	}
	out := slices.Clone(standing)
	for i := range out {
		if out[i].State == catalogv1.PlexRecommendedListed {
			out[i].Picks = int32(picks) //nolint:gosec // at most the collection's limit
		}
	}
	return c.writePeople(ctx, pc, out)
}

// writePeople writes status.recommended.people of pc, whole, under the
// people's field manager, at most the status's cap; nothing when it
// already says so.
func (c *Collections) writePeople(ctx context.Context, pc *catalogv1.PlexCollection, people []catalogv1.PlexRecommendedPerson) error {
	const maxPeople = 100
	if len(people) > maxPeople {
		people = people[:maxPeople]
	}
	slices.SortFunc(people, func(a, b catalogv1.PlexRecommendedPerson) int { return cmp.Compare(a.Account, b.Account) })
	var have []catalogv1.PlexRecommendedPerson
	if r := pc.Status.Recommended; r != nil {
		have = r.People
	}
	if len(have) == 0 && len(people) == 0 || equality.Semantic.DeepEqual(have, people) {
		return nil
	}
	st := catalogac.PlexCollectionStatus()
	if len(people) > 0 {
		rs := catalogac.PlexRecommendedStatus()
		for _, p := range people {
			ps := catalogac.PlexRecommendedPerson().WithName(p.Name).WithAccount(p.Account).WithState(p.State)
			if p.Evidence != 0 {
				ps.WithEvidence(p.Evidence)
			}
			if p.Liked {
				ps.WithLiked(true)
			}
			if p.Picks != 0 {
				ps.WithPicks(p.Picks)
			}
			if p.Collection != "" {
				ps.WithCollection(p.Collection)
			}
			rs.WithPeople(ps)
		}
		st.WithRecommended(rs)
	}
	if _, err := k8s.PatchStatus(ctx, c.Client, k8s.ManagerCatalogRecommendPeople, catalogac.PlexCollection(pc.Name, pc.Namespace).WithStatus(st)); err != nil {
		return fmt.Errorf("recommend: the people's status of %s: %w", pc.Name, err)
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
	return c.children(ctx, pc, &recommend.Picks{}, "", nil, "", nil)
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
		Sort:        t.Spec.Sort,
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
