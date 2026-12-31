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

// Package grammar turns a JSON Schema into GBNF, llama.cpp's grammar format,
// so a model's output can be held to the schema. It is a port of llama.cpp's
// common/json-schema-to-grammar.cpp. Unlike that converter it never skips a
// keyword: a constraint it cannot hold the output to is an error naming it.
package grammar

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Builder collects rules, so a caller can set a schema's rules beside rules
// of its own (a tool call's envelope around its arguments).
type Builder struct {
	rules map[string]string
	// refs maps a schema document and a $ref in it to the rule made for it,
	// so two documents with their own $defs of one name stay apart.
	refs map[string]string
}

// NewBuilder returns a Builder holding only the whitespace rule.
func NewBuilder() *Builder {
	return &Builder{rules: map[string]string{spaceName: spaceRule}, refs: map[string]string{}}
}

// FromSchema returns a grammar whose rule "root" accepts the JSON documents
// that fit schema, and nothing else.
func FromSchema(schema map[string]any) (string, error) {
	b := NewBuilder()
	if _, err := b.Schema(rootName, schema); err != nil {
		return "", err
	}
	return b.String(), nil
}

// Schema adds the rules that accept the documents fitting schema and returns
// the name of the rule that does. name is the rule name asked for; if a rule
// of that name with a different body exists, a numbered variant is made
// (name, name0, name1, ...), as llama.cpp's _add_rule does. A schema that
// fits a built-in rule may be answered with that rule's name. On an error the
// Builder is left as it was.
func (b *Builder) Schema(name string, schema map[string]any) (string, error) {
	doc, key, err := normalise(schema)
	if err != nil {
		return "", err
	}
	if name == rootName {
		name = ""
	}
	rules, refs := maps.Clone(b.rules), maps.Clone(b.refs)
	c := &converter{b: b, root: doc, key: key, pending: map[string]bool{}, recursed: map[string]bool{}}
	got, err := c.visit(doc, name, "#")
	if err != nil {
		b.rules, b.refs = rules, refs
		return "", fmt.Errorf("grammar: %w", err)
	}
	return got, nil
}

// Rule adds a rule written by the caller and returns the name it was given
// (the same de-duplication as Schema). The names of the built-in rules are
// taken: asking for one gives a variant.
func (b *Builder) Rule(name, body string) string {
	return b.add(name, body)
}

// String is every rule, sorted by name, one a line, "name ::= body".
func (b *Builder) String() string {
	var out strings.Builder
	for _, name := range slices.Sorted(maps.Keys(b.rules)) {
		out.WriteString(name + " ::= " + b.rules[name] + "\n")
	}
	return out.String()
}

// add is a rule that is not built in: it may not take a built-in's name, since
// the built-ins refer to each other by name.
func (b *Builder) add(name, body string) string {
	name = ruleName(name)
	if isReserved(name) && name != rootName {
		name += "-"
	}
	return b.insert(name, body)
}

// insert stores body under name, or under the first numbered variant of it
// that is free or already holds body.
func (b *Builder) insert(name, body string) string {
	key := name
	for i := 0; ; i++ {
		if old, ok := b.rules[key]; !ok || old == body {
			b.rules[key] = body
			return key
		}
		key = name + strconv.Itoa(i)
	}
}

// ruleName replaces each run of characters GBNF does not allow with "-".
func ruleName(name string) string {
	var out strings.Builder
	invalid := false
	for i := range len(name) {
		c := name[i]
		if c == '-' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' {
			out.WriteByte(c)
			invalid = false
		} else if !invalid {
			out.WriteByte('-')
			invalid = true
		}
	}
	return out.String()
}

// Literal returns the GBNF for a literal string: quoted, with GBNF's escapes.
func Literal(s string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '\r':
			out.WriteString(`\r`)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '"':
			out.WriteString(`\"`)
		case r == '\\':
			out.WriteString(`\\`)
		// llama.cpp leaves these raw; a NUL would end the grammar early.
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&out, `\x%02X`, r)
		default:
			out.WriteRune(r)
		}
	}
	out.WriteByte('"')
	return out.String()
}
