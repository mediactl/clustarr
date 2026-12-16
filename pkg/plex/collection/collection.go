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

// Package collection keeps families of normal PlexCollections whose
// members are library items, one collection in each Plex section that
// holds them (the recommendations design, 2026-12-16, §11 and §12): a
// person's "Recommended for" collections and an import list's
// spec.collection. cluster-plex makes each in Plex and resolves its
// members by the provider's members route.
package collection

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// Sections is what a Placer asks the Plex server: the title of the
// section holding an item, by the guid Plex knows it by; "" for none.
// pkg/plex/sharing.Server is one.
type Sections interface {
	Section(ctx context.Context, guid string) (string, error)
}

// Shelf is one collection's place: a section and the type it holds.
type Shelf struct {
	Section  string
	ItemType catalogv1.PlexItemType
}

// DefaultTTL is how long a Placer remembers where an item is.
const DefaultTTL = 6 * time.Hour

// Placer finds the section that holds a Movie or Series, remembering each
// section found for TTL. An item Plex holds in no section is asked again
// next time: it may be in Plex by then.
type Placer struct {
	Plex  Sections
	TTL   time.Duration
	Clock func() time.Time

	mu    sync.Mutex
	known map[string]placed
}

type placed struct {
	section string
	at      time.Time
}

// Place is where Plex holds obj, a Movie or Series; the zero Shelf when it
// has no Plex id yet or no section holds it.
func (p *Placer) Place(ctx context.Context, obj client.Object) (Shelf, error) {
	var (
		plexID   string
		itemType catalogv1.PlexItemType
	)
	switch o := obj.(type) {
	case *catalogv1.Movie:
		itemType = catalogv1.PlexItemMovie
		if md := o.Status.Metadata; md != nil {
			plexID = md.ExternalIDs["plex"]
		}
	case *catalogv1.Series:
		itemType = catalogv1.PlexItemShow
		if md := o.Status.Metadata; md != nil {
			plexID = md.ExternalIDs["plex"]
		}
	default:
		return Shelf{}, fmt.Errorf("collection: %T is neither a Movie nor a Series", obj)
	}
	if plexID == "" {
		return Shelf{}, nil
	}
	guid := "plex://" + string(itemType) + "/" + plexID
	now := p.now()
	p.mu.Lock()
	k, ok := p.known[guid]
	p.mu.Unlock()
	if ok && now.Sub(k.at) < p.ttl() {
		return Shelf{Section: k.section, ItemType: itemType}, nil
	}
	section, err := p.Plex.Section(ctx, guid)
	if err != nil {
		return Shelf{}, fmt.Errorf("collection: the section of %s: %w", obj.GetName(), err)
	}
	if section == "" {
		return Shelf{}, nil
	}
	p.mu.Lock()
	if p.known == nil {
		p.known = map[string]placed{}
	}
	p.known[guid] = placed{section: section, at: now}
	p.mu.Unlock()
	return Shelf{Section: section, ItemType: itemType}, nil
}

func (p *Placer) ttl() time.Duration {
	if p.TTL > 0 {
		return p.TTL
	}
	return DefaultTTL
}

func (p *Placer) now() time.Time {
	if p.Clock != nil {
		return p.Clock()
	}
	return time.Now()
}

// Group gathers members by shelf, in the order each shelf was first seen
// and each member was added.
type Group struct {
	order   []Shelf
	members map[Shelf][]*catalogac.PlexMemberApplyConfiguration
	seen    map[Shelf]map[string]bool
}

// Add puts obj, a Movie or Series, on at; once.
func (g *Group) Add(at Shelf, obj client.Object) {
	if g.members == nil {
		g.members = map[Shelf][]*catalogac.PlexMemberApplyConfiguration{}
		g.seen = map[Shelf]map[string]bool{}
	}
	if _, ok := g.members[at]; !ok {
		g.order = append(g.order, at)
		g.members[at] = nil
		g.seen[at] = map[string]bool{}
	}
	if g.seen[at][obj.GetName()] {
		return
	}
	g.seen[at][obj.GetName()] = true
	kind := "Movie"
	if at.ItemType == catalogv1.PlexItemShow {
		kind = "Series"
	}
	g.members[at] = append(g.members[at], catalogac.PlexMember().WithKind(kind).WithName(obj.GetName()))
}

// Shelves are the shelves members were added to.
func (g *Group) Shelves() []Shelf { return g.order }

// Members are at's members.
func (g *Group) Members(at Shelf) *catalogac.PlexMembersApplyConfiguration {
	return catalogac.PlexMembers().WithItems(g.members[at]...)
}

// Name is a collection's object name: prefix, the shelf's type and a
// hash of its section, since a section's title need not be a valid name.
func Name(prefix string, at Shelf) string {
	sum := sha256.Sum256([]byte(at.Section))
	return prefix + "-" + string(at.ItemType) + "-" + hex.EncodeToString(sum[:4])
}

// Set is one owner's family of collections: the PlexCollections in
// Namespace carrying Labels, applied under Manager.
type Set struct {
	Client    client.Client
	Namespace string
	Manager   k8s.FieldManager
	Labels    map[string]string
}

// Keep applies each of want with the set's labels, each a whole
// declaration of what Manager owns on it, then deletes the set's
// collections want does not name.
func (s Set) Keep(ctx context.Context, want []*catalogac.PlexCollectionApplyConfiguration) error {
	keep := map[string]bool{}
	for _, ac := range want {
		ac.WithLabels(maps.Clone(s.Labels))
		if _, err := k8s.Apply(ctx, s.Client, s.Manager, ac); err != nil {
			return fmt.Errorf("collection: %w", err)
		}
		keep[*ac.GetName()] = true
	}
	var have catalogv1.PlexCollectionList
	if err := s.Client.List(ctx, &have, client.InNamespace(s.Namespace), client.MatchingLabels(s.Labels)); err != nil {
		return fmt.Errorf("collection: list %v: %w", s.Labels, err)
	}
	for i := range have.Items {
		pc := &have.Items[i]
		if keep[pc.Name] {
			continue
		}
		if err := s.Client.Delete(ctx, pc); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("collection: delete %s: %w", pc.Name, err)
		}
	}
	return nil
}
