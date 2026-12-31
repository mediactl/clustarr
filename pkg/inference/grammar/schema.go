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
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

const (
	// maxDepth bounds how far schemas and patterns may nest.
	maxDepth = 256
	// maxRepeat is llama.cpp's MAX_REPETITION_THRESHOLD: a larger minimum is
	// refused by its parser and a larger maximum silently becomes unbounded.
	maxRepeat = 2000
	// maxOptionalItems is lower: with no minimum the whole list sits in an
	// optional group, and the parser counts every rule the group made against
	// the same threshold.
	maxOptionalItems = 1990
)

// converter is the state of one Builder.Schema call.
type converter struct {
	b    *Builder
	root any
	// key is the document's canonical JSON, the scope of its $refs.
	key string
	// pending are rule names held for $refs being resolved; recursed marks
	// those that were referred to before being written.
	pending  map[string]bool
	recursed map[string]bool
	depth    int
}

// normalise round-trips the schema through JSON, which leaves only map[string]any,
// []any, json.Number, string, bool and nil whatever Go types the caller used.
func normalise(schema map[string]any) (any, string, error) {
	raw, err := marshal(schema)
	if err != nil {
		return nil, "", fmt.Errorf("grammar: schema is not JSON: %w", err)
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, "", fmt.Errorf("grammar: schema is not JSON: %w", err)
	}
	return doc, raw, nil
}

// marshal is compact JSON with sorted keys and no HTML escaping.
func marshal(v any) (string, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(out.String(), "\n"), nil
}

var annotations = map[string]bool{
	"description": true, "title": true, "default": true, "examples": true,
	"$schema": true, "$id": true, "$comment": true, "$defs": true, "definitions": true,
	"deprecated": true, "readOnly": true, "writeOnly": true,
}

// The constraint keywords, by the type of value each one constrains.
var (
	objectWords  = []string{"properties", "required", "additionalProperties"}
	arrayWords   = []string{"items", "prefixItems", "minItems", "maxItems"}
	stringWords  = []string{"minLength", "maxLength", "format", "pattern"}
	numberWords  = []string{"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum"}
	generalWords = []string{"type", "enum", "const", "anyOf", "oneOf", "allOf", "$ref"}
	knownWords   = slices.Concat(objectWords, arrayWords, stringWords, numberWords, generalWords)
)

func unsupported(path, keyword, why string) error {
	return fmt.Errorf("%s: unsupported keyword %q: %s", path, keyword, why)
}

// constraints are the node's keywords that are not annotations, sorted.
func constraints(s map[string]any) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(s)) {
		if !annotations[k] {
			out = append(out, k)
		}
	}
	return out
}

// only refuses every constraint keyword outside allowed.
func only(s map[string]any, path, why string, allowed ...string) error {
	for _, k := range constraints(s) {
		if !slices.Contains(allowed, k) {
			return unsupported(path, k, why)
		}
	}
	return nil
}

// schemaNode reads a node as an object schema; true means any value.
func schemaNode(v any, path string) (map[string]any, error) {
	switch s := v.(type) {
	case map[string]any:
		for _, k := range constraints(s) {
			if !slices.Contains(knownWords, k) {
				return nil, unsupported(path, k, "not implemented")
			}
		}
		return s, nil
	case bool:
		if s {
			return map[string]any{}, nil
		}
		return nil, fmt.Errorf("%s: unsupported schema false: a grammar cannot match nothing", path)
	}
	return nil, fmt.Errorf("%s: a schema must be an object or true", path)
}

func (c *converter) visit(v any, name, path string) (string, error) {
	c.depth++
	defer func() { c.depth-- }()
	if c.depth > maxDepth {
		return "", fmt.Errorf("%s: schema nests more than %d levels", path, maxDepth)
	}
	s, err := schemaNode(v, path)
	if err != nil {
		return "", err
	}
	rule := name
	switch {
	case name == "":
		rule = rootName
	case isReserved(ruleName(name)):
		rule = name + "-"
	}

	_, hasAny := s["anyOf"]
	_, hasOne := s["oneOf"]
	_, hasConst := s["const"]
	_, hasEnum := s["enum"]
	switch {
	case has(s, "$ref"):
		if err := only(s, path, "beside $ref", "$ref"); err != nil {
			return "", err
		}
		target, err := c.ref(s["$ref"], path)
		if err != nil {
			return "", err
		}
		return c.b.add(rule, target), nil
	case has(s, "allOf"):
		return c.allOf(s, name, rule, path)
	case hasAny || hasOne:
		key := "anyOf"
		if hasOne {
			key = "oneOf"
		}
		if err := only(s, path, "beside "+key, key); err != nil {
			return "", err
		}
		alts, ok := s[key].([]any)
		if !ok || len(alts) == 0 {
			return "", fmt.Errorf("%s: %s must be a non-empty array", path, key)
		}
		return c.union(alts, name, rule, path+"/"+key)
	case hasConst || hasEnum:
		return c.enum(s, rule, path)
	}
	if list, ok := s["type"].([]any); ok {
		if len(list) == 0 {
			return "", fmt.Errorf("%s: type must not be empty", path)
		}
		alts := make([]any, len(list))
		for i, t := range list {
			one := maps.Clone(s)
			one["type"] = t
			alts[i] = one
		}
		return c.union(alts, name, rule, path+"/type")
	}
	return c.typed(s, name, rule, path)
}

