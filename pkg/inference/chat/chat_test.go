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

package chat_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/inference/chat"
	"github.com/mediactl/clustarr/pkg/inference/engine"
	"github.com/mediactl/clustarr/pkg/inference/llama"
)

// The two templates are models' own, as their files carry them: tagged is
// the served model's (unsloth/Qwen4-35B-A3B-GGUF), json a public model's
// that writes a call as a JSON object (Qwen/Qwen3-0.6B).
const (
	tagged = "qwen4.jinja"
	object = "qwen3.jinja"
)

func template(t *testing.T, name string) *chat.Template {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "test", "data", "inference", name))
	require.NoError(t, err)
	tpl, err := chat.New(chat.Source{Template: string(src), EOS: "<|im_end|>"})
	require.NoError(t, err)
	return tpl
}

func request(t *testing.T, body string) *chat.Request {
	t.Helper()
	req, err := chat.Decode(strings.NewReader(body))
	require.NoError(t, err)
	return req
}

const tools = `[
 {"type":"function","function":{"name":"search_library","description":"Search the library.","parameters":{"type":"object","properties":{
   "query":{"type":"string"},"exact":{"type":"boolean"},"kinds":{"type":"array","items":{"enum":["movie","series"]}},"sort":{"type":"string","enum":["rating","year"]},"year":{"type":"integer"}},"required":["query"]}}},
 {"type":"function","function":{"name":"finish","description":"Stop.","parameters":{"type":"object","properties":{}}}}
]`

func TestATemplatesFormatIsReadOffIt(t *testing.T) {
	assert.Equal(t, chat.FormatTagged, template(t, tagged).Format())
	assert.Equal(t, chat.FormatJSON, template(t, object).Format())
	plain, err := chat.New(chat.Source{Template: `{% for m in messages %}{{ m.role }}: {{ m.content }}\n{% endfor %}assistant:`})
	require.NoError(t, err)
	assert.Equal(t, chat.FormatNone, plain.Format())

	_, err = chat.New(chat.Source{})
	require.Error(t, err)
	_, err = chat.New(chat.Source{Template: "{% if %}"})
	require.Error(t, err)
}

// The prompt is what the model's template writes, with the request's keys
// in the order they came: a schema's properties are not sorted on the way.
func TestAPromptIsTheTemplates(t *testing.T) {
	body := `{"messages":[{"role":"system","content":"You recommend films."},{"role":"user","content":[{"type":"text","text":"Like Heat?"},{"type":"text","text":"Newer."}]}],
	  "tools":[{"type":"function","function":{"name":"find","description":"Find.","parameters":{"type":"object","properties":{"zeta":{"type":"string"},"alpha":{"type":"integer"}},"required":["zeta"]}}}],
	  "reasoning_effort":"low"}`
	turn, err := template(t, tagged).Turn(request(t, body))
	require.NoError(t, err)
	p := turn.Prompt
	assert.Contains(t, p, "You recommend films.")
	assert.Contains(t, p, "Like Heat?\nNewer.", "text parts are one text")
	assert.Contains(t, p, "Reasoning effort is set to low.")
	require.Contains(t, p, `"zeta"`)
	assert.Less(t, strings.Index(p, `"zeta"`), strings.Index(p, `"alpha"`), "a schema's keys keep their order")
	assert.Less(t, strings.Index(p, `"description"`), strings.Index(p, `"parameters"`))
	assert.True(t, strings.HasSuffix(p, "<|im_start|>assistant\n<think>"), "%q", p[len(p)-60:])
	assert.NotEmpty(t, turn.Grammar, "tools the model may call are held to their shape")
	require.Len(t, turn.Triggers, 1)
	assert.Contains(t, turn.Triggers[0], "</think>", "a call written while reasoning opens nothing")

	// The other template is told not to think in its own way.
	turn, err = template(t, object).Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}],"chat_template_kwargs":{"enable_thinking":false}}`))
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(turn.Prompt, "<|im_start|>assistant\n<think>\n\n</think>\n\n"), "%q", turn.Prompt)
	assert.Empty(t, turn.Grammar)

	// A template that writes the document's first token itself, for a
	// tokenizer that adds it too.
	bos, err := chat.New(chat.Source{Template: `{{ bos_token }}{% for m in messages %}[{{ m.content }}]{% endfor %}`, BOS: "<s>", AddsBOS: true})
	require.NoError(t, err)
	turn, err = bos.Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}]}`))
	require.NoError(t, err)
	assert.Equal(t, "[Hi]", turn.Prompt)
}

