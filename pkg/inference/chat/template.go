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

package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ardanlabs/jinja"

	"github.com/mediactl/clustarr/pkg/inference/grammar"
)

// Format is how a template writes a tool call, which is how the model was
// taught to make one.
type Format int

const (
	// FormatNone: the template writes no tool call this package knows.
	FormatNone Format = iota
	// FormatTagged is a call as tags, each argument its own:
	//
	//	<tool_call>
	//	<function=name>
	//	<parameter=arg>
	//	value
	//	</parameter>
	//	</function>
	//	</tool_call>
	FormatTagged
	// FormatJSON is a call as one JSON object:
	//
	//	<tool_call>
	//	{"name": "name", "arguments": {...}}
	//	</tool_call>
	FormatJSON
)

func (f Format) String() string {
	switch f {
	case FormatTagged:
		return "tagged"
	case FormatJSON:
		return "json"
	}
	return "none"
}

const (
	thinkOpen  = "<think>"
	thinkClose = "</think>"
	callOpen   = "<tool_call>"
	callClose  = "</tool_call>"
)

// Source is what a model file says of its conversations.
type Source struct {
	// Template is the Jinja source of its chat template.
	Template string
	// BOS and EOS are the texts a template may write for the tokens that
	// begin and end a document.
	BOS, EOS string
	// AddsBOS says the tokenizer puts BOS before a prompt itself, so one the
	// template wrote is taken off.
	AddsBOS bool
}

// Template is a model's chat template, ready to render.
type Template struct {
	src    Source
	t      *jinja.Template
	format Format
	// thinks says the template knows of reasoning, so a model may open
	// its own where the prompt did not.
	thinks bool
}

// ChatML is the template for weights that carry none: each message between
// <|im_start|> and <|im_end|> under its role, as llama.cpp's own server
// falls back to. It knows no tools.
const ChatML = `{%- for message in messages -%}
{{- '<|im_start|>' + message.role + '\n' + message.content + '<|im_end|>\n' -}}
{%- endfor -%}
{%- if add_generation_prompt -%}
{{- '<|im_start|>assistant\n' -}}
{%- endif -%}`

// New compiles a model's template.
func New(src Source) (*Template, error) {
	if strings.TrimSpace(src.Template) == "" {
		return nil, errors.New("chat: the model carries no chat template")
	}
	t, err := jinja.Compile(src.Template)
	if err != nil {
		return nil, fmt.Errorf("chat: the model's chat template: %w", err)
	}
	return &Template{src: src, t: t, format: detect(src.Template), thinks: strings.Contains(src.Template, thinkOpen)}, nil
}

// detect reads the tool-call format off the template's own text.
func detect(src string) Format {
	switch {
	case strings.Contains(src, "<function=") && strings.Contains(src, "<parameter="):
		return FormatTagged
	case strings.Contains(src, callOpen):
		return FormatJSON
	}
	return FormatNone
}

// Format is how the template writes tool calls.
func (t *Template) Format() Format { return t.format }

// Turn is one request made ready for the model.
type Turn struct {
	// Prompt is the text to complete.
	Prompt string
	// Grammar, when set, is the GBNF the answer must fit; with Triggers it
	// holds only from where one of them matches.
	Grammar  string
	Triggers []string

	// thinking says the prompt ends inside the model's reasoning, and
	// mayThink that the model may open reasoning of its own.
	thinking bool
	mayThink bool
	// calls says the answer's tool calls are to be read.
	calls  bool
	format Format
	tools  []tool
}

// tool is a function the model may call.
type tool struct {
	name string
	// schema is its parameters' JSON Schema, and order their names as
	// written.
	schema map[string]any
	order  []string
}

// How an argument stands between its tags. A template writes a string as
// it is and anything else as JSON.
const (
	// asText: declared a string.
	asText = iota
	// asEither: nothing says what it is.
	asEither
	// asJSON: declared something other than a string.
	asJSON
)

func (t tool) param(name string) map[string]any {
	props, _ := t.schema["properties"].(map[string]any)
	p, _ := props[name].(map[string]any)
	return p
}

// written is how a parameter's value stands between its tags.
func written(schema map[string]any) int {
	kind, _ := schema["type"].(string)
	switch {
	case kind == "string":
		return asText
	case kind != "" || hasShape(schema):
		return asJSON
	}
	return asEither
}

