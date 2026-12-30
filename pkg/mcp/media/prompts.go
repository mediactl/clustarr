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
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/prompt"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/pkg/recommend/window"
)

// PromptShelf is the prompt that assembles a turn's session (§6.5).
const PromptShelf = "recommend_shelf"

// The asks of a turn (§7.3). AskNear, AskTop and AskFar are built.
const (
	AskNear = "near"
	AskTop  = "top"
	AskFar  = "far"
)

// MixShown is how many genres the target mix names.
const MixShown = 6

func (s *Server) addPrompts() {
	s.MCP.AddPrompt(&mcp.Prompt{
		Name:        PromptShelf,
		Title:       "Recommend a shelf",
		Description: "The standing prompt followed by the resources of a turn's session, in the order that keeps its start the same from turn to turn.",
		Arguments: []*mcp.PromptArgument{
			{Name: "collection", Description: "the shelf's name", Required: true},
			{Name: "ask", Description: "near, top or far", Required: false},
			{Name: "turn", Description: "update or rebuild", Required: false},
		},
	}, s.shelfPrompt)
}

// shelfPrompt returns the session of §7.2: the standing prompt and the
// server's instructions, then the ledger, the profile, the pools and dislikes, the habits,
// the activity, the notes, the shelf, and this ask's candidates, the
// collection's prompt, the target mix and the ask.
func (s *Server) shelfPrompt(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	args := req.Params.Arguments
	d, ok := s.declared(args["collection"])
	if !ok {
		return nil, advise("No shelf %q. The shelves are: %s.", args["collection"], s.shelfNames())
	}
	ask := cmp.Or(args["ask"], AskTop)
	if ask != AskTop && ask != AskNear && ask != AskFar {
		return nil, advise("There is no %s ask. Use near, top or far.", ask)
	}
	turn := cmp.Or(args["turn"], recommend.TurnUpdate)
	if turn != recommend.TurnUpdate && turn != recommend.TurnRebuild {
		return nil, advise("Unknown turn %q. Use update or rebuild.", turn)
	}
	size := window.UpdateSize
	if turn == recommend.TurnRebuild {
		size = window.RebuildSize
	}

	var msgs []*mcp.PromptMessage
	text := func(t string) {
		msgs = append(msgs, &mcp.PromptMessage{Role: "user", Content: &mcp.TextContent{Text: t}})
	}
	embed := func(uri, mime, t string, priority float64) {
		msgs = append(msgs, &mcp.PromptMessage{Role: "user", Content: &mcp.EmbeddedResource{
			Resource:    &mcp.ResourceContents{URI: uri, MIMEType: mime, Text: t},
			Annotations: ann(priority, s.p.Taste.Now()),
		}})
	}
	// Part 1: the standing prompt and the server's instructions.
	text(prompt.Standing + "\n\n" + Instructions)
	// Parts 2 to 5, the same text from turn to turn until the ledger is
	// rewritten.
	for _, r := range []struct {
		uri  string
		prio float64
		text func(context.Context) (string, error)
	}{
		{URILedger, 1.0, s.ledgerText},
		{URIProfile, 0.9, s.profileText},
		{URIPools, 1.0, s.poolsText},
		{URIDislikes, 0.9, s.dislikesText},
		{URIHabits, 0.6, s.habitsText},
		{URIActivity, 0.9, s.activityText},
		{URINotes, 0.9, s.notesText},
	} {
		t, err := r.text(ctx)
		if err != nil {
			return nil, err
		}
		embed(r.uri, "text/plain", t, r.prio)
	}
	// Part 6: the row this ask is for.
	embed("clustarr://me/shelf/"+d.Name, "text/plain", s.shelfText(d), 0.9)
	// Part 7: this ask's candidates and the ask.
	if ask == AskNear {
		t, err := s.rowsText(ctx)
		if err != nil {
			return nil, err
		}
		embed(URIRows, "text/plain", t, 0.9)
		text(s.nearText(d))
		return &mcp.GetPromptResult{Description: "Rows beside Top picks for " + d.Name, Messages: msgs}, nil
	}
	if ask == AskFar {
		t, err := s.farText(ctx)
		if err != nil {
			return nil, err
		}
		embed(URIFar, "text/plain", t, 0.9)
		text(s.farAskText(d, rows.FarSize))
		return &mcp.GetPromptResult{Description: "Something different for " + d.Name, Messages: msgs}, nil
	}
	embed(fmt.Sprintf("clustarr://me/window/%s?size=%d", d.Name, size), "text/plain", s.windowText(d, size), 0.9)
	var tail []string
	if d.Prompt != "" {
		tail = append(tail, fmt.Sprintf("The shelf's owner asks: %s; every title must answer it.", d.Prompt))
	}
	if mix := s.mixText(d); mix != "" {
		tail = append(tail, "Target mix, from their positive weight: "+mix+".")
	}
	tail = append(tail, s.askText(d, turn))
	text(strings.Join(tail, "\n"))
	return &mcp.GetPromptResult{Description: "Top picks for " + d.Name, Messages: msgs}, nil
}

