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

package ui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/a-h/templ"
	"golang.org/x/time/rate"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

// The Users page's handlers (docs/superpowers/specs/2026-12-02-plex-users-design.md):
// the list, the user, invite and defaults editors (pages, saved by a form
// post), the share section's redraw, and the public join page. Reads and
// writes are the data service's (ui/actions for the writes); a user's and
// the sharing's state are the manager's.

const dateLayout = "2006-01-02"

// The conditions the manager reports a user's and the sharing's sync by.
const (
	plexUserSynced    = "Synced"
	plexSharingSynced = "Synced"
)

func (s *Server) plexUsers(ctx context.Context) ([]*pb.PlexUser, error) {
	if s.opts.Data == nil {
		return nil, nil
	}
	var out []*pb.PlexUser
	req := &pb.ListPlexUsersRequest{PageSize: listPage}
	for {
		page, err := s.opts.Data.PlexUsers.ListPlexUsers(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("list Plex users: %w", err)
		}
		out = append(out, page.GetPlexUsers()...)
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			return out, nil
		}
	}
}

func (s *Server) plexInvites(ctx context.Context) ([]*pb.PlexInvite, error) {
	if s.opts.Data == nil {
		return nil, nil
	}
	var out []*pb.PlexInvite
	req := &pb.ListPlexInvitesRequest{PageSize: listPage}
	for {
		page, err := s.opts.Data.PlexInvites.ListPlexInvites(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("list Plex invites: %w", err)
		}
		out = append(out, page.GetPlexInvites()...)
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			return out, nil
		}
	}
}

// plexSharing is the PlexSharing: the one named actions.PlexSharingName,
// else the first; nil when there is none.
func (s *Server) plexSharing(ctx context.Context) (*pb.PlexSharing, error) {
	if s.opts.Data == nil {
		return nil, nil
	}
	list, err := s.opts.Data.PlexSharings.ListPlexSharings(ctx, &pb.ListPlexSharingsRequest{PageSize: listPage})
	if err != nil {
		return nil, fmt.Errorf("list Plex sharing: %w", err)
	}
	all := list.GetPlexSharings()
	if len(all) == 0 {
		return nil, nil
	}
	for _, ps := range all {
		if ps.GetId() == actions.PlexSharingName {
			return ps, nil
		}
	}
	return all[0], nil
}

// catalogOf is the sharing's library catalog for the editors.
func catalogOf(ps *pb.PlexSharing) []views.CatalogLibrary {
	libs := ps.GetState().GetLibraries()
	if len(libs) == 0 {
		return nil
	}
	out := make([]views.CatalogLibrary, 0, len(libs))
	for _, l := range libs {
		out = append(out, views.CatalogLibrary{Title: l.GetTitle(), Type: l.GetType(), Ratings: l.GetRatings(), Labels: l.GetLabels()})
	}
	return out
}

// inviteUses counts each invite's users: the users that name it.
func inviteUses(users []*pb.PlexUser) map[string]int {
	uses := map[string]int{}
	for _, u := range users {
		if name := u.GetInvite(); name != "" {
			uses[name]++
		}
	}
	return uses
}

// inviteState is an invite's state at now with uses users: Expired past
// its expiry, UsedUp at its most uses, else Active.
func inviteState(inv *pb.PlexInvite, now time.Time, uses int) string {
	switch {
	case inv.GetExpires() != nil && !now.Before(inv.GetExpires().AsTime()):
		return views.InviteExpired
	case inv.GetMaxUses() > 0 && uses >= int(inv.GetMaxUses()):
		return views.InviteUsedUp
	}
	return views.InviteActive
}

// requestBase is the ui's address as the browser reached it, for the
// invite links the page shows.
func requestBase(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if p := r.Header.Get("X-Forwarded-Proto"); p == "https" || p == "http" {
		scheme = p
	}
	return scheme + "://" + r.Host
}

func dateOf(t *timestamppb.Timestamp) string {
	if t == nil {
		return ""
	}
	return t.AsTime().UTC().Format(dateLayout)
}