// Turn renders req's prompt and works out what its answer must fit.
func (t *Template) Turn(req *Request) (*Turn, error) {
	messages, err := readMessages(req.Messages)
	if err != nil {
		return nil, err
	}
	vars := map[string]jinja.Value{
		"messages":              value(messages),
		"add_generation_prompt": jinja.NewBool(true),
		"bos_token":             jinja.NewString(t.src.BOS),
		"eos_token":             jinja.NewString(t.src.EOS),
	}
	tools, shown, err := readTools(req.Tools)
	if err != nil {
		return nil, err
	}
	if len(tools) > 0 {
		vars["tools"] = value(shown)
	}
	if req.ReasoningEffort != "" {
		vars["reasoning_effort"] = jinja.NewString(req.ReasoningEffort)
	}
	if len(req.TemplateArguments) > 0 && string(req.TemplateArguments) != "null" {
		extra, err := ordered(req.TemplateArguments)
		o, ok := extra.(*object)
		if err != nil || !ok {
			return nil, refuse("chat_template_kwargs is not an object")
		}
		for _, k := range o.keys {
			vars[k] = value(o.vals[k])
		}
	}
	prompt, err := t.t.RenderValues(vars)
	if err != nil {
		// A template refuses what it was not written for (a role out of
		// turn, an effort it does not know) by raising.
		return nil, refuse("the model's template refused the conversation: %v", err)
	}
	if t.src.AddsBOS && t.src.BOS != "" {
		prompt = strings.TrimPrefix(prompt, t.src.BOS)
	}

	turn := &Turn{Prompt: prompt, format: t.format}
	end := strings.TrimRight(prompt, " \n")
	turn.thinking = strings.HasSuffix(end, thinkOpen)
	turn.mayThink = t.thinks && !turn.thinking && !strings.HasSuffix(end, thinkClose)

	choice, named, err := readChoice(req.ToolChoice, len(tools) > 0)
	if err != nil {
		return nil, err
	}
	schema, err := readFormat(req.ResponseFormat)
	if err != nil {
		return nil, err
	}
	switch {
	case choice != "none" && schema != nil:
		return nil, refuse("response_format beside tools the model may call: set tool_choice to none, or leave response_format out")
	case choice != "none":
		if t.format == FormatNone {
			return nil, refuse("the model's template writes tool calls in no way this server knows")
		}
		if named != "" {
			var one []tool
			for _, tl := range tools {
				if tl.name == named {
					one = append(one, tl)
				}
			}
			if len(one) == 0 {
				return nil, refuse("tool_choice names %q, which is not one of the tools", named)
			}
			tools = one
		}
		turn.calls, turn.tools = true, tools
		many := req.ParallelToolCalls == nil || *req.ParallelToolCalls
		if err := turn.constrainCalls(choice == "auto", many); err != nil {
			return nil, err
		}
	case schema != nil:
		if err := turn.constrainJSON(schema); err != nil {
			return nil, err
		}
	}
	return turn, nil
}

// readMessages reads the conversation and puts it the way templates expect
// it: a content of text parts is one text, and a tool call's arguments are
// an object, not the JSON text of one that OpenAI sends.
func readMessages(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, refuse("no messages")
	}
	v, err := ordered(raw)
	list, ok := v.([]any)
	if err != nil || !ok || len(list) == 0 {
		return nil, refuse("messages is not a list of messages")
	}
	for i, m := range list {
		msg, ok := m.(*object)
		if !ok {
			return nil, refuse("message %d is not an object", i)
		}
		if _, ok := msg.get("role").(string); !ok {
			return nil, refuse("message %d has no role", i)
		}
		switch c := msg.get("content").(type) {
		case nil:
			msg.set("content", "")
		case string:
		case []any:
			var text []string
			for _, part := range c {
				p, _ := part.(*object)
				s, isText := p.get("text").(string)
				if kind, _ := p.get("type").(string); kind != "text" || !isText {
					return nil, refuse("message %d has a part that is not text; this model reads text", i)
				}
				text = append(text, s)
			}
			msg.set("content", strings.Join(text, "\n"))
		default:
			return nil, refuse("message %d's content is neither text nor parts", i)
		}
		calls, _ := msg.get("tool_calls").([]any)
		for _, c := range calls {
			call, _ := c.(*object)
			fn, _ := call.get("function").(*object)
			if fn == nil {
				return nil, refuse("message %d has a tool call with no function", i)
			}
			text, isText := fn.get("arguments").(string)
			if !isText {
				continue
			}
			if strings.TrimSpace(text) == "" {
				text = "{}"
			}
			args, err := ordered([]byte(text))
			if _, isObject := args.(*object); err != nil || !isObject {
				return nil, refuse("message %d has a tool call whose arguments are not a JSON object", i)
			}
			fn.set("arguments", args)
		}
	}
	return list, nil
}