// said is an assistant message with tool calls, as a client sends one back.
const said = `{"role":"assistant","content":"","reasoning_content":"They like crime films.","tool_calls":[
  {"id":"call_a","type":"function","function":{"name":"search_library","arguments":"{\"query\":\"007\",\"exact\":true,\"kinds\":[\"movie\",\"series\"],\"sort\":\"rating\",\"year\":1995}"}},
  {"id":"call_b","type":"function","function":{"name":"search_library","arguments":"{\"query\":\"two lines\\nand a \\\"quote\\\" <b>\"}"}},
  {"id":"call_c","type":"function","function":{"name":"finish","arguments":"{}"}}]}`

// written is what the template writes for said: the text a model that
// learnt from this template answers with.
func written(t *testing.T, tpl *chat.Template) string {
	t.Helper()
	turn, err := tpl.Turn(request(t, `{"messages":[{"role":"user","content":"Like Heat?"},`+said+`,
	  {"role":"tool","tool_call_id":"call_a","content":"[]"},{"role":"tool","tool_call_id":"call_b","content":"[]"},{"role":"tool","tool_call_id":"call_c","content":"ok"}],"tools":`+tools+`}`))
	require.NoError(t, err)
	_, after, ok := strings.Cut(turn.Prompt, "Like Heat?<|im_end|>\n<|im_start|>assistant\n")
	require.True(t, ok, turn.Prompt)
	text, _, ok := strings.Cut(after, "<|im_end|>")
	require.True(t, ok)
	return text
}

// What a template writes for a message's calls reads back as those calls,
// each argument the JSON it was: a string that looks like a number is still
// a string.
func TestCallsReadBackAsTheyWereWritten(t *testing.T) {
	for _, name := range []string{tagged, object} {
		t.Run(name, func(t *testing.T) {
			tpl := template(t, name)
			text := written(t, tpl)
			require.Contains(t, text, "<tool_call>")

			turn, err := tpl.Turn(request(t, `{"messages":[{"role":"user","content":"Like Heat?"}],"tools":`+tools+`}`))
			require.NoError(t, err)
			// The prompt of the tagged template ends inside the reasoning;
			// the other's model opens its own.
			if name == tagged {
				text = strings.TrimPrefix(text, "<think>")
			}
			got := turn.Parse(text)
			assert.Equal(t, "They like crime films.", got.Reasoning)
			assert.Empty(t, got.Content)
			require.Len(t, got.ToolCalls, 3)
			var want struct {
				Calls []struct {
					Function struct{ Name, Arguments string }
				} `json:"tool_calls"`
			}
			require.NoError(t, json.Unmarshal([]byte(said), &want))
			ids := map[string]bool{}
			for i, c := range got.ToolCalls {
				assert.Equal(t, want.Calls[i].Function.Name, c.Name)
				assert.JSONEq(t, want.Calls[i].Function.Arguments, c.Arguments)
				assert.True(t, strings.HasPrefix(c.ID, "call_"))
				ids[c.ID] = true
			}
			assert.Len(t, ids, 3, "each call has its own id")
			assert.True(t, strings.HasPrefix(got.ToolCalls[0].Arguments, `{"query":"007","exact":true,`), "arguments keep the order they were written in: %s", got.ToolCalls[0].Arguments)

			reply := got.Reply()
			assert.Nil(t, reply.Content, "a message that only calls tools has no content")
			assert.Equal(t, "They like crime films.", reply.ReasoningContent)
		})
	}
}

