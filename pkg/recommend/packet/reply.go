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

package packet

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

// The nudges a reply may give a title, and why it may drop one.
const (
	Up2   = "up2"
	Up1   = "up1"
	Keep  = "keep"
	Down1 = "down1"
	Down2 = "down2"
	Drop  = "drop"

	OffProfile = "off_profile"
	TooSimilar = "too_similar"
	WrongMood  = "wrong_mood"
)

var (
	nudges = []string{Up2, Up1, Keep, Down1, Down2, Drop}
	whys   = []string{OffProfile, TooSimilar, WrongMood}
)

// SchemaName names Schema to the server.
const SchemaName = "recommend_packet"

// maxMoves is the most moves a reply is read with.
const maxMoves = 4 * Head

// Instructions is what the model is told before the packet.
const Instructions = `You are given one JSON packet: what a person likes, and the titles a recommendation engine chose for them, in its order. You may nudge titles and give each a reason. You may not add a title or name one by anything but its n.

- "from":"crowd" means many people's watching placed it. "from":"cold" means little is known of it beyond its votes: there your own reading of it can add the most.
- "confidence" is how sure the engine is.
- nudge: up2, up1, keep, down1, down2 or drop. A drop says why: off_profile, too_similar or wrong_mood. Drop at most task.maxDrop.
- reason: one line of at most task.reasonChars characters, said to the person, about this title and what they liked. Do not mention their age, sex, region or politics.
- A title you leave out is kept where it is.

Answer only in the JSON asked for.`

// Schema is the schema of the reply.
func Schema() map[string]any {
	move := map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"n", "nudge", "reason"},
		"properties": map[string]any{
			"n":      map[string]any{"type": "integer"},
			"nudge":  map[string]any{"type": "string", "enum": nudges},
			"why":    map[string]any{"type": "string", "enum": whys},
			"reason": map[string]any{"type": "string", "maxLength": ReasonChars},
		},
	}
	return map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"moves"},
		"properties": map[string]any{"moves": map[string]any{"type": "array", "items": move, "maxItems": Head}},
	}
}

// Move is one of a reply's.
type Move struct {
	N      int    `json:"n"`
	Nudge  string `json:"nudge"`
	Why    string `json:"why,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ErrReply is a reply that does not fit the schema, which is no answer.
var ErrReply = errors.New("packet: the reply does not fit its schema")

// Parse reads a reply strictly. An n the packet lacks fits the schema: it is
// skipped by Changes. The error holds nothing of the reply's text.
func Parse(raw []byte) ([]Move, error) {
	var reply struct {
		Moves *[]struct {
			N      *int   `json:"n"`
			Nudge  string `json:"nudge"`
			Why    string `json:"why"`
			Reason string `json:"reason"`
		} `json:"moves"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&reply); err != nil {
		return nil, fmt.Errorf("%w: not the JSON asked for", ErrReply)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: text after the JSON", ErrReply)
	}
	if reply.Moves == nil || len(*reply.Moves) > maxMoves {
		return nil, fmt.Errorf("%w: no moves, or too many", ErrReply)
	}
	out := make([]Move, 0, len(*reply.Moves))
	for _, m := range *reply.Moves {
		if m.N == nil || !slices.Contains(nudges, m.Nudge) || m.Why != "" && !slices.Contains(whys, m.Why) {
			return nil, fmt.Errorf("%w: a move", ErrReply)
		}
		out = append(out, Move{N: *m.N, Nudge: m.Nudge, Why: m.Why, Reason: m.Reason})
	}
	return out, nil
}

// Changes are the moves by title id: an n the packet lacks, or named twice,
// is skipped, and a candidate left out is kept.
func (p Packet) Changes(moves []Move) map[string]Change {
	times := map[int]int{}
	for _, m := range moves {
		times[m.N]++
	}
	id := map[int]string{}
	for _, c := range p.Candidates {
		id[c.N] = c.id
	}
	out := map[string]Change{}
	for _, m := range moves {
		title, ok := id[m.N]
		if !ok || times[m.N] > 1 {
			continue
		}
		c := Change{Nudge: m.Nudge, Reason: oneLine(m.Reason, ReasonChars)}
		if m.Nudge == Drop {
			c.Why, c.Reason = m.Why, ""
		}
		if c.Nudge == Keep && c.Reason == "" {
			continue
		}
		out[title] = c
	}
	return out
}