// readTools reads the tools twice: as the template is shown them, and as
// the grammar and the parser need them.
func readTools(raw json.RawMessage) ([]tool, any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil, nil
	}
	shown, err := ordered(raw)
	list, ok := shown.([]any)
	if err != nil || !ok {
		return nil, nil, refuse("tools is not a list")
	}
	var plain []struct {
		Type     string `json:"type"`
		Function struct {
			Name       string         `json:"name"`
			Parameters map[string]any `json:"parameters"`
		} `json:"function"`
	}
	if err := json.Unmarshal(raw, &plain); err != nil {
		return nil, nil, refuse("tools: %v", err)
	}
	tools := make([]tool, len(plain))
	seen := map[string]bool{}
	for i, p := range plain {
		if p.Type != "function" || p.Function.Name == "" {
			return nil, nil, refuse("tool %d is not a named function", i)
		}
		if seen[p.Function.Name] {
			return nil, nil, refuse("two tools are named %q", p.Function.Name)
		}
		seen[p.Function.Name] = true
		tools[i] = tool{name: p.Function.Name, schema: p.Function.Parameters}
		fn, _ := list[i].(*object).get("function").(*object)
		params, _ := fn.get("parameters").(*object)
		if props, _ := params.get("properties").(*object); props != nil {
			tools[i].order = props.keys
		}
	}
	return tools, shown, nil
}

// readChoice is tool_choice: "auto", "none" or "required", and the one tool
// a choice names.
func readChoice(raw json.RawMessage, tools bool) (choice, named string, err error) {
	if !tools {
		return "none", "", nil
	}
	if len(raw) == 0 || string(raw) == "null" {
		return "auto", "", nil
	}
	var word string
	if json.Unmarshal(raw, &word) == nil {
		switch word {
		case "auto", "none", "required":
			return word, "", nil
		}
		return "", "", refuse("tool_choice %q is not auto, none or required", word)
	}
	var one struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if json.Unmarshal(raw, &one) != nil || one.Function.Name == "" {
		return "", "", refuse("tool_choice is neither a word nor a named function")
	}
	return "required", one.Function.Name, nil
}

// readFormat is the schema response_format holds the answer to, or nil.
func readFormat(f *ResponseFormat) (map[string]any, error) {
	if f == nil {
		return nil, nil
	}
	switch f.Type {
	case "", "text":
		return nil, nil
	case "json_object":
		if f.Schema != nil {
			return f.Schema, nil
		}
		return map[string]any{"type": "object"}, nil
	case "json_schema":
		if f.JSONSchema == nil || f.JSONSchema.Schema == nil {
			return nil, refuse("response_format json_schema carries no schema")
		}
		return f.JSONSchema.Schema, nil
	}
	return nil, refuse("response_format type %q is not text, json_object or json_schema", f.Type)
}

// gap is the blank a model leaves between the parts of its answer.
const gap = `[ \t\n]{0,8}`

// preamble is what comes before a constrained answer: the rest of the
// reasoning the prompt left open, to its closing tag.
func (tu *Turn) preamble(b *grammar.Builder) string {
	g := b.Rule("gap", gap)
	switch {
	case tu.thinking:
		return until(b, "reasoning", thinkClose) + " " + grammar.Literal(thinkClose) + " " + g + " "
	case tu.mayThink:
		return g + " (" + grammar.Literal(thinkOpen) + " " + until(b, "reasoning", thinkClose) + " " + grammar.Literal(thinkClose) + " " + g + ")? "
	}
	return g + " "
}

// constrainJSON holds the answer to a schema, after its reasoning.
func (tu *Turn) constrainJSON(schema map[string]any) error {
	b := grammar.NewBuilder()
	answer, err := b.Schema("answer", schema)
	if err != nil {
		return refuse("response_format: %v", err)
	}
	b.Rule("root", tu.preamble(b)+answer)
	tu.Grammar = b.String()
	return nil
}