func TestAnAnswerCutShortIsWhatWasWhole(t *testing.T) {
	tpl := template(t, tagged)
	auto, err := tpl.Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}],"tools":`+tools+`}`))
	require.NoError(t, err)
	none, err := tpl.Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}],"tools":`+tools+`,"tool_choice":"none"}`))
	require.NoError(t, err)
	assert.Empty(t, none.Grammar)
	off, err := tpl.Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}],"reasoning_effort":"off"}`))
	require.NoError(t, err)

	const call = "<tool_call>\n<function=finish>\n</function>\n</tool_call>"
	for _, tc := range []struct {
		name      string
		turn      *chat.Turn
		text      string
		reasoning string
		content   string
		calls     int
	}{
		{"still reasoning", auto, "Let me think about <tool_call>", "Let me think about <tool_call>", "", 0},
		{"words only", auto, "Hm.</think>\n\nHello there.", "Hm.", "Hello there.", 0},
		{"words then a call", auto, "Hm.\n</think>\n\nOne moment.\n\n" + call, "Hm.", "One moment.", 1},
		{"a whole call and half of one", auto, "</think>" + call + "<tool_call>\n<function=search_library>\n<parameter=query>\nhea", "", "", 1},
		{"half a call", auto, "</think>Looking.<tool_call>\n<function=sea", "", "Looking.", 0},
		{"calls not asked for are words", none, "</think>" + call, "", call, 0},
		{"no reasoning to read", off, "Hello.", "", "Hello.", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.turn.Parse(tc.text)
			assert.Equal(t, tc.reasoning, got.Reasoning)
			assert.Equal(t, tc.content, got.Content)
			assert.Len(t, got.ToolCalls, tc.calls)
		})
	}

	// A model that opens its reasoning itself.
	own, err := template(t, object).Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}]}`))
	require.NoError(t, err)
	got := own.Parse("<think>\nHm.\n</think>\n\nHello.")
	assert.Equal(t, "Hm.", got.Reasoning)
	assert.Equal(t, "Hello.", got.Content)
}

