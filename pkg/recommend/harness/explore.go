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
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend/session"
)

// conn is the harness's connection to its own media server over the SDK's
// in-memory transport (§6): the harness is the server's first client.
type conn struct {
	cs    *mcp.ClientSession
	ss    *mcp.ServerSession
	tools []llm.Tool
}

func (cn *conn) close() {
	_ = cn.cs.Close()
	_ = cn.ss.Close()
}

// connect makes the server for the person and connects to it. The server
// is bound to the person when it is made, so nothing the model says can
// reach another's record.
func (c *Case) connect(ctx context.Context) (*conn, error) {
	srv := media.New(media.Options{Person: c.person(), Gateway: c.h.Gateway, Shown: c.shown, Now: c.h.now})
	t1, t2 := mcp.NewInMemoryTransports()
	ss, err := srv.MCP.Connect(ctx, t1, nil)
	if err != nil {
		return nil, fmt.Errorf("recommend: the media server: %w", err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "clustarr-recommend", Version: "1"}, nil).Connect(ctx, t2, nil)
	if err != nil {
		_ = ss.Close()
		return nil, fmt.Errorf("recommend: connect to the media server: %w", err)
	}
	cn := &conn{cs: cs, ss: ss}
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		cn.close()
		return nil, fmt.Errorf("recommend: the media server's tools: %w", err)
	}
	for _, t := range list.Tools {
		params, _ := t.InputSchema.(map[string]any)
		cn.tools = append(cn.tools, llm.Tool{Name: t.Name, Description: t.Description, Parameters: params})
	}
	return cn, nil
}

// assemble is §7.3 step 1: one call for the prompt recommend_shelf, whose
// messages are the standing prompt and then the session's parts in §7.2's
// order. The harness adds what became of earlier picks to the ask.
func (c *Case) assemble(ctx context.Context, cn *conn, ask Ask) (*session.Session, error) {
	res, err := cn.cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: media.PromptShelf, Arguments: map[string]string{
		"collection": c.d.Name, "ask": ask.Name, "turn": c.turn.Kind,
	}})
	if err != nil {
		return nil, fmt.Errorf("recommend: the prompt for %s: %w", c.d.Name, err)
	}
	var system string
	var parts []session.Part
	for i, m := range res.Messages {
		switch content := m.Content.(type) {
		case *mcp.TextContent:
			if i == 0 {
				system = content.Text
				continue
			}
			parts = append(parts, session.Part{Name: "Ask", Text: content.Text, Tier: session.Keep})
		case *mcp.EmbeddedResource:
			if content.Resource == nil {
				continue
			}
			parts = append(parts, session.Part{Name: partName(content.Resource.URI), Text: content.Resource.Text, Tier: tierOf(content.Resource.URI)})
		}
	}
	if system == "" || len(parts) == 0 {
		return nil, fmt.Errorf("recommend: the prompt for %s was empty", c.d.Name)
	}
	if c.feedback != "" {
		parts[len(parts)-1].Text += "\n" + c.feedback
	}
	// The shelf's own picks are in front of the model, so it may name them.
	for _, pk := range c.kept {
		c.shown.Add(pk.ID, "shelf")
	}
	toolsJSON, _ := json.Marshal(cn.tools)
	return session.New(c.h.Context, session.Tokens(string(toolsJSON)), system, parts), nil
}

// send is one request of the session: room for its answer first, which is
// the request's token limit, and the server's count of what was sent after,
// so the session's size is the server's and not a guess (§7.2).
func (c *Case) send(ctx context.Context, sess *session.Session, req llm.Chat) (llm.Answer, error) {
	sess.Room(req.MaxTokens)
	req.Messages = sess.Messages()
	ans, err := c.model.Chat(ctx, req)
	c.tokens += ans.Usage.PromptTokens + ans.Usage.CompletionTokens
	c.count(ans.Usage)
	sess.Counted(ans.Usage.PromptTokens)
	return ans, err
}

// think is one exploring request. One the token limit ends before it has
// called a tool is asked again with low effort, which reasons less; ended
// again, it is ErrCutShort.
func (c *Case) think(ctx context.Context, cn *conn, sess *session.Session) (ans llm.Answer, err error) {
	for _, effort := range lessEffort(c.effort()) {
		ans, err = c.send(ctx, sess, llm.Chat{
			Tools: cn.tools, ToolChoice: "auto", ReasoningEffort: effort, MaxTokens: ExploreTokens,
		})
		if !errors.Is(err, llm.ErrCutShort) {
			break
		}
	}
	return ans, err
}

// lessEffort is effort, then low effort if that is less.
func lessEffort(effort string) []string {
	if effort == llm.EffortLow {
		return []string{effort}
	}
	return []string{effort, llm.EffortLow}
}

// partName is a resource's address as a heading.
func partName(uri string) string { return strings.TrimPrefix(uri, "clustarr://") }

func tierOf(uri string) session.Tier {
	switch {
	case strings.Contains(uri, "/window/"):
		return session.Window
	case strings.HasSuffix(uri, "/ledger"):
		return session.Ledger
	}
	return session.Keep
}

