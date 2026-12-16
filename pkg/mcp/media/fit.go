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
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mediactl/clustarr/pkg/recommend"
)

// ToolFit is the sixth tool (§6.3): a title checked against one pool.
const ToolFit = "fit_titles"

// MaxFit is how many titles fit_titles checks in a call.
const MaxFit = 10

// The bars of §5.8's bands.
const (
	// ComplementSurface is the most surface likeness to any seed a
	// complement may have; ComplementEthos the least ethos likeness it needs.
	ComplementSurface = 0.25
	ComplementEthos   = 0.3
	// NeighbourLikeness is the likeness to a seed at which a title is its
	// neighbour even when its fit is under the pool's floor.
	NeighbourLikeness = 0.3
)

// PoolFit is a title's fit to one pool.
type PoolFit struct {
	Pool string  `json:"pool"`
	Fit  float64 `json:"fit"`
}

// Fit is what fit_titles says of one title (§6.3).
type Fit struct {
	// Pools are its two best pools by fit.
	Pools []PoolFit `json:"pools,omitempty"`
	// Pool is the pool the band and the likenesses are for.
	Pool string `json:"pool,omitempty"`
	// Surface is its greatest surface likeness to a seed of the pool, Ethos
	// its overlap with the pool's ethos keywords, rarer keywords counting
	// more; zero with no ethos yet.
	Surface float64 `json:"surface"`
	Ethos   float64 `json:"ethos"`
	// Dislike is the dislike it is nearest, with its likeness.
	Dislike     string  `json:"dislike,omitempty"`
	DislikeLike float64 `json:"dislikeLikeness,omitempty"`
	// Band is neighbour, complement, far or ruled out.
	Band string `json:"band"`
}

type fitArgs struct {
	IDs  []string `json:"ids"`
	Pool string   `json:"pool"`
}

func fitSchema() map[string]any {
	return object(nil, map[string]any{
		"pools": list("its two best pools", object(nil, map[string]any{"pool": str("pool id"), "fit": map[string]any{"type": "number"}}), 2),
		"pool":  str("the pool the band is for"), "surface": map[string]any{"type": "number"},
		"ethos": map[string]any{"type": "number"}, "dislike": str("the dislike it is nearest"),
		"dislikeLikeness": map[string]any{"type": "number"}, "band": str("neighbour, complement, far or ruled out"),
	})
}

func (s *Server) addFit(add func(name, desc string, ann *mcp.ToolAnnotations, in map[string]any, h func(context.Context, json.RawMessage) *mcp.CallToolResult), open *mcp.ToolAnnotations) {
	add(ToolFit,
		"Check up to ten titles against what they like: each one's score, the two pools it fits best, how it stands to one pool, the dislike it is nearest and its band. Call it on a title a tool showed you, before you put it on a row. Do not call it for a title already in the window.",
		open, object([]string{"ids"}, map[string]any{
			"ids":  list("ids of the titles", str("a title id"), MaxFit),
			"pool": str("the pool to judge them against, like p3; each title's best pool if left out"),
		}), s.fitTitles)
}

// ethosWeights is each keyword's weight in an ethos overlap: the rarer a
// keyword is among the person's titles the more it counts.
func (s *Server) ethosWeight(kw string) float64 {
	s.dfOnce.Do(func() {
		s.df = map[string]int{}
		for _, t := range s.byID {
			seen := map[string]bool{}
			for _, k := range t.Keywords {
				if k = strings.ToLower(k); !seen[k] {
					seen[k] = true
					s.df[k]++
				}
			}
		}
	})
	return math.Log(1 + float64(len(s.byID)+1)/float64(s.df[strings.ToLower(kw)]+1))
}

// ethosLikeness is the overlap of t's keywords with the pool's ethos
// keywords, 0 to 1.
func (s *Server) ethosLikeness(t recommend.Title, p recommend.Pool) float64 {
	if len(p.EthosKeywords) == 0 {
		return 0
	}
	has := map[string]bool{}
	for _, k := range t.Keywords {
		has[strings.ToLower(k)] = true
	}
	var hit, all float64
	for _, k := range p.EthosKeywords {
		w := s.ethosWeight(k)
		all += w
		if has[strings.ToLower(k)] {
			hit += w
		}
	}
	if all == 0 {
		return 0
	}
	return hit / all
}

// bandOf is §5.8's band of t to pool p.
func (s *Server) bandOf(t recommend.Title, p recommend.Pool, fit, surface, ethos float64) string {
	tt := s.p.Taste
	if tt.RuledOut(t.ID) {
		return string(recommend.BandRuledOut)
	}
	if fit >= p.Floor && fit > 0 {
		return string(recommend.BandNeighbour)
	}
	for _, seed := range p.Seeds() {
		st, ok := s.title0(seed)
		if !ok {
			continue
		}
		if slices.Contains(st.Similar, t.ID) || t.Franchise != "" && t.Franchise == st.Franchise ||
			len(intersectFold(t.Directors, st.Directors)) > 0 {
			return string(recommend.BandNeighbour)
		}
	}
	if surface <= ComplementSurface && ethos >= ComplementEthos {
		return string(recommend.BandComplement)
	}
	return string(recommend.BandFar)
}