func has(s map[string]any, key string) bool {
	_, ok := s[key]
	return ok
}

func hasAnyOfWords(s map[string]any, words []string) bool {
	return slices.ContainsFunc(words, func(k string) bool { return has(s, k) })
}

// typed handles a node with one type, or none and no combinator.
func (c *converter) typed(s map[string]any, name, rule, path string) (string, error) {
	typ, isString := s["type"].(string)
	if has(s, "type") && !isString {
		return "", fmt.Errorf("%s: type must be a string or an array of strings", path)
	}
	if !has(s, "type") {
		// Without a type the structural keywords decide. The grammar then
		// makes only that type, which is narrower than the schema.
		switch {
		case has(s, "properties") || has(s, "required") ||
			has(s, "additionalProperties") && s["additionalProperties"] != true:
			typ = "object"
		case hasAnyOfWords(s, arrayWords):
			typ = "array"
		case hasAnyOfWords(s, stringWords):
			typ = "string"
		case hasAnyOfWords(s, numberWords):
			return "", unsupported(path, constraints(s)[0], "numeric bounds need \"type\": \"integer\"")
		default:
			return c.b.add(rule, c.b.builtinRule("value", "value")), nil
		}
	}
	switch typ {
	case "object":
		return c.object(s, name, rule, path)
	case "array":
		return c.array(s, name, rule, path)
	case "string":
		return c.str(s, rule, path)
	case "integer":
		return c.integer(s, rule, path)
	case "number":
		for _, k := range numberWords {
			if has(s, k) {
				return "", unsupported(path, k, "bounds are only supported for integers")
			}
		}
		return c.primitive(rule, typ), nil
	case "boolean", "null":
		return c.primitive(rule, typ), nil
	}
	return "", fmt.Errorf("%s: unsupported keyword \"type\": unrecognised type %q", path, typ)
}

// primitive is the built-in under its own name, or under root.
func (c *converter) primitive(rule, key string) string {
	if rule == rootName {
		return c.b.builtinRule(rootName, key)
	}
	return c.b.builtinRule(key, key)
}

func (c *converter) union(alts []any, name, rule, path string) (string, error) {
	prefix := name + "-"
	if name == "" {
		prefix = "alternative-"
	}
	rules := make([]string, len(alts))
	for i, alt := range alts {
		got, err := c.visit(alt, prefix+strconv.Itoa(i), path+"/"+strconv.Itoa(i))
		if err != nil {
			return "", err
		}
		rules[i] = got
	}
	return c.b.add(rule, strings.Join(rules, " | ")), nil
}

// ref returns the rule for a $ref, writing it first unless it is written or
// being written (a recursive schema).
func (c *converter) ref(v any, path string) (string, error) {
	ref, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s: $ref must be a string", path)
	}
	key := c.key + "\x00" + ref
	if name, ok := c.b.refs[key]; ok {
		if c.pending[name] {
			c.recursed[name] = true
		}
		return name, nil
	}
	target, err := c.resolve(ref, path)
	if err != nil {
		return "", err
	}
	if c.refersToItself(target, ref, map[string]bool{}) {
		return "", unsupported(path, "$ref", ref+" refers to itself before reading anything (left recursion)")
	}
	base := "ref" + ruleName(strings.TrimPrefix(ref, "#"))
	name := base
	for i := 0; ; i++ {
		if _, taken := c.b.rules[name]; !taken && !c.pending[name] {
			break
		}
		name = base + strconv.Itoa(i)
	}
	c.pending[name] = true
	c.b.refs[key] = name
	got, err := c.visit(target, name, ref)
	delete(c.pending, name)
	if err != nil {
		return "", err
	}
	if c.recursed[name] && got != name {
		c.b.rules[name] = got
		got = name
	}
	c.b.refs[key] = got
	return got, nil
}