// An argument nothing declares is read as what it looks like, one declared
// a string never is.
func TestAnArgumentIsWhatItsParameterSays(t *testing.T) {
	const loose = `[{"type":"function","function":{"name":"set","parameters":{"type":"object","properties":{
	  "text":{"type":"string"},"any":{},"maybe":{"type":["integer","null"]},"either":{"anyOf":[{"type":"string"},{"type":"null"}]},"n":{"type":"number"}}}}}]`
	turn, err := template(t, tagged).Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}],"tools":`+loose+`,"reasoning_effort":"off"}`))
	require.NoError(t, err)
	param := func(name, val string) string { return "<parameter=" + name + ">\n" + val + "\n</parameter>\n" }
	got := turn.Parse("<tool_call>\n<function=set>\n" +
		param("text", "true") + param("any", "12") + param("maybe", "null") + param("either", `"quoted"`) + param("n", "not a number") + param("undeclared", "word") +
		"</function>\n</tool_call>")
	require.Len(t, got.ToolCalls, 1)
	assert.JSONEq(t, `{"text":"true","any":12,"maybe":null,"either":"quoted","n":"not a number","undeclared":"word"}`, got.ToolCalls[0].Arguments)
}

func TestRefusals(t *testing.T) {
	const hi = `"messages":[{"role":"user","content":"Hi"}]`
	for name, body := range map[string]string{
		"no messages":                     `{}`,
		"messages not a list":             `{"messages":{"role":"user"}}`,
		"a message with no role":          `{"messages":[{"content":"Hi"}]}`,
		"a part that is not text":         `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"x"}}]}]}`,
		"an unknown tool choice":          `{` + hi + `,"tools":` + tools + `,"tool_choice":"sometimes"}`,
		"a choice of no such tool":        `{` + hi + `,"tools":` + tools + `,"tool_choice":{"type":"function","function":{"name":"nope"}}}`,
		"a schema beside open tools":      `{` + hi + `,"tools":` + tools + `,"response_format":{"type":"json_object"}}`,
		"an unnamed tool":                 `{` + hi + `,"tools":[{"type":"function","function":{}}]}`,
		"two tools of one name":           `{` + hi + `,"tools":[{"type":"function","function":{"name":"a"}},{"type":"function","function":{"name":"a"}}]}`,
		"arguments that are no JSON":      `{"messages":[{"role":"user","content":"Hi"},{"role":"assistant","tool_calls":[{"id":"x","type":"function","function":{"name":"finish","arguments":"{"}}]}]}`,
		"an effort the template refuses":  `{` + hi + `,"reasoning_effort":"enormous"}`,
		"a schema that cannot be held":    `{` + hi + `,"response_format":{"type":"json_schema","json_schema":{"name":"a","schema":{"not":{}}}}}`,
		"a response format with no kind":  `{` + hi + `,"response_format":{"type":"yaml"}}`,
		"a json_schema with no schema":    `{` + hi + `,"response_format":{"type":"json_schema"}}`,
		"template arguments not a object": `{` + hi + `,"chat_template_kwargs":[1]}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := template(t, tagged).Turn(request(t, body))
			require.ErrorIs(t, err, chat.ErrRequest)
		})
	}

	_, err := chat.Decode(strings.NewReader(`{"messages":`))
	require.ErrorIs(t, err, chat.ErrRequest)

	plain, err := chat.New(chat.Source{Template: `{% for m in messages %}{{ m.content }}{% endfor %}`})
	require.NoError(t, err)
	_, err = plain.Turn(request(t, `{`+hi+`,"tools":`+tools+`}`))
	require.ErrorIs(t, err, chat.ErrRequest, "tools for a template that writes no call")
	turn, err := plain.Turn(request(t, `{`+hi+`,"tools":`+tools+`,"tool_choice":"none"}`))
	require.NoError(t, err)
	assert.Equal(t, "Hi", turn.Prompt)
}

func TestARequestsSmallParts(t *testing.T) {
	req := request(t, `{"messages":[],"stop":"END","max_tokens":5,"max_completion_tokens":9}`)
	assert.Equal(t, chat.Stops{"END"}, req.Stop)
	assert.Equal(t, 9, req.Limit())
	req = request(t, `{"messages":[],"stop":["a","b"],"max_tokens":5}`)
	assert.Equal(t, chat.Stops{"a", "b"}, req.Stop)
	assert.Equal(t, 5, req.Limit())
	assert.Zero(t, request(t, `{"stop":null}`).Limit())
}

// The grammars, read by llama.cpp's own parser and asked what they allow.
// These need its libraries and a model's vocabulary, as pkg/inference/llama's
// tests do.
var (
	loadOnce sync.Once
	loaded   *llama.Model
	errLoad  error
)

func parser(t *testing.T) *llama.Model {
	t.Helper()
	lib, path := os.Getenv("CLUSTARR_LLAMA_LIB"), os.Getenv("CLUSTARR_LLAMA_TEST_MODEL")
	if lib == "" || path == "" {
		t.Skip("CLUSTARR_LLAMA_LIB and CLUSTARR_LLAMA_TEST_MODEL are not set")
	}
	loadOnce.Do(func() {
		loaded, errLoad = llama.Load(llama.Options{Library: lib, Path: path, ContextTokens: 64})
	})
	require.NoError(t, errLoad)
	return loaded
}

func fits(t *testing.T, m *llama.Model, turn *chat.Turn, text string) bool {
	t.Helper()
	ok, err := m.Fits(engine.Sampling{Grammar: turn.Grammar, Triggers: turn.Triggers}, text)
	require.NoError(t, err, turn.Grammar)
	return ok
}

