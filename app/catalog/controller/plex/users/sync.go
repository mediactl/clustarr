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
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

// The CRDs' list caps.
const (
	maxLibraries        = 64
	maxRatings          = 64
	maxLabels           = 128
	maxUnmanaged        = 200
	maxConditionMessage = 32768
)

// verdict is how a sync ended: the Synced condition's reason and message.
type verdict struct {
	Reason  string
	Message string
	// failed is a sync that did not get through: Plex or plex.tv did not
	// answer, or plex.tv did not take the share's update. Its status says
	// of the generation and of the share what the last sync that did get
	// through recorded (asRecorded).
	failed bool
}

// healthy is a reason that reads Synced=True.
func healthy(reason string) bool {
	switch reason {
	case catalogv1alpha1.PlexUserReasonSynced, catalogv1alpha1.PlexUserReasonInvited, catalogv1alpha1.PlexUserReasonExpired:
		return true
	}
	return false
}

func capped[T any](s []T, n int) []T {
	if len(s) > n {
		return slices.Clone(s[:n])
	}
	return s
}

func epoch(sec int64) *metav1.Time {
	if sec <= 0 {
		return nil
	}
	t := metav1.NewTime(time.Unix(sec, 0).UTC())
	return &t
}

// unavailable is the status of a sync Plex or plex.tv did not answer: what
// the last one recorded, kept, and the condition that says so. A field left
// out of the apply would be released.
func unavailable(prev catalogv1alpha1.PlexUserStatus, err error) (catalogv1alpha1.PlexUserStatus, verdict) {
	return prev, verdict{Reason: catalogv1alpha1.PlexUserReasonPlexUnavailable, Message: err.Error(), failed: true}
}

// shareFailed is the status of a sync whose read of the share, or update of
// it, plex.tv did not answer: the account and its last use as this pass
// read them, the share and the generation as the last sync recorded them.
// (The whole of prev kept the account's last use at the day the share's
// update first failed: "seen 2026-12-03" for a user seen that day.)
func shareFailed(st, prev catalogv1alpha1.PlexUserStatus, err error) (catalogv1alpha1.PlexUserStatus, verdict) {
	st.ObservedGeneration, st.State, st.Libraries, st.Observed = prev.ObservedGeneration, prev.State, prev.Libraries, prev.Observed
	reason := catalogv1alpha1.PlexUserReasonPlexUnavailable
	if sharing.Refused(err) {
		reason = catalogv1alpha1.PlexUserReasonRefused
	}
	return st, verdict{Reason: reason, Message: err.Error(), failed: true}
}

// asRecorded is st, the status of a sync that did not get through, saying
// of the generation and of the share what the last sync that did get
// through recorded (last): its observed generation and its share hash, and
// its invited generation unless this pass sent the invite or made the share
// itself. prev is last as the generation guards read it (rebased), and is
// what a failed pass must not write. A status that held the hash of a share
// edit beside the generation before it read, at the next pass, as that edit
// carried over from a generation plex.tv was never asked in: a share edited
// while plex.tv did not answer and then gone was never offered again
// ("none is sent again until the spec changes"), and an account whose first
// sync failed on the share's read was Declined with no invite ever sent.
// And one that held the new generation said a profile edit had been synced
// in a pass plex.tv never answered.
func asRecorded(st, prev, last catalogv1alpha1.PlexUserStatus) catalogv1alpha1.PlexUserStatus {
	st.ObservedGeneration, st.ShareHash = last.ObservedGeneration, last.ShareHash
	if st.InvitedGeneration == prev.InvitedGeneration {
		st.InvitedGeneration = last.InvitedGeneration
	}
	return st
}

// filterOf is a PlexContentFilter as plex.tv's filter.
func filterOf(f *catalogv1alpha1.PlexContentFilter) sharing.Filter {
	if f == nil {
		return sharing.Filter{}
	}
	return sharing.Filter{AllowRatings: f.AllowRatings, ExcludeRatings: f.ExcludeRatings, AllowLabels: f.AllowLabels, ExcludeLabels: f.ExcludeLabels}
}

// settingsOf are a share's features and filters as plex.tv keeps them.
// Plex filters music by labels alone.
func settingsOf(s catalogv1alpha1.PlexShare) sharing.Settings {
	set := sharing.Settings{AllowSync: s.AllowDownloads, AllowCameraUpload: s.AllowCameraUpload, AllowTuners: s.AllowLiveTV}
	if r := s.Restrictions; r != nil {
		set.Movies, set.Television = filterOf(r.Movies), filterOf(r.Television)
		music := filterOf(r.Music)
		set.Music = sharing.Filter{AllowLabels: music.AllowLabels, ExcludeLabels: music.ExcludeLabels}
	}
	return set
}