// resolve follows a JSON pointer into the document.
func (c *converter) resolve(ref, path string) (any, error) {
	rest, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return nil, unsupported(path, "$ref", "only references into the same document (#/...), not "+ref)
	}
	node := c.root
	for token := range strings.SplitSeq(rest, "/") {
		token = strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
		switch n := node.(type) {
		case map[string]any:
			if node, ok = n[token]; !ok {
				return nil, fmt.Errorf("%s: cannot resolve $ref %s", path, ref)
			}
		case []any:
			i, err := strconv.Atoi(token)
			if err != nil || i < 0 || i >= len(n) {
				return nil, fmt.Errorf("%s: cannot resolve $ref %s", path, ref)
			}
			node = n[i]
		default:
			return nil, fmt.Errorf("%s: cannot resolve $ref %s", path, ref)
		}
	}
	return node, nil
}

// refersToItself looks for ref along the edges that consume no input.
func (c *converter) refersToItself(node any, ref string, seen map[string]bool) bool {
	s, ok := node.(map[string]any)
	if !ok {
		return false
	}
	if next, ok := s["$ref"].(string); ok {
		if next == ref {
			return true
		}
		if seen[next] {
			return false
		}
		seen[next] = true
		target, err := c.resolve(next, "#")
		return err == nil && c.refersToItself(target, ref, seen)
	}
	for _, key := range []string{"anyOf", "oneOf", "allOf"} {
		alts, _ := s[key].([]any)
		for _, alt := range alts {
			if c.refersToItself(alt, ref, seen) {
				return true
			}
		}
	}
	return false
}

// jsonType reports whether value is of the JSON Schema type typ.
func jsonType(value any, typ string) bool {
	switch v := value.(type) {
	case nil:
		return typ == "null"
	case bool:
		return typ == "boolean"
	case string:
		return typ == "string"
	case []any:
		return typ == "array"
	case map[string]any:
		return typ == "object"
	case json.Number:
		if typ == "number" {
			return true
		}
		f, err := v.Float64()
		return typ == "integer" && err == nil && f == math.Trunc(f)
	}
	return false
}

// typeNames is the node's type keyword as a list; nil when there is none.
func typeNames(s map[string]any, path string) ([]string, error) {
	var list []any
	switch t := s["type"].(type) {
	case nil:
		if has(s, "type") {
			return nil, fmt.Errorf("%s: type must be a string or an array of strings", path)
		}
		return nil, nil
	case string:
		list = []any{t}
	case []any:
		list = t
	}
	var out []string
	for _, v := range list {
		name, ok := v.(string)
		if !ok || !slices.Contains([]string{"object", "array", "string", "integer", "number", "boolean", "null"}, name) {
			return nil, fmt.Errorf("%s: unsupported keyword \"type\": unrecognised type %v", path, v)
		}
		out = append(out, name)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: type must be a string or an array of strings", path)
	}
	return out, nil
}

// values are the constants the node's const and enum allow, as compact JSON.
func values(s map[string]any, path string) ([]string, []any, error) {
	var list []any
	if has(s, "enum") {
		e, ok := s["enum"].([]any)
		if !ok || len(e) == 0 {
			return nil, nil, fmt.Errorf("%s: enum must be a non-empty array", path)
		}
		list = e
	}
	if v, ok := s["const"]; ok {
		text, err := marshal(v)
		if err != nil {
			return nil, nil, err
		}
		if list != nil && !slices.ContainsFunc(list, func(e any) bool { t, _ := marshal(e); return t == text }) {
			return nil, nil, unsupported(path, "const", "it is not one of the enum values")
		}
		list = []any{v}
	}
	out := make([]string, len(list))
	for i, v := range list {
		text, err := marshal(v)
		if err != nil {
			return nil, nil, err
		}
		out[i] = text
	}
	return out, list, nil
}

func (c *converter) enum(s map[string]any, rule, path string) (string, error) {
	if err := only(s, path, "beside enum or const", "type", "enum", "const"); err != nil {
		return "", err
	}
	types, err := typeNames(s, path)
	if err != nil {
		return "", err
	}
	texts, list, err := values(s, path)
	if err != nil {
		return "", err
	}
	var kept []string
	for i, v := range list {
		if types == nil || slices.ContainsFunc(types, func(t string) bool { return jsonType(v, t) }) {
			kept = append(kept, Literal(texts[i]))
		}
	}
	if len(kept) == 0 {
		return "", unsupported(path, "type", "no enum or const value is of this type")
	}
	if !has(s, "enum") {
		return c.b.add(rule, kept[0]), nil
	}
	return c.b.add(rule, "("+strings.Join(kept, " | ")+")"), nil
}

