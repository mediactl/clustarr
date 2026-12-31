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
	"encoding/json"
	"math/big"
	"slices"
	"strconv"
	"strings"
)

type component struct {
	s    map[string]any
	path string
	// optional marks an alternative of an anyOf inside the allOf.
	optional bool
}

// flatten lists the schemas an allOf joins, following $ref and nested allOf.
// The node's own keywords beside allOf are one more of them.
func (c *converter) flatten(v any, path string, direct bool, depth int, out *[]component) error {
	s, err := schemaNode(v, path)
	if err != nil {
		return err
	}
	if depth > maxDepth {
		return unsupported(path, "allOf", "nests too deep or refers to itself")
	}
	if has(s, "$ref") {
		if err := only(s, path, "beside $ref", "$ref"); err != nil {
			return err
		}
		ref, _ := s["$ref"].(string)
		target, err := c.resolve(ref, path)
		if err != nil {
			return err
		}
		return c.flatten(target, ref, direct, depth+1, out)
	}
	rest := map[string]any{}
	for _, k := range constraints(s) {
		if k != "allOf" {
			rest[k] = s[k]
		}
	}
	if has(s, "allOf") {
		list, ok := s["allOf"].([]any)
		if !ok || len(list) == 0 {
			return unsupported(path, "allOf", "must be a non-empty array")
		}
		for i, child := range list {
			if err := c.flatten(child, path+"/allOf/"+strconv.Itoa(i), true, depth+1, out); err != nil {
				return err
			}
		}
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		if !has(rest, key) {
			continue
		}
		alts, ok := rest[key].([]any)
		if !direct || !ok || len(rest) != 1 {
			return unsupported(path, key, "only as a whole member of allOf")
		}
		var members []component
		for i, alt := range alts {
			if err := c.flatten(alt, path+"/"+key+"/"+strconv.Itoa(i), false, depth+1, &members); err != nil {
				return err
			}
		}
		for _, m := range members {
			if err := only(m.s, m.path, "in an anyOf inside allOf only optional properties merge", "type", "properties"); err != nil {
				return err
			}
			if t, ok := m.s["type"]; ok && t != "object" || !has(m.s, "properties") {
				return unsupported(m.path, key, "inside allOf every alternative must declare properties")
			}
			m.optional = true
			*out = append(*out, m)
		}
		return nil
	}
	if len(rest) > 0 {
		*out = append(*out, component{s: rest, path: path})
	}
	return nil
}

func (c *converter) allOf(s map[string]any, name, rule, path string) (string, error) {
	var parts []component
	if err := c.flatten(s, path, false, 0, &parts); err != nil {
		return "", err
	}
	var enums, objects bool
	for _, p := range parts {
		enums = enums || has(p.s, "enum") || has(p.s, "const")
		objects = objects || has(p.s, "properties") || has(p.s, "required") ||
			has(p.s, "additionalProperties") && p.s["additionalProperties"] != true
	}
	switch {
	case enums:
		return c.allOfEnums(parts, rule, path)
	case objects:
		return c.allOfObjects(parts, name, rule, path)
	}
	merged := map[string]any{}
	for _, p := range parts {
		for k, v := range p.s {
			if err := mergeKeyword(merged, k, v, p.path); err != nil {
				return "", err
			}
		}
	}
	return c.visit(merged, name, path+"/allOf")
}

// mergeKeyword adds one keyword of an allOf member, keeping the tighter bound.
func mergeKeyword(merged map[string]any, k string, v any, path string) error {
	old, ok := merged[k]
	if !ok {
		merged[k] = v
		return nil
	}
	a, _ := marshal(old)
	b, _ := marshal(v)
	if a == b {
		return nil
	}
	switch k {
	case "type":
		if old == "integer" && v == "number" || old == "number" && v == "integer" {
			merged[k] = "integer"
			return nil
		}
	case "minimum", "exclusiveMinimum", "minLength", "minItems", "maximum", "exclusiveMaximum", "maxLength", "maxItems":
		x, xok := old.(json.Number)
		y, yok := v.(json.Number)
		if !xok || !yok {
			break
		}
		fx, _, errX := big.ParseFloat(x.String(), 10, 128, big.ToNearestEven)
		fy, _, errY := big.ParseFloat(y.String(), 10, 128, big.ToNearestEven)
		if errX != nil || errY != nil {
			break
		}
		lower := strings.Contains(strings.ToLower(k), "min")
		if cmp := fy.Cmp(fx); lower && cmp > 0 || !lower && cmp < 0 {
			merged[k] = v
		}
		return nil
	}
	return unsupported(path, k, "the members of allOf disagree on it")
}

