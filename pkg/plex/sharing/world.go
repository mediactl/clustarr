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

package sharing

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// World is what one pass read of Plex and plex.tv: the server, its
// catalog, plex.tv's users of the owner and the pending invites to this
// server. Every PlexUser of a pass is judged against the same snapshot,
// which keeps plex.tv's calls to one list of each.
type World struct {
	Server Identity
	// Catalog is the server's libraries, each with plex.tv's id of it.
	Catalog []Library
	// Sections are the server's sections as plex.tv lists them.
	Sections []Section
	// Users are the people who hold a share of one of the owner's servers,
	// as plex.tv lists them, and after them the members of the owner's
	// Plex Home that hold none: a member with no share of this server is
	// one ShareOn answers nil for.
	Users []User
	// Invites are the pending invites to this server.
	Invites []Invite

	tv     *TV
	mu     sync.Mutex
	shares map[int64]*Share
}

// Load reads Plex and plex.tv for a pass: the identity, the catalog and
// plex.tv's ids for its sections, the users, the members of the owner's
// Plex Home and the pending invites.
func Load(ctx context.Context, server *Server, tv *TV) (*World, error) {
	w := &World{tv: tv, shares: map[int64]*Share{}}
	var err error
	if w.Server, err = server.Identity(ctx); err != nil {
		return nil, fmt.Errorf("read Plex's identity: %w", err)
	}
	if w.Catalog, err = server.Catalog(ctx); err != nil {
		return nil, fmt.Errorf("read Plex's libraries: %w", err)
	}
	if w.Sections, err = tv.ServerSections(ctx, w.Server.MachineID); err != nil {
		return nil, fmt.Errorf("read the server's sections from plex.tv: %w", err)
	}
	for i := range w.Catalog {
		for _, sec := range w.Sections {
			if sec.Key == w.Catalog[i].Key {
				w.Catalog[i].ID = sec.ID
			}
		}
	}
	if w.Users, err = tv.ListUsers(ctx); err != nil {
		return nil, fmt.Errorf("list plex.tv users: %w", err)
	}
	home, err := tv.ListHome(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the members of the owner's Plex Home: %w", err)
	}
	w.Users = withHome(w.Users, home)
	all, err := tv.ListPendingInvites(ctx)
	if err != nil {
		return nil, fmt.Errorf("list plex.tv invites: %w", err)
	}
	for _, inv := range all {
		if w.invitesThisServer(inv) {
			w.Invites = append(w.Invites, inv)
		}
	}
	return w, nil
}

// withHome is users with the members of the owner's Plex Home plex.tv's
// list of users left out: the list names the people who hold a share of
// one of the owner's servers, so a member with none is on the Home's list
// alone. Each is added as a Home member with no server; the owner is
// nobody's user, and a member the list names stays as it names them.
func withHome(users []User, home []HomeMember) []User {
	for _, m := range home {
		if m.Admin || m.ID == 0 || slices.ContainsFunc(users, func(u User) bool { return u.ID == m.ID }) {
			continue
		}
		users = append(users, User{ID: m.ID, Title: m.Title, Username: m.Username, Email: m.Email, Thumb: m.Thumb, Home: true})
	}
	return users
}

// invitesThisServer is whether a pending invite is to this server. The
// owner's invites list names no server except by <Server name>, so an invite
// that names servers is this one's when one is called the server's
// friendlyName (or has its machineIdentifier); one that names none is taken
// as this server's when it was sent with a server at all. Best effort: an
// owner with several servers of one name, or an invite that names none, is
// the case it can get wrong.
func (w *World) invitesThisServer(inv Invite) bool {
	if len(inv.Servers) == 0 {
		return inv.Server
	}
	for _, s := range inv.Servers {
		if s.MachineIdentifier != "" && s.MachineIdentifier == w.Server.MachineID {
			return true
		}
		if s.MachineIdentifier == "" && w.Server.Name != "" && strings.EqualFold(s.Name, w.Server.Name) {
			return true
		}
	}
	return false
}