func (s *Server) usersPage(r *http.Request) views.UsersPage {
	ctx := r.Context()
	log := logging.FromContext(ctx)
	ps, err := s.plexSharing(ctx)
	if err != nil {
		log.Error("read Plex sharing", "err", err)
	}
	users, err := s.plexUsers(ctx)
	if err != nil {
		log.Error("list Plex users", "err", err)
	}
	invites, err := s.plexInvites(ctx)
	if err != nil {
		log.Error("list Plex invites", "err", err)
	}
	p := views.UsersPage{SharingMissing: ps == nil}
	if ps != nil {
		st := ps.GetState()
		p.Server = st.GetServer().GetName()
		if c := conditionOf(st.GetConditions(), plexSharingSynced); c != nil {
			p.Synced, p.SyncReason, p.SyncMessage = c.GetStatus() == pb.ConditionStatus_CONDITION_STATUS_TRUE, c.GetReason(), c.GetMessage()
		}
		if at := st.GetLastSyncedAt(); at != nil {
			p.LastSynced = at.AsTime().UTC().Format("2006-01-02 15:04 UTC")
		}
		if st.GetOwnerId() != 0 {
			// The owner is known: the managed members of the owner's Plex
			// Home are listed under the owner's row.
			p.Owner = &views.OwnerRow{
				Display: cmp.Or(st.GetOwnerTitle(), st.GetOwner()), Account: st.GetOwner(),
				Thumb: s.searchArt.URL(st.GetOwnerThumb()),
			}
		}
		for _, u := range st.GetUnmanaged() {
			row := unmanagedRow(u)
			row.Thumb = s.searchArt.URL(u.GetThumb())
			if row.Managed && p.Owner != nil {
				row.Nested = true
				p.Owner.Undeclared = append(p.Owner.Undeclared, row)
				continue
			}
			p.Unmanaged = append(p.Unmanaged, row)
		}
	}
	for _, u := range users {
		row := userRow(s.opts.Namespace, u)
		row.Thumb = s.searchArt.URL(u.GetState().GetThumb())
		if row.Managed && p.Owner != nil {
			row.Nested = true
			p.Owner.Members = append(p.Owner.Members, row)
			continue
		}
		p.Users = append(p.Users, row)
	}
	byName := func(a, b views.UserRow) int {
		return strings.Compare(strings.ToLower(a.Display), strings.ToLower(b.Display))
	}
	slices.SortFunc(p.Users, byName)
	if p.Owner != nil {
		slices.SortFunc(p.Owner.Members, byName)
	}
	uses := inviteUses(users)
	base := requestBase(r)
	now := s.clock()
	for _, inv := range invites {
		row := views.InviteRow{
			Namespace: s.opts.Namespace, Name: inv.GetId(), Code: inv.GetCode(),
			Link:      base + "/join/" + inv.GetCode(),
			Libraries: inv.GetShare().GetLibraries(), Features: views.ShareFeatures(inv.GetShare()),
			Restrictions: views.ShareRestrictions(inv.GetShare()),
			Uses:         uses[inv.GetId()], MaxUses: inv.GetMaxUses(),
			Expires: dateOf(inv.GetExpires()),
			State:   inviteState(inv, now, uses[inv.GetId()]),
		}
		if d := inv.GetAccessDuration().AsDuration(); d > 0 {
			row.AccessFor = daysWord(int(d / (24 * time.Hour)))
		}
		p.Invites = append(p.Invites, row)
	}
	slices.SortFunc(p.Invites, func(a, b views.InviteRow) int { return strings.Compare(a.Code, b.Code) })
	return p
}

func daysWord(n int) string {
	if n == 1 {
		return "1 day"
	}
	return strconv.Itoa(n) + " days"
}

func (s *Server) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// userRow is a PlexUser's row: the account as plex.tv knows it once
// the manager has read it, the state, and the libraries with the ratings
// the user sees in each.
func userRow(namespace string, u *pb.PlexUser) views.UserRow {
	st := u.GetState()
	row := views.UserRow{
		Namespace: namespace, Name: u.GetId(), Account: u.GetAccount(),
		Display: u.GetAccount(), Email: st.GetEmail(),
		State:        st.GetState(),
		AllLibraries: len(u.GetShare().GetLibraries()) == 0,
		Features:     views.ShareFeatures(u.GetShare()),
		Restrictions: views.ShareRestrictions(u.GetShare()),
		Expires:      dateOf(u.GetExpires()),
		LastSeen:     dateOf(st.GetLastSeenAt()),
		Invite:       u.GetInvite(),
		Managed:      managedMember(st.GetId(), st.GetHome(), st.GetUsername(), st.GetEmail()),
	}
	switch {
	case st.GetTitle() != "":
		row.Display = st.GetTitle()
	case st.GetUsername() != "":
		row.Display = st.GetUsername()
	}
	if row.State == "" || st.GetObservedGeneration() < u.GetGeneration() {
		row.State = "Pending"
	}
	if c := conditionOf(st.GetConditions(), plexUserSynced); c != nil && c.GetStatus() != pb.ConditionStatus_CONDITION_STATUS_TRUE {
		row.Reason, row.Message = c.GetReason(), c.GetMessage()
	}
	if libs := st.GetLibraries(); len(libs) > 0 {
		for _, l := range libs {
			row.Libraries = append(row.Libraries, views.UserLibrary{Title: l.GetTitle(), Type: l.GetType(), Ratings: l.GetRatings(), RatingsKnown: true})
		}
	} else {
		for _, t := range u.GetShare().GetLibraries() {
			row.Libraries = append(row.Libraries, views.UserLibrary{Title: t})
		}
	}
	return row
}

// managedMember is whether an account plex.tv reported is a managed member
// of the owner's Plex Home: a member with no username and no email, one
// the owner made, which has no sign-in of its own (the data service's
// ManagedMember, which holds a profile image's upload to the same).
func managedMember(id int64, home bool, username, email string) bool {
	return id != 0 && home && username == "" && email == ""
}

