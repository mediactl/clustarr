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

package session_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/recommend/session"
)

func windowText(n int) string {
	var lines []string
	for i := range n {
		lines = append(lines, fmt.Sprintf("m%03d · Title %d (2001) · drama\n       score 8.0, confidence 0.5", i, i))
	}
	return strings.Join(lines, "\n")
}

func TestTokensRoundsUp(t *testing.T) {
	assert.Equal(t, 0, session.Tokens(""))
	assert.Equal(t, 1, session.Tokens("abcd"))
	assert.Equal(t, 2, session.Tokens("abcde"))
}

func TestMessagesAreSystemThenOneUserMessageOfNamedParts(t *testing.T) {
	s := session.New(0, session.AnswerReserve, "standing", []session.Part{
		{Name: "Notes", Text: "likes heists", Tier: session.Keep},
		{Name: "Empty", Text: "", Tier: session.Keep},
		{Name: "Window", Text: "m1 · A", Tier: session.Window},
	})
	assert.Equal(t, session.DefaultContext, s.Context)
	assert.Equal(t, session.DefaultContext-session.AnswerReserve, s.Budget())
	m := s.Messages()
	require.Len(t, m, 2)
	assert.Equal(t, llm.RoleSystem, m[0].Role)
	assert.Equal(t, "standing", m[0].Content)
	assert.Equal(t, "## Notes\nlikes heists\n\n## Window\nm1 · A", m[1].Content, "an empty part is left out")
}

func TestStartIsStableAcrossTurns(t *testing.T) {
	parts := []session.Part{{Name: "Notes", Text: "n", Tier: session.Keep}}
	a := session.New(0, 0, "s", parts)
	b := session.New(0, 0, "s", parts)
	b.Append(llm.ChatMessage{Role: llm.RoleAssistant, Content: "x"})
	assert.Equal(t, a.Messages(), b.Messages()[:2], "the prefix llama.cpp caches does not move")
}

func TestFitTrimsTheWindowFirstFromItsEndAndKeepsTheKept(t *testing.T) {
	notes := strings.Repeat("keep this note. ", 50)
	s := session.New(900, 400, "standing", []session.Part{
		{Name: "Notes", Text: notes, Tier: session.Keep},
		{Name: "Window", Text: windowText(60), Tier: session.Window},
	})
	user := s.Messages()[1].Content
	assert.LessOrEqual(t, s.Tokens(), s.Budget())
	assert.Contains(t, user, notes, "a kept part is never trimmed")
	assert.Contains(t, user, "m000 ·", "the best entries stay")
	assert.NotContains(t, user, "m059 ·", "the weakest entries go first")
	assert.Contains(t, user, "confidence 0.5", "an entry's indented facts stay with it")
	// An entry is whole or gone.
	assert.Equal(t, strings.Count(user, "m0"), strings.Count(user, "confidence"))
}

func TestFitNeverTrimsTheWindowBelowItsFloor(t *testing.T) {
	s := session.New(100, 0, "s", []session.Part{{Name: "Window", Text: windowText(30), Tier: session.Window}})
	assert.Equal(t, session.MinWindowEntries, strings.Count(s.Messages()[1].Content, "confidence"))
	assert.Greater(t, s.Tokens(), s.Budget(), "nothing left to trim is not an error")
}

func TestFitDropsToolResultsOldestFirstBeforeTheLedger(t *testing.T) {
	ledger := "loved m1 · A\nseen m2 · B\nwatched m3 · C"
	s := session.New(500, 0, "s", []session.Part{{Name: "Ledger", Text: ledger, Tier: session.Ledger}})
	big := strings.Repeat("x", 1500)
	s.Append(llm.ChatMessage{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "1", Name: "t", Arguments: "{}"}}})
	s.Append(llm.ChatMessage{Role: llm.RoleTool, ToolCallID: "1", Content: big})
	s.Append(llm.ChatMessage{Role: llm.RoleTool, ToolCallID: "2", Content: big})
	m := s.Messages()
	assert.Contains(t, m[3].Content, "dropped to fit")
	assert.Equal(t, big, m[4].Content, "the newer result stands once the session fits")
	assert.Contains(t, m[1].Content, "seen m2", "the ledger is not touched while results can go")
	assert.LessOrEqual(t, s.Tokens(), s.Budget())
}

