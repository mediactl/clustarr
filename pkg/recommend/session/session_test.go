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

// exact is a session whose estimate is the server's count, trimmed to leave
// answer: the arithmetic of what is trimmed, with no scale in it.
func exact(context, answer int, system string, parts []session.Part) *session.Session {
	s := session.New(context, 0, system, parts)
	s.Scale = 1
	s.Room(answer)
	return s
}

// served is what a server whose tokenizer makes a token of perToken
// characters counts for a request of msgs with tools of toolChars
// characters: every message's text and calls, and a few tokens of chat
// template around each.
func served(msgs []llm.ChatMessage, toolChars int, perToken float64) int {
	chars := toolChars
	for _, m := range msgs {
		chars += len(m.Content) + 12
		for _, tc := range m.ToolCalls {
			chars += len(tc.Name) + len(tc.Arguments) + 12
		}
	}
	return int(float64(chars)/perToken) + 1
}

func TestTokensRoundsUp(t *testing.T) {
	assert.Equal(t, 0, session.Tokens(""))
	assert.Equal(t, 1, session.Tokens("abcd"))
	assert.Equal(t, 2, session.Tokens("abcde"))
}

func TestMessagesAreSystemThenOneUserMessageOfNamedParts(t *testing.T) {
	s := session.New(0, 0, "standing", []session.Part{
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
	s := exact(900, 400, "standing", []session.Part{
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
	s := exact(100, 0, "s", []session.Part{{Name: "Window", Text: windowText(30), Tier: session.Window}})
	assert.Equal(t, session.MinWindowEntries, strings.Count(s.Messages()[1].Content, "confidence"))
	assert.Greater(t, s.Tokens(), s.Budget(), "nothing left to trim is not an error")
}

func TestFitDropsToolResultsOldestFirstBeforeTheLedger(t *testing.T) {
	ledger := "loved m1 · A\nseen m2 · B\nwatched m3 · C"
	s := exact(500, 0, "s", []session.Part{{Name: "Ledger", Text: ledger, Tier: session.Ledger}})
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
	s := exact(3000, 0, "s", parts)
	s.Append(llm.ChatMessage{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "1", Name: "t", Arguments: "{}"}}})
	s.Append(llm.ChatMessage{Role: llm.RoleTool, ToolCallID: "1", Content: result})
	require.Equal(t, 0, strings.Count(s.Messages()[3].Content, "dropped"), "it all fits")

	// A little over: only the window gives.
	over := exact(s.Tokens()-40, 0, "s", parts)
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
		s := exact(ctx, 0, "s", []session.Part{{Name: "Ledger", Text: strings.Join(lines, "\n"), Tier: session.Ledger}})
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

func TestASessionCountsDenserThanItEstimatesUntilTheServerHasCounted(t *testing.T) {
	s := session.New(0, 100, "standing", []session.Part{{Name: "Window", Text: windowText(20), Tier: session.Window}})
	m := s.Messages()
	assert.Equal(t, 100+session.Tokens(m[0].Content)+session.Tokens(m[1].Content), s.Estimate(), "the tools' definitions are in the size")
	assert.InDelta(t, session.StartScale, s.Scale, 1e-9)
	assert.Greater(t, s.Tokens(), s.Estimate())
	assert.Equal(t, session.DefaultContext-session.AnswerReserve, s.Budget())
}

func TestTheServersCountBecomesTheSessionsScale(t *testing.T) {
	s := session.New(0, 0, "standing", []session.Part{{Name: "Window", Text: windowText(20), Tier: session.Window}})
	s.Room(1000)
	est := s.Estimate()
	s.Counted(est * 3 / 2)
	assert.InDelta(t, 1.5*session.Slack, s.Scale, 0.01, "what the server counted, and the slack over it")
	assert.GreaterOrEqual(t, s.Tokens(), est*3/2)

	// A second count is of what was sent then, not of the first.
	s.Append(llm.ChatMessage{Role: llm.RoleTool, ToolCallID: "1", Content: strings.Repeat("r", 4000)})
	s.Room(1000)
	s.Counted(s.Estimate() * 2)
	assert.InDelta(t, 2*session.Slack, s.Scale, 0.01)
}

func TestACountThatIsNotOfTheWholePromptIsLeft(t *testing.T) {
	parts := []session.Part{{Name: "Window", Text: windowText(20), Tier: session.Window}}
	unsent := session.New(0, 0, "standing", parts)
	unsent.Counted(5000)
	assert.InDelta(t, session.StartScale, unsent.Scale, 1e-9, "nothing was sent to be counted")

	for _, tc := range []struct {
		name  string
		count func(est int) int
	}{
		{"no count", func(int) int { return 0 }},
		{"only what the server had not cached", func(est int) int { return est / 10 }},
		{"more than any tokenizer makes of it", func(est int) int { return est * 10 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := session.New(0, 0, "standing", parts)
			s.Room(1000)
			s.Counted(tc.count(s.Estimate()))
			assert.InDelta(t, session.StartScale, s.Scale, 1e-9)
		})
	}
}

func TestRoomTrimsToLeaveTheRequestsLimitOfTheContext(t *testing.T) {
	parts := []session.Part{{Name: "Window", Text: windowText(60), Tier: session.Window}}
	whole := exact(100000, 0, "standing", parts).Tokens()
	s := exact(whole+400, 400, "standing", parts)
	require.Equal(t, 60, strings.Count(s.Messages()[1].Content, "confidence"), "it fits with 400 for the answer")

	s.Room(900)
	assert.Less(t, strings.Count(s.Messages()[1].Content, "confidence"), 60, "a larger answer takes the window's end")
	assert.LessOrEqual(t, s.Tokens()+900, s.Context)
}

// A conversation is held to what the server counts, not to the estimate:
// through an ask's requests, each one's prompt and its token limit are
// within the context by the count of a tokenizer denser than the estimate
// (talos, 2026-12-16: 2.2 to 3.2 characters a token where 4 was assumed,
// and a commit of 32,298 tokens in a context of 32,768).
func TestEveryRequestOfAnAskLeavesItsLimitOfTheContextAsTheServerCounts(t *testing.T) {
	const (
		context = 8000
		explore = 1000
		commit  = 2000
	)
	tools := strings.Repeat("t", 1200)
	// Characters a token: prose, what talos measured, and denser than the
	// session assumes before the server has counted.
	for _, perToken := range []float64{4.2, 3.2, 2.4, 1.7} {
		t.Run(fmt.Sprint(perToken), func(t *testing.T) {
			s := session.New(context, session.Tokens(tools), strings.Repeat("standing prompt. ", 40), []session.Part{
				{Name: "Ledger", Text: strings.TrimSpace(strings.Repeat("watched Title (2001) · drama · 2026-11-30\n", 60)), Tier: session.Ledger},
				{Name: "Window", Text: windowText(80), Tier: session.Window},
			})
			send := func(limit int) {
				t.Helper()
				s.Room(limit)
				counted := served(s.Messages(), len(tools), perToken)
				assert.LessOrEqual(t, counted+limit, context, "the prompt and the limit are within the context")
				s.Counted(counted)
			}
			for i := range 6 {
				send(explore)
				id := fmt.Sprint(i)
				s.Append(llm.ChatMessage{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: id, Name: "search_library", Arguments: `{"query":"heist"}`}}})
				s.Append(llm.ChatMessage{Role: llm.RoleTool, ToolCallID: id, Content: windowText(25)})
			}
			s.Say("Now choose.")
			send(commit)
			send(commit)
			assert.Contains(t, s.Messages()[1].Content, "m000 ·", "the best of the window is still there to choose from")
		})
	}
}
