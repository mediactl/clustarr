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

// Package session is a turn's conversation under its budget (the
// recommender design, 2026-12-16, §7.2): the standing prompt, then the
// parts a person's record makes in the order of how often each changes,
// least first, so the start is the same text from one turn to the next and
// llama.cpp keeps it evaluated. Over the budget it trims the window, then
// the tool results, then the weakest ledger lines. It is a pure function of
// its parts: it calls nothing and keeps no clock.
package session

import (
	"fmt"
	"strings"

	"github.com/mediactl/clustarr/pkg/llm"
)

// The budget's defaults (§7.2): Qwen's 32,768 tokens, less what a turn
// reserves for the tools' definitions and the model's reasoning and answer.
const (
	DefaultContext = 32768
	// AnswerReserve is what the model's reasoning and answer may take.
	AnswerReserve = 5000
	// CharsPerToken is how tokens are estimated.
	CharsPerToken = 4
	// MinWindowEntries is the fewest entries a window is trimmed to.
	MinWindowEntries = 10
)

// Tokens estimates a text's tokens at CharsPerToken characters each.
func Tokens(s string) int { return (len(s) + CharsPerToken - 1) / CharsPerToken }

// Tier says how soon a part is trimmed when the session is over budget.
type Tier int

const (
	// Keep is never trimmed: the standing prompt, the notes, the shelf.
	Keep Tier = iota
	// Window is trimmed first, from its end: its lines are in score order,
	// so its weakest candidates go.
	Window
	// Ledger is trimmed last, its weakest lines first.
	Ledger
)

// Part is one block of the session's first user message.
type Part struct {
	Name string
	Text string
	Tier Tier
}

// Session is the conversation of one ask.
type Session struct {
	// Context is the model's context in tokens; Reserve what is set aside
	// for the tools' definitions and the answer.
	Context, Reserve int

	system string
	parts  []Part
	msgs   []llm.ChatMessage
}

// New is a session of system, which is the standing prompt, and parts. The
// reserve is AnswerReserve plus tools' definitions' tokens. It trims at
// once if the parts alone are over.
func New(context, reserve int, system string, parts []Part) *Session {
	if context <= 0 {
		context = DefaultContext
	}
	s := &Session{Context: context, Reserve: reserve, system: system, parts: append([]Part(nil), parts...)}
	s.Fit()
	return s
}

// Budget is the tokens the conversation may take.
func (s *Session) Budget() int { return s.Context - s.Reserve }

// Tokens is the conversation's estimated size now.
func (s *Session) Tokens() int {
	n := Tokens(s.system) + Tokens(s.user())
	for _, m := range s.msgs {
		n += Tokens(m.Content) + 8
		for _, tc := range m.ToolCalls {
			n += Tokens(tc.Name) + Tokens(tc.Arguments) + 8
		}
	}
	return n
}

// user is the first user message: each part under its name.
func (s *Session) user() string {
	var b strings.Builder
	for _, p := range s.parts {
		if p.Text == "" {
			continue
		}
		fmt.Fprintf(&b, "## %s\n%s\n\n", p.Name, p.Text)
	}
	return strings.TrimRight(b.String(), "\n")
}

// Messages are the system message, the first user message and what has
// been said since.
func (s *Session) Messages() []llm.ChatMessage {
	out := []llm.ChatMessage{{Role: llm.RoleSystem, Content: s.system}, {Role: llm.RoleUser, Content: s.user()}}
	return append(out, s.msgs...)
}

// Append adds a message and trims if it put the session over budget.
func (s *Session) Append(m llm.ChatMessage) {
	s.msgs = append(s.msgs, m)
	s.Fit()
}

// Say adds what the harness says to the model after the exploring: to the
// last user message when that is how the conversation stands, else as a new
// one, so no chat template meets two user messages in a row.
func (s *Session) Say(text string) {
	switch {
	case len(s.msgs) == 0:
		s.parts = append(s.parts, Part{Name: "Now", Text: text, Tier: Keep})
		s.Fit()
	case s.msgs[len(s.msgs)-1].Role == llm.RoleUser:
		s.msgs[len(s.msgs)-1].Content += "\n\n" + text
		s.Fit()
	default:
		s.Append(llm.ChatMessage{Role: llm.RoleUser, Content: text})
	}
}

// Fit trims until the session is within its budget or nothing is left to
// trim: the window, then the tool results (oldest first), then the weakest
// ledger lines.
func (s *Session) Fit() {
	for s.Tokens() > s.Budget() {
		if s.trimWindow() || s.trimResult() || s.trimLedger() {
			continue
		}
		return
	}
}

// resultStub replaces a tool result that was dropped to fit.
const resultStub = "(this result was dropped to fit the session)"

func (s *Session) trimResult() bool {
	for i, m := range s.msgs {
		if m.Role == llm.RoleTool && m.Content != resultStub {
			s.msgs[i].Content = resultStub
			return true
		}
	}
	return false
}

// entries splits a text into candidate entries: a line that starts at the
// margin begins one, and the lines indented under it belong to it.
func entries(text string) (es []string) {
	for l := range strings.SplitSeq(text, "\n") {
		if l == "" {
			continue
		}
		if strings.HasPrefix(l, " ") && len(es) > 0 {
			es[len(es)-1] += "\n" + l
			continue
		}
		es = append(es, l)
	}
	return es
}

func (s *Session) trimWindow() bool {
	for i, p := range s.parts {
		if p.Tier != Window || p.Text == "" {
			continue
		}
		es := entries(p.Text)
		if len(es) <= MinWindowEntries {
			continue
		}
		// Drop a tenth of what is left, at least one entry.
		drop := max(1, len(es)/10)
		es = es[:len(es)-drop]
		s.parts[i].Text = strings.Join(es, "\n")
		return true
	}
	return false
}

// classRank orders a ledger line's class by how little it says, weakest
// first: seen, then watched, dropped, disliked, liked and loved last.
var classRank = map[string]int{"seen": 0, "watched": 1, "dropped": 2, "liked": 3, "disliked": 4, "loved": 5}

func (s *Session) trimLedger() bool {
	for i, p := range s.parts {
		if p.Tier != Ledger || p.Text == "" {
			continue
		}
		lines := strings.Split(p.Text, "\n")
		worst, rank := -1, 99
		for j, l := range lines {
			f := strings.Fields(l)
			if len(f) == 0 || l[0] == ' ' {
				continue
			}
			r, ok := classRank[f[0]]
			if !ok {
				continue
			}
			// A later line is newer within a class; the oldest goes first,
			// which is the last of its class.
			if r <= rank {
				worst, rank = j, r
			}
		}
		if worst < 0 {
			continue
		}
		s.parts[i].Text = strings.Join(append(lines[:worst:worst], lines[worst+1:]...), "\n")
		return true
	}
	return false
}
