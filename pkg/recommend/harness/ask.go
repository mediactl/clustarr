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

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/session"
)

// Ask is one question of a turn (§7.3): the rows it fills, the JSON schema
// its answer must fit, and how the answer is applied. A turn runs the asks
// in Asks that apply to it, each on the same opening of the session.
type Ask struct {
	// Name is the ask's, as the prompt recommend_shelf takes it.
	Name string
	// Rows are the row keys the ask fills.
	Rows []string
	// When says whether the turn makes this ask (§7.3's table).
	When func(c *Case) bool
	// Schema is the schema of the answer, which names only the ids in
	// allowed.
	Schema func(c *Case, allowed []string) map[string]any
	// Apply verifies the answer and puts what it decides into the case's
	// change. It reports the titles it changed, as journal lines.
	Apply func(c *Case, raw json.RawMessage) ([]string, error)
}

// Asks are the asks the harness knows, in the order a turn makes them.
// far comes last: it is formed from what the other rows hold.
//
// near comes before top on an update turn, since an update's Up next must
// not wait on a shelf that may not change, and after it on a rebuild, which
// settles the shelf first so the rows are formed without its titles (§7.3).
var Asks = []Ask{nearBefore, topAsk, nearAfter, farAsk}

var topAsk = Ask{
	Name: media.AskTop,
	Rows: []string{"top"},
	// Top picks is asked on a rebuild, and on an update only when a place
	// on it is open (§7.3).
	When: func(c *Case) bool {
		return c.turn.Kind == recommend.TurnRebuild || len(c.kept) < c.d.Limit
	},
	Schema: topSchema,
	Apply:  applyTop,
}

// ---- the schema of the top ask ----

func objectSchema(required []string, props map[string]any) map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": required, "properties": props}
}

func arr(items map[string]any, limit int) map[string]any {
	return map[string]any{"type": "array", "items": items, "maxItems": limit}
}

func strSchema(limit int) map[string]any { return map[string]any{"type": "string", "maxLength": limit} }

func idSchema(allowed []string) map[string]any {
	return map[string]any{"type": "string", "enum": allowed}
}

// commonSchema is what any ask may answer: notes and passed-over titles.
func commonProps(allowed []string) map[string]any {
	return map[string]any{
		"notes": arr(objectSchema([]string{"op", "n", "text", "evidence", "strength"}, map[string]any{
			"op":       map[string]any{"type": "string", "enum": []string{NoteAdd, NoteRevise, NoteDrop}},
			"n":        map[string]any{"type": "integer", "minimum": 0},
			"text":     strSchema(memory.MaxNoteText),
			"evidence": arr(strSchema(12), 6),
			"strength": map[string]any{"type": "string", "enum": []string{memory.Tentative, memory.Firm}},
		}), 6),
		"passed": arr(objectSchema([]string{"id", "why"}, map[string]any{
			"id": idSchema(allowed), "why": strSchema(120),
		}), 10),
	}
}

func topSchema(c *Case, allowed []string) map[string]any {
	props := commonProps(allowed)
	props["top"] = arr(objectSchema([]string{"id", "reason", "basis"}, map[string]any{
		"id":     idSchema(allowed),
		"reason": strSchema(220),
		"basis":  arr(strSchema(12), 6),
	}), c.d.Limit)
	return objectSchema([]string{"top", "notes", "passed"}, props)
}

// commonAnswer is what any ask may answer: notes and passed-over titles.
type commonAnswer struct {
	Notes []struct {
		Op       string   `json:"op"`
		N        int      `json:"n"`
		Text     string   `json:"text"`
		Evidence []string `json:"evidence"`
		Strength string   `json:"strength"`
	} `json:"notes"`
	Passed []struct {
		ID  string `json:"id"`
		Why string `json:"why"`
	} `json:"passed"`
}

// topAnswer is the top ask's answer.
type topAnswer struct {
	Top []struct {
		ID     string   `json:"id"`
		Reason string   `json:"reason"`
		Basis  []string `json:"basis"`
	} `json:"top"`
	commonAnswer
}

