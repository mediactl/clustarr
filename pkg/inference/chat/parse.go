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
	"bytes"
	"crypto/rand"
	"encoding/json"
	"strings"
)

// Parse reads the model's text as the answer to this turn. A text cut short
// gives what of it was whole: a call that was not finished is not a call.
func (tu *Turn) Parse(text string) Message {
	var m Message
	rest := text
	switch {
	case tu.thinking:
		m.Reasoning, rest = splitReasoning(rest)
	case strings.HasPrefix(strings.TrimLeft(rest, " \n"), thinkOpen):
		// A model that opens its reasoning itself.
		rest = strings.TrimPrefix(strings.TrimLeft(rest, " \n"), thinkOpen)
		m.Reasoning, rest = splitReasoning(rest)
	}
	if tu.calls {
		if at := strings.Index(rest, callOpen); at >= 0 {
			m.ToolCalls = tu.readCalls(rest[at:])
			rest = rest[:at]
		}
	}
	m.Content = strings.TrimSpace(rest)
	return m
}

// splitReasoning cuts text at the end of the reasoning. With no end the
// model was still reasoning when it stopped, and has answered nothing.
func splitReasoning(text string) (reasoning, rest string) {
	before, after, closed := strings.Cut(text, thinkClose)
	if !closed {
		return strings.TrimSpace(text), ""
	}
	return strings.TrimSpace(before), after
}

// readCalls reads the calls at the start of text, which begins with one.
func (tu *Turn) readCalls(text string) []ToolCall {
	var calls []ToolCall
	for {
		text = strings.TrimLeft(text, " \n")
		body, ok := strings.CutPrefix(text, callOpen)
		if !ok {
			return calls
		}
		var c ToolCall
		var rest string
		if tu.format == FormatTagged {
			c, rest, ok = tu.readTagged(body)
		} else {
			c, rest, ok = readJSON(body)
		}
		if !ok {
			return calls
		}
		c.ID = callID()
		calls = append(calls, c)
		text = strings.TrimPrefix(strings.TrimLeft(rest, " \n"), callClose)
	}
}

// readTagged reads one call written as tags, from after its opening tag.
func (tu *Turn) readTagged(text string) (ToolCall, string, bool) {
	text = strings.TrimLeft(text, " \n")
	text, ok := strings.CutPrefix(text, "<function=")
	if !ok {
		return ToolCall{}, "", false
	}
	name, text, ok := strings.Cut(text, ">")
	if !ok {
		return ToolCall{}, "", false
	}
	var tl tool
	for _, t := range tu.tools {
		if t.name == name {
			tl = t
		}
	}
	args := &object{vals: map[string]any{}}
	for {
		text = strings.TrimLeft(text, " \n")
		if rest, done := strings.CutPrefix(text, "</function>"); done {
			var out strings.Builder
			write(&out, args)
			return ToolCall{Name: name, Arguments: out.String()}, rest, true
		}
		rest, isParam := strings.CutPrefix(text, "<parameter=")
		if !isParam {
			return ToolCall{}, "", false
		}
		param, rest, ok := strings.Cut(rest, ">")
		if !ok {
			return ToolCall{}, "", false
		}
		val, rest, ok := strings.Cut(rest, "</parameter>")
		if !ok {
			return ToolCall{}, "", false
		}
		// The template puts a line break each side of a value; they are
		// its, and any other blank is the value's own.
		val = strings.TrimSuffix(strings.TrimPrefix(val, "\n"), "\n")
		args.set(param, argument(val, written(tl.param(param))))
		text = rest
	}
}

// argument is a value from between its tags as the JSON it stands for. A
// parameter declared a string is the text as it is, whatever it looks
// like; any other is JSON where it reads as JSON, and the text where it
// does not.
func argument(text string, how int) any {
	if how == asText {
		return text
	}
	v, err := ordered([]byte(text))
	if err != nil {
		return text
	}
	if _, quoted := v.(string); quoted && how == asEither {
		// Nothing says it is not a string, and a string is written as it
		// is: the quotes are its own.
		return text
	}
	return v
}

// readJSON reads one call written as a JSON object, from after its opening
// tag.
func readJSON(text string) (ToolCall, string, bool) {
	dec := json.NewDecoder(strings.NewReader(text))
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := dec.Decode(&call); err != nil || call.Name == "" {
		return ToolCall{}, "", false
	}
	args := "{}"
	if len(call.Arguments) > 0 {
		var compact bytes.Buffer
		if err := json.Compact(&compact, call.Arguments); err != nil {
			return ToolCall{}, "", false
		}
		args = compact.String()
	}
	return ToolCall{Name: call.Name, Arguments: args}, text[dec.InputOffset():], true
}

const idLetters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// callID names a call, for the result that answers it.
func callID() string {
	raw := make([]byte, 24)
	_, _ = rand.Read(raw)
	for i, b := range raw {
		raw[i] = idLetters[int(b)%len(idLetters)]
	}
	return "call_" + string(raw)
}