// shareOf is the share Plex holds: the sections' titles and the settings.
func shareOf(titles []string, s sharing.Settings) catalogv1alpha1.PlexShare {
	sh := catalogv1alpha1.PlexShare{Libraries: titles, AllowDownloads: s.AllowSync, AllowLiveTV: s.AllowTuners, AllowCameraUpload: s.AllowCameraUpload}
	r := &catalogv1alpha1.PlexRestrictions{}
	for _, f := range []struct {
		dst **catalogv1alpha1.PlexContentFilter
		src sharing.Filter
	}{{&r.Movies, s.Movies}, {&r.Television, s.Television}, {&r.Music, s.Music}} {
		if !f.src.Empty() {
			*f.dst = &catalogv1alpha1.PlexContentFilter{
				AllowRatings: f.src.AllowRatings, ExcludeRatings: f.src.ExcludeRatings,
				AllowLabels: f.src.AllowLabels, ExcludeLabels: f.src.ExcludeLabels,
			}
		}
	}
	if r.Movies != nil || r.Television != nil || r.Music != nil {
		sh.Restrictions = r
	}
	return sh
}

// userLibraries are the sections a share holds as the status lists them:
// each with the catalog's ratings that pass the user's filter for its type.
func userLibraries(w *sharing.World, held []sharing.Section, r *catalogv1alpha1.PlexRestrictions) []catalogv1alpha1.PlexUserLibrary {
	var out []catalogv1alpha1.PlexUserLibrary
	for _, sec := range held {
		ul := catalogv1alpha1.PlexUserLibrary{Title: sec.Title, Type: sec.Type}
		if lib, ok := w.Library(sec); ok {
			ul.Title, ul.Type = lib.Title, lib.Type
			var f sharing.Filter
			if r != nil {
				switch lib.Type {
				case "movie":
					f = filterOf(r.Movies)
				case "show":
					f = filterOf(r.Television)
				}
			}
			for _, rt := range lib.Ratings {
				if f.Passes(rt) {
					ul.Ratings = append(ul.Ratings, rt)
				}
			}
			ul.Ratings = capped(ul.Ratings, maxRatings)
		}
		out = append(out, ul)
	}
	return capped(out, maxLibraries)
}

func (r *Reconciler) now() time.Time { return r.Now() }