// What a template writes for a call is what the grammar made for that
// template allows, whichever way the model is let to call.
func TestTheGrammarAllowsWhatTheTemplateWrites(t *testing.T) {
	m := parser(t)
	for _, name := range []string{tagged, object} {
		for _, choice := range []string{"auto", "required"} {
			t.Run(name+"/"+choice, func(t *testing.T) {
				tpl := template(t, name)
				text := written(t, tpl)
				if name == tagged {
					text = strings.TrimPrefix(text, "<think>")
				}
				turn, err := tpl.Turn(request(t, `{"messages":[{"role":"user","content":"Like Heat?"}],"tools":`+tools+`,"tool_choice":"`+choice+`"}`))
				require.NoError(t, err)
				assert.True(t, fits(t, m, turn, text), "%s\n---\n%s", text, turn.Grammar)

				lead, calls, ok := strings.Cut(text, "<tool_call>")
				require.True(t, ok)
				one, _, ok := strings.Cut(calls, "</tool_call>")
				require.True(t, ok)
				first := "<tool_call>" + one + "</tool_call>"
				for why, bad := range map[string]string{
					"words after the calls":      text + " And so on.",
					"a tool there is not":        lead + strings.Replace(first, "search_library", "search_everything", 1),
					"a year that is no number":   lead + strings.Replace(first, "1995", "last year", 1),
					"a kind that is not offered": lead + strings.Replace(first, "series", "podcast", 1),
					"a call left open":           lead + strings.TrimSuffix(first, "</tool_call>"),
				} {
					assert.False(t, fits(t, m, turn, bad), "%s: %s", why, bad)
				}

				single, err := tpl.Turn(request(t, `{"messages":[{"role":"user","content":"Like Heat?"}],"tools":`+tools+`,"tool_choice":"`+choice+`","parallel_tool_calls":false}`))
				require.NoError(t, err)
				assert.True(t, fits(t, m, single, lead+first))
				assert.False(t, fits(t, m, single, text), "three calls where one is allowed")
			})
		}
	}
}