func (s *Server) title0(id string) (recommend.Title, bool) {
	if t, ok := s.byID[id]; ok {
		return t, true
	}
	return s.p.Taste.Title(id)
}

func intersectFold(a, b []string) []string {
	var out []string
	for _, x := range a {
		if slices.ContainsFunc(b, func(y string) bool { return strings.EqualFold(x, y) }) {
			out = append(out, x)
		}
	}
	return out
}

// fitOf works out what fit_titles says of t against pool want, or its best
// pool when want is empty.
func (s *Server) fitOf(t recommend.Title, want string) (Fit, string) {
	tt := s.p.Taste
	pools := s.poolsFor(t)
	type pf struct {
		p   recommend.Pool
		fit float64
	}
	var fits []pf
	for _, p := range pools {
		fits = append(fits, pf{p, tt.Fit(t.ID, p)})
	}
	slices.SortStableFunc(fits, func(a, b pf) int { return cmp.Compare(b.fit, a.fit) })
	var f Fit
	for _, x := range fits[:min(2, len(fits))] {
		f.Pools = append(f.Pools, PoolFit{Pool: x.p.ID, Fit: round2(x.fit)})
	}
	for _, d := range tt.Watched() {
		if d.Role != recommend.RoleDislike {
			continue
		}
		if l := tt.Likeness(t.ID, d.ID); l > f.DislikeLike {
			f.Dislike, f.DislikeLike = d.ID, round2(l)
		}
	}
	var target *pf
	switch {
	case want != "":
		for i := range fits {
			if strings.EqualFold(fits[i].p.ID, want) {
				target = &fits[i]
			}
		}
		if target == nil {
			return f, fmt.Sprintf("No pool %s for %s.", want, t.ID)
		}
	case len(fits) > 0:
		target = &fits[0]
	}
	if target == nil {
		f.Band = string(recommend.BandFar)
		if tt.RuledOut(t.ID) {
			f.Band = string(recommend.BandRuledOut)
		}
		return f, "They have no pool of this kind yet; the band is not worked out."
	}
	f.Pool = target.p.ID
	for _, seed := range target.p.Seeds() {
		f.Surface = max(f.Surface, tt.Surface(t.ID, seed))
	}
	f.Surface = round2(f.Surface)
	f.Ethos = round2(s.ethosLikeness(t, target.p))
	f.Band = s.bandOf(t, target.p, target.fit, f.Surface, f.Ethos)
	note := ""
	if len(target.p.EthosKeywords) == 0 {
		note = target.p.ID + " has no ethos yet, so no title is a complement to it."
	}
	return f, note
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func (s *Server) fitTitles(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
	var a fitArgs
	if bad := decode(raw, &a); bad != nil {
		return bad
	}
	if len(a.IDs) == 0 {
		return problem("Give the ids of up to %d titles.", MaxFit)
	}
	if len(a.IDs) > MaxFit {
		a.IDs = a.IDs[:MaxFit]
	}
	ans := answer{Total: len(a.IDs)}
	var lines, notes []string
	for _, id := range a.IDs {
		t, err := s.title(ctx, id)
		if err != nil {
			notes = append(notes, err.Error())
			continue
		}
		row, _ := s.rowOf(t)
		f, note := s.fitOf(t, a.Pool)
		row.Fit = &f
		ans.Rows = append(ans.Rows, row)
		if s.shown.Add(t.ID, ToolFit) {
			ans.New++
		}
		if note != "" {
			notes = append(notes, note)
		}
		var line strings.Builder
		fmt.Fprintf(&line, "%s · %s (%d)", t.ID, t.Title, t.Year)
		if row.Score != nil {
			fmt.Fprintf(&line, " · score %.1f, confidence %.1f", *row.Score, *row.Confidence)
		}
		for _, p := range f.Pools {
			fmt.Fprintf(&line, " · fits %s at %.2f", p.Pool, p.Fit)
		}
		if f.Pool != "" {
			fmt.Fprintf(&line, " · to %s: surface %.2f, ethos %.2f", f.Pool, f.Surface, f.Ethos)
		}
		if f.Dislike != "" {
			fmt.Fprintf(&line, " · nearest dislike %s %s at %.2f", f.Dislike, s.name(f.Dislike), f.DislikeLike)
		}
		line.WriteString(" · " + f.Band + " · " + row.State)
		lines = append(lines, line.String())
	}
	ans.Shown = len(ans.Rows)
	ans.Note = strings.Join(notes, " ")
	text := strings.Join(lines, "\n")
	if ans.Note != "" {
		text += "\n" + ans.Note
	}
	r := textResult(text)
	r.StructuredContent = ans
	r.IsError = ans.Shown == 0
	return r
}
