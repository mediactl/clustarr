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

package users

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=plexusers,verbs=create

// OriginAdopted is the clustarr.io/origin of a PlexUser the pass declared
// for a share nobody had (PlexSharing spec.adopt).
const OriginAdopted = "adopted"

// OriginHome is the clustarr.io/origin of a PlexUser the pass declared for
// a member of the owner's Plex Home that held no share of the server
// (PlexSharing spec.shareHome).
const OriginHome = "home"

// adoption is what a pass's declaring came to: the PlexUsers it declared
// for shares nobody had (made) and for members of the owner's Plex Home
// that held none (shared), and the people it left with the reason (left,
// homeLeft), as the PlexSharing's condition says them.
type adoption struct {
	made     []string
	left     []string
	shared   []string
	homeLeft []string
}

// note is the adoption as a clause of the PlexSharing's message; empty for
// nothing to say.
func (a adoption) note() string {
	var parts []string
	if len(a.made) > 0 {
		parts = append(parts, fmt.Sprintf("declared %d shares nobody had (%s)", len(a.made), strings.Join(a.made, ", ")))
	}
	if len(a.left) > 0 {
		parts = append(parts, "not declared: "+strings.Join(a.left, "; "))
	}
	return strings.Join(parts, "; ")
}

// homeNote is what spec.shareHome came to as a clause of the PlexSharing's
// message; empty for nothing to say.
func (a adoption) homeNote() string {
	var parts []string
	if len(a.shared) > 0 {
		parts = append(parts, fmt.Sprintf("declared %d of the owner's Plex Home that held no share (%s)", len(a.shared), strings.Join(a.shared, ", ")))
	}
	if len(a.homeLeft) > 0 {
		parts = append(parts, "given no share: "+strings.Join(a.homeLeft, "; "))
	}
	return strings.Join(parts, "; ")
}

// adopts says whether a PlexSharing of the namespace has every share
// declared (spec.adopt).
func adopts(sharings []catalogv1alpha1.PlexSharing) bool {
	return slices.ContainsFunc(sharings, func(ps catalogv1alpha1.PlexSharing) bool {
		return ps.Spec.Adopt && ps.DeletionTimestamp == nil
	})
}

// sharesHome is the PlexSharing of the namespace that has the members of
// the owner's Plex Home given a share (spec.shareHome), the first by name;
// nil for none.
func sharesHome(sharings []catalogv1alpha1.PlexSharing) *catalogv1alpha1.PlexSharing {
	var out *catalogv1alpha1.PlexSharing
	for i := range sharings {
		ps := &sharings[i]
		if ps.Spec.ShareHome && ps.DeletionTimestamp == nil && (out == nil || ps.Name < out.Name) {
			out = ps
		}
	}
	return out
}

// declareHome declares a PlexUser for each member of the owner's Plex Home
// that holds no share of the server and that no PlexUser declares
// (PlexSharing spec.shareHome): home, the member by the name the Home
// gives it, and the sharing's defaults. The share itself is the next
// pass's to make, as it makes any such PlexUser's, once a generation: so
// one taken away in Plex Web afterwards is not made again while that
// PlexUser stands. What it declares it marks claimed, so the pass's
// PlexSharing does not list it as holding no share. It leaves a member
// whose name is not its alone in the Home and one a PlexUser already
// names.
func (r *Reconciler) declareHome(ctx context.Context, w *sharing.World, ps *catalogv1alpha1.PlexSharing, users []catalogv1alpha1.PlexUser, claimed claims, out *adoption) {
	log := logging.FromContext(ctx)
	taken := map[string]bool{}
	for i := range users {
		taken[users[i].Name] = true
	}
	for _, name := range out.made {
		taken[name] = true
	}
	for i := range w.Users {
		u := &w.Users[i]
		if !u.Home || w.ShareOn(u) != nil || claimed.users[u.ID] {
			continue
		}
		account := recommend.PersonName(u.Username, u.Title, true)
		label := cmp.Or(account, strconv.FormatInt(u.ID, 10))
		why := ""
		switch m, ambiguous := w.MatchHome(account, 0); {
		case account == "" || ambiguous || m == nil || m.ID != u.ID:
			why = "the Home gives its name to more than one member, or none"
		case slices.ContainsFunc(users, func(o catalogv1alpha1.PlexUser) bool {
			return strings.EqualFold(strings.TrimSpace(o.Spec.Account), account)
		}):
			why = "a PlexUser names it already"
		}
		if why != "" {
			out.homeLeft = append(out.homeLeft, label+" ("+why+")")
			continue
		}
		pu := &catalogv1alpha1.PlexUser{
			Namespace: ps.Namespace, Name: adoptedName(account, u.ID, taken),
			Labels: map[string]string{clustarrv1.LabelOrigin: OriginHome},
			Spec:   catalogv1alpha1.PlexUserSpec{Account: account, Home: true, Share: *ps.Spec.Defaults.DeepCopy()},
		}
		if err := r.Client.Create(ctx, pu); err != nil {
			if !apierrors.IsAlreadyExists(err) {
				log.WarnContext(ctx, "declare a Home member that holds no share", "account", u.ID, "err", err)
			}
			out.homeLeft = append(out.homeLeft, label+" (the PlexUser was not made: "+string(apierrors.ReasonForError(err))+")")
			continue
		}
		taken[pu.Name] = true
		claimed.users[u.ID] = true
		out.shared = append(out.shared, pu.Name)
		log.InfoContext(ctx, "declared a Home member that held no share", "plexuser", pu.Name, "account", u.ID, "plexsharing", ps.Name)
		r.event(pu, false, "Declared", "declared for a member of the owner's Plex Home that held no share (PlexSharing spec.shareHome)")
	}
}

