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

package recommendtest

import (
	"fmt"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
)

// The kinds of title Complements adds, by the prefix of their names.
const (
	// ComplementPrefix names the films that carry the crime cluster's
	// keywords in another genre, era and language, and share no person,
	// franchise or similar list with it.
	ComplementPrefix = "complement"
	// DecoyPrefix names the films of no theme at all: nothing in common with
	// the crime cluster, but what a dull pair shares.
	DecoyPrefix = "decoy"
	// NearPrefix names the films that look like the crime cluster and say
	// nothing of its themes: its genres, its era and its cast, with no
	// director, franchise or similar list of it. Only their surface rules
	// them out.
	NearPrefix = "near"
)

// FarID is the id of the n-th title Complements adds, of prefix.
func FarID(prefix string, n int) string {
	return recommend.TitleID(recommend.KindMovie, farBase(prefix)+int64(n))
}

func farBase(prefix string) int64 {
	switch prefix {
	case ComplementPrefix:
		return 800
	case DecoyPrefix:
		return 850
	}
	return 900
}

// Complements are films to add to Catalog for the far ask: eight of each
// prefix. A complement is French, a documentary of the 1950s that holds
// the crime cluster's keywords; a decoy holds none of them; a near has
// the crime cluster's own genres, era and cast and none of its keywords.
func Complements() []recommend.Title {
	var out []recommend.Title
	for i := range 8 {
		base := recommend.Title{
			Kind: recommend.KindMovie, Runtime: 95, Certification: "PG", Rating: 8, Votes: 6000,
			OnServer: true, Section: Section, AddedAt: Now.Add(-90 * Day),
		}
		c := base
		c.TmdbID = farBase(ComplementPrefix) + int64(i)
		c.ID = recommend.TitleID(c.Kind, c.TmdbID)
		c.Title, c.Name = fmt.Sprintf("%s %02d", ComplementPrefix, i), fmt.Sprintf("%s-%02d", ComplementPrefix, i)
		c.Year, c.Language = 1953+int32(i), "fr"
		c.Genres = []string{"documentary"}
		c.Keywords = []string{"heist", "betrayal", "noir", fmt.Sprintf("complement-theme-%d", i)}
		c.Directors, c.Cast = []string{fmt.Sprintf("Clouzot %d", i)}, []string{fmt.Sprintf("Gabin %d", i)}
		c.Franchise = fmt.Sprintf("The French Reel %d", i)
		out = append(out, c)

		d := base
		d.TmdbID = farBase(DecoyPrefix) + int64(i)
		d.ID = recommend.TitleID(d.Kind, d.TmdbID)
		d.Title, d.Name = fmt.Sprintf("%s %02d", DecoyPrefix, i), fmt.Sprintf("%s-%02d", DecoyPrefix, i)
		d.Year, d.Language = 2011+int32(i), "ja"
		d.Genres = []string{"animation"}
		d.Keywords = []string{fmt.Sprintf("decoy-theme-%d", i)}
		d.Directors, d.Cast = []string{fmt.Sprintf("Kon %d", i)}, []string{fmt.Sprintf("Voice %d", i)}
		d.Franchise = fmt.Sprintf("The Decoy Reel %d", i)
		out = append(out, d)

		n := base
		n.TmdbID = farBase(NearPrefix) + int64(i)
		n.ID = recommend.TitleID(n.Kind, n.TmdbID)
		n.Title, n.Name = fmt.Sprintf("%s %02d", NearPrefix, i), fmt.Sprintf("%s-%02d", NearPrefix, i)
		n.Year, n.Language, n.Certification = 1990+int32(i%8), "en", "R"
		n.Genres = []string{"crime", "drama"}
		n.Keywords = []string{fmt.Sprintf("near-theme-%d", i)}
		n.Directors, n.Cast = []string{fmt.Sprintf("Lumet %d", i)}, []string{"Pacino", "DeNiro", "Pesci"}
		n.Franchise = fmt.Sprintf("The Near Reel %d", i)
		out = append(out, n)
	}
	return out
}

// FarProfileTitles is Catalog with Complements added.
func FarProfileTitles() []recommend.Title { return append(Catalog(), Complements()...) }

// FarProfile is the taste of the person who did watches over
// FarProfileTitles.
func FarProfile(managed bool, mem *memory.Record, watches ...Watch) *profile.Profile {
	titles := FarProfileTitles()
	return profile.Build(Record(managed, titles, watches...), titles, mem, Now)
}
