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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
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
	// ErrProtected is a member behind a PIN, which a profile switch needs,
	// that the list holds no PIN for.
	ErrProtected = errors.New("importlist/plex: that member of the Plex Home is behind a PIN the list holds none for")
	// ErrPIN is a member plex.tv would not switch to for its PIN: the one
	// the list holds is not the member's.
	ErrPIN = errors.New("importlist/plex: plex.tv refused the PIN of that member of the Plex Home")
	// ErrPINs is a Secret's pins that do not read as a PIN for each member
	// they name.
	ErrPINs = errors.New("importlist/plex: the list's pins do not read as a member's name and its PIN each")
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
// (sharing.TV.SwitchHome). It is kept in memory alone and asked for again
// only when Discover refuses it (Tokens).
//
// A member behind a PIN is switched to with the PIN the list holds for it
// (importlist.PlexConfig.PINs, the list's Secret); without one the fetch
// stops before anything is asked, and a PIN plex.tv refuses stops it too.
// Each title says whose watchlists hold it (importlist.Item.RequestedBy).
type Home struct {
	name    string
	kind    commonv1.MediaKind
	members []string
	pins    map[string]string
	token   string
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
	if o.tokens == nil {
		o.tokens = &Tokens{}
	}
	tv := &sharing.TV{
		BaseURL:  o.tvBaseURL,
		Token:    func(context.Context) (string, error) { return token, nil },
		ClientID: HomeClientID,
		HTTP:     o.client,
	}
	return &Home{name: name, kind: kind, members: cfg.Members, pins: cfg.PINs, token: token, tv: tv, opts: o}, nil
}

// Name implements importlist.ImportList.
func (h *Home) Name() string { return h.name }

// Kind implements importlist.ImportList.
func (h *Home) Kind() commonv1.MediaKind { return h.kind }