// shareHash is the digest of what an invite, or a Home member's share, is
// sent for: the account, whether it is a Home member, the share, when it
// expires and the invite it joined by. A profile, admin or OPDS edit moves
// the generation and not this.
func shareHash(spec catalogv1alpha1.PlexUserSpec) string {
	b, _ := json.Marshal(struct {
		Account string                    `json:"account"`
		Home    bool                      `json:"home"`
		Share   catalogv1alpha1.PlexShare `json:"share"`
		Expires *metav1.Time              `json:"expires,omitempty"`
		Invite  string                    `json:"invite"`
	}{spec.Account, spec.Home, spec.Share, spec.Expires, spec.Invite})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// rebased is prev as the generation guards (an invite once a generation,
// a Home member's share once a generation) must read it: when the new
// generation was reached by an edit that changed nothing an invite is sent
// for (the hash is the one the last sync recorded), the last generation's
// state carries over to it, so that a Declined or Removed person is not
// invited, and a Home member not shared, again for a profile edit. A
// status with no hash (written before the field) is left as it is: the
// first pass after an upgrade changes nothing.
func rebased(prev catalogv1alpha1.PlexUserStatus, hash string, gen int64) catalogv1alpha1.PlexUserStatus {
	if prev.ShareHash == "" || prev.ShareHash != hash || prev.ObservedGeneration == gen {
		return prev
	}
	if prev.InvitedGeneration == prev.ObservedGeneration {
		prev.InvitedGeneration = gen
	}
	prev.ObservedGeneration = gen
	return prev
}

// syncUser brings one PlexUser's share to its spec and returns its new
// status. At most one invite is sent per generation
// (status.invitedGeneration); a share no PlexUser declares is never touched,
// because this reads one user at a time. A sync that did not get through
// moves neither the generation nor the share hash the status records.
func (r *Reconciler) syncUser(ctx context.Context, w *sharing.World, u *catalogv1alpha1.PlexUser) (catalogv1alpha1.PlexUserStatus, verdict) {
	last := u.DeepCopy().Status
	hash := shareHash(u.Spec)
	prev := rebased(last, hash, u.Generation)
	st, v := r.syncFrom(ctx, w, u, prev, hash)
	if v.failed {
		st = asRecorded(st, prev, last)
	}
	return st, v
}

// syncFrom is syncUser's pass from prev, the last status as the generation
// guards read it (rebased); hash is the spec's share hash.
func (r *Reconciler) syncFrom(ctx context.Context, w *sharing.World, u *catalogv1alpha1.PlexUser, prev catalogv1alpha1.PlexUserStatus, hash string) (catalogv1alpha1.PlexUserStatus, verdict) {
	gen := u.Generation
	spec := u.Spec
	st := prev
	st.ObservedGeneration = gen
	st.ExcludedLabels = nil
	st.ShareHash = hash
	if strings.TrimSpace(spec.Account) == "" {
		st.State = catalogv1alpha1.PlexUserFailed
		return st, verdict{Reason: catalogv1alpha1.PlexUserReasonRefused, Message: "spec.account is empty"}
	}
	if spec.Home {
		return r.syncHome(ctx, w, u, st, prev)
	}
	tvu, inv := w.Match(spec.Account, prev.ID)
	switch {
	case tvu != nil:
		st.ID, st.Username, st.Title, st.Email, st.Thumb, st.Home = tvu.ID, tvu.Username, tvu.Title, tvu.Email, tvu.Thumb, tvu.Home
	case inv != nil:
		st.Username, st.Title, st.Email, st.Thumb, st.Home = inv.Username, inv.Title, inv.Email, inv.Thumb, inv.Home
	default:
		// Nobody plex.tv lists and no invite: the account would be invited
		// by that name. A managed member of the owner's Plex Home has a
		// name and no username, and an invite to "Nick" goes to whoever
		// holds that username at plex.tv.
		if m, several := w.MatchHome(spec.Account, 0); m != nil || several {
			st.State, st.Libraries, st.Observed, st.LastSeenAt = catalogv1alpha1.PlexUserFailed, nil, nil, nil
			return st, verdict{Reason: catalogv1alpha1.PlexUserReasonRefused, Message: fmt.Sprintf("the owner's Plex Home has a member named %q and nobody is invited by that name: a PlexUser with spec.home manages the member; nothing was sent to plex.tv", strings.TrimSpace(spec.Account))}
		}
	}
	srv := w.ShareOn(tvu)
	st.LastSeenAt = nil
	if srv != nil {
		st.LastSeenAt = epoch(srv.LastSeenAt)
	}

	// A member of the owner's Plex Home is managed when the spec says it
	// is one (spec.home), and not by an account that happens to be one:
	// such a share is never removed, and this one's would be.
	if (tvu != nil && tvu.Home) || (tvu == nil && inv != nil && inv.Home) {
		st.State, st.Libraries, st.Observed = catalogv1alpha1.PlexUserFailed, nil, nil
		return st, verdict{Reason: catalogv1alpha1.PlexUserReasonRefused, Message: "the account is a member of the owner's Plex Home: a PlexUser with spec.home manages it, and nothing about it is changed"}
	}

	if spec.Expires != nil && !spec.Expires.After(r.now()) {
		if err := r.remove(ctx, w, srv, inv); err != nil {
			return unavailable(prev, err)
		}
		st.State, st.Libraries, st.Observed, st.LastSeenAt = catalogv1alpha1.PlexUserExpired, nil, nil, nil
		return st, verdict{Reason: catalogv1alpha1.PlexUserReasonExpired, Message: "the share expired " + spec.Expires.UTC().Format(time.RFC3339) + " and is removed"}
	}

	ids, missing := w.Resolve(spec.Share.Libraries)
	if len(missing) > 0 {
		return st, libraryNotFound(w, missing)
	}
	want := settingsOf(spec.Share)
	// Every other person's rows are hidden from this share, and the
	// owner's from all of them (the recommender design, §5.10).
	var account int64
	if tvu != nil {
		account = tvu.ID
	}
	want, st.ExcludedLabels = withRowLabels(want, r.rowLabelsOf(ctx, w, u.Namespace).excludedFor(account, avoidsOf(u)))

	switch {
	case srv != nil && !srv.Pending:
		return r.syncShare(ctx, w, st, prev, gen, srv, ids, len(spec.Share.Libraries) == 0, want)
	case srv != nil || inv != nil:
		// A pending invite is not edited: the share is brought to the spec
		// once it is accepted.
		st.State, st.Libraries, st.Observed = catalogv1alpha1.PlexUserInvited, nil, nil
		if st.InvitedGeneration == 0 {
			st.InvitedGeneration = gen
			st.InvitedAt = invitedAt(inv, r.now())
		}
		return st, verdict{Reason: catalogv1alpha1.PlexUserReasonInvited, Message: "the invite is sent and not yet accepted"}
	}

	// No share and no invite.
	st.State, st.Libraries, st.Observed = "", nil, nil
	if st.InvitedGeneration == gen || prev.ObservedGeneration == gen && slices.Contains([]catalogv1alpha1.PlexUserState{
		catalogv1alpha1.PlexUserActive, catalogv1alpha1.PlexUserRemoved, catalogv1alpha1.PlexUserDeclined,
	}, prev.State) {
		switch prev.State {
		case catalogv1alpha1.PlexUserActive, catalogv1alpha1.PlexUserRemoved:
			st.State = catalogv1alpha1.PlexUserRemoved
			return st, verdict{Reason: catalogv1alpha1.PlexUserReasonRemoved, Message: "the share is gone from plex.tv (the user left, or it was removed in Plex Web); none is sent again until the spec changes"}
		case catalogv1alpha1.PlexUserFailed:
			st.State = catalogv1alpha1.PlexUserFailed
			msg := "plex.tv refused the invite"
			if c := syncedOf(prev.Conditions); c != nil && c.Message != "" {
				msg = c.Message
			}
			return st, verdict{Reason: catalogv1alpha1.PlexUserReasonRefused, Message: msg}
		}
		st.State = catalogv1alpha1.PlexUserDeclined
		return st, verdict{Reason: catalogv1alpha1.PlexUserReasonDeclined, Message: "the invite sent for this generation is gone without a share (declined, or cancelled in Plex Web); none is sent again until the spec changes"}
	}
	req := sharing.InviteRequest{SectionIDs: ids, Email: strings.TrimSpace(spec.Account), Settings: want}
	if tvu != nil {
		// A friend who has none of this server's: invited by id.
		req.UserID, req.Email = tvu.ID, ""
	}
	// The generation is recorded for an invite plex.tv refused too: it is
	// not asked again until the spec changes. A failure that says nothing
	// of the request (plex.tv down, a 429) is asked again at the next pass.
	err := r.TV.Invite(ctx, w.Server.MachineID, req)
	switch {
	case err == nil:
		now := metav1.NewTime(r.now().UTC())
		st.State, st.InvitedAt, st.InvitedGeneration = catalogv1alpha1.PlexUserInvited, &now, gen
		return st, verdict{Reason: catalogv1alpha1.PlexUserReasonInvited, Message: "invited " + spec.Account + " to " + w.Server.Name}
	case sharing.Refused(err):
		st.State, st.InvitedGeneration = catalogv1alpha1.PlexUserFailed, gen
		return st, verdict{Reason: catalogv1alpha1.PlexUserReasonRefused, Message: "plex.tv refused the invite: " + err.Error()}
	}
	return unavailable(prev, err)
}

// libraryNotFound is the verdict for a share that names a library the
// server has none of.
func libraryNotFound(w *sharing.World, missing []string) verdict {
	have := make([]string, 0, len(w.Catalog))
	for _, l := range w.Catalog {
		have = append(have, fmt.Sprintf("%q", l.Title))
	}
	return verdict{Reason: catalogv1alpha1.PlexUserReasonLibraryNotFound, Message: fmt.Sprintf("the server has no library titled %s (it has %s); nothing was sent to plex.tv", quoted(missing), strings.Join(have, ", "))}
}

// syncHome brings the share of a member of the owner's Plex Home to its
// spec (spec.home): the libraries, the features and the restrictions, with
// every other person's row labels excluded, as for anyone. What differs is
// what is never done. The member is found by the name the Home gives it
// (a managed member has no username) and is never invited: with no member
// of the name, or two, nothing is sent to plex.tv. Its share is never
// removed, so spec.expires is refused. A member that holds no share of the
// server is given one (shareHome): the Plex apps add a member to the Home
// with no library, and Plex Web makes the share in a request of its own,
// which it leaves out when no library is ticked (owner's talos,
// 2026-12-29: two members made the day before had none).
func (r *Reconciler) syncHome(ctx context.Context, w *sharing.World, u *catalogv1alpha1.PlexUser, st, prev catalogv1alpha1.PlexUserStatus) (catalogv1alpha1.PlexUserStatus, verdict) {
	spec := u.Spec
	name := strings.TrimSpace(spec.Account)
	refused := func(msg string) (catalogv1alpha1.PlexUserStatus, verdict) {
		st.State, st.Libraries, st.Observed = catalogv1alpha1.PlexUserFailed, nil, nil
		return st, verdict{Reason: catalogv1alpha1.PlexUserReasonRefused, Message: msg}
	}
	st.LastSeenAt = nil
	tvu, several := w.MatchHome(name, prev.ID)
	switch {
	case several:
		return refused(fmt.Sprintf("the owner's Plex Home has more than one member named %q; nothing about them is changed", name))
	case tvu == nil:
		return refused(fmt.Sprintf("the owner's Plex Home has no member named %q; a Home member is never invited, and nothing was sent to plex.tv", name))
	}
	st.ID, st.Username, st.Title, st.Email, st.Thumb, st.Home = tvu.ID, tvu.Username, tvu.Title, tvu.Email, tvu.Thumb, tvu.Home
	srv := w.ShareOn(tvu)
	if srv != nil {
		st.LastSeenAt = epoch(srv.LastSeenAt)
	}
	switch {
	case !tvu.Home:
		return refused(fmt.Sprintf("%s is not a member of the owner's Plex Home; nothing about it is changed", name))
	case spec.Expires != nil:
		return refused("spec.expires is set and a Home member's share is never removed: clear it; nothing about the member is changed")
	case srv != nil && srv.Pending:
		return refused(fmt.Sprintf("%s's share of %s is not accepted yet; nothing about it is changed", name, w.Server.Name))
	}
	ids, missing := w.Resolve(spec.Share.Libraries)
	if len(missing) > 0 {
		return st, libraryNotFound(w, missing)
	}
	all := len(spec.Share.Libraries) == 0
	var want sharing.Settings
	want, st.ExcludedLabels = withRowLabels(settingsOf(spec.Share), r.rowLabelsOf(ctx, w, u.Namespace).excludedFor(tvu.ID, avoidsOf(u)))
	if srv != nil {
		return r.syncShare(ctx, w, st, prev, u.Generation, srv, ids, all, want)
	}
	srv, st, v := r.shareHome(ctx, w, st, prev, u.Generation, tvu, ids, all, want)
	if srv == nil {
		return st, v
	}
	st, v = r.syncShare(ctx, w, st, prev, u.Generation, srv, ids, all, want)
	if v.Reason == catalogv1alpha1.PlexUserReasonSynced {
		v.Message = fmt.Sprintf("gave %s a share of %s", name, w.Server.Name)
	}
	return st, v
}

// shareHome gives a member of the owner's Plex Home that holds no share of
// the server one, by the member's id: the spec's libraries and settings,
// held at once, since a Home member accepts nothing. It answers the share
// made, for syncShare to read and judge, or nil with the status and the
// verdict the sync ends on.
//
// One is made once a generation (status.invitedGeneration), as an invite is
// sent: a share this generation's sync held and that is gone was taken
// away in Plex Web, and is not made again until the spec changes; nor is
// one plex.tv refused. A failure that says nothing of the request (plex.tv
// down, a 429) is asked again at the next pass.
func (r *Reconciler) shareHome(ctx context.Context, w *sharing.World, st, prev catalogv1alpha1.PlexUserStatus, gen int64,
	tvu *sharing.User, ids []int64, all bool, want sharing.Settings,
) (*sharing.UserServer, catalogv1alpha1.PlexUserStatus, verdict) {
	st.Libraries, st.Observed = nil, nil
	if prev.ObservedGeneration == gen {
		switch prev.State {
		case catalogv1alpha1.PlexUserActive, catalogv1alpha1.PlexUserRemoved:
			st.State = catalogv1alpha1.PlexUserRemoved
			return nil, st, verdict{Reason: catalogv1alpha1.PlexUserReasonRemoved, Message: "the share is gone from plex.tv (it was taken away in Plex Web); none is made again until the spec changes"}
		case catalogv1alpha1.PlexUserFailed:
			if prev.InvitedGeneration == gen {
				st.State = catalogv1alpha1.PlexUserFailed
				msg := "plex.tv refused the share"
				if c := syncedOf(prev.Conditions); c != nil && c.Reason == catalogv1alpha1.PlexUserReasonRefused && c.Message != "" {
					msg = c.Message
				}
				return nil, st, verdict{Reason: catalogv1alpha1.PlexUserReasonRefused, Message: msg}
			}
		}
	}
	made, err := r.TV.CreateShare(ctx, w.Server.MachineID, tvu.ID, ids, all, want)
	now := metav1.NewTime(r.now().UTC())
	switch {
	case err == nil:
		st.InvitedAt, st.InvitedGeneration = &now, gen
		logging.FromContext(ctx).InfoContext(ctx, "gave a Home member a share of the server", "account", tvu.ID, "share", made.ID, "everyLibrary", all)
		// The pass's snapshot was read before the share was made: the
		// member holds it for the rest of the pass, so the PlexSharing
		// does not count the member among those with none.
		tvu.Servers = append(tvu.Servers, sharing.UserServer{ID: made.ID, Name: w.Server.Name, MachineIdentifier: w.Server.MachineID, AllLibraries: all})
		return &tvu.Servers[len(tvu.Servers)-1], st, verdict{}
	case sharing.Refused(err):
		st.State, st.InvitedAt, st.InvitedGeneration = catalogv1alpha1.PlexUserFailed, &now, gen
		return nil, st, verdict{Reason: catalogv1alpha1.PlexUserReasonRefused, Message: "plex.tv refused the share: " + err.Error()}
	}
	st, v := unavailable(prev, err)
	return nil, st, v
}

// syncShare is an accepted share brought to the spec: its sections and its
// settings in one update of plex.tv's share (all: every library, those
// added later too), then the share read again, since plex.tv can keep less
// than it is asked -- Live TV for a friend outside the owner's Plex Home
// stays off. A share plex.tv kept other than the spec is not updated again
// while the spec's generation and the share stay as they were after the
// update and the update would be the one this process sent: no update is
// sent every pass for a setting plex.tv will not keep, and one is sent when
// what is asked changed with no new generation -- another person's row
// label to exclude (the recommender design, §5.10; talos, 2026-12-16: a
// share held for its Live TV since 2026-12-03 was never told of the label
// its status listed). The status alone cannot say what was asked, so a new
// process asks a held share once.
func (r *Reconciler) syncShare(ctx context.Context, w *sharing.World, st, prev catalogv1alpha1.PlexUserStatus, gen int64,
	srv *sharing.UserServer, ids []int64, all bool, want sharing.Settings,
) (catalogv1alpha1.PlexUserStatus, verdict) {
	sh, err := w.Share(ctx, srv.ID)
	if err != nil {
		return shareFailed(st, prev, err)
	}
	updated := false
	if !sameLibraries(sh, ids, all) || !sh.Settings.Equal(want) {
		a := ask{gen: gen, all: all, ids: ids, want: want}
		if obs := observedShare(sh); !askedBefore(prev, gen, obs) || !r.sent(srv.ID, a) {
			err := r.TV.UpdateShare(ctx, sh, ids, all, want)
			if err == nil || sharing.Refused(err) {
				r.remember(srv.ID, a)
			}
			if err != nil {
				return shareFailed(st, prev, err)
			}
			updated = true
			w.Forget(srv.ID)
			if sh, err = w.Share(ctx, srv.ID); err != nil {
				return shareFailed(st, prev, fmt.Errorf("read the share after updating it: %w", err))
			}
		}
	}
	obs := observedShare(sh)
	st.State = catalogv1alpha1.PlexUserActive
	st.Observed = &obs
	st.Libraries = userLibraries(w, sh.Sections, obs.Restrictions)

	var kept []string
	if !sameLibraries(sh, ids, all) {
		kept = append(kept, "the libraries")
	}
	kept = append(kept, sh.Settings.Differences(want)...)
	if len(kept) > 0 {
		msg := "plex.tv keeps " + strings.Join(kept, ", ") + " other than the spec states"
		if want.AllowTuners && !sh.Settings.AllowTuners && !sh.Home {
			msg += "; plex.tv gives Live TV to members of the owner's Plex Home alone"
		}
		msg += "; the share is not updated again until the spec or the share changes"
		return st, verdict{Reason: catalogv1alpha1.PlexUserReasonNotKept, Message: msg}
	}
	if updated {
		return st, verdict{Reason: catalogv1alpha1.PlexUserReasonSynced, Message: "brought plex.tv's share to the spec"}
	}
	return st, verdict{Reason: catalogv1alpha1.PlexUserReasonSynced, Message: "plex.tv holds the share the spec states"}
}

// observedShare is a share as the status lists it: its sections' titles and
// its settings.
func observedShare(sh *sharing.Share) catalogv1alpha1.PlexShare {
	titles := make([]string, 0, len(sh.Sections))
	for _, sec := range sh.Sections {
		titles = append(titles, sec.Title)
	}
	return shareOf(capped(titles, maxLibraries), sh.Settings)
}

// ask is one update of a share as plex.tv was asked it: the spec's
// generation, its sections and its settings, the row labels among them.
type ask struct {
	gen  int64
	all  bool
	ids  []int64
	want sharing.Settings
}

func (a ask) same(o ask) bool {
	return a.gen == o.gen && a.all == o.all && (a.all || sameIDs(a.ids, o.ids)) && a.want.Equal(o.want)
}

// sent is whether a is what this process last asked of the share.
func (r *Reconciler) sent(share int64, a ask) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	last, ok := r.asked[share]
	return ok && last.same(a)
}

