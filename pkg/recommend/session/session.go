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
// the tool results, then the weakest ledger lines. Its size is an estimate
// held to the count the model's server gives back with each answer (Room,
// Counted). It calls nothing and keeps no clock.
package session

import (
	"fmt"
	"math"
	"strings"

	"github.com/mediactl/clustarr/pkg/llm"
)

// The budget's defaults (§7.2): Qwen's 32,768 tokens, less what the next
// request's reasoning and answer may take.
const (
	DefaultContext = 32768
	// AnswerReserve is what a request's reasoning and answer may take until
	// Room says what the request's own limit is.
	AnswerReserve = 5000
	// CharsPerToken is how tokens are estimated.
	CharsPerToken = 4
	// MinWindowEntries is the fewest entries a window is trimmed to.
	MinWindowEntries = 10
)

// How an estimate becomes the server's count. A session's text is denser
// than prose: on talos, 2026-12-16, Qwen's tokenizer made a token of 2.7
// characters of a window, 2.2 of a ledger and 3.2 of a tool's JSON, so a
// session estimated at CharsPerToken and inside its budget was 32,298
// tokens at its commit, and the server ended the answer where the context
// did, 469 tokens in.
const (
	// StartScale is the server's tokens for one estimated until the server
	// has counted a request of the session's own: 2 characters a token,
	// denser than any part that was measured.
	StartScale = 2.0
	// Slack is held over the server's own count, for what is appended
	// after a count being denser than what was counted.
	Slack = 1.05
	// MinScale and MaxScale bound a count the session believes: outside
	// them it is not a count of the whole prompt (a server that leaves
	// out what it had cached), and the scale stands.
	MinScale = 0.5
	MaxScale = 4.0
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
	// Context is the model's context in tokens.
	Context int
	// Tools is the estimate of the tools' definitions, which go with every
	// request and which the server counts with the prompt.
	Tools int
	// Answer is what the next request's reasoning and answer may take.
	Answer int
	// Scale is the server's tokens for one estimated: StartScale, then what
	// Counted measured.
	Scale float64

	// sent is the estimate of what Room last left to be sent.
	sent   int
	system string
	parts  []Part
	msgs   []llm.ChatMessage
}

// New is a session of system, which is the standing prompt, and parts;
// tools is the estimate of the tools' definitions. Nothing is trimmed
// until Room says what the first request's answer may take.
func New(context, tools int, system string, parts []Part) *Session {
	if context <= 0 {
		context = DefaultContext
	}
	return &Session{
		Context: context, Tools: tools, Answer: AnswerReserve, Scale: StartScale,
		system: system, parts: append([]Part(nil), parts...),
	}
}

// Budget is the tokens the conversation may take, as the server counts
// them: the context less the next request's answer.
func (s *Session) Budget() int { return s.Context - s.Answer }

// Room says what the next request's reasoning and answer may take, which is
// the request's own token limit, and trims the conversation to leave it: a
// prompt and a limit that are together over the context are an answer the
// server ends where the context does.
func (s *Session) Room(answer int) {
	s.Answer = answer
	s.Fit()
	s.sent = s.Estimate()
}

// Counted is the server's count of the prompt of the request Room was last
// called for: the tools' definitions, the chat template and every message.
// The session's scale becomes what the count shows, with Slack over it.
func (s *Session) Counted(prompt int) {
	if prompt <= 0 || s.sent <= 0 {
		return
	}
	scale := float64(prompt) / float64(s.sent)
	if scale < MinScale || scale > MaxScale {
		return
	}
	s.Scale = scale * Slack
}

// Tokens is the conversation's size as the server counts it: the estimate
// at the session's scale.
func (s *Session) Tokens() int {
	return int(math.Ceil(float64(s.Estimate()) * s.Scale))
}

// Estimate is the conversation's size at CharsPerToken characters a token,
// the tools' definitions in.
func (s *Session) Estimate() int {
	n := s.Tools + Tokens(s.system) + Tokens(s.user())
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