func unmanagedRow(u *pb.PlexUnmanagedUser) views.UnmanagedRow {
	row := views.UnmanagedRow{
		Display: u.GetTitle(), Account: u.GetUsername(), Email: u.GetEmail(), State: u.GetState(), Home: u.GetHome(),
		Libraries: u.GetShare().GetLibraries(), Features: views.ShareFeatures(u.GetShare()),
		Managed: managedMember(u.GetId(), u.GetHome(), u.GetUsername(), u.GetEmail()),
	}
	if row.Account == "" {
		row.Account = u.GetEmail()
	}
	if row.Home {
		// A managed Home member has no username: the Home's name for it is
		// the account.
		row.Account = u.GetTitle()
	}
	if row.Display == "" {
		row.Display = row.Account
	}
	return row
}

func (s *Server) renderUsers(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := c.Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render a Users page", "err", err)
	}
}

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.Users(s.usersPage(r)).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the Users page", "err", err)
	}
}

func (s *Server) handleSharingSetup(w http.ResponseWriter, r *http.Request) {
	if err := s.opts.Actions.EnsurePlexSharing(r.Context()); err != nil {
		s.finish(w, r, err, "", false)
		return
	}
	http.Redirect(w, r, views.UsersPath, http.StatusSeeOther)
}

// shareEditor is the share section for share, with the catalog.
func shareEditor(ps *pb.PlexSharing, share *pb.PlexShare) views.ShareEditor {
	if share == nil {
		share = &pb.PlexShare{}
	}
	return views.ShareEditor{Catalog: catalogOf(ps), Share: share, All: len(share.GetLibraries()) == 0}
}

// cloneShare is a copy of share to edit; an empty share for none.
func cloneShare(share *pb.PlexShare) *pb.PlexShare {
	if share == nil {
		return &pb.PlexShare{}
	}
	return proto.Clone(share).(*pb.PlexShare)
}

func (s *Server) defaultShare(ctx context.Context) (*pb.PlexSharing, *pb.PlexShare) {
	ps, err := s.plexSharing(ctx)
	if err != nil {
		logging.FromContext(ctx).Error("read Plex sharing", "err", err)
	}
	return ps, cloneShare(ps.GetDefaults())
}

func (s *Server) handleUserNew(w http.ResponseWriter, r *http.Request) {
	ps, share := s.defaultShare(r.Context())
	e := views.UserEditor{Share: shareEditor(ps, share)}
	// Manage, from the Other Plex users list: the account and the share
	// Plex already holds, so saving changes nothing in Plex.
	if adopt := r.URL.Query().Get("adopt"); adopt != "" && ps != nil {
		for _, u := range ps.GetState().GetUnmanaged() {
			home := r.URL.Query().Get("home") == "1" && u.GetHome()
			if home && strings.EqualFold(u.GetTitle(), adopt) ||
				!home && (strings.EqualFold(u.GetUsername(), adopt) || strings.EqualFold(u.GetEmail(), adopt)) {
				e.Account, e.Home = adopt, home
				// A Home member with no share has none to start from: it
				// is given the defaults a new user starts with.
				if !unmanagedRow(u).Unshared() {
					e.Share = shareEditor(ps, cloneShare(u.GetShare()))
				}
				break
			}
		}
	}
	s.renderUsers(w, r, http.StatusOK, views.UserEditorPage(e))
}

func (s *Server) handleUserCreate(w http.ResponseWriter, r *http.Request) {
	e, u, err := s.userForm(r)
	if err == nil {
		_, err = s.opts.Actions.CreatePlexUser(r.Context(), u)
		if errors.Is(err, actions.ErrConflict) {
			err = fmt.Errorf("%s is a user already: edit that user instead", u.GetAccount())
		}
	}
	if err != nil {
		e.Error = err.Error()
		s.renderUsers(w, r, http.StatusBadRequest, views.UserEditorPage(e))
		return
	}
	http.Redirect(w, r, views.UsersPath, http.StatusSeeOther)
}

// handleManagedUserNew is Add Managed User (the owner, 2026-12-30: "We
// should be able to add managed users from this page"): a member of the
// owner's Plex Home with no Plex account of its own, made on plex.tv and
// declared here in one save. It starts from the share a new user starts
// with.
func (s *Server) handleManagedUserNew(w http.ResponseWriter, r *http.Request) {
	ps, share := s.defaultShare(r.Context())
	e := views.UserEditor{Managed: true, Home: true, Restriction: views.RestrictionNone, Share: shareEditor(ps, share)}
	s.renderUsers(w, r, http.StatusOK, views.UserEditorPage(e))
}

// restrictionProfile is the restriction profile a form's choice names to
// plex.tv: none for None, as Plex Web sends none.
func restrictionProfile(choice string) (string, error) {
	if choice == "" || choice == views.RestrictionNone {
		return "", nil
	}
	for _, c := range views.RestrictionProfileChoices {
		if c.Key == choice {
			return choice, nil
		}
	}
	return "", errors.New("the restriction profile is none Plex has")
}