// remember records a as what plex.tv was last asked of the share: an
// update it took or refused, not one that never reached it.
func (r *Reconciler) remember(share int64, a ask) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.asked == nil {
		r.asked = map[int64]ask{}
	}
	a.ids = slices.Clone(a.ids)
	r.asked[share] = a
}

// askedBefore is whether this generation's update was sent already and
// plex.tv kept the share as it holds it now: the last sync of the same
// generation ended NotKept (or Refused) over the same observed share.
func askedBefore(prev catalogv1alpha1.PlexUserStatus, gen int64, obs catalogv1alpha1.PlexShare) bool {
	c := syncedOf(prev.Conditions)
	if c == nil || c.ObservedGeneration != gen || prev.Observed == nil {
		return false
	}
	if c.Reason != catalogv1alpha1.PlexUserReasonNotKept && c.Reason != catalogv1alpha1.PlexUserReasonRefused {
		return false
	}
	return equality.Semantic.DeepEqual(*prev.Observed, obs)
}

// sameLibraries is whether a share holds the sections the spec names:
// every library (all) or exactly ids.
func sameLibraries(sh *sharing.Share, ids []int64, all bool) bool {
	if all {
		return sh.AllLibraries
	}
	return !sh.AllLibraries && sameIDs(sh.SectionIDs(), ids)
}

