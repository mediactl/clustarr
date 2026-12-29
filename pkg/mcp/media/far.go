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

package media

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/window"
)

// farText is what the far ask is given (§5.8): each source with its seeds,
// their keywords and the notes about it, and then its complement candidates,
// which the harness took from the band and which are all the answer may
// name.
func (s *Server) farText(context.Context) (string, error) {
	if len(s.p.Far) == 0 {
		return "No sources.", nil
	}
	var b strings.Builder
	for _, src := range s.p.Far {
		fmt.Fprintf(&b, "Source %s: ", src.Key)
		if len(src.Seeds) == 1 {
			b.WriteString("one seed.\n")
		} else {
			fmt.Fprintf(&b, "%d seeds.\n", len(src.Seeds))
		}
		for _, id := range src.Seeds {
			t, ok := s.title0(id)
			if !ok {
				continue
			}
			b.WriteString("Seed " + window.Head(t) + "\n")
			if len(t.Keywords) > 0 {
				b.WriteString("       keywords: " + strings.Join(t.Keywords, ", ") + "\n")
			}
		}
		if mp, ok := s.farPool(src.Pool); ok && mp.Ethos != "" {
			b.WriteString("Ethos you gave it: " + mp.Ethos)
			if len(mp.EthosKeywords) > 0 {
				b.WriteString(" (" + strings.Join(mp.EthosKeywords, ", ") + ")")
			}
			b.WriteString("\n")
		}
		for _, n := range s.p.Memory.Notes {
			if n.Pool == src.Pool || slices.ContainsFunc(n.Evidence, func(e string) bool { return slices.Contains(src.Seeds, e) }) {
				fmt.Fprintf(&b, "Note n%d [%s]: %s\n", n.N, n.Strength, n.Text)
			}
		}
		b.WriteString("Candidates for " + src.Key + ":\n")
		for _, id := range src.Candidates {
			t, ok := s.title0(id)
			if !ok {
				continue
			}
			s.shown.Add(id, "far")
			e := s.entryOf(t)
			b.WriteString(window.Line(t, e, window.Note(e)) + "\n")
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String()), nil
}

// farPool is the memory's entry for a pool.
func (s *Server) farPool(id string) (poolEthos, bool) {
	for _, p := range s.p.Memory.Pools {
		if p.ID == id {
			return poolEthos{p.Ethos, p.EthosKeywords}, true
		}
	}
	return poolEthos{}, false
}

type poolEthos struct {
	Ethos         string
	EthosKeywords []string
}

// farAskText is the ask of Something different.
func (s *Server) farAskText(d recommend.Declared, rowSize int) string {
	return fmt.Sprintf("Ask: far. For each source above, first write its ethos: one sentence of at most 30 words on what its seed or seeds are about beneath their genre, and up to six of the seeds' own keywords that carry it, leaving out the incidental ones, the city and the trade. "+
		"Then choose up to %d complements across the sources, from each source's candidates only. "+
		"A complement is related to a source without being its neighbour: it has the same nerve in another genre, era, country or form. The candidates are already no nearer than that, but being listed does not make one a complement: leave out a title that only shares a theme in name, and do not fill the row. A title that is the nearest thing to a seed is not one. "+
		"For each, name its source; in shares, what it shares with the ethos; in differs, how it differs from the seed or seeds; and give a reason of at most 25 words addressed to the person, built from the two. If you cannot say both in a sentence, it is not a complement. "+
		"A source with no ethos yet gets its ethos from this answer, so write it from its seeds; fit_titles has no band to report for it. A leap asks more of them, so choose the better film. Recommend only titles the candidates above list."+passedText, rowSize)
}
