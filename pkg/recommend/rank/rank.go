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

// Package rank asks a model to choose or name titles for an Ask.
package rank

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// Asker is the model: llm.Client.JSON.
type Asker interface {
	JSON(ctx context.Context, req llm.Request, out any) (llm.Usage, error)
}

// maxTokens bounds one answer, a reasoning model's reasoning included:
// twelve reasons and their reasoning came to about 2,000 tokens on
// gpt-oss-20b.
func maxTokens(limit int) int { return min(4000+250*limit, 28000) }

// limitOf is a's limit, within 1 and recommend.MaxLimit.
func limitOf(a recommend.Ask) int { return min(max(a.Limit, 1), recommend.MaxLimit) }

type chosen struct {
	Picks []struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	} `json:"picks"`
}

// Choose asks the model to choose and explain up to a.Limit of a's
// candidates, and returns them as picks in its order. Ids the model gives
// that are not candidates, and repeats, are dropped; the schema allows
// none, but a server may not hold the model to it.
func Choose(ctx context.Context, m Asker, a recommend.Ask) ([]recommend.Pick, error) {
	if len(a.Candidates) == 0 {
		return nil, nil
	}
	limit := limitOf(a)
	ids := make([]any, len(a.Candidates))
	byID := make(map[string]recommend.Candidate, len(a.Candidates))
	for i, c := range a.Candidates {
		id := "c" + strconv.Itoa(i+1)
		ids[i] = id
		byID[id] = c
	}
	req := llm.Request{
		SchemaName: "picks",
		Schema: object("picks", limit, map[string]any{
			"id":     map[string]any{"type": "string", "enum": ids},
			"reason": map[string]any{"type": "string"},
		}, "id", "reason"),
		Messages: []llm.Message{
			{Role: "system", Content: systemPrompt(a, true)},
			{Role: "user", Content: userPrompt(a)},
		},
		MaxTokens: maxTokens(limit),
	}
	var ans chosen
	if _, err := m.JSON(ctx, req, &ans); err != nil {
		return nil, err
	}
	var out []recommend.Pick
	seen := map[string]bool{}
	for _, p := range ans.Picks {
		c, ok := byID[p.ID]
		if !ok || seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		out = append(out, pickOf(c, strings.TrimSpace(p.Reason), len(out)+1))
		if len(out) == limit {
			break
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no candidate chosen", llm.ErrBadAnswer)
	}
	return out, nil
}

type named struct {
	Titles []struct {
		Title  string `json:"title"`
		Year   int32  `json:"year"`
		Reason string `json:"reason"`
	} `json:"titles"`
}

// Suggest asks the model to name up to a.Limit titles of a.Kind of its
// own, and returns them as picks with no TMDB id: the caller looks each up
// by its title and year. Repeats are dropped.
func Suggest(ctx context.Context, m Asker, a recommend.Ask) ([]recommend.Pick, error) {
	limit := limitOf(a)
	req := llm.Request{
		SchemaName: "titles",
		Schema: object("titles", limit, map[string]any{
			"title":  map[string]any{"type": "string"},
			"year":   map[string]any{"type": "integer"},
			"reason": map[string]any{"type": "string"},
		}, "title", "year", "reason"),
		Messages: []llm.Message{
			{Role: "system", Content: systemPrompt(a, false)},
			{Role: "user", Content: userPrompt(a)},
		},
		MaxTokens: maxTokens(limit),
	}
	var ans named
	if _, err := m.JSON(ctx, req, &ans); err != nil {
		return nil, err
	}
	var out []recommend.Pick
	seen := map[string]bool{}
	for _, t := range ans.Titles {
		title := strings.TrimSpace(t.Title)
		k := strings.ToLower(title) + "\x00" + strconv.Itoa(int(t.Year))
		if title == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, recommend.Pick{Kind: a.Kind, Title: title, Year: max(t.Year, 0), Reason: strings.TrimSpace(t.Reason), Rank: len(out) + 1})
		if len(out) == limit {
			break
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no title named", llm.ErrBadAnswer)
	}
	return out, nil
}

// Fallback is a's best a.Limit candidates by score, with no reason: what
// stands when the model cannot be asked.
func Fallback(a recommend.Ask) []recommend.Pick {
	limit := limitOf(a)
	var out []recommend.Pick
	for _, c := range a.Candidates {
		out = append(out, pickOf(c, "", len(out)+1))
		if len(out) == limit {
			break
		}
	}
	return out
}

// object is the schema of an answer: {list: [items]}, at most limit.
func object(list string, limit int, props map[string]any, required ...any) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			list: map[string]any{
				"type":     "array",
				"maxItems": limit,
				"items": map[string]any{
					"type":                 "object",
					"properties":           props,
					"required":             required,
					"additionalProperties": false,
				},
			},
		},
		"required":             []any{list},
		"additionalProperties": false,
	}
}