func TestFitTrimsTheWindowBeforeToolResultsAndResultsBeforeTheLedger(t *testing.T) {
	ledger := "loved m1 · A\nseen m2 · B"
	parts := []session.Part{
		{Name: "Ledger", Text: ledger, Tier: session.Ledger},
		{Name: "Window", Text: windowText(40), Tier: session.Window},
	}
	result := strings.Repeat("r", 800)
	s := session.New(3000, 0, "s", parts)
	s.Append(llm.ChatMessage{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "1", Name: "t", Arguments: "{}"}}})
	s.Append(llm.ChatMessage{Role: llm.RoleTool, ToolCallID: "1", Content: result})
	require.Equal(t, 0, strings.Count(s.Messages()[3].Content, "dropped"), "it all fits")

	// A little over: only the window gives.
	over := session.New(s.Tokens()-40, 0, "s", parts)
	over.Append(llm.ChatMessage{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "1", Name: "t", Arguments: "{}"}}})
	over.Append(llm.ChatMessage{Role: llm.RoleTool, ToolCallID: "1", Content: result})
	m := over.Messages()
	assert.Equal(t, result, m[3].Content, "the result stands while the window can give")
	assert.Less(t, strings.Count(m[1].Content, "confidence"), 40)
	assert.Contains(t, m[1].Content, "seen m2")
}

func TestFitTrimsTheLedgerWeakestClassFirstOldestFirst(t *testing.T) {
	lines := []string{"loved m1 · A", "seen m2 · B", "liked m3 · C", "seen m4 · D", "disliked m5 · E", "watched m6 · F", "dropped m7 · G"}
	// Weakest class first, and within a class the later line (the older).
	order := []string{"m4", "m2", "m6", "m7", "m3", "m5", "m1"}
	gone := map[string]bool{}
	for _, g := range order[:6] {
		gone[g] = true
		var keep []string
		for _, l := range lines {
			if !gone[strings.Fields(l)[1]] {
				keep = append(keep, l)
			}
		}
		// A budget that exactly holds the lines that should be left.
		want := "## Ledger\n" + strings.Join(keep, "\n")
		ctx := session.Tokens("s") + session.Tokens(want)
		s := session.New(ctx, 0, "s", []session.Part{{Name: "Ledger", Text: strings.Join(lines, "\n"), Tier: session.Ledger}})
		assert.Equal(t, want, s.Messages()[1].Content, "after %s goes", g)
	}
}

func TestSayMergesIntoTheLastUserMessage(t *testing.T) {
	for _, tc := range []struct {
		name string
		pre  []llm.ChatMessage
		want []string // roles after the system message
	}{
		{"nothing said yet joins the first user message", nil, []string{"user"}},
		{"after a tool result a user message is added", []llm.ChatMessage{
			{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "1", Name: "t"}}},
			{Role: llm.RoleTool, ToolCallID: "1", Content: "r"},
		}, []string{"user", "assistant", "tool", "user"}},
		{"after a user message it joins it", []llm.ChatMessage{{Role: llm.RoleUser, Content: "q"}}, []string{"user", "user"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := session.New(0, 0, "s", []session.Part{{Name: "Notes", Text: "n", Tier: session.Keep}})
			for _, m := range tc.pre {
				s.Append(m)
			}
			s.Say("Now choose.")
			var roles []string
			for _, m := range s.Messages()[1:] {
				roles = append(roles, m.Role)
			}
			if tc.name == "after a user message it joins it" {
				// The first user message and the appended one stay two; Say
				// joined the appended one.
				assert.Equal(t, "q\n\nNow choose.", s.Messages()[2].Content)
				return
			}
			assert.Equal(t, tc.want, roles)
			assert.Contains(t, s.Messages()[len(tc.want)].Content, "Now choose.")
			for i := 1; i < len(roles); i++ {
				assert.False(t, roles[i] == "user" && roles[i-1] == "user", "no two user messages in a row")
			}
		})
	}
}