// ShareOn is the user's share of this server, or nil.
func (w *World) ShareOn(u *User) *UserServer {
	if u == nil {
		return nil
	}
	for i := range u.Servers {
		if u.Servers[i].MachineIdentifier == w.Server.MachineID {
			return &u.Servers[i]
		}
	}
	return nil
}

// Match is the plex.tv user an account names and the pending invite to it,
// either may be nil: by the id a status recorded first, else the username or
// email, case folded.
func (w *World) Match(account string, id int64) (*User, *Invite) {
	account = strings.TrimSpace(account)
	named := func(username, email string) bool {
		return strings.EqualFold(username, account) || email != "" && strings.EqualFold(email, account)
	}
	var user *User
	if id != 0 {
		for i := range w.Users {
			if w.Users[i].ID == id {
				user = &w.Users[i]
			}
		}
	}
	for i := range w.Users {
		if user == nil && named(w.Users[i].Username, w.Users[i].Email) {
			user = &w.Users[i]
		}
	}
	for i := range w.Invites {
		if named(w.Invites[i].Username, w.Invites[i].Email) {
			return user, &w.Invites[i]
		}
	}
	return user, nil
}

// MatchHome is the member of the owner's Plex Home a name is for: the user
// of the id a status recorded first, whoever that is now, else the one
// member the Home gives the name (a managed member has nothing else), or
// whose username or email it is, case folded. A name two members answer to
// is nobody's, and ambiguous says so. There is no invite to match: a Home
// member is never invited.
func (w *World) MatchHome(name string, id int64) (user *User, ambiguous bool) {
	name = strings.TrimSpace(name)
	if id != 0 {
		for i := range w.Users {
			if w.Users[i].ID == id {
				return &w.Users[i], false
			}
		}
	}
	if name == "" {
		return nil, false
	}
	for i := range w.Users {
		u := &w.Users[i]
		if !u.Home {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(u.Title), name) || strings.EqualFold(u.Username, name) || u.Email != "" && strings.EqualFold(u.Email, name) {
			if user != nil {
				return nil, true
			}
			user = u
		}
	}
	return user, false
}

// Share is a share as plex.tv holds it -- its sections and settings -- read
// once a pass, or again after Forget.
func (w *World) Share(ctx context.Context, shareID int64) (*Share, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s, ok := w.shares[shareID]; ok {
		return s, nil
	}
	s, err := w.tv.Share(ctx, shareID)
	if err != nil {
		return nil, err
	}
	w.shares[shareID] = s
	return s, nil
}

// Forget drops a share read, so that the next Share asks plex.tv: after an
// update, what plex.tv kept of it.
func (w *World) Forget(shareID int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.shares, shareID)
}

// Resolve is the plex.tv section ids a share names, by title: every library
// when it names none. missing are the titles the server has no library of.
func (w *World) Resolve(titles []string) (ids []int64, missing []string) {
	if len(titles) == 0 {
		for _, l := range w.Catalog {
			if l.ID != 0 {
				ids = append(ids, l.ID)
			}
		}
		return ids, nil
	}
	for _, t := range titles {
		i := slices.IndexFunc(w.Catalog, func(l Library) bool { return l.ID != 0 && strings.EqualFold(l.Title, t) })
		if i < 0 {
			missing = append(missing, t)
			continue
		}
		if !slices.Contains(ids, w.Catalog[i].ID) {
			ids = append(ids, w.Catalog[i].ID)
		}
	}
	return ids, missing
}

// Section is the server's section plex.tv gives this id.
func (w *World) Section(id int64) (Section, bool) {
	i := slices.IndexFunc(w.Sections, func(s Section) bool { return s.ID == id })
	if i < 0 {
		return Section{}, false
	}
	return w.Sections[i], true
}

// Library is the catalog's library of a plex.tv section, by id or, failing
// that, key.
func (w *World) Library(sec Section) (Library, bool) {
	for _, l := range w.Catalog {
		if l.ID != 0 && l.ID == sec.ID {
			return l, true
		}
	}
	for _, l := range w.Catalog {
		if sec.Key != "" && l.Key == sec.Key {
			return l, true
		}
	}
	return Library{}, false
}