// handleManagedUserCreate makes the member, then declares it. Everything
// that can be refused without plex.tv is checked first, the PlexUser's own
// name being free among them: once plex.tv has made the member nothing
// here takes it back, and a second member of the name is a second profile
// in every Plex app. The manager refuses a name the Home already has. A
// member made whose PlexUser was then not saved is in the list under the
// owner, where Give Access declares it, and the page says so.
func (s *Server) handleManagedUserCreate(w http.ResponseWriter, r *http.Request) {
	e, u, err := s.userForm(r)
	e.Managed, e.Home, e.Admin, e.Invite, e.Expires = true, true, false, "", ""
	e.Restriction = r.PostForm.Get("restriction")
	if u != nil {
		u.Home, u.Admin, u.Invite, u.Expires = true, false, "", nil
	}
	if err == nil {
		err = actions.ValidPlexUserAccount(e.Account, true)
	}
	var profile string
	if err == nil {
		profile, err = restrictionProfile(e.Restriction)
	}
	if err == nil && profile != "" && u.GetShare().GetRestrictions() != nil {
		// plex.tv derives a profiled member's filters from the profile and
		// keeps no edit of them: such a PlexUser would read NotKept for good.
		err = errors.New("under a restriction profile Plex sets the restrictions itself and keeps none from here: clear Restrictions, or choose None and set the ratings by hand")
	}
	if err == nil {
		err = s.plexUserFree(r.Context(), e.Account)
	}
	made := false
	if err == nil {
		err = s.opts.Actions.CreatePlexHomeMember(r.Context(), e.Account, profile)
		switch {
		case errors.Is(err, actions.ErrConflict):
			err = fmt.Errorf("your Plex Home already has a member named %s: give them access from the Users list instead", e.Account)
		case err == nil:
			made = true
		}
	}
	if err == nil {
		if _, err = s.opts.Actions.CreatePlexUser(r.Context(), u); err != nil {
			err = fmt.Errorf("%s is in your Plex Home now, but their libraries were not saved: %w. They are in the Users list under your account, where Give Access finishes this", e.Account, err)
		}
	}
	if err != nil {
		e.Error = err.Error()
		status := http.StatusBadRequest
		if made {
			// Not the form's fault: the member stands, and a second save
			// would be refused for its name.
			status = http.StatusBadGateway
		}
		s.renderUsers(w, r, status, views.UserEditorPage(e))
		return
	}
	http.Redirect(w, r, views.UsersPath, http.StatusSeeOther)
}

// plexUserFree refuses an account a PlexUser already declares: the name a
// new PlexUser of it would take is taken.
func (s *Server) plexUserFree(ctx context.Context, account string) error {
	if s.opts.Data == nil {
		return nil
	}
	_, err := s.opts.Data.PlexUsers.GetPlexUser(ctx, &pb.GetPlexUserRequest{Id: actions.PlexUserName(account)})
	switch {
	case err == nil:
		return fmt.Errorf("%s is a user already: edit that user instead", account)
	case status.Code(err) == codes.NotFound:
		return nil
	}
	return err
}

func (s *Server) handleUserEdit(w http.ResponseWriter, r *http.Request) {
	if s.opts.Data == nil || r.PathValue("namespace") != s.opts.Namespace {
		notFound(w, r)
		return
	}
	u, err := s.opts.Data.PlexUsers.GetPlexUser(r.Context(), &pb.GetPlexUserRequest{Id: r.PathValue("name")})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			notFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ps, _ := s.defaultShare(r.Context())
	e := views.UserEditor{
		Namespace: s.opts.Namespace, Name: u.GetId(), Generation: u.GetGeneration(),
		Account: u.GetAccount(), Display: userRow(s.opts.Namespace, u).Display, Invite: u.GetInvite(), Expires: dateOf(u.GetExpires()),
		Admin: u.GetAdmin(), Home: u.GetHome(), Share: shareEditor(ps, cloneShare(u.GetShare())),
		Profile: profileToForm(u.GetProfile()),
	}
	s.renderUsers(w, r, http.StatusOK, views.UserEditorPage(e))
}

func (s *Server) handleUserUpdate(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	e, u, err := s.userForm(r)
	e.Namespace, e.Name = ns, name
	if err == nil {
		err = s.opts.Actions.UpdatePlexUser(r.Context(), name, e.Generation, u)
		err = editedMeanwhile(err, "user")
	}
	if err != nil {
		e.Error = err.Error()
		s.renderUsers(w, r, http.StatusBadRequest, views.UserEditorPage(e))
		return
	}
	http.Redirect(w, r, views.UsersPath, http.StatusSeeOther)
}

func (s *Server) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	err := s.opts.Actions.DeletePlexUser(r.Context(), r.PathValue("name"))
	s.finish(w, r, err, "User removed", true)
}

// editedMeanwhile names a refused generation hold for what it is.
func editedMeanwhile(err error, what string) error {
	if errors.Is(err, actions.ErrConflict) {
		return fmt.Errorf("the %s was edited since this editor opened it: reload it and edit again", what)
	}
	return err
}

