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

package plexfilter

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// maxRules and maxMembers are the CRD's caps.
const (
	maxRules   = 32
	maxMembers = 1000
)

// Validate checks a collection's settings before the UI writes them:
// everything the CRD's CEL rules check, plus a known field, an operator its
// type takes, a value where one is needed, and no member twice. Every
// problem is reported, each led by its path (filter.rules[1].rules[0],
// members.items[3]).
func Validate(c *pb.PlexCollection) error {
	var errs []error
	fail := func(p, format string, a ...any) {
		errs = append(errs, fmt.Errorf("%s: "+format, append([]any{p}, a...)...))
	}

	if strings.TrimSpace(c.GetLibrary()) == "" {
		fail("library", "required")
	}
	if strings.TrimSpace(c.GetTitle()) == "" && c.GetTmdbCollection() == nil {
		fail("title", "required, except on a TMDB collection, which takes TMDB's")
	}
	t := c.GetItemType()
	switch t {
	case pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE, pb.PlexItemType_PLEX_ITEM_TYPE_SHOW, pb.PlexItemType_PLEX_ITEM_TYPE_SEASON, pb.PlexItemType_PLEX_ITEM_TYPE_EPISODE:
	default:
		fail("itemType", "%q is not movie, show, season or episode", Word(t))
	}

	forms := 0
	// A recommended collection's members are the manager's: it is not a
	// normal collection for having them.
	for _, has := range []bool{c.GetFilter() != nil, c.GetMembers() != nil || c.GetRecommended() != nil, c.GetTmdbCollection() != nil} {
		if has {
			forms++
		}
	}
	switch {
	case forms > 1:
		fail("filter, members, tmdbCollection and recommended", "a collection is exactly one of smart (filter), normal (members), a TMDB collection's (tmdbCollection) and recommended")
	case forms == 0:
		fail("filter, members, tmdbCollection or recommended", "a collection needs a filter, members, a TMDB collection or recommended")
	}
	if tmdb := c.GetTmdbCollection(); tmdb != nil {
		if tmdb.GetId() < 1 {
			fail("tmdbCollection.id", "a TMDB collection's id is a positive number, as in themoviedb.org/collection/95051")
		}
		if t != pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE {
			fail("tmdbCollection", "a TMDB collection holds movies, not %ss", Word(t))
		}
	}
	if r := c.GetRecommended(); r != nil {
		if t != pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE && t != pb.PlexItemType_PLEX_ITEM_TYPE_SHOW {
			fail("recommended", "a recommended collection holds movies or shows, not %ss", Word(t))
		}
		if r.GetLimit() < 0 || r.GetLimit() > 100 {
			fail("recommended.limit", "is a number from 1 to 100")
		}
		if r.GetEveryone() && len(r.GetUsers()) > 0 {
			fail("recommended.everyone", "names nobody: leave users out")
		}
	}
	if c.GetFilter() != nil {
		validateFilter(t, c.GetFilter(), fail)
	}
	// A collection of members written as a smart one (members.smart,
	// recommended.smart) is ordered by its sort as a filter's is, and takes
	// no order of a normal collection (the CRD's rules, 2026-12-30).
	smart := c.GetFilter() != nil || c.GetMembers().GetSmart() != nil || c.GetRecommended().GetSmart() != nil
	if !smart && c.GetSort() != nil {
		fail("sort", "belongs to a smart collection: a filter, members.smart or recommended.smart")
	}
	if smart && c.GetSort() != nil && !slices.ContainsFunc(Sorts(t), func(s Sort) bool { return s.Key == c.GetSort().GetField() }) {
		fail("sort.field", "a %s collection sorts by none of %q", Word(t), c.GetSort().GetField())
	}
	if c.GetFilter() == nil && c.Limit != nil {
		fail("limit", "belongs to a smart collection")
	}
	if c.Limit != nil && c.GetLimit() < 1 {
		fail("limit", "must be at least 1")
	}
	if c.GetMembers() != nil && c.GetRecommended() == nil {
		validateMembers(t, c.GetMembers(), fail)
	}
	if s := c.GetSettings(); s != nil {
		switch s.GetMode() {
		case pb.PlexCollectionMode_PLEX_COLLECTION_MODE_UNSPECIFIED, pb.PlexCollectionMode_PLEX_COLLECTION_MODE_DEFAULT,
			pb.PlexCollectionMode_PLEX_COLLECTION_MODE_HIDE_COLLECTION, pb.PlexCollectionMode_PLEX_COLLECTION_MODE_HIDE_ITEMS,
			pb.PlexCollectionMode_PLEX_COLLECTION_MODE_SHOW_COLLECTION_AND_ITEMS:
		default:
			fail("settings.mode", "%d is not a collection mode", s.GetMode())
		}
		switch s.GetOrder() {
		case pb.PlexCollectionOrder_PLEX_COLLECTION_ORDER_UNSPECIFIED:
		case pb.PlexCollectionOrder_PLEX_COLLECTION_ORDER_RELEASE_DATE, pb.PlexCollectionOrder_PLEX_COLLECTION_ORDER_ALPHABETICAL:
			if smart {
				fail("settings.order", "belongs to a normal or TMDB collection; a smart one is ordered by its sort")
			}
		default:
			fail("settings.order", "%d is not releaseDate or alphabetical", s.GetOrder())
		}
	}
	return errors.Join(errs...)
}