// remove ends a share or cancels an invite, whichever the account has; a
// 404 is done.
func (r *Reconciler) remove(ctx context.Context, w *sharing.World, srv *sharing.UserServer, inv *sharing.Invite) error {
	if srv != nil {
		if err := r.TV.RemoveShare(ctx, w.Server.MachineID, srv.ID); err != nil && !errors.Is(err, sharing.ErrNotFound) {
			return err
		}
	}
	if inv != nil {
		if err := r.TV.CancelInvite(ctx, *inv); err != nil && !errors.Is(err, sharing.ErrNotFound) {
			return err
		}
	}
	return nil
}

// removeUser is a deleted PlexUser's share removed, or its invite
// cancelled. Its error keeps the finalizer.
func (r *Reconciler) removeUser(ctx context.Context, w *sharing.World, u *catalogv1alpha1.PlexUser) error {
	if u.Spec.Home {
		return nil // a Home member's share is never removed
	}
	tvu, inv := w.Match(u.Spec.Account, u.Status.ID)
	if tvu != nil && tvu.Home {
		return nil // never touched
	}
	return r.remove(ctx, w, w.ShareOn(tvu), inv)
}

// syncSharing is a PlexSharing's new status: the server, its owner, the
// library catalog and the shares no PlexUser declares. claimed are the
// plex.tv users and invites a PlexUser accounts for.
func (r *Reconciler) syncSharing(ctx context.Context, w *sharing.World, ps *catalogv1alpha1.PlexSharing, claimed claims) (catalogv1alpha1.PlexSharingStatus, verdict) {
	prev := ps.DeepCopy().Status
	st := prev
	st.ObservedGeneration = ps.Generation
	owner, err := r.TV.Owner(ctx)
	if err != nil || owner.ID == 0 {
		// The owner's name is a label and the id only identifies the owner
		// at sign-in: neither fails the pass.
		owner = sharing.OwnerAccount{ID: prev.OwnerID, Username: prev.Owner, Title: prev.OwnerTitle, Thumb: prev.OwnerThumb}
	}
	libs := make([]catalogv1alpha1.PlexSharedLibrary, 0, len(w.Catalog))
	for _, l := range w.Catalog {
		libs = append(libs, catalogv1alpha1.PlexSharedLibrary{
			Key: l.Key, ID: l.ID, Title: l.Title, Type: l.Type,
			Ratings: capped(l.Ratings, maxRatings), Labels: capped(l.Labels, maxLabels),
		})
	}
	var unmanaged []catalogv1alpha1.PlexUnmanagedUser
	unshared := 0
	for i := range w.Users {
		u := &w.Users[i]
		srv := w.ShareOn(u)
		if srv == nil && u.Home {
			// A member of the owner's Plex Home with no share of the
			// server: the Plex apps show it no library, and nothing else
			// plex.tv answers names it.
			unshared++
			if !claimed.users[u.ID] {
				unmanaged = append(unmanaged, catalogv1alpha1.PlexUnmanagedUser{ID: u.ID, Username: u.Username, Title: u.Title, Email: u.Email, Thumb: u.Thumb, Home: true, State: catalogv1alpha1.PlexUserUnshared})
			}
			continue
		}
		if srv == nil || claimed.users[u.ID] {
			continue
		}
		row := catalogv1alpha1.PlexUnmanagedUser{ID: u.ID, Username: u.Username, Title: u.Title, Email: u.Email, Thumb: u.Thumb, Home: u.Home, State: catalogv1alpha1.PlexUserInvited}
		var titles []string
		if !srv.Pending {
			row.State = catalogv1alpha1.PlexUserActive
			sh, err := w.Share(ctx, srv.ID)
			if err != nil && !errors.Is(err, sharing.ErrNotFound) {
				return prev, verdict{Reason: catalogv1alpha1.PlexUserReasonPlexUnavailable, Message: err.Error()}
			}
			if sh != nil {
				row.Share = observedShare(sh)
				unmanaged = append(unmanaged, row)
				continue
			}
		}
		row.Share = shareOf(capped(titles, maxLibraries), sharing.SettingsOf(*u))
		unmanaged = append(unmanaged, row)
	}
	for _, inv := range w.Invites {
		if claimed.invites[inv.ID] {
			continue
		}
		unmanaged = append(unmanaged, catalogv1alpha1.PlexUnmanagedUser{
			ID: inv.ID, Username: inv.Username, Title: inv.Title, Email: inv.Email, Thumb: inv.Thumb, Home: inv.Home, State: catalogv1alpha1.PlexUserInvited,
		})
	}
	slices.SortFunc(unmanaged, func(a, b catalogv1alpha1.PlexUnmanagedUser) int {
		// A managed member of the Home has a title and nothing else.
		return cmp.Or(strings.Compare(strings.ToLower(cmp.Or(a.Username, a.Email, a.Title)), strings.ToLower(cmp.Or(b.Username, b.Email, b.Title))), cmp.Compare(a.ID, b.ID))
	})
	st.Server = &catalogv1alpha1.PlexServerIdentity{Name: w.Server.Name, MachineIdentifier: w.Server.MachineID}
	st.Owner, st.OwnerID = owner.Username, owner.ID
	st.OwnerTitle, st.OwnerThumb = owner.Title, owner.Thumb
	st.Libraries = capped(libs, maxLibraries)
	st.Unmanaged = capped(unmanaged, maxUnmanaged)
	msg := fmt.Sprintf("read %d libraries, %d users and %d pending invites of %q", len(libs), len(w.Users)-unshared, len(w.Invites), w.Server.Name)
	if unshared > 0 {
		msg += fmt.Sprintf("; %d of the owner's Plex Home hold no share of it", unshared)
	}
	return st, verdict{Reason: catalogv1alpha1.PlexUserReasonSynced, Message: msg}
}