// passedText says what an answer's passed is for, at the end of each ask.
//
// talos, 2026-12-16: with no word on it, answers put under passed the titles
// they had placed, with how they ranked them ("Promoted to first", "kept as
// a pick, but ..."), and titles a rebuild's window had not shown ("not in
// the window this turn"), and each was then refused for 180 days.
const passedText = " In passed, name only a title you judged wrong for them, with why from the evidence, and leave it off every row. A title you placed is not passed over, however low; nor is one that was only not shown this turn. An empty passed is a good answer."

// askText is the ask of the top row.
func (s *Server) askText(d recommend.Declared, turn string) string {
	out := fmt.Sprintf("Ask: top. Fill Top picks for %s with %d titles of kind %s, in order, best first: the row has %d places, and one you leave open is filled without you. Name fewer only when fewer titles that may go on it were shown. Recommend only titles shown above or by a tool this turn."+passedText, d.Name, d.Limit, d.Kind, d.Limit)
	if turn == recommend.TurnRebuild {
		return out + " This is a rebuild: any title may change."
	}
	keep := len(s.p.Memory.Rows[d.UID]["top"])
	return out + fmt.Sprintf(" This is an update: keep what stands unless they watched it, ignored it or the evidence turned; change at most %d of its %d titles beyond that.", (keep+4)/5, keep)
}

// nearText is the ask of the rows beside Top picks: order each, say why, and
// leave out what does not belong.
func (s *Server) nearText(d recommend.Declared) string {
	return fmt.Sprintf("Ask: near. Order each row above, best first, and give every title a reason. You may leave a title out. You may add a title only if a tool showed it to you this turn and it is on the server, unwatched and on no other row; check it with fit_titles first. "+
		"Each list is the whole row, at most %d titles; a row you leave with fewer than %d stands as it is. "+
		"For Up next, name in after the recent title each pick follows, and write the reason from it, like: After The Master: ... "+
		"For a panel, give its seed, and say what each title shares with it. For a pool's own panel give its pool, and a name of at most five words for what its titles share only if it has none. Recommend only titles the rows above or a tool showed this turn."+passedText, d.Limit, recommend.MinRowPicks)
}

// mixText is the share of each genre in the person's positive weight, the
// target for the shelf (§7.1): a taste that is 60% one genre does not
// produce a shelf that is all of it.
func (s *Server) mixText(d recommend.Declared) string {
	share := map[string]float64{}
	var total float64
	for _, w := range s.p.Taste.Watched() {
		pull := w.Pull()
		if pull <= 0 {
			continue
		}
		t, ok := s.byID[w.ID]
		if !ok {
			t, ok = s.p.Taste.Title(w.ID)
		}
		if !ok || t.Kind != d.Kind || len(t.Genres) == 0 {
			continue
		}
		for _, g := range t.Genres {
			share[strings.ToLower(g)] += pull / float64(len(t.Genres))
		}
		total += pull
	}
	if total == 0 {
		return ""
	}
	keys := make([]string, 0, len(share))
	for g := range share {
		keys = append(keys, g)
	}
	slices.SortFunc(keys, func(a, b string) int { return cmp.Or(cmp.Compare(share[b], share[a]), strings.Compare(a, b)) })
	var parts []string
	for _, g := range keys[:min(len(keys), MixShown)] {
		parts = append(parts, fmt.Sprintf("%s %d%%", g, int(share[g]/total*100+0.5)))
	}
	return strings.Join(parts, ", ")
}