// userForm reads the user editor's post: the editor to redraw and the
// user to save.
func (s *Server) userForm(r *http.Request) (views.UserEditor, *pb.PlexUser, error) {
	if err := r.ParseForm(); err != nil {
		return views.UserEditor{}, nil, err
	}
	f := r.PostForm
	ps, _ := s.defaultShare(r.Context())
	share, se, err := shareFromForm(f, catalogOf(ps), true)
	e := views.UserEditor{
		Generation: formGeneration(f), Account: strings.TrimSpace(f.Get("account")),
		Invite: f.Get("invite"), Expires: f.Get("expires"), Admin: f.Get("admin") == "1", Home: f.Get("home") == "1", Share: se,
	}
	u := &pb.PlexUser{Account: e.Account, Share: share, Invite: e.Invite, Admin: e.Admin, Home: e.Home}
	var perr error
	e.Profile, u.Profile, perr = profileFromForm(f)
	err = errors.Join(err, perr)
	if err == nil {
		err = actions.ValidPlexUserAccount(e.Account, e.Home)
	}
	if err == nil {
		u.Expires, err = endOfDay(e.Expires)
	}
	return e, u, err
}

// The limits of a profile's fields (api PlexPersonProfile): checked here so
// a refusal names the field, never the value a person typed.
const (
	profileMaxSex     = 64
	profileMaxRegion  = 128
	profileMaxPolitic = 128
	profileMaxTopics  = 32
	profileMaxTopic   = 64
	profileMaxNotes   = 1000
)

// profileToForm is a profile's fields as the form holds them.
func profileToForm(p *pb.PlexPersonProfile) views.ProfileForm {
	f := views.ProfileForm{
		Sex: p.GetSex(), Region: p.GetRegion(), Politics: p.GetPolitics(), Notes: p.GetNotes(),
		Likes: strings.Join(p.GetLikes(), "\n"), Avoids: strings.Join(p.GetAvoids(), "\n"),
	}
	if p.GetBirthYear() != 0 {
		f.BirthYear = strconv.Itoa(int(p.GetBirthYear()))
	}
	return f
}