func TestTheGrammarOfAChoice(t *testing.T) {
	m := parser(t)
	tpl := template(t, tagged)
	const finish = "<tool_call>\n<function=finish>\n</function>\n</tool_call>"
	const search = "<tool_call>\n<function=search_library>\n<parameter=query>\nheat\n</parameter>\n</function>\n</tool_call>"
	ask := func(extra string) *chat.Turn {
		turn, err := tpl.Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}],"tools":`+tools+extra+`}`))
		require.NoError(t, err)
		return turn
	}

	auto := ask("")
	assert.True(t, fits(t, m, auto, "I could call <tool_call> but no.</think>\n\nHello."), "words alone, and a call only written about while reasoning")
	assert.True(t, fits(t, m, auto, "Hm.</think>\n\nOne moment.\n\n"+search), "words and then a call")
	assert.False(t, fits(t, m, auto, "Hm.</think>\n\n<tool_call>\nsearch"))

	must := ask(`,"tool_choice":"required"`)
	assert.True(t, fits(t, m, must, "Hm.</think>\n\n"+search+finish))
	assert.False(t, fits(t, m, must, "Hm.</think>\n\nHello."), "words where a call is required")
	assert.False(t, fits(t, m, must, search), "the reasoning the prompt opened is closed first")

	named := ask(`,"tool_choice":{"type":"function","function":{"name":"finish"}}`)
	assert.True(t, fits(t, m, named, "</think>"+finish))
	assert.False(t, fits(t, m, named, "</think>"+search), "another tool than the one named")

	off := ask(`,"tool_choice":"required","reasoning_effort":"off"`)
	assert.True(t, fits(t, m, off, search))
	assert.False(t, fits(t, m, off, "Hm.</think>"+search), "reasoning the prompt closed")

	// A text argument may hold anything but its own closing tag.
	odd := strings.Replace(search, "heat", "a\n</parameter\n<parameter=x>\n</param eter>", 1)
	assert.True(t, fits(t, m, must, "</think>"+odd))
	got := must.Parse("</think>" + odd)
	require.Len(t, got.ToolCalls, 1)
	assert.JSONEq(t, `{"query":"a\n</parameter\n<parameter=x>\n</param eter>"}`, got.ToolCalls[0].Arguments)

	// Arguments are written in the order the tool declares them, which is
	// the order the model was shown.
	order, err := tpl.Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}],"tool_choice":"required","reasoning_effort":"off","tools":[{"type":"function","function":{"name":"set",
	  "parameters":{"type":"object","properties":{"zeta":{"type":"integer"},"alpha":{"type":"integer"}},"required":["alpha","zeta"]}}}]}`))
	require.NoError(t, err)
	const zeta, alpha = "<parameter=zeta>\n1\n</parameter>\n", "<parameter=alpha>\n2\n</parameter>\n"
	assert.True(t, fits(t, m, order, "<tool_call>\n<function=set>\n"+zeta+alpha+"</function>\n</tool_call>"))
	assert.False(t, fits(t, m, order, "<tool_call>\n<function=set>\n"+alpha+zeta+"</function>\n</tool_call>"))

	// A model that opens its own reasoning may, before a call it must make.
	own, err := template(t, object).Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}],"tools":`+tools+`,"tool_choice":"required"}`))
	require.NoError(t, err)
	const call = `<tool_call>` + "\n" + `{"name": "finish", "arguments": {}}` + "\n" + `</tool_call>`
	assert.True(t, fits(t, m, own, "<think>\nHm.\n</think>\n\n"+call))
	assert.True(t, fits(t, m, own, call))
	lazy, err := template(t, object).Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}],"tools":`+tools+`}`))
	require.NoError(t, err)
	assert.True(t, fits(t, m, lazy, "<think>\nI might write <tool_call> here.\n</think>\n\nHello."))
	assert.True(t, fits(t, m, lazy, "<think>\nHm.\n</think>\n\n"+call))
	assert.False(t, fits(t, m, lazy, "<think>\nHm.\n</think>\n\n<tool_call>\nfinish"))
	assert.False(t, fits(t, m, lazy, "<tool_call>\nfinish"))
}

func TestTheGrammarOfASchema(t *testing.T) {
	m := parser(t)
	const format = `,"response_format":{"type":"json_schema","json_schema":{"name":"pick","strict":true,"schema":{"type":"object","properties":{"title":{"type":"string"},"year":{"type":"integer"}},"required":["title","year"]}}}`
	turn, err := template(t, tagged).Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}]`+format+`}`))
	require.NoError(t, err)
	assert.Empty(t, turn.Triggers)
	assert.True(t, fits(t, m, turn, `Hm, {"title": 1}.</think>`+"\n\n"+`{"title": "Heat", "year": 1995}`))
	assert.False(t, fits(t, m, turn, `{"title": "Heat", "year": 1995}`), "the reasoning is closed first")
	assert.False(t, fits(t, m, turn, `</think>{"title": "Heat"}`), "a year is required")
	got := turn.Parse(`Hm.</think>` + "\n\n" + `{"title": "Heat", "year": 1995}`)
	assert.JSONEq(t, `{"title":"Heat","year":1995}`, got.Content)

	// With the tools shown and none to be called, as the recommender asks
	// for its last answer.
	shown, err := template(t, tagged).Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}],"tools":`+tools+`,"tool_choice":"none","reasoning_effort":"off"`+format+`}`))
	require.NoError(t, err)
	assert.Contains(t, shown.Prompt, "search_library")
	assert.True(t, fits(t, m, shown, `{"title": "Heat", "year": 1995}`))

	loose, err := template(t, tagged).Turn(request(t, `{"messages":[{"role":"user","content":"Hi"}],"reasoning_effort":"off","response_format":{"type":"json_object"}}`))
	require.NoError(t, err)
	assert.True(t, fits(t, m, loose, `{"anything": [1, "two"]}`))
	assert.False(t, fits(t, m, loose, `[1]`))
}