// count adds a request's tokens to the turn's and the metrics.
func (c *Case) count(u llm.Usage) {
	metrics.RecommendTokensTotal.WithLabelValues("prompt").Add(float64(u.PromptTokens))
	metrics.RecommendTokensTotal.WithLabelValues("completion").Add(float64(u.CompletionTokens))
}

// toolResult is one call's answer.
type toolResult struct {
	text string
	// fresh is how many rows the call showed that the turn had not seen.
	fresh int
}

// explore is §7.3 step 2: the session goes to the model with the server's
// tools. The calls of one message run together; each counts against the
// ask's budget; a call repeated within the turn is answered from the
// turn's own results; exploring ends when the model stops calling, the
// budget is spent, two calls in a row show nothing new (§6.4), or a
// request is ended twice at its token limit with nothing called.
func (c *Case) explore(ctx context.Context, cn *conn, sess *session.Session) error {
	log := logging.FromContext(ctx)
	left := c.calls()
	cache := map[string]toolResult{}
	stale := 0
	for round := 0; round < c.calls()+3 && left > 0; round++ {
		ans, err := c.think(ctx, cn, sess)
		if errors.Is(err, llm.ErrCutShort) {
			// The model reasoned to its limit twice and called nothing: it
			// chooses from what it has been shown.
			log.InfoContext(ctx, "recommend: exploring ended at the token limit", "collection", c.d.Name, "ask", c.asking, "round", round)
			return nil
		}
		if err != nil {
			return err
		}
		if len(ans.ToolCalls) == 0 {
			return nil
		}
		sess.Append(ans.Message())
		results := make([]toolResult, len(ans.ToolCalls))
		charged := make([]bool, len(ans.ToolCalls))
		// Decide each call's fate in order, so the budget goes to the first
		// calls; then run what is to be run together.
		var wg sync.WaitGroup
		for i, tc := range ans.ToolCalls {
			key := cacheKey(tc)
			if r, ok := cache[key]; ok {
				results[i] = toolResult{text: r.text, fresh: 0}
				metrics.RecommendToolCallsTotal.WithLabelValues(tc.Name, "cached").Inc()
				continue
			}
			if left <= 0 {
				results[i] = toolResult{text: "No calls left. Choose from what you have."}
				metrics.RecommendToolCallsTotal.WithLabelValues(tc.Name, "refused").Inc()
				continue
			}
			left--
			charged[i] = true
			c.tools++
			wg.Go(func() {
				results[i] = c.callTool(ctx, cn, tc)
			})
		}
		wg.Wait()
		for i, tc := range ans.ToolCalls {
			if charged[i] {
				cache[cacheKey(tc)] = results[i]
			}
			if results[i].fresh == 0 {
				stale++
			} else {
				stale = 0
			}
			sess.Append(llm.ChatMessage{
				Role: llm.RoleTool, ToolCallID: tc.ID,
				Content: fmt.Sprintf("%s\nCalls left: %d.", results[i].text, left),
			})
		}
		log.DebugContext(ctx, "recommend: tools ran", "calls", len(ans.ToolCalls), "left", left, "stale", stale)
		if stale >= 2 {
			return nil
		}
	}
	return nil
}

// cacheKey is a call's name and arguments, the arguments in canonical form.
func cacheKey(tc llm.ToolCall) string {
	var v any
	if json.Unmarshal([]byte(tc.Arguments), &v) != nil {
		return tc.Name + ":" + tc.Arguments
	}
	b, _ := json.Marshal(v)
	return tc.Name + ":" + string(b)
}

// callTool carries one call to the server.
func (c *Case) callTool(ctx context.Context, cn *conn, tc llm.ToolCall) toolResult {
	ctx, span := tracing.Start(ctx, "recommend.harness.tool")
	defer span.End()
	args := json.RawMessage(tc.Arguments)
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	res, err := cn.cs.CallTool(ctx, &mcp.CallToolParams{Name: tc.Name, Arguments: args})
	if err != nil {
		tracing.RecordError(span, err)
		metrics.RecommendToolCallsTotal.WithLabelValues(tc.Name, "error").Inc()
		return toolResult{text: fmt.Sprintf("The call failed: %v. Try another, or choose from what you have.", err)}
	}
	var text []string
	for _, ct := range res.Content {
		if t, ok := ct.(*mcp.TextContent); ok {
			text = append(text, t.Text)
		}
	}
	out := toolResult{text: strings.Join(text, "\n")}
	if m, ok := res.StructuredContent.(map[string]any); ok {
		// The SDK hands a number to the client as a json.Number.
		switch n := m["new"].(type) {
		case json.Number:
			v, _ := n.Int64()
			out.fresh = int(v)
		case float64:
			out.fresh = int(n)
		}
	}
	outcome := "ok"
	if res.IsError {
		outcome = "error"
	}
	metrics.RecommendToolCallsTotal.WithLabelValues(tc.Name, outcome).Inc()
	return out
}