// constrainCalls holds the answer's tool calls to the tools. Where the
// model may answer in words instead (lazy), the grammar holds nothing until
// a call is opened; otherwise the answer is its reasoning and then calls.
func (tu *Turn) constrainCalls(lazy, many bool) error {
	b := grammar.NewBuilder()
	var names []string
	for _, tl := range tu.tools {
		var body string
		var err error
		if tu.format == FormatTagged {
			body, err = taggedCall(b, tl)
		} else {
			body, err = jsonCall(b, tl)
		}
		if err != nil {
			return refuse("tool %q: %v", tl.name, err)
		}
		names = append(names, b.Rule("call-"+tl.name, body))
	}
	var call string
	if tu.format == FormatTagged {
		call = grammar.Literal(callOpen+"\n") + " (" + strings.Join(names, " | ") + ") " + grammar.Literal(callClose)
	} else {
		call = grammar.Literal(callOpen) + " space (" + strings.Join(names, " | ") + ") space " + grammar.Literal(callClose)
	}
	call = b.Rule("call", call)
	calls := call
	if many {
		calls = call + ` ("\n"{0,2} ` + call + `)*`
	}
	if lazy {
		b.Rule("root", calls)
		tu.Grammar = b.String()
		// A pattern written from ^ to $ is matched against the whole
		// answer so far (llama.cpp searches for any other anywhere in
		// it), and the grammar reads from the group on. A call the model
		// only writes about while it is still reasoning opens nothing.
		const call = `[\s\S]*?(` + callOpen + `)[\s\S]*$`
		switch {
		case tu.thinking:
			tu.Triggers = []string{`^[\s\S]*?` + thinkClose + call}
		case tu.mayThink:
			tu.Triggers = []string{`^\s*` + thinkOpen + `[\s\S]*?` + thinkClose + call, `^(?!\s*` + thinkOpen + `)` + call}
		default:
			tu.Triggers = []string{`^` + call}
		}
		return nil
	}
	b.Rule("root", tu.preamble(b)+calls)
	tu.Grammar = b.String()
	return nil
}

// taggedCall is the rule body for one tool's call written as tags.
func taggedCall(b *grammar.Builder, tl tool) (string, error) {
	props, _ := tl.schema["properties"].(map[string]any)
	required := map[string]bool{}
	if list, ok := tl.schema["required"].([]any); ok {
		for _, r := range list {
			if s, ok := r.(string); ok {
				required[s] = true
			}
		}
	}
	var out strings.Builder
	out.WriteString(grammar.Literal("<function=" + tl.name + ">\n"))
	for _, name := range tl.order {
		schema, _ := props[name].(map[string]any)
		val, err := taggedValue(b, "arg-"+tl.name+"-"+name, schema)
		if err != nil {
			return "", fmt.Errorf("parameter %q: %w", name, err)
		}
		param := grammar.Literal("<parameter="+name+">\n") + " " + val + " " + grammar.Literal("\n</parameter>\n")
		if required[name] {
			out.WriteString(" " + param)
		} else {
			out.WriteString(" (" + param + ")?")
		}
	}
	out.WriteString(" " + grammar.Literal("</function>\n"))
	return out.String(), nil
}

// taggedValue is the rule for one argument between its tags. A template
// writes a string as it is and anything else as JSON, so that is what each
// is held to.
func taggedValue(b *grammar.Builder, name string, schema map[string]any) (string, error) {
	if written(schema) == asJSON {
		return b.Schema(name, schema)
	}
	if choices, ok := schema["enum"].([]any); ok && len(choices) > 0 {
		var alts []string
		for _, c := range choices {
			s, ok := c.(string)
			if !ok {
				return "", fmt.Errorf("an enum of a string holds %v", c)
			}
			alts = append(alts, grammar.Literal(s))
		}
		return "(" + strings.Join(alts, " | ") + ")", nil
	}
	return until(b, "text", "\n</parameter>"), nil
}

// hasShape says a schema with no type still says what its value is.
func hasShape(schema map[string]any) bool {
	for _, k := range []string{"properties", "items", "anyOf", "oneOf", "allOf", "$ref", "const"} {
		if _, ok := schema[k]; ok {
			return true
		}
	}
	if choices, ok := schema["enum"].([]any); ok {
		for _, c := range choices {
			if _, isText := c.(string); !isText {
				return true
			}
		}
	}
	return false
}

// jsonCall is the rule body for one tool's call written as a JSON object.
func jsonCall(b *grammar.Builder, tl tool) (string, error) {
	schema := tl.schema
	if schema == nil {
		schema = map[string]any{"type": "object"}
	}
	args, err := b.Schema("args-"+tl.name, schema)
	if err != nil {
		return "", err
	}
	return `"{" space ` + grammar.Literal(`"name"`) + ` space ":" space ` + grammar.Literal(quote(tl.name)) +
		` space "," space ` + grammar.Literal(`"arguments"`) + ` space ":" space ` + args + ` space "}"`, nil
}