func (c *converter) str(s map[string]any, rule, path string) (string, error) {
	minLen, err := count(s, "minLength", 0, path)
	if err != nil {
		return "", err
	}
	maxLen, err := count(s, "maxLength", unbounded, path)
	if err != nil {
		return "", err
	}
	format := ""
	if v, ok := s["format"]; ok {
		format, _ = v.(string)
		switch format {
		case "date", "time", "date-time", "uuid":
		case "uuid1", "uuid2", "uuid3", "uuid4", "uuid5":
			format = "uuid"
		default:
			return "", unsupported(path, "format", fmt.Sprintf("unknown format %v", v))
		}
	}
	if v, ok := s["pattern"]; ok {
		pattern, isString := v.(string)
		if !isString {
			return "", fmt.Errorf("%s: pattern must be a string", path)
		}
		for _, k := range []string{"format", "minLength", "maxLength"} {
			if has(s, k) {
				return "", unsupported(path, k, "cannot be combined with pattern")
			}
		}
		got, err := c.b.pattern(pattern, rule)
		if err != nil {
			return "", unsupported(path, "pattern", fmt.Sprintf("%q: %v", pattern, err))
		}
		return got, nil
	}
	if format != "" {
		for _, k := range []string{"minLength", "maxLength"} {
			if has(s, k) {
				return "", unsupported(path, k, "cannot be combined with format")
			}
		}
		if format == "uuid" {
			return c.primitive(rule, "uuid"), nil
		}
		key := format + "-string"
		return c.b.add(rule, c.b.builtinRule(key, key)), nil
	}
	if minLen > maxLen {
		return "", unsupported(path, "maxLength", "less than minLength")
	}
	if minLen == 0 && maxLen == unbounded {
		return c.primitive(rule, "string"), nil
	}
	char := c.b.builtinRule("char", "char")
	return c.b.add(rule, `"\"" `+repeat(char, minLen, maxLen, "")+` "\""`), nil
}

// count reads a length or item count keyword.
func count(s map[string]any, key string, def int, path string) (int, error) {
	v, ok := s[key]
	if !ok {
		return def, nil
	}
	n, isNumber := v.(json.Number)
	f, err := n.Float64()
	if !isNumber || err != nil || f < 0 || f != math.Trunc(f) {
		return 0, fmt.Errorf("%s: %s must be a non-negative integer", path, key)
	}
	if f > maxRepeat {
		return 0, unsupported(path, key, fmt.Sprintf("more than %d", maxRepeat))
	}
	return int(f), nil
}

func (c *converter) array(s map[string]any, name, rule, path string) (string, error) {
	sub := name
	if sub != "" {
		sub += "-"
	}
	minItems, err := count(s, "minItems", 0, path)
	if err != nil {
		return "", err
	}
	maxItems, err := count(s, "maxItems", unbounded, path)
	if err != nil {
		return "", err
	}
	if minItems > maxItems {
		return "", unsupported(path, "maxItems", "less than minItems")
	}
	if minItems == 0 && maxItems != unbounded && maxItems > maxOptionalItems {
		return "", unsupported(path, "maxItems", fmt.Sprintf("more than %d without minItems", maxOptionalItems))
	}

	items, hasItems := s["items"]
	key := "items"
	if prefix, ok := s["prefixItems"]; ok {
		if hasItems && items != false {
			return "", unsupported(path, "prefixItems", "cannot be combined with items")
		}
		items, hasItems, key = prefix, true, "prefixItems"
		if _, isList := prefix.([]any); !isList {
			return "", fmt.Errorf("%s: prefixItems must be an array", path)
		}
	}
	if tuple, ok := items.([]any); ok {
		// Exactly the listed items, as llama.cpp does.
		if len(tuple) < minItems {
			return "", unsupported(path, "minItems", "more than the tuple holds")
		}
		if len(tuple) > maxItems {
			return "", unsupported(path, "maxItems", "fewer than the tuple holds")
		}
		items := make([]string, len(tuple))
		for i, item := range tuple {
			got, err := c.visit(item, sub+"tuple-"+strconv.Itoa(i), path+"/"+key+"/"+strconv.Itoa(i))
			if err != nil {
				return "", err
			}
			items[i] = got
		}
		return c.b.add(rule, `"[" space `+strings.Join(items, ` "," space `)+` space "]"`), nil
	}
	if !hasItems {
		items = true
	}
	node, err := schemaNode(items, path+"/items")
	if err != nil {
		return "", err
	}
	if len(constraints(node)) == 0 && minItems == 0 && maxItems == unbounded {
		return c.primitive(rule, "array"), nil
	}
	item, err := c.visit(node, sub+"item", path+"/items")
	if err != nil {
		return "", err
	}
	return c.b.add(rule, `"[" space `+repeat(item, minItems, maxItems, `"," space`)+` space "]"`), nil
}
