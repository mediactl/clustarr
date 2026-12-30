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

package plex

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

// HomeClientID is the X-Plex-Client-Identifier a Home asks plex.tv under.
// A member's token is the member's on one identifier, so this one is the
// Home's alone: no token asked for here is one a Plex app, the manager or
// the list's own account holds, and plex.tv answers every sync the token it
// answered the last.
const HomeClientID = "clustarr-watchlists"

// What a Home refuses to read, each a reason the whole fetch fails: a list
// read short of a member would read as that member's titles having left it.
var (
	// ErrNoSuchMember is a name the Plex Home has no member of.
	ErrNoSuchMember = errors.New("importlist/plex: the Plex Home has no member of that name")
	// ErrAmbiguousMember is a name two managed members of the Home share.
	ErrAmbiguousMember = errors.New("importlist/plex: two managed members of the Plex Home share that name")
	// ErrNotManaged is a named member with an account of its own, whose
	// watchlist is its own token's to read (a Watchlist).
	ErrNotManaged = errors.New("importlist/plex: that member of the Plex Home has an account of its own")
	// ErrProtected is a member behind a PIN, which a profile switch needs
	// and a list does not hold.
	ErrProtected = errors.New("importlist/plex: that member of the Plex Home is behind a PIN")
)

// Home fetches, for a single catalog kind, the Plex Discover watchlists of
// the managed members of its token's Plex Home, merged.
//
// A managed member has no sign-in, so no token of its own to put in a
// Secret, and Plex lists its watchlist to nobody else: the community API
// that reads a friend's watchlist on the owner's token does not know a
// managed member, and the owner's feed of friends' watchlists leaves them
// out (plex.tv, 2026-12-30). What does answer is the member's own token on
// the watchlist a Watchlist reads, and plex.tv gives a member of the Home
// that token by the profile switch a Plex app makes
// (sharing.TV.SwitchHome). A Home asks for it at every fetch and keeps it
// nowhere.
type Home struct {
	name    string
	kind    commonv1.MediaKind
	members []string
	tv      *sharing.TV
	opts    options
}

// NewHome returns a Home that reads, on token, the members cfg names, or
// every managed member when it names none. It returns ErrUnsupportedKind
// unless kind is movie or series.
func NewHome(name string, kind commonv1.MediaKind, cfg importlist.PlexConfig, token string, opts ...Option) (*Home, error) {
	if kind != commonv1.MediaKindMovie && kind != commonv1.MediaKindSeries {
		return nil, ErrUnsupportedKind
	}
	o := options{baseURL: defaultBaseURL, client: http.DefaultClient, pageSize: defaultPageSize}
	for _, apply := range opts {
		apply(&o)
	}
	tv := &sharing.TV{
		BaseURL:  o.tvBaseURL,
		Token:    func(context.Context) (string, error) { return token, nil },
		ClientID: HomeClientID,
		HTTP:     o.client,
	}
	return &Home{name: name, kind: kind, members: cfg.Members, tv: tv, opts: o}, nil
}

// Name implements importlist.ImportList.
func (h *Home) Name() string { return h.name }

// Kind implements importlist.ImportList.
func (h *Home) Kind() commonv1.MediaKind { return h.kind }

// Fetch implements importlist.ImportList: the Home's members, a token for
// each one read, each one's watchlist, and the titles of them all, one
// entry for a title two members hold. A step that fails is the fetch's
// failure.
func (h *Home) Fetch(ctx context.Context) ([]importlist.Item, error) {
	ctx, span := tracing.Start(ctx, "importlist.plex.home.fetch")
	defer span.End()
	items, err := h.fetch(ctx)
	if err != nil {
		tracing.RecordError(span, err)
	}
	return items, err
}

func (h *Home) fetch(ctx context.Context) ([]importlist.Item, error) {
	home, err := h.tv.Home(ctx)
	if err != nil {
		return nil, fmt.Errorf("importlist/plex: read the Plex Home: %w", err)
	}
	read, err := Members(home, h.members)
	if err != nil {
		return nil, err
	}
	log := logging.FromContext(ctx)
	var out []importlist.Item
	seen := map[string]bool{}
	for _, m := range read {
		token, err := h.tv.SwitchHome(ctx, m.UUID)
		if err != nil {
			return nil, fmt.Errorf("importlist/plex: a token for the Plex Home's member %q: %w", m.Title, err)
		}
		w := &Watchlist{name: h.name, kind: h.kind, token: token, clientID: HomeClientID, opts: h.opts}
		items, err := w.Fetch(ctx)
		if err != nil {
			return nil, fmt.Errorf("importlist/plex: the watchlist of the Plex Home's member %q: %w", m.Title, err)
		}
		for _, it := range items {
			if k := itemKey(it); !seen[k] {
				seen[k] = true
				out = append(out, it)
			}
		}
		log.InfoContext(ctx, "importlist: a Plex Home member's watchlist read",
			"list", h.name, "kind", string(h.kind), "member", m.ID, "titles", len(items))
	}
	return out, nil
}

// Members is who of home a list reads: the managed members named, or with
// no name every managed member but the Home's guest profile. A name is the
// one the Home gives a member, matched without regard to case. It refuses
// a name the Home has no member of or two managed members of, a named
// member that is not managed, and anyone it would read who is behind a PIN.
func Members(home []sharing.HomeMember, names []string) ([]sharing.HomeMember, error) {
	var read []sharing.HomeMember
	if len(names) == 0 {
		for _, m := range home {
			if m.Managed && !m.Admin && !m.Guest {
				read = append(read, m)
			}
		}
	}
	for _, name := range names {
		name = strings.TrimSpace(name)
		var managed, others []sharing.HomeMember
		for _, m := range home {
			switch {
			case !strings.EqualFold(strings.TrimSpace(m.Title), name):
			case m.Managed && !m.Admin:
				managed = append(managed, m)
			default:
				others = append(others, m)
			}
		}
		switch {
		case len(managed) > 1:
			return nil, fmt.Errorf("%w: %q", ErrAmbiguousMember, name)
		case len(managed) == 1:
			read = append(read, managed[0])
		case len(others) > 0:
			return nil, fmt.Errorf("%w: %q; its watchlist is read by a list on its own token", ErrNotManaged, name)
		default:
			return nil, fmt.Errorf("%w: %q", ErrNoSuchMember, name)
		}
	}
	for _, m := range read {
		if m.Protected {
			return nil, fmt.Errorf("%w: %q; take the PIN off in Plex, or name the members to read in spec.plex.members", ErrProtected, m.Title)
		}
	}
	return read, nil
}

// itemKey is what makes two members' entries one title: the ids Plex gave
// it, else its title and year.
func itemKey(it importlist.Item) string {
	switch ids := it.ExternalIDs; {
	case ids.TMDB != "":
		return "tmdb:" + ids.TMDB
	case ids.IMDb != "":
		return "imdb:" + ids.IMDb
	case ids.TVDB != "":
		return "tvdb:" + ids.TVDB
	}
	return fmt.Sprintf("title:%s|%d", strings.ToLower(it.Title), it.Year)
}

var _ importlist.ImportList = (*Home)(nil)