// claims are the plex.tv users and pending invites the PlexUsers account
// for -- one being deleted too -- so that the rest are unmanaged.
type claims struct {
	users   map[int64]bool
	invites map[int64]bool
}

func claimedBy(w *sharing.World, users []catalogv1alpha1.PlexUser) claims {
	c := claims{users: map[int64]bool{}, invites: map[int64]bool{}}
	for i := range users {
		if users[i].Spec.Home {
			if u, _ := w.MatchHome(users[i].Spec.Account, users[i].Status.ID); u != nil {
				c.users[u.ID] = true
			}
			continue
		}
		u, inv := w.Match(users[i].Spec.Account, users[i].Status.ID)
		if u != nil {
			c.users[u.ID] = true
		}
		if inv != nil {
			c.invites[inv.ID] = true
		}
	}
	return c
}

func invitedAt(inv *sharing.Invite, now time.Time) *metav1.Time {
	if inv != nil {
		if t := epoch(inv.CreatedAt); t != nil {
			return t
		}
	}
	t := metav1.NewTime(now.UTC())
	return &t
}

func syncedOf(conds []metav1.Condition) *metav1.Condition {
	for i := range conds {
		if conds[i].Type == catalogv1alpha1.PlexUserConditionSynced {
			return &conds[i]
		}
	}
	return nil
}

// condition is the Synced condition, its transition time kept while its
// status stays.
func condition(prev *metav1.Condition, v verdict, gen int64, now time.Time) metav1.Condition {
	status := metav1.ConditionFalse
	if healthy(v.Reason) {
		status = metav1.ConditionTrue
	}
	since := metav1.NewTime(now.UTC())
	if prev != nil && prev.Status == status && !prev.LastTransitionTime.IsZero() {
		since = prev.LastTransitionTime
	}
	msg := v.Message
	if len(msg) > maxConditionMessage {
		msg = msg[:maxConditionMessage]
	}
	return metav1.Condition{Type: catalogv1alpha1.PlexUserConditionSynced, Status: status, Reason: v.Reason, Message: msg, LastTransitionTime: since, ObservedGeneration: gen}
}

func sameIDs(a, b []int64) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

func quoted(ss []string) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(q, ", ")
}