func pickOf(c recommend.Candidate, reason string, rank int) recommend.Pick {
	return recommend.Pick{
		Kind: c.Kind, Title: c.Title, Year: c.Year, TmdbID: c.TmdbID, TvdbID: c.TvdbID, Poster: c.Poster,
		Reason: reason, Because: c.Because, Rank: rank,
	}
}

func noun(kind recommend.Kind) string {
	if kind == recommend.KindSeries {
		return "TV series"
	}
	return "films"
}

func systemPrompt(a recommend.Ask, grounded bool) string {
	var b strings.Builder
	b.WriteString("You recommend " + noun(a.Kind))
	if len(a.Recent) > 0 {
		b.WriteString(" from what the people you recommend to have watched")
	}
	b.WriteString(". ")
	if a.Prompt != "" {
		b.WriteString("They ask for something particular; every title must answer it. ")
	}
	if grounded {
		if a.InLibrary {
			b.WriteString("Every candidate is already in their library and they have not watched it: choose what they " +
				"would most like to watch next. ")
		}
		b.WriteString("Choose only from the numbered candidates, by their id. ")
		if len(a.Recent) > 0 {
			b.WriteString("Prefer candidates that fit their evident tastes across several things they enjoyed, not only one. ")
		}
	} else {
		b.WriteString("Name real, released " + noun(a.Kind) + " by their original title and first release year. ")
		if len(a.Recent) > 0 {
			b.WriteString("Never name one they have watched. ")
		}
	}
	b.WriteString("Give up to " + strconv.Itoa(limitOf(a)) + ", best first, each with one short sentence on why it fits")
	if len(a.Recent) > 0 {
		b.WriteString(", naming what it shares with what they enjoyed: its tone, themes or kind of story")
	}
	b.WriteString(". Never name a person, nor a studio, and state no fact about a title you are not sure of: a reason " +
		"that is wrong is worse than one that is plain. Answer in JSON.")
	return b.String()
}

func userPrompt(a recommend.Ask) string {
	var b strings.Builder
	if a.Prompt != "" {
		b.WriteString("What they ask for:\n")
		b.WriteString(a.Prompt)
		b.WriteString("\n\n")
	}
	if len(a.Recent) > 0 {
		b.WriteString("Recently watched, newest first:\n")
		for _, w := range a.Recent {
			b.WriteString("- ")
			b.WriteString(label(w))
			if w.Kind == recommend.KindSeries {
				b.WriteString(" [TV]")
			}
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	if a.Candidates == nil {
		fmt.Fprintf(&b, "Name up to %d %s.\n", limitOf(a), noun(a.Kind))
		return b.String()
	}
	where := ""
	if a.InLibrary {
		where = " in their library"
	}
	fmt.Fprintf(&b, "Candidate %s%s (id: title, and what it is recommended beside):\n", noun(a.Kind), where)
	for i, c := range a.Candidates {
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

// label is w as the prompts show it: its title and, when known, its year.
func label(w recommend.Watched) string {
	if w.Year > 0 {
		return w.Title + " (" + strconv.Itoa(int(w.Year)) + ")"
	}
	return w.Title
}