func validateFilter(t pb.PlexItemType, f *pb.PlexFilter, fail func(string, string, ...any)) {
	switch f.GetMatch() {
	case pb.PlexMatch_PLEX_MATCH_UNSPECIFIED, pb.PlexMatch_PLEX_MATCH_ALL, pb.PlexMatch_PLEX_MATCH_ANY:
	default:
		fail("filter.match", "%d is not all or any", f.GetMatch())
	}
	switch n := len(f.GetRules()); {
	case n == 0:
		fail("filter.rules", "a filter needs a rule")
	case n > maxRules:
		fail("filter.rules", "at most %d rules, not %d", maxRules, n)
	}
	for i, r := range f.GetRules() {
		p := fmt.Sprintf("filter.rules[%d]", i)
		condition := r.GetField() != "" || r.GetOperator() != pb.PlexOperator_PLEX_OPERATOR_UNSPECIFIED || r.GetValue() != ""
		group := r.GetMatch() != pb.PlexMatch_PLEX_MATCH_UNSPECIFIED || len(r.GetRules()) > 0
		switch {
		case condition && group:
			fail(p, "a rule is a condition (field, operator) or a group (match, rules), not both")
		case group:
			if r.GetMatch() != pb.PlexMatch_PLEX_MATCH_ALL && r.GetMatch() != pb.PlexMatch_PLEX_MATCH_ANY {
				fail(p+".match", "%q is not all or any", Word(r.GetMatch()))
			}
			switch n := len(r.GetRules()); {
			case n == 0:
				fail(p+".rules", "a group needs a rule")
			case n > maxRules:
				fail(p+".rules", "at most %d rules, not %d", maxRules, n)
			}
			for j, c := range r.GetRules() {
				validateCondition(t, fmt.Sprintf("%s.rules[%d]", p, j), c.GetField(), c.GetOperator(), c.GetValue(), fail)
			}
		default:
			validateCondition(t, p, r.GetField(), r.GetOperator(), r.GetValue(), fail)
		}
	}
}

func validateCondition(t pb.PlexItemType, p, field string, op pb.PlexOperator, value string, fail func(string, string, ...any)) {
	f, ok := Lookup(t, field)
	if !ok {
		fail(p, "%q is not a field a %s collection filters on", field, Word(t))
		return
	}
	if !takes(f.Type, op) {
		fail(p, "%s (%s) takes no operator %q", f.Title, f.Type, Word(op))
		return
	}
	if op != pb.PlexOperator_PLEX_OPERATOR_IS_TRUE && op != pb.PlexOperator_PLEX_OPERATOR_IS_FALSE && strings.TrimSpace(value) == "" {
		fail(p, "%s %s needs a value", f.Title, OperatorLabel(op))
	}
}

func validateMembers(t pb.PlexItemType, m *pb.PlexMembers, fail func(string, string, ...any)) {
	want := map[pb.PlexItemType]string{pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE: "Movie", pb.PlexItemType_PLEX_ITEM_TYPE_SHOW: "Series"}[t]
	if want == "" {
		fail("members", "a normal collection holds movies or shows, not %s", Word(t))
	}
	switch n := len(m.GetItems()); {
	case n == 0:
		fail("members.items", "a normal collection needs a member")
	case n > maxMembers:
		fail("members.items", "at most %d members, not %d", maxMembers, n)
	}
	type member struct{ kind, name string }
	seen := map[member]int{}
	for i, it := range m.GetItems() {
		p := fmt.Sprintf("members.items[%d]", i)
		if want != "" && it.GetKind() != want {
			fail(p, "a %s collection's members are %s, not %s", Word(t), want, it.GetKind())
		}
		if strings.TrimSpace(it.GetName()) == "" {
			fail(p, "name required")
		}
		key := member{it.GetKind(), it.GetName()}
		if j, dup := seen[key]; dup {
			fail(p, "duplicate of members.items[%d]", j)
			continue
		}
		seen[key] = i
	}
}

// ImageURLAllowed is the design's image URL rule as far as it can be
// judged without resolving a name: https to a host that is no private,
// loopback or link-local address and no cluster or single-label name, or
// anything under uiArtBase, clustarr UI's own /art/ at its external URL.
// The UI's own host is internal, so outside /art/ it is refused too.
// cluster-plex judges again after resolving.
func ImageURLAllowed(raw, uiArtBase string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%q is not a URL", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%q: only http and https are fetched", raw)
	}
	if b, err := url.Parse(uiArtBase); uiArtBase != "" && err == nil && strings.EqualFold(u.Host, b.Host) {
		base := strings.TrimSuffix(b.Path, "/") + "/"
		if u.Scheme == b.Scheme && strings.HasPrefix(path.Clean(u.Path), base) {
			return nil
		}
		return fmt.Errorf("%q: clustarr's own host serves images only under %s", raw, base)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("%q: an image outside clustarr's /art/ must be https", raw)
	}
	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); err == nil {
		if !publicIP(ip.Unmap()) {
			return fmt.Errorf("%q: %s is not a public address", raw, host)
		}
		return nil
	}
	if host == "localhost" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".svc") ||
		strings.HasSuffix(host, ".cluster.local") || strings.HasSuffix(host, ".local") {
		return fmt.Errorf("%q: %s is not a public host", raw, host)
	}
	return nil
}

// notPublic are ranges IsGlobalUnicast admits that are no public host:
// "this network", shared (CGNAT), IETF protocol assignments, the
// documentation and benchmarking nets, future use, IPv6 documentation,
// local-use NAT64 and Teredo. cluster-plex's image fetcher holds every
// dialled address to the same ranges (its pkg/plex/collections).
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"),
}

// Translated IPv6 is judged by the IPv4 it carries.
var (
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
)

func publicIP(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(ip) {
			return false
		}
	}
	b := ip.As16()
	switch {
	case nat64.Contains(ip):
		return publicIP(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
	case sixToFour.Contains(ip):
		return publicIP(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}))
	}
	return true
}
