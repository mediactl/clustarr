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

package recommend

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/mediactl/clustarr/pkg/llm"
)

const (
	// MaxPicks is how many of each kind the page shows.
	MaxPicks = 12
	// maxTokens bounds one answer, a reasoning model's reasoning included:
	// twelve reasons and their reasoning came to about 2,000 tokens on
	// gpt-oss-20b.
	maxTokens = 6000
)

// Asker is the model: llm.Client.JSON.
type Asker interface {
	JSON(ctx context.Context, req llm.Request, out any) (llm.Usage, error)
}

type answer struct {
	Picks []struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	} `json:"picks"`
}

// Rank asks the model to choose and explain up to MaxPicks of one kind's
// candidates for the person, and returns them as picks in its order. Ids
// the model gives that are not candidates, and repeats, are dropped; the
// schema allows none, but a server may not hold the model to it.
func Rank(ctx context.Context, m Asker, task Task, kind Kind) ([]Pick, error) {
	var cands []Candidate
	for _, c := range task.Candidates {
		if c.Kind == kind {
			cands = append(cands, c)
		}
	}
	if len(cands) == 0 {
		return nil, nil
	}
	ids := make([]any, len(cands))
	byID := make(map[string]Candidate, len(cands))
	for i, c := range cands {
		id := "c" + strconv.Itoa(i+1)
		ids[i] = id
		byID[id] = c
	}
	req := llm.Request{
		SchemaName: "picks",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"picks": map[string]any{
					"type":     "array",
					"maxItems": MaxPicks,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":     map[string]any{"type": "string", "enum": ids},
							"reason": map[string]any{"type": "string"},
						},
						"required":             []any{"id", "reason"},
						"additionalProperties": false,
					},
				},
			},
			"required":             []any{"picks"},
			"additionalProperties": false,
		},
		Messages: []llm.Message{
			{Role: "system", Content: systemPrompt(kind)},
			{Role: "user", Content: userPrompt(task, kind, cands)},
		},
		MaxTokens: maxTokens,
	}
	var a answer
	if _, err := m.JSON(ctx, req, &a); err != nil {
		return nil, err
	}
	var out []Pick
	seen := map[string]bool{}
	for _, p := range a.Picks {
		c, ok := byID[p.ID]
		if !ok || seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		out = append(out, pickOf(c, strings.TrimSpace(p.Reason), len(out)+1))
		if len(out) == MaxPicks {
			break
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no candidate chosen", llm.ErrBadAnswer)
	}
	return out, nil
}

// Fallback is one kind's best MaxPicks candidates by score, with no reason:
// what the page shows when the model cannot be asked.
func Fallback(task Task, kind Kind) []Pick {
	var out []Pick
	for _, c := range task.Candidates {
		if c.Kind == kind {
			out = append(out, pickOf(c, "", len(out)+1))
			if len(out) == MaxPicks {
				break
			}
		}
	}
	return out
}

func pickOf(c Candidate, reason string, rank int) Pick {
	return Pick{
		Kind: c.Kind, Title: c.Title, Year: c.Year, TmdbID: c.TmdbID, TvdbID: c.TvdbID,
		Reason: reason, Because: c.Because, Rank: rank,
	}
}

func noun(kind Kind) string {
	if kind == KindSeries {
		return "TV series"
	}
	return "films"
}

func systemPrompt(kind Kind) string {
	return "You recommend " + noun(kind) + " to one person from their viewing history. " +
		"Choose only from the numbered candidates, by their id. Prefer titles that fit the person's " +
		"evident tastes across several things they watched, not only one. Give up to " + strconv.Itoa(MaxPicks) +
		" picks, best first, each with one short sentence on why this person would enjoy it, naming what " +
		"it shares with what they watched: its tone, themes or kind of story. Never name a director, writer, actor " +
		"or studio, and state no fact about a title beyond what the lists say: a reason that is wrong is worse " +
		"than one that is plain. Answer in JSON."
}

func userPrompt(task Task, kind Kind, cands []Candidate) string {
	var b strings.Builder
	b.WriteString("Recently watched, newest first:\n")
	for _, w := range task.Recent {
		b.WriteString("- ")
		b.WriteString(label(w))
		if w.Kind == KindSeries {
			b.WriteString(" [TV]")
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "\nCandidate %s (id: title, and what it is recommended beside):\n", noun(kind))
	for i, c := range cands {
		fmt.Fprintf(&b, "c%d: %s", i+1, c.Title)
		if c.Year > 0 {
			fmt.Fprintf(&b, " (%d)", c.Year)
		}
		if len(c.Because) > 0 {
			b.WriteString(" -- beside ")
			b.WriteString(strings.Join(c.Because, ", "))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func itoa(n int32) string { return strconv.FormatInt(int64(n), 10) }