func (c *converter) allOfEnums(parts []component, rule, path string) (string, error) {
	var kept []string
	var list []any
	var types [][]string
	first := true
	for _, p := range parts {
		if err := only(p.s, p.path, "beside enum or const in allOf", "type", "enum", "const"); err != nil {
			return "", err
		}
		t, err := typeNames(p.s, p.path)
		if err != nil {
			return "", err
		}
		if t != nil {
			types = append(types, t)
		}
		if !has(p.s, "enum") && !has(p.s, "const") {
			continue
		}
		texts, vals, err := values(p.s, p.path)
		if err != nil {
			return "", err
		}
		if first {
			kept, list, first = texts, vals, false
			continue
		}
		var both []string
		var bothList []any
		for i, text := range kept {
			if slices.Contains(texts, text) {
				both, bothList = append(both, text), append(bothList, list[i])
			}
		}
		kept, list = both, bothList
	}
	var out []string
	for i, v := range list {
		fits := func(names []string) bool {
			return slices.ContainsFunc(names, func(t string) bool { return jsonType(v, t) })
		}
		if !slices.ContainsFunc(types, func(names []string) bool { return !fits(names) }) {
			out = append(out, Literal(kept[i]))
		}
	}
	if len(out) == 0 {
		return "", unsupported(path, "allOf", "no value is allowed by every member")
	}
	return c.b.add(rule, "("+strings.Join(out, " | ")+")"), nil
}

// allOfObjects merges the members' properties into one closed object. As in
// llama.cpp every property of a direct member becomes required.
func (c *converter) allOfObjects(parts []component, name, rule, path string) (string, error) {
	var props []property
	index := map[string]int{}
	texts := map[string]string{}
	var required []string
	var closed []component
	for _, p := range parts {
		if err := only(p.s, p.path, "in an allOf of objects", "type", objectWords[0], objectWords[1], objectWords[2]); err != nil {
			return "", err
		}
		if t, ok := p.s["type"]; ok && t != "object" {
			return "", unsupported(p.path, "type", "an allOf of objects holds only objects")
		}
		switch p.s["additionalProperties"] {
		case nil, true:
		case false:
			closed = append(closed, p)
		default:
			return "", unsupported(p.path, "additionalProperties", "a schema cannot be merged by allOf")
		}
		own := map[string]any{}
		for k, v := range p.s {
			if k != "additionalProperties" && k != "required" {
				own[k] = v
			}
		}
		list, ok := p.s["required"].([]any)
		if has(p.s, "required") && !ok {
			return "", unsupported(p.path, "required", "must be an array of strings")
		}
		declared, _ := p.s["properties"].(map[string]any)
		var ordered []any
		for _, item := range list {
			n, isString := item.(string)
			if !isString {
				return "", unsupported(p.path, "required", "must be an array of strings")
			}
			required = append(required, n)
			if _, ok := declared[n]; ok {
				ordered = append(ordered, n)
			}
		}
		own["required"] = ordered
		found, _, err := objectParts(own, p.path)
		if err != nil {
			return "", err
		}
		for _, f := range found {
			f.required = !p.optional
			text, err := marshal(f.schema)
			if err != nil {
				return "", err
			}
			i, seen := index[f.name]
			if !seen {
				index[f.name], texts[f.name] = len(props), text
				props = append(props, f)
				continue
			}
			if texts[f.name] != text {
				return "", unsupported(p.path, "allOf", "members give property "+strconv.Quote(f.name)+" different schemas")
			}
			props[i].required = props[i].required || f.required
		}
	}
	// Names required by one member and declared by none.
	for _, n := range required {
		if i, ok := index[n]; ok {
			props[i].required = true
			continue
		}
		index[n] = len(props)
		props = append(props, property{name: n, schema: true, required: true})
	}
	for _, p := range closed {
		declared, _ := p.s["properties"].(map[string]any)
		for _, prop := range props {
			if _, ok := declared[prop.name]; !ok {
				return "", unsupported(p.path, "additionalProperties", "false forbids "+strconv.Quote(prop.name)+" from another member of allOf")
			}
		}
	}
	body, err := c.objectBody(props, nil, name, path)
	if err != nil {
		return "", err
	}
	return c.b.add(rule, body), nil
}
