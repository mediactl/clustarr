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

package grammar

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

type property struct {
	name     string
	schema   any
	required bool
}

// objectParts reads a node's object keywords. A Go map has no order, so the
// required properties come first in the order of "required", then the others
// by name. A nil additional means no other keys.
func objectParts(s map[string]any, path string) (props []property, additional any, err error) {
	var declared map[string]any
	if v, ok := s["properties"]; ok {
		if declared, ok = v.(map[string]any); !ok {
			return nil, nil, fmt.Errorf("%s: properties must be an object", path)
		}
	}
	if v, ok := s["additionalProperties"]; ok {
		switch a := v.(type) {
		case bool:
			if a {
				additional = map[string]any{}
			}
		case map[string]any:
			additional = a
		default:
			return nil, nil, fmt.Errorf("%s: additionalProperties must be a boolean or a schema", path)
		}
	} else if declared == nil {
		additional = map[string]any{}
	}

	seen := map[string]bool{}
	if v, ok := s["required"]; ok {
		list, isList := v.([]any)
		if !isList {
			return nil, nil, fmt.Errorf("%s: required must be an array of strings", path)
		}
		for _, item := range list {
			name, isString := item.(string)
			if !isString {
				return nil, nil, fmt.Errorf("%s: required must be an array of strings", path)
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			schema, ok := declared[name]
			if !ok {
				// Required but not declared: it takes what any other key would.
				switch {
				case additional != nil:
					schema = additional
				case s["additionalProperties"] == false:
					return nil, nil, unsupported(path, "required", strconv.Quote(name)+" is not a property and no others are allowed")
				default:
					schema = true
				}
			}
			props = append(props, property{name: name, schema: schema, required: true})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		if !seen[name] {
			props = append(props, property{name: name, schema: declared[name]})
		}
	}
	return props, additional, nil
}

func (c *converter) object(s map[string]any, name, rule, path string) (string, error) {
	props, additional, err := objectParts(s, path)
	if err != nil {
		return "", err
	}
	if additional != nil {
		node, err := schemaNode(additional, path+"/additionalProperties")
		if err != nil {
			return "", err
		}
		if len(props) == 0 && len(constraints(node)) == 0 {
			return c.b.add(rule, c.b.builtinRule("object", "object")), nil
		}
	}
	body, err := c.objectBody(props, additional, name, path)
	if err != nil {
		return "", err
	}
	return c.b.add(rule, body), nil
}

// objectBody is llama.cpp's _build_object_rule: the required keys in order,
// then any subset of the optional ones in order.
func (c *converter) objectBody(props []property, additional any, name, path string) (string, error) {
	prefix := name
	if prefix != "" {
		prefix += "-"
	}
	type entry struct{ label, kv string }
	var required, optional []entry
	names := make([]string, 0, len(props))
	for _, p := range props {
		propName := prefix + p.name
		if propName == "" {
			propName = "property"
		}
		value, err := c.visit(p.schema, propName, path+"/properties/"+p.name)
		if err != nil {
			return "", err
		}
		key, err := marshal(p.name)
		if err != nil {
			return "", err
		}
		e := entry{p.name, c.b.add(prefix+p.name+"-kv", Literal(key)+` space ":" space `+value)}
		if p.required {
			required = append(required, e)
		} else {
			optional = append(optional, e)
		}
		names = append(names, p.name)
	}

	star := -1
	if additional != nil {
		sub := prefix + "additional"
		node, err := schemaNode(additional, path+"/additionalProperties")
		if err != nil {
			return "", err
		}
		var value string
		if len(constraints(node)) == 0 {
			value = c.b.builtinRule("value", "value")
		} else if value, err = c.visit(node, sub+"-value", path+"/additionalProperties"); err != nil {
			return "", err
		}
		var key string
		if len(names) == 0 {
			key = c.b.builtinRule("string", "string")
		} else {
			body, err := c.b.notStrings(names)
			if err != nil {
				return "", unsupported(path, "additionalProperties", err.Error())
			}
			key = c.b.add(sub+"-k", body)
		}
		star = len(optional)
		optional = append(optional, entry{"*", c.b.add(sub+"-kv", key+` ":" space `+value)})
	}

	if len(required) == 0 && len(optional) == 0 {
		return `"{" space "}"`, nil
	}
	kvs := make([]string, len(required))
	for i, e := range required {
		kvs[i] = e.kv
	}
	body := `"{" space ` + strings.Join(kvs, ` "," space `)
	if len(optional) > 0 {
		body += " ("
		if len(required) > 0 {
			body += ` "," space ( `
		}
		// tail(i, true) is what may follow once an earlier optional key is out.
		var tail func(i int, afterComma bool) string
		tail = func(i int, afterComma bool) string {
			e := optional[i]
			commaKV := `( "," space ` + e.kv + ` )`
			var out string
			switch {
			case afterComma && i == star:
				out = commaKV + "*"
			case afterComma:
				out = commaKV + "?"
			case i == star:
				out = e.kv + " " + commaKV + "*"
			default:
				out = e.kv
			}
			if i+1 < len(optional) {
				out += " " + c.b.add(prefix+e.label+"-rest", tail(i+1, true))
			}
			return out
		}
		alts := make([]string, len(optional))
		for i := range optional {
			alts[i] = tail(i, false)
		}
		body += strings.Join(alts, " | ")
		if len(required) > 0 {
			body += " )"
		}
		body += " )?"
	}
	return body + ` space "}"`, nil
}

type trie struct {
	children map[rune]*trie
	end      bool
}

// notStrings is a JSON string that is none of names, for the keys beside the
// declared ones. Unlike llama.cpp's it keeps quotes, backslashes and control
// characters out of the first differing character, so the key stays JSON.
func (b *Builder) notStrings(names []string) (string, error) {
	root := &trie{}
	for _, name := range names {
		node := root
		n := 0
		for _, r := range name {
			if r == '"' || r == '\\' || r < 0x20 {
				return "", fmt.Errorf("property name %q needs JSON escaping", name)
			}
			if n++; n > maxDepth {
				return "", fmt.Errorf("property name is longer than %d characters", maxDepth)
			}
			if node.children == nil {
				node.children = map[rune]*trie{}
			}
			if node.children[r] == nil {
				node.children[r] = &trie{}
			}
			node = node.children[r]
		}
		node.end = true
	}
	char := b.builtinRule("char", "char")
	var out strings.Builder
	out.WriteString(`["] ( `)
	var walk func(node *trie)
	walk = func(node *trie) {
		var rejects []classRange
		for i, r := range slices.Sorted(maps.Keys(node.children)) {
			if i > 0 {
				out.WriteString(" | ")
			}
			rejects = append(rejects, classRange{r, r})
			out.WriteString("[" + classRune(r) + "]")
			if child := node.children[r]; len(child.children) > 0 {
				out.WriteString(" (")
				walk(child)
				out.WriteString(")")
			} else {
				out.WriteString(" " + char + "+")
			}
		}
		if len(node.children) > 0 {
			excluded := merge(append(rejects, classRange{0, 0x1f}, classRange{'"', '"'}, classRange{'\\', '\\'}, classRange{0x7f, 0x7f}))
			out.WriteString(" | [^" + classBody(excluded) + "] " + char + "*")
		}
	}
	walk(root)
	out.WriteString(" )")
	if !root.end {
		out.WriteString("?")
	}
	out.WriteString(` ["]`)
	return out.String(), nil
}