// Fetch implements importlist.ImportList: the Home's members, a token for
// each one read, each one's watchlist, and the titles of them all, one
// entry for a title two members hold, naming both. A step that fails is
// the fetch's failure.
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
	read, err := Members(home, h.members, h.pins)
	if err != nil {
		return nil, err
	}
	log := logging.FromContext(ctx)
	var out []importlist.Item
	at := map[string]int{}
	for _, m := range read {
		var items []importlist.Item
		err := h.opts.tokens.use(ctx, h.tv, h.token, m, h.pins, func(token string) error {
			w := &Watchlist{name: h.name, kind: h.kind, token: token, clientID: HomeClientID, opts: h.opts}
			var err error
			if items, err = w.Fetch(ctx); err != nil {
				return fmt.Errorf("importlist/plex: the watchlist of the Plex Home's member %q: %w", m.Title, err)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		who := strings.TrimSpace(m.Title)
		for _, it := range items {
			k := itemKey(it)
			i, held := at[k]
			if !held {
				i = len(out)
				at[k] = i
				it.RequestedBy = nil
				out = append(out, it)
			}
			if who != "" && !slices.Contains(out[i].RequestedBy, who) {
				out[i].RequestedBy = append(out[i].RequestedBy, who)
			}
		}
		log.InfoContext(ctx, "importlist: a Plex Home member's watchlist read",
			"list", h.name, "kind", string(h.kind), "member", m.ID, "titles", len(items))
	}
	return out, nil
}

// switchTo asks plex.tv for a token of the Home's member m, with the PIN pins
// holds for a member behind one.
func switchTo(ctx context.Context, tv *sharing.TV, m sharing.HomeMember, pins map[string]string) (string, error) {
	pin := ""
	if m.Protected {
		pin, _ = pinOf(pins, m.Title)
	}
	token, err := tv.SwitchHome(ctx, m.UUID, pin)
	switch {
	case errors.Is(err, sharing.ErrPIN) && pin != "":
		return "", fmt.Errorf("%w: %q; correct it in the list's Secret, under pins: %w", ErrPIN, m.Title, err)
	case errors.Is(err, sharing.ErrPIN):
		return "", fmt.Errorf("%w: %q, which the Plex Home does not list as behind one: %w", ErrPIN, m.Title, err)
	case err != nil:
		return "", fmt.Errorf("importlist/plex: a token for the Plex Home's member %q: %w", m.Title, err)
	}
	return token, nil
}

// Members is who of home a list reads: the managed members named, or with
// no name every managed member but the Home's guest profile. A name is the
// one the Home gives a member, matched without regard to case. It refuses
// a name the Home has no member of or two managed members of, a named
// member that is not managed, and anyone it would read who is behind a PIN
// that pins, by the same names, holds none for.
func Members(home []sharing.HomeMember, names []string, pins map[string]string) ([]sharing.HomeMember, error) {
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
		if !m.Protected {
			continue
		}
		if _, held := pinOf(pins, m.Title); !held {
			return nil, fmt.Errorf("%w: %q; put its PIN in the list's Secret under pins, take the PIN off in Plex, or name the members to read in spec.plex.members",
				ErrProtected, m.Title)
		}
	}
	return read, nil
}

// pinOf is the PIN pins holds for the member the Home names title, matched
// as a list's members are: without regard to case.
func pinOf(pins map[string]string, title string) (string, bool) {
	title = strings.TrimSpace(title)
	for name, pin := range pins {
		if strings.EqualFold(strings.TrimSpace(name), title) {
			return pin, true
		}
	}
	return "", false
}

// ParsePINs reads the pins of a list's Secret: the profile PIN of each
// member of the Plex Home behind one, by the name the Home gives it. It is
// one entry a member, `name: 1234` or `name=1234`, on lines or one line
// with commas or semicolons between, a line that starts with # passed over;
// or a JSON object of names to PINs, each PIN a string so a leading zero
// stays. A PIN is Plex's four digits. An entry that is neither, a PIN that
// is not four digits and a member named twice are ErrPINs, which names the
// entry by its place and its member and never repeats what stood for a PIN.
// Empty text is no PINs.
func ParsePINs(text string) (map[string]string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}
	type entry struct{ name, pin string }
	var entries []entry
	if strings.HasPrefix(text, "{") {
		var object map[string]string
		if err := json.Unmarshal([]byte(text), &object); err != nil {
			return nil, fmt.Errorf("%w: as JSON they are an object of names to PINs, each PIN a string", ErrPINs)
		}
		for name, pin := range object {
			entries = append(entries, entry{name, pin})
		}
		slices.SortFunc(entries, func(a, b entry) int { return strings.Compare(a.name, b.name) })
	} else {
		for part := range strings.FieldsFuncSeq(text, func(r rune) bool { return r == '\n' || r == ',' || r == ';' }) {
			part = strings.TrimSpace(part)
			if part == "" || strings.HasPrefix(part, "#") {
				continue
			}
			cut := strings.LastIndexAny(part, ":=")
			if cut < 0 {
				return nil, fmt.Errorf("%w: entry %d is not `name: PIN`", ErrPINs, len(entries)+1)
			}
			entries = append(entries, entry{part[:cut], part[cut+1:]})
		}
	}
	unquote := func(s string) string { return strings.TrimSpace(strings.Trim(strings.TrimSpace(s), `"'`)) }
	pins := make(map[string]string, len(entries))
	for i, e := range entries {
		name, pin := unquote(e.name), unquote(e.pin)
		if name == "" {
			return nil, fmt.Errorf("%w: entry %d names no member", ErrPINs, i+1)
		}
		if len(pin) != 4 || strings.Trim(pin, "0123456789") != "" {
			return nil, fmt.Errorf("%w: entry %d (%q): a PIN is four digits", ErrPINs, i+1, name)
		}
		if _, twice := pinOf(pins, name); twice {
			return nil, fmt.Errorf("%w: entry %d names %q a second time", ErrPINs, i+1, name)
		}
		pins[name] = pin
	}
	return pins, nil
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