// profileFromForm reads the profile section (profile.*) of a posted form:
// the fields as typed, for the redraw of a refused save, and the profile
// they make, nil when every one is empty (a save of that clears it). An
// error names a field and its limit, never a value.
func profileFromForm(f url.Values) (views.ProfileForm, *pb.PlexPersonProfile, error) {
	form := views.ProfileForm{
		BirthYear: strings.TrimSpace(f.Get("profile.birthYear")), Sex: strings.TrimSpace(f.Get("profile.sex")),
		Region: strings.TrimSpace(f.Get("profile.region")), Politics: strings.TrimSpace(f.Get("profile.politics")),
		Likes: f.Get("profile.likes"), Avoids: f.Get("profile.avoids"), Notes: strings.TrimSpace(f.Get("profile.notes")),
	}
	p := &pb.PlexPersonProfile{Sex: form.Sex, Region: form.Region, Politics: form.Politics, Notes: form.Notes}
	var errs []error
	if form.BirthYear != "" {
		n, err := strconv.Atoi(form.BirthYear)
		if err != nil || n < 1900 || n > 2100 {
			errs = append(errs, errors.New("the birth year is a whole year from 1900 to 2100"))
		}
		p.BirthYear = int32(n)
	}
	for _, c := range []struct {
		label string
		got   string
		max   int
	}{{"Sex", form.Sex, profileMaxSex}, {"Region", form.Region, profileMaxRegion}, {"Politics", form.Politics, profileMaxPolitic}, {"Notes", form.Notes, profileMaxNotes}} {
		if utf8.RuneCountInString(c.got) > c.max {
			errs = append(errs, fmt.Errorf("%s is at most %d characters", strings.ToLower(c.label), c.max))
		}
	}
	for _, t := range []struct {
		label string
		raw   string
		into  *[]string
	}{{"Likes", form.Likes, &p.Likes}, {"Avoids", form.Avoids, &p.Avoids}} {
		*t.into = formTopics(t.raw)
		if len(*t.into) > profileMaxTopics {
			errs = append(errs, fmt.Errorf("%s are at most %d topics", strings.ToLower(t.label), profileMaxTopics))
		}
		for _, topic := range *t.into {
			if !validProfileTopic(topic) {
				errs = append(errs, fmt.Errorf("a topic in %s is a word or phrase of up to %d characters with a letter or digit in it, and no | or =", strings.ToLower(t.label), profileMaxTopic))
				break
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return form, p, err
	}
	if proto.Equal(p, &pb.PlexPersonProfile{}) {
		return form, nil, nil
	}
	return form, p, nil
}

// validProfileTopic is a topic the CRD takes: up to 64 characters, a letter
// or digit among them, none of | = (a comma parts two topics, so none is
// left).
func validProfileTopic(t string) bool {
	return utf8.RuneCountInString(t) <= profileMaxTopic && !strings.ContainsAny(t, "|=,") &&
		strings.IndexFunc(t, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) >= 0
}

// handleOwnerProfile is the editor of the server owner's profile
// (PlexSharing spec.ownerProfile), once the manager has read who the owner
// is.
func (s *Server) handleOwnerProfile(w http.ResponseWriter, r *http.Request) {
	ps, err := s.plexSharing(r.Context())
	if err != nil {
		logging.FromContext(r.Context()).ErrorContext(r.Context(), "read Plex sharing", "err", err)
	}
	if ps == nil || ps.GetState().GetOwnerId() == 0 {
		notFound(w, r)
		return
	}
	e := views.OwnerProfileEditor{
		Namespace: s.opts.Namespace, Name: ps.GetId(), Generation: ps.GetGeneration(),
		Display: ownerDisplay(ps), Profile: profileToForm(ps.GetOwnerProfile()),
	}
	s.renderUsers(w, r, http.StatusOK, views.OwnerProfileEditorPage(e))
}

// ownerDisplay is the owner's name as the Users list shows it.
func ownerDisplay(ps *pb.PlexSharing) string {
	return cmp.Or(ps.GetState().GetOwnerTitle(), ps.GetState().GetOwner())
}

// handleOwnerProfileSave saves the owner's profile alone.
func (s *Server) handleOwnerProfileSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ps, err := s.plexSharing(r.Context())
	if err != nil {
		logging.FromContext(r.Context()).ErrorContext(r.Context(), "read Plex sharing", "err", err)
	}
	if ps == nil || ps.GetState().GetOwnerId() == 0 {
		notFound(w, r)
		return
	}
	e := views.OwnerProfileEditor{Namespace: s.opts.Namespace, Name: ps.GetId(), Generation: formGeneration(r.PostForm), Display: ownerDisplay(ps)}
	var profile *pb.PlexPersonProfile
	e.Profile, profile, err = profileFromForm(r.PostForm)
	if err == nil {
		err = s.opts.Actions.UpdatePlexOwnerProfile(r.Context(), ps.GetId(), e.Generation, profile)
		err = editedMeanwhile(err, "profile")
	}
	if err != nil {
		e.Error = err.Error()
		s.renderUsers(w, r, http.StatusBadRequest, views.OwnerProfileEditorPage(e))
		return
	}
	http.Redirect(w, r, views.UsersPath, http.StatusSeeOther)
}

// endOfDay is the last second of a yyyy-mm-dd date, in UTC; nil for "".
func endOfDay(v string) (*timestamppb.Timestamp, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	d, err := time.Parse(dateLayout, v)
	if err != nil {
		return nil, fmt.Errorf("%q is not a date (yyyy-mm-dd)", v)
	}
	return timestamppb.New(d.Add(24*time.Hour - time.Second)), nil
}

// shareFromForm reads a share section's fields (share.*). The editor it
// returns redraws the section as posted; strict refuses what a save may
// not hold (no library ticked, a separator in a value), which a redraw
// lets pass.
func shareFromForm(f url.Values, catalog []views.CatalogLibrary, strict bool) (*pb.PlexShare, views.ShareEditor, error) {
	share := &pb.PlexShare{}
	e := views.ShareEditor{Catalog: catalog, All: f.Get("share.all") == "1", Modes: map[string]string{}}
	var errs []error
	if !e.All {
		libs := f["share.libraries"]
		libs = append(libs, splitList(f.Get("share.librariesText"))...)
		switch {
		case len(libs) > 0:
			share.Libraries = dedupe(libs)
		case f.Get("share.listed") != "":
			if strict {
				errs = append(errs, errors.New("choose at least one library, or All libraries"))
			}
		default:
			// All was just turned off: start from every library ticked.
			for _, l := range catalog {
				share.Libraries = append(share.Libraries, l.Title)
			}
			if len(share.Libraries) == 0 && strict {
				errs = append(errs, errors.New("name at least one library, or choose All libraries"))
			}
		}
	}
	share.AllowDownloads = f.Get("share.allowDownloads") == "1"
	share.AllowLiveTv = f.Get("share.allowLiveTV") == "1"
	share.AllowCameraUpload = f.Get("share.allowCameraUpload") == "1"

	r := &pb.PlexRestrictions{}
	for _, t := range []struct {
		prefix  string
		ratings bool
		into    **pb.PlexContentFilter
	}{{"movies", true, &r.Movies}, {"television", true, &r.Television}, {"music", false, &r.Music}} {
		cf := &pb.PlexContentFilter{}
		if t.ratings {
			mode := f.Get("share." + t.prefix + ".mode")
			e.Modes[t.prefix] = mode
			ratings := dedupe(f["share."+t.prefix+".ratings"])
			switch mode {
			case "allow":
				cf.AllowRatings = ratings
			case "exclude":
				cf.ExcludeRatings = ratings
			}
		}
		cf.AllowLabels = splitList(f.Get("share." + t.prefix + ".allowLabels"))
		cf.ExcludeLabels = splitList(f.Get("share." + t.prefix + ".excludeLabels"))
		for _, v := range slices.Concat(cf.AllowRatings, cf.ExcludeRatings, cf.AllowLabels, cf.ExcludeLabels) {
			if strings.ContainsAny(v, "|=") && strict {
				errs = append(errs, fmt.Errorf("%q: Plex cannot filter by a value holding | or =", v))
			}
		}
		if len(cf.AllowRatings)+len(cf.ExcludeRatings)+len(cf.AllowLabels)+len(cf.ExcludeLabels) > 0 {
			*t.into = cf
		}
	}
	if r.Movies != nil || r.Television != nil || r.Music != nil {
		share.Restrictions = r
	}
	e.Share = share
	return share, e, errors.Join(errs...)
}

// splitList is a comma-separated field's values, trimmed, blanks dropped.
func splitList(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return dedupe(out)
}

func dedupe(v []string) []string {
	var out []string
	for _, s := range v {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// handleShareRefresh redraws a share section from its posted fields, so
// each library's line shows the ratings the rule leaves. Nothing is
// written.
func (s *Server) handleShareRefresh(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ps, _ := s.defaultShare(r.Context())
	_, e, _ := shareFromForm(r.PostForm, catalogOf(ps), false)
	s.renderUsers(w, r, http.StatusOK, views.ShareSection(e))
}

func (s *Server) handleInviteNew(w http.ResponseWriter, r *http.Request) {
	ps, share := s.defaultShare(r.Context())
	s.renderUsers(w, r, http.StatusOK, views.InviteEditorPage(views.InviteEditor{Share: shareEditor(ps, share)}))
}

func (s *Server) handleInviteCreate(w http.ResponseWriter, r *http.Request) {
	e, inv, err := s.inviteForm(r)
	if err == nil {
		_, err = s.opts.Actions.CreatePlexInvite(r.Context(), inv)
	}
	if err != nil {
		e.Error = err.Error()
		s.renderUsers(w, r, http.StatusBadRequest, views.InviteEditorPage(e))
		return
	}
	http.Redirect(w, r, views.UsersPath, http.StatusSeeOther)
}

func (s *Server) handleInviteEdit(w http.ResponseWriter, r *http.Request) {
	if s.opts.Data == nil || r.PathValue("namespace") != s.opts.Namespace {
		notFound(w, r)
		return
	}
	inv, err := s.opts.Data.PlexInvites.GetPlexInvite(r.Context(), &pb.GetPlexInviteRequest{Id: r.PathValue("name")})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			notFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ps, _ := s.defaultShare(r.Context())
	e := views.InviteEditor{
		Namespace: s.opts.Namespace, Name: inv.GetId(), Generation: inv.GetGeneration(), Code: inv.GetCode(),
		Expires: dateOf(inv.GetExpires()), MaxUses: inv.GetMaxUses(), Share: shareEditor(ps, cloneShare(inv.GetShare())),
	}
	if d := inv.GetAccessDuration(); d != nil {
		e.AccessDays = int(d.AsDuration() / (24 * time.Hour))
	}
	s.renderUsers(w, r, http.StatusOK, views.InviteEditorPage(e))
}

func (s *Server) handleInviteUpdate(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	e, inv, err := s.inviteForm(r)
	e.Namespace, e.Name = ns, name
	if err == nil {
		err = s.opts.Actions.UpdatePlexInvite(r.Context(), name, e.Generation, inv)
		err = editedMeanwhile(err, "invite")
	}
	if err != nil {
		e.Error = err.Error()
		s.renderUsers(w, r, http.StatusBadRequest, views.InviteEditorPage(e))
		return
	}
	http.Redirect(w, r, views.UsersPath, http.StatusSeeOther)
}

func (s *Server) handleInviteDelete(w http.ResponseWriter, r *http.Request) {
	err := s.opts.Actions.DeletePlexInvite(r.Context(), r.PathValue("name"))
	s.finish(w, r, err, "Invite deleted", true)
}

func (s *Server) inviteForm(r *http.Request) (views.InviteEditor, *pb.PlexInvite, error) {
	if err := r.ParseForm(); err != nil {
		return views.InviteEditor{}, nil, err
	}
	f := r.PostForm
	ps, _ := s.defaultShare(r.Context())
	share, se, err := shareFromForm(f, catalogOf(ps), true)
	e := views.InviteEditor{Generation: formGeneration(f), Code: f.Get("code"), Expires: f.Get("expires"), Share: se}
	inv := &pb.PlexInvite{Code: e.Code, Share: share}
	var errs []error
	errs = append(errs, err)
	maxUses, merr := nonNegative(f.Get("maxUses"), "Uses")
	days, derr := nonNegative(f.Get("accessDays"), "Access for")
	errs = append(errs, merr, derr)
	e.MaxUses, e.AccessDays = int32(maxUses), days
	inv.MaxUses = int32(maxUses)
	if days > 0 {
		inv.AccessDuration = durationpb.New(time.Duration(days) * 24 * time.Hour)
	}
	exp, xerr := endOfDay(e.Expires)
	inv.Expires = exp
	errs = append(errs, xerr)
	return e, inv, errors.Join(errs...)
}

// nonNegative reads a whole number field; "" is 0.
func nonNegative(v, label string) (int, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 100000 {
		return 0, fmt.Errorf("%s is a whole number from 0", label)
	}
	return n, nil
}

func (s *Server) handleDefaults(w http.ResponseWriter, r *http.Request) {
	ps, share := s.defaultShare(r.Context())
	if ps == nil {
		http.Redirect(w, r, views.UsersPath, http.StatusSeeOther)
		return
	}
	e := views.DefaultsEditor{Namespace: s.opts.Namespace, Name: ps.GetId(), Generation: ps.GetGeneration(), Share: shareEditor(ps, share)}
	s.renderUsers(w, r, http.StatusOK, views.DefaultsEditorPage(e))
}

func (s *Server) handleDefaultsSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ps, _ := s.defaultShare(r.Context())
	if ps == nil {
		http.Redirect(w, r, views.UsersPath, http.StatusSeeOther)
		return
	}
	share, se, err := shareFromForm(r.PostForm, catalogOf(ps), true)
	e := views.DefaultsEditor{Namespace: s.opts.Namespace, Name: ps.GetId(), Generation: formGeneration(r.PostForm), Share: se}
	if err == nil {
		err = s.opts.Actions.UpdatePlexSharing(r.Context(), ps.GetId(), e.Generation, share)
		err = editedMeanwhile(err, "defaults")
	}
	if err != nil {
		e.Error = err.Error()
		s.renderUsers(w, r, http.StatusBadRequest, views.DefaultsEditorPage(e))
		return
	}
	http.Redirect(w, r, views.UsersPath, http.StatusSeeOther)
}

// joinGate serialises joins, so two people cannot both take an invite's
// last use, and paces them: the join page is the one page meant for
// people outside, so it refuses a burst.
type joinGate struct {
	mu      sync.Mutex
	once    sync.Once
	limiter *rate.Limiter
}

func (g *joinGate) allow() bool {
	g.once.Do(func() { g.limiter = rate.NewLimiter(rate.Every(3*time.Second), 10) })
	return g.limiter.Allow()
}

// inviteByCode is the invite with code, or nil.
func (s *Server) inviteByCode(ctx context.Context, code string) (*pb.PlexInvite, error) {
	invites, err := s.plexInvites(ctx)
	if err != nil {
		return nil, err
	}
	for _, inv := range invites {
		if inv.GetCode() == code {
			return inv, nil
		}
	}
	return nil, nil
}

// joinPage is what /join/<code> shows for the invite, at now.
func (s *Server) joinPage(ctx context.Context, code string) (views.JoinPage, *pb.PlexInvite, error) {
	p := views.JoinPage{Code: code}
	inv, err := s.inviteByCode(ctx, code)
	if err != nil || inv == nil {
		return p, nil, err
	}
	users, err := s.plexUsers(ctx)
	if err != nil {
		return p, nil, err
	}
	p.Found = true
	now := s.clock()
	p.State = inviteState(inv, now, inviteUses(users)[inv.GetId()])
	p.Libraries = inv.GetShare().GetLibraries()
	p.Features = views.ShareFeatures(inv.GetShare())
	if d := inv.GetAccessDuration().AsDuration(); d > 0 {
		p.Expires = now.Add(d).UTC().Format(dateLayout)
	}
	if ps, _ := s.plexSharing(ctx); ps != nil {
		p.Server = ps.GetState().GetServer().GetName()
	}
	return p, inv, nil
}

func (s *Server) renderJoin(w http.ResponseWriter, r *http.Request, status int, p views.JoinPage) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	s.renderUsers(w, r, status, views.JoinPageView(p))
}

func (s *Server) handleJoin(w http.ResponseWriter, r *http.Request) {
	p, _, err := s.joinPage(r.Context(), r.PathValue("code"))
	if err != nil {
		logging.FromContext(r.Context()).Error("read an invite", "err", err)
		http.Error(w, "the invite could not be read; try again", http.StatusServiceUnavailable)
		return
	}
	status := http.StatusOK
	if !p.Found {
		status = http.StatusNotFound
	}
	s.renderJoin(w, r, status, p)
}

// handleJoinPost makes the PlexUser an invite promises for the account
// posted: the invite's share, naming the invite, its access from now.
func (s *Server) handleJoinPost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !s.join.allow() {
		http.Error(w, "too many joins at once; try again in a minute", http.StatusTooManyRequests)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.join.mu.Lock()
	defer s.join.mu.Unlock()
	p, inv, err := s.joinPage(ctx, r.PathValue("code"))
	if err != nil {
		logging.FromContext(ctx).Error("read an invite", "err", err)
		http.Error(w, "the invite could not be read; try again", http.StatusServiceUnavailable)
		return
	}
	if !p.Found {
		s.renderJoin(w, r, http.StatusNotFound, p)
		return
	}
	if p.State != views.InviteActive {
		s.renderJoin(w, r, http.StatusGone, p)
		return
	}
	p.Account = strings.TrimSpace(r.PostForm.Get("account"))
	if err := actions.ValidPlexAccount(p.Account); err != nil {
		p.Error = "Enter the username or email of your Plex account."
		s.renderJoin(w, r, http.StatusBadRequest, p)
		return
	}
	_, err = s.opts.Actions.CreatePlexUser(ctx, actions.JoinUser(inv, p.Account, s.clock()))
	switch {
	case errors.Is(err, actions.ErrConflict):
		p.Error = "That account has access or an invitation already."
		s.renderJoin(w, r, http.StatusConflict, p)
		return
	case err != nil:
		logging.FromContext(ctx).Error("join by an invite", "invite", inv.GetId(), "err", err)
		p.Error = "The invitation could not be made; try again later."
		s.renderJoin(w, r, http.StatusInternalServerError, p)
		return
	}
	logging.FromContext(ctx).Info("joined by an invite", "invite", inv.GetId())
	p.Joined = true
	s.renderJoin(w, r, http.StatusOK, p)
}