// applyCommon puts an answer's notes and passed-over titles into the
// change. A shelf for several people revises no notes.
func (c *Case) applyCommon(a commonAnswer, allowed map[string]bool) {
	if !c.shared {
		for _, n := range a.Notes {
			op := noteOp{Op: n.Op, N: n.N, Text: n.Text, Strength: n.Strength}
			for _, e := range n.Evidence {
				if _, _, ok := recommend.ParseTitleID(e); ok {
					op.Evidence = append(op.Evidence, e)
				}
			}
			if op.Op == NoteAdd && strings.TrimSpace(op.Text) == "" {
				continue
			}
			c.change.notes = append(c.change.notes, op)
		}
	}
	for _, ps := range a.Passed {
		if allowed[ps.ID] {
			c.change.passed = append(c.change.passed, passedOp{ID: ps.ID, Why: ps.Why})
		}
	}
}

// ---- running an ask ----

// allowed are the ids the answer may name (§7.3): the titles shown this
// turn that may go on this shelf.
func (c *Case) allowed() []string {
	var out []string
	for _, id := range c.shown.IDs() {
		if c.candidates[id] && !c.mem.IsPassed(id) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// ask runs one ask: assemble, explore, commit, verify, store.
func (c *Case) ask(ctx context.Context, ask Ask) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.asking = ask.Name
	conn, err := c.connect(ctx)
	if err != nil {
		return err
	}
	defer conn.close()
	sess, err := c.assemble(ctx, conn, ask)
	if err != nil {
		return err
	}
	if err := c.explore(ctx, conn, sess); err != nil {
		return err
	}
	allowed := c.allowed()
	if len(allowed) == 0 {
		if !c.change.stale || ask.Name != media.AskTop {
			return c.store(ctx)
		}
		// Nothing may be chosen, which is an answer too: a list's picks do not
		// stand for want of one.
		changed, err := ask.Apply(c, json.RawMessage("{}"))
		if err != nil {
			return err
		}
		return c.store(ctx, changed...)
	}
	raw, err := c.commit(ctx, conn, sess, ask, allowed)
	if err != nil {
		return err
	}
	changed, err := ask.Apply(c, raw)
	if err != nil {
		return err
	}
	return c.store(ctx, changed...)
}

// commit asks for the answer with tools off and the schema on (§7.3 step
// 3): one retry for an answer the schema did not hold, then the shelf
// stands. The retry is with low effort: an answer the token limit ended is
// most often one whose reasoning left it no room.
func (c *Case) commit(ctx context.Context, conn *conn, sess *session.Session, ask Ask, allowed []string) (json.RawMessage, error) {
	sess.Say("Now choose. Answer only in the JSON the request asks for.")
	var lastErr error
	for _, effort := range []string{c.effort(), llm.EffortLow} {
		ans, err := c.send(ctx, sess, llm.Chat{
			Tools: conn.tools, ToolChoice: "none",
			ReasoningEffort: effort, SchemaName: "shelf_" + ask.Name,
			Schema: ask.Schema(c, allowed), MaxTokens: CommitTokens,
		})
		if err != nil {
			if errors.Is(err, llm.ErrBadAnswer) {
				lastErr = err
				continue
			}
			return nil, err
		}
		var probe map[string]json.RawMessage
		if err := json.Unmarshal([]byte(ans.Content), &probe); err != nil {
			lastErr = fmt.Errorf("%w: %w", llm.ErrBadAnswer, err)
			continue
		}
		return json.RawMessage(ans.Content), nil
	}
	return nil, lastErr
}

// effort is the turn's reasoning effort (§7.4).
func (c *Case) effort() string {
	if c.turn.Kind == recommend.TurnRebuild {
		return llm.EffortHigh
	}
	return llm.EffortLow
}

// calls is each ask's tool budget (§7.4).
func (c *Case) calls() int {
	if c.turn.Kind == recommend.TurnRebuild {
		return RebuildCalls
	}
	return UpdateCalls
}