// adopt declares a PlexUser for each accepted share of the server that no
// PlexUser declares (PlexSharing spec.adopt; the recommender design,
// 2026-12-16, §19): the share as plex.tv holds it, so that nothing about
// it changes by being declared -- its libraries by title, or none for a
// share of every library; its features; its filters less the recommended
// rows' labels, which are the pass's to add -- and home for a member of the
// owner's Plex Home. What it declares it marks claimed, so the pass's
// PlexSharing does not list it as nobody's. It leaves a pending invite, a
// share whose filters the spec cannot state whole, a person whose name is
// not theirs alone and one a PlexUser already names.
func (r *Reconciler) adopt(ctx context.Context, w *sharing.World, namespace string, users []catalogv1alpha1.PlexUser, claimed claims) adoption {
	log := logging.FromContext(ctx)
	var out adoption
	taken := map[string]bool{}
	for i := range users {
		taken[users[i].Name] = true
	}
	for i := range w.Users {
		u := &w.Users[i]
		srv := w.ShareOn(u)
		if srv == nil || srv.Pending || claimed.users[u.ID] {
			continue
		}
		label := recommend.PersonName(u.Username, u.Title, true)
		if label == "" {
			label = strconv.FormatInt(u.ID, 10)
		}
		sh, err := w.Share(ctx, srv.ID)
		if err != nil || sh == nil {
			out.left = append(out.left, label+" (its share was not read)")
			continue
		}
		spec, why := adoptedSpec(w, u, sh)
		if why == "" && slices.ContainsFunc(users, func(o catalogv1alpha1.PlexUser) bool {
			return strings.EqualFold(strings.TrimSpace(o.Spec.Account), spec.Account)
		}) {
			why = "a PlexUser names it already"
		}
		if why != "" {
			out.left = append(out.left, label+" ("+why+")")
			continue
		}
		pu := &catalogv1alpha1.PlexUser{
			Namespace: namespace, Name: adoptedName(spec.Account, u.ID, taken),
			Labels: map[string]string{clustarrv1.LabelOrigin: OriginAdopted},
			Spec:   spec,
		}
		if err := r.Client.Create(ctx, pu); err != nil {
			if !apierrors.IsAlreadyExists(err) {
				log.WarnContext(ctx, "declare a share nobody had", "account", u.ID, "err", err)
			}
			out.left = append(out.left, label+" (the PlexUser was not made: "+string(apierrors.ReasonForError(err))+")")
			continue
		}
		taken[pu.Name] = true
		claimed.users[u.ID] = true
		out.made = append(out.made, pu.Name)
		log.InfoContext(ctx, "declared a share nobody had", "plexuser", pu.Name, "account", u.ID, "home", spec.Home)
		r.event(pu, false, "Adopted", "declared from the share plex.tv holds (PlexSharing spec.adopt)")
	}
	return out
}

// adoptedSpec is the PlexUser that states u's share as plex.tv holds it,
// or why there is none.
func adoptedSpec(w *sharing.World, u *sharing.User, sh *sharing.Share) (catalogv1alpha1.PlexUserSpec, string) {
	var spec catalogv1alpha1.PlexUserSpec
	if un := sh.Unstated(); len(un) > 0 {
		return spec, "plex.tv holds more in " + strings.Join(un, ", ") + " than a PlexUser states"
	}
	if u.Home {
		spec.Account, spec.Home = recommend.PersonName(u.Username, u.Title, true), true
		if m, ambiguous := w.MatchHome(spec.Account, 0); spec.Account == "" || ambiguous || m == nil || m.ID != u.ID {
			return spec, "the Home gives its name to more than one member, or none"
		}
	} else {
		spec.Account = strings.TrimSpace(u.Username)
		if spec.Account == "" {
			spec.Account = strings.TrimSpace(u.Email)
		}
		if m, _ := w.Match(spec.Account, 0); spec.Account == "" || m == nil || m.ID != u.ID {
			return spec, "its username or email is not its alone"
		}
	}
	share := observedShare(sh)
	if sh.AllLibraries {
		share.Libraries = nil
	}
	if r := share.Restrictions; r != nil {
		// A row's label is excluded by the pass for whoever it is not
		// for: it is no part of what somebody declared.
		for _, f := range []*catalogv1alpha1.PlexContentFilter{r.Movies, r.Television, r.Music} {
			if f != nil {
				f.ExcludeLabels = slices.DeleteFunc(slices.Clone(f.ExcludeLabels), recommend.IsRowLabel)
			}
		}
		empty := func(f *catalogv1alpha1.PlexContentFilter) bool {
			return f == nil || len(f.AllowRatings)+len(f.ExcludeRatings)+len(f.AllowLabels)+len(f.ExcludeLabels) == 0
		}
		if empty(r.Movies) {
			r.Movies = nil
		}
		if empty(r.Television) {
			r.Television = nil
		}
		if empty(r.Music) {
			r.Music = nil
		}
		if r.Movies == nil && r.Television == nil && r.Music == nil {
			share.Restrictions = nil
		}
	}
	spec.Share = share
	return spec, ""
}

// adoptedName is the resource name of the PlexUser for account: the
// account as a DNS label, or user-<id> when that is empty or taken.
func adoptedName(account string, id int64, taken map[string]bool) string {
	var b strings.Builder
	for _, r := range strings.ToLower(account) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
		if b.Len() >= 40 {
			break
		}
	}
	name := strings.Trim(b.String(), "-")
	if name == "" || taken[name] {
		name = "user-" + strconv.FormatInt(id, 10)
	}
	return name
}
