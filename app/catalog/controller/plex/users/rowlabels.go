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

package users

import (
	"context"
	"slices"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/topics"
)

// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=plexcollections,verbs=get;list;watch

// maxExcludedLabels is the CRD's cap on one filter's excludeLabels.
const maxExcludedLabels = 64

// collectionsChanged queues a pass when a recommended PlexCollection is
// made or deleted, or the people it is for change, and when a collection's
// topics are made, changed or deleted: the labels a share excludes follow
// them. The keeper's own writes (members, rows) leave both alone and queue
// nothing.
func collectionsChanged() predicate.Funcs {
	relevant := func(o client.Object) bool {
		pc, ok := o.(*catalogv1alpha1.PlexCollection)
		return ok && (pc.Spec.Recommended != nil || len(pc.Spec.Topics) > 0)
	}
	return predicate.Funcs{
		CreateFunc:  func(e event.CreateEvent) bool { return relevant(e.Object) },
		DeleteFunc:  func(e event.DeleteEvent) bool { return relevant(e.Object) },
		GenericFunc: func(event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			o, n := e.ObjectOld.(*catalogv1alpha1.PlexCollection), e.ObjectNew.(*catalogv1alpha1.PlexCollection)
			if !slices.Equal(o.Spec.Topics, n.Spec.Topics) {
				return true
			}
			switch {
			case o.Spec.Recommended == nil && n.Spec.Recommended == nil:
				return false
			case o.Spec.Recommended == nil || n.Spec.Recommended == nil:
				return true
			}
			return !slices.Equal(o.Spec.Recommended.Users, n.Spec.Recommended.Users)
		},
	}
}

// rowLabels are the labels a share excludes so that a person's rows are
// theirs alone (the recommender design, 2026-12-16, §5.10): each other
// person's who has a recommended collection for exactly one person, and
// the server owner's whatever.
type rowLabels struct {
	owner  int64
	people map[int64]string
	// topics are the slugs of every topic a live PlexCollection declares:
	// an avoid is excluded only where it hides something (the personal
	// collections design, 2026-12-30, §4.5).
	topics map[string]bool
}

// rowLabelsOf reads the namespace's recommended collections and the server
// owner. A read that fails is logged and reads as none: a share is then
// updated without the labels, and again at the next pass.
func (r *Reconciler) rowLabelsOf(ctx context.Context, w *sharing.World, namespace string) rowLabels {
	out := rowLabels{people: map[int64]string{}, topics: map[string]bool{}}
	var sharings catalogv1alpha1.PlexSharingList
	if err := r.Client.List(ctx, &sharings, client.InNamespace(namespace)); err == nil {
		for _, s := range sharings.Items {
			if s.Status.OwnerID != 0 {
				out.owner = s.Status.OwnerID
				break
			}
		}
	}
	// Only managed people are given rows: the owner, and a PlexUser that is
	// Active, a member of the owner's Plex Home among them (spec.home).
	active := map[int64]bool{}
	var pus catalogv1alpha1.PlexUserList
	if err := r.Client.List(ctx, &pus, client.InNamespace(namespace)); err == nil {
		for _, u := range pus.Items {
			if u.Status.State == catalogv1alpha1.PlexUserActive && u.Status.ID != 0 {
				active[u.Status.ID] = true
			}
		}
	}
	var cols catalogv1alpha1.PlexCollectionList
	if err := r.Client.List(ctx, &cols, client.InNamespace(namespace)); err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "read the recommended collections for the row labels", "err", err)
		return out
	}
	for i := range cols.Items {
		pc := &cols.Items[i]
		if pc.DeletionTimestamp == nil {
			for _, t := range pc.Spec.Topics {
				if slug := topics.Slug(t); slug != "" {
					out.topics[slug] = true
				}
			}
		}
		if pc.Spec.Recommended == nil || pc.DeletionTimestamp != nil || pc.Spec.Recommended.Everyone {
			// A declaration for each person is nobody's collection: the
			// keeper makes each person's, and those are read here.
			continue
		}
		if acct := accountOf(w, out.owner, pc.Spec.Recommended.Users); acct != 0 && (acct == out.owner || active[acct]) {
			out.people[acct] = recommend.RowLabel(acct)
		}
	}
	return out
}

// accountOf is the plex.tv account a recommended collection is for: its
// one named user (recommend.PersonName: a username, or the name the
// owner's Plex Home gives a member that has none), or the owner when it
// names none; 0 for several people, a name two people answer to, or one
// plex.tv does not list.
func accountOf(w *sharing.World, owner int64, users []string) int64 {
	var names []string
	for _, u := range users {
		if u = strings.ToLower(strings.TrimSpace(u)); u != "" && !slices.Contains(names, u) {
			names = append(names, u)
		}
	}
	switch len(names) {
	case 0:
		return owner
	case 1:
		var found int64
		if w != nil {
			for _, u := range w.Users {
				if name := recommend.PersonName(u.Username, u.Title, u.Home); name != "" && strings.ToLower(name) == names[0] {
					if found != 0 {
						return 0
					}
					found = u.ID
				}
			}
		}
		return found
	}
	return 0
}

// excludedFor are the labels the share of account must exclude: every
// other person's row label, and the owner's, sorted; then the topic label
// of every avoid some live collection declares as a topic, sorted. An
// account of 0 (an invite not yet accepted) excludes every row label, and
// is corrected at its first sync. The server's owner is never given a
// topic exclusion: their share cannot be filtered, and their view is whole.
// Row labels come first, so that under the cap of 64 it is a topic label
// that is dropped.
func (l rowLabels) excludedFor(account int64, avoids []string) []string {
	var out []string
	if l.owner != 0 && l.owner != account {
		out = append(out, recommend.RowLabel(l.owner))
	}
	for acct, label := range l.people {
		if acct != account && !slices.Contains(out, label) {
			out = append(out, label)
		}
	}
	slices.Sort(out)
	if l.owner != 0 && l.owner == account {
		return out
	}
	var topicLabels []string
	for _, a := range avoids {
		label := topics.Label(a)
		if label == "" || !l.topics[topics.Slug(a)] ||
			slices.ContainsFunc(topicLabels, func(x string) bool { return strings.EqualFold(x, label) }) {
			continue
		}
		topicLabels = append(topicLabels, label)
	}
	slices.Sort(topicLabels)
	return append(out, topicLabels...)
}

// avoidsOf are the topics a PlexUser's profile avoids; none without one.
func avoidsOf(u *catalogv1alpha1.PlexUser) []string {
	if u.Spec.Profile == nil {
		return nil
	}
	return u.Spec.Profile.Avoids
}

// withRowLabels adds the labels a share excludes to its movie and TV
// filters, and returns them as the status lists them: those beyond the
// spec's own.
func withRowLabels(set sharing.Settings, labels []string) (sharing.Settings, []string) {
	var movies, tv []string
	set.Movies, movies = set.Movies.WithExcluded(maxExcludedLabels, labels...)
	set.Television, tv = set.Television.WithExcluded(maxExcludedLabels, labels...)
	added := slices.Concat(movies, tv)
	slices.Sort(added)
	return set, slices.Compact(added)
}
