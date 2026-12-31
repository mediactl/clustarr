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

package views

import (
	"strconv"
	"strings"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// Card is one library card as the data service answers it
// (clustarr.v1.LibraryCard): what the card shows, its status and
// availability already read by the service (the stateless ui design,
// 2026-12-03), so the page maps one message's fields and computes nothing.
type Card struct {
	Namespace, Name string
	Kind            mediakind.Kind
	Tab             cards.Tab
	Title           string
	Year            int32
	Monitored       bool
	Phase           string
	HasFile         bool
	Profile         string
	Poster, ArtKey  string
	Status          string
	Avail           cards.Avail
	Fingerprint     string
}

// CardOf is c, an item of namespace ns, as a card.
func CardOf(ns string, c *pb.LibraryCard) Card {
	a := c.GetAvailability()
	return Card{
		Namespace: ns, Name: c.GetName(), Kind: cards.KindOf(c.GetKind()), Tab: cards.Tab(c.GetTab()),
		Title: c.GetTitle(), Year: c.GetYear(), Monitored: c.GetMonitored(), Phase: c.GetPhase(), HasFile: c.GetHasFile(),
		Profile: c.GetQualityProfile(), Poster: c.GetPoster(), ArtKey: c.GetArtKey(), Status: c.GetStatus(),
		Avail: cards.Avail{
			Have: a.GetHave(), Flight: a.GetFlight(), Missing: a.GetMissing(), Total: a.GetTotal(),
			Wanted: a.GetWanted(), Cutoff: a.GetCutoff(), Deleting: a.GetDeleting(),
		},
		Fingerprint: c.GetFingerprint(),
	}
}

// CardsOf are cs, items of namespace ns, as cards.
func CardsOf(ns string, cs []*pb.LibraryCard) []Card {
	out := make([]Card, len(cs))
	for i, c := range cs {
		out[i] = CardOf(ns, c)
	}
	return out
}

// CardID names a library card: the stream's manifest lists cards by it,
// ui/assets/js/library.js finds, morphs, moves and drops them by it (a
// morphed card keeps its node -- its loaded poster, its hover state, its
// tooltip), and an A-Z letter links to its first title's card by it.
func CardID(kind mediakind.Kind, ns, name string) string {
	return "card-" + string(kind) + "-" + ns + "-" + name
}

// id is the card's CardID.
func (c Card) id() string { return CardID(c.Kind, c.Namespace, c.Name) }

// path is the card's item's page.
func (c Card) path() string { return "/library/" + c.Namespace + "/" + string(c.Kind) + "/" + c.Name }

// LibraryManifest is a library-manifest's data, the stream's event and the
// page's inline #library-manifest alike: "total <n>", the tab's item count,
// then a line per card the view keeps, in order, of its CardID and its
// fingerprint.
func LibraryManifest(ns string, entries []*pb.LibraryManifestEntry, total int) string {
	var b strings.Builder
	b.Grow(16 + len(entries)*64)
	b.WriteString("total ")
	b.WriteString(strconv.Itoa(total))
	for _, e := range entries {
		b.WriteByte('\n')
		b.WriteString(CardID(cards.KindOf(e.GetKind()), ns, e.GetName()))
		b.WriteByte(' ')
		b.WriteString(e.GetFingerprint())
	}
	return b.String()
}

// LibraryPage is what a tab's page renders of its query: its leading cards
// (LibraryFirstCards) and, when the view keeps more, the rest of them in
// order as empty roots (Blanks), which ui/assets/js/library.js fills as the
// reader approaches. Namespace names a card the stream adds (data-ns).
type LibraryPage struct {
	Namespace string
	Cards     []Card
	Rest      []Card
	Kept      int
}

// Blanks are the manifest's entries after the cards rendered whole, as the
// cards of empty roots: a name, a kind and a fingerprint.
func Blanks(ns string, entries []*pb.LibraryManifestEntry, rendered []Card) []Card {
	whole := make(map[string]bool, len(rendered))
	for _, c := range rendered {
		whole[c.id()] = true
	}
	out := make([]Card, 0, max(len(entries)-len(rendered), 0))
	for _, e := range entries {
		c := Card{Namespace: ns, Name: e.GetName(), Kind: cards.KindOf(e.GetKind()), Fingerprint: e.GetFingerprint()}
		if !whole[c.id()] {
			out = append(out, c)
		}
	}
	return out
}
