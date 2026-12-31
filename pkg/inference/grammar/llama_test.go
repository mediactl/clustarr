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

package grammar_test

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/hybridgroup/yzma/pkg/llama"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/inference/grammar"
)

var engine struct {
	once  sync.Once
	model llama.Model
	vocab llama.Vocab
	err   error
}

func loadEngine(t *testing.T) (llama.Model, llama.Vocab) {
	t.Helper()
	lib, path := os.Getenv("CLUSTARR_LLAMA_LIB"), os.Getenv("CLUSTARR_LLAMA_TEST_MODEL")
	if lib == "" || path == "" {
		t.Skip("CLUSTARR_LLAMA_LIB and CLUSTARR_LLAMA_TEST_MODEL are not set")
	}
	engine.once.Do(func() {
		if engine.err = llama.Load(lib); engine.err != nil {
			return
		}
		llama.LogSet(llama.LogSilent())
		if engine.err = llama.Init(); engine.err != nil {
			return
		}
		params := llama.ModelDefaultParams()
		params.NGpuLayers = 0
		if engine.model, engine.err = llama.ModelLoadFromFile(path, params); engine.err == nil {
			engine.vocab = llama.ModelGetVocab(engine.model)
		}
	})
	require.NoError(t, engine.err)
	return engine.model, engine.vocab
}

const (
	maxTokens = 400
	seeds     = 3
)

// generate samples under the grammar; done reports that the grammar let the
// model stop before the token cap.
func generate(t *testing.T, ctx llama.Context, vocab llama.Vocab, text string, seed uint32) (string, bool) {
	t.Helper()
	mem, err := llama.GetMemory(ctx)
	require.NoError(t, err)
	require.NoError(t, llama.MemoryClear(mem, true))

	chain := llama.SamplerChainInit(llama.SamplerChainDefaultParams())
	defer llama.SamplerFree(chain)
	g := llama.SamplerInitGrammar(vocab, text, "root")
	require.NotZero(t, g)
	llama.SamplerChainAdd(chain, g)
	llama.SamplerChainAdd(chain, llama.SamplerInitTemp(1.0))
	llama.SamplerChainAdd(chain, llama.SamplerInitDist(seed))

	_, err = llama.Decode(ctx, llama.BatchGetOne(llama.Tokenize(vocab, "Here is the JSON:", true, true)))
	require.NoError(t, err)

	var out []byte
	buf := make([]byte, 256)
	for range maxTokens {
		tok := llama.SamplerSample(chain, ctx, -1)
		if llama.VocabIsEOG(vocab, tok) {
			return string(out), true
		}
		if n := llama.TokenToPiece(vocab, tok, buf, 0, true); n > 0 {
			out = append(out, buf[:n]...)
		}
		_, err = llama.Decode(ctx, llama.BatchGetOne([]llama.Token{tok}))
		require.NoError(t, err)
	}
	return string(out), false
}

func TestLlamaGrammar(t *testing.T) {
	model, vocab := loadEngine(t)
	params := llama.ContextDefaultParams()
	params.NCtx = 2048
	ctx, err := llama.InitFromModel(model, params)
	require.NoError(t, err)
	defer func() { assert.NoError(t, llama.Free(ctx)) }()

	for _, tc := range llamaCases {
		t.Run(tc.name, func(t *testing.T) {
			var schema map[string]any
			require.NoError(t, json.Unmarshal([]byte(tc.schema), &schema))
			text, err := grammar.FromSchema(schema)
			require.NoError(t, err)

			finished := 0
			for seed := range uint32(seeds) {
				out, done := generate(t, ctx, vocab, text, seed+1)
				if !done {
					continue
				}
				finished++
				dec := json.NewDecoder(strings.NewReader(out))
				dec.UseNumber()
				var doc any
				require.NoError(t, dec.Decode(&doc), "output %q\n%s", out, text)
				_, err := dec.Token()
				require.ErrorIs(t, err, io.EOF, "output %q", out)
				require.NoError(t, fits(schema, schema, doc, "$"), "output %q\n%s", out, text)
				if testing.Verbose() {
					t.Logf("%q", out)
				}
			}
			require.Positive(t, finished, "no seed finished\n%s", text)
		})
	}
}

// Every rule of the parser this package relies on, without generating: a
// grammar llama.cpp cannot read gives a null sampler.
func TestLlamaParses(t *testing.T) {
	_, vocab := loadEngine(t)
	for _, schema := range []map[string]any{
		{"type": "string", "maxLength": 2000},
		{"type": "array", "items": map[string]any{"type": "integer"}, "maxItems": 1990},
		{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"a": map[string]any{"type": "number"}}}, "maxItems": 1990},
		{"type": "array", "items": map[string]any{"type": "string", "maxLength": 100}, "minItems": 2000, "maxItems": 2000},
		{"type": "integer", "minimum": -123456, "maximum": 9876543},
		{"type": "integer", "minimum": 100005},
		{"type": "integer", "maximum": -100},
		{"type": "string", "pattern": `^[^a-z\]\-"\\]{2,5}(\.|x\n)*\u0041[\x00-\x7F]?$`},
		{"type": "object", "properties": map[string]any{`a]-^"b`: true, "é€": true}},
		{"type": "object", "properties": map[string]any{`a]-^b`: true, "é€": true}, "additionalProperties": true},
		{"const": "nul\x00 tab\t del\x7f"},
	} {
		text, err := grammar.FromSchema(schema)
		require.NoError(t, err)
		s := llama.SamplerInitGrammar(vocab, text, "root")
		assert.NotZero(t, s, "%v\n%s", schema, text)
		llama.SamplerFree(s)
	}
}

var llamaCases = []struct{ name, schema string }{
	{"object", `{"type":"object","properties":{"name":{"type":"string","maxLength":8},"age":{"type":"integer"}},"required":["name","age"]}`},
	{"optional", `{"type":"object","properties":{"a":{"type":"boolean"},"b":{"type":"null"},"c":{"type":"integer","minimum":0,"maximum":9},"d":{"type":"boolean"}},"required":["b"]}`},
	{"all-optional", `{"type":"object","properties":{"a":{"type":"boolean"},"b":{"type":"boolean"}},"additionalProperties":false}`},
	{"nested", `{"type":"object","properties":{"o":{"type":"object","properties":{"p":{"type":"object","properties":{"q":{"type":"boolean"}},"required":["q"]}},"required":["p"]}},"required":["o"]}`},
	{"additional-schema", `{"type":"object","properties":{"id":{"type":"integer"},"ab":{"type":"null"}},"required":["id"],"additionalProperties":{"type":"boolean"}}`},
	{"additional-only", `{"type":"object","additionalProperties":{"type":"integer","minimum":1,"maximum":5}}`},
	{"any-object", `{"type":"object"}`},
	{"array-bounds", `{"type":"array","items":{"type":"integer","minimum":-5,"maximum":5},"minItems":2,"maxItems":4}`},
	{"array-min", `{"type":"array","items":{"type":"boolean"},"minItems":3}`},
	{"tuple", `{"type":"array","prefixItems":[{"type":"boolean"},{"enum":["x","y"]},{"type":"null"}]}`},
	{"enum", `{"enum":["a b","q\"uote","back\\slash",1,2.5,null,true,{"k":[1,"v"]}]}`},
	{"const", `{"type":"object","properties":{"kind":{"const":"movie\nshow"}},"required":["kind"]}`},
	{"anyOf", `{"anyOf":[{"type":"integer"},{"type":"object","properties":{"s":{"type":"string","maxLength":3}},"required":["s"]}]}`},
	{"oneOf", `{"oneOf":[{"type":"boolean"},{"type":"null"}]}`},
	{"allOf", `{"allOf":[{"type":"object","properties":{"a":{"type":"boolean"}}},{"$ref":"#/$defs/b"}],"$defs":{"b":{"type":"object","properties":{"b":{"type":"integer","minimum":10,"maximum":20}}}}}`},
	{"allOf-leaf", `{"allOf":[{"type":"integer","minimum":3},{"maximum":30},{"minimum":7}]}`},
	{"ref-recursive", `{"$ref":"#/$defs/node","$defs":{"node":{"type":"object","properties":{"v":{"type":"integer","minimum":0,"maximum":99},"next":{"anyOf":[{"type":"null"},{"$ref":"#/$defs/node"}]}},"required":["v","next"]}}}`},
	{"ref-array", `{"type":"array","items":{"$ref":"#/definitions/tree"},"maxItems":2,"definitions":{"tree":{"type":"array","items":{"$ref":"#/definitions/tree"},"maxItems":2}}}`},
	{"int-ranges", `{"type":"array","prefixItems":[{"type":"integer","minimum":105},{"type":"integer","maximum":-5},{"type":"integer","exclusiveMinimum":10,"exclusiveMaximum":13},{"type":"integer","minimum":-20,"maximum":-3},{"type":"integer","minimum":-7},{"type":"integer","maximum":1005},{"type":"integer","minimum":8},{"type":"integer","minimum":95,"maximum":1010}]}`},
	{"string-lengths", `{"type":"array","prefixItems":[{"type":"string","minLength":2,"maxLength":4},{"type":"string","maxLength":0},{"type":"string","minLength":5,"maxLength":5}]}`},
	{"formats", `{"type":"object","properties":{"d":{"type":"string","format":"date"},"t":{"type":"string","format":"time"},"dt":{"type":"string","format":"date-time"},"u":{"type":"string","format":"uuid"}},"required":["d","t","dt","u"]}`},
	{"pattern", `{"type":"string","pattern":"^[A-Z]{2}-([0-4]|[5-9]){3}$"}`},
	{"pattern-dot", `{"type":"string","pattern":"^a.{3,6}[^b-y]\"(x|yz)+\\.$"}`},
	{"pattern-negated", `{"type":"array","items":{"type":"string","pattern":"^[^ ]{1,4}$"},"minItems":3,"maxItems":3}`},
	{"type-list", `{"type":"array","items":{"type":["string","null","integer"],"maxLength":2},"maxItems":5}`},
	{"type-list-enum", `{"type":["string","null"],"enum":["on",null,3]}`},
	{"number", `{"type":"array","items":{"type":"number"},"minItems":1,"maxItems":3}`},
	{"any", `{"type":"object","properties":{"x":{}},"required":["x"]}`},
	{"reserved-names", `{"type":"object","properties":{"string":{"type":"string","maxLength":2},"char":{"type":"boolean"},"date time":{"type":"boolean"},"date-time":{"type":"string","format":"date-time"},"root":{"type":"null"},"space":{"type":"null"},"value":{}, "":{"type":"null"}},"required":["string","char","date time","date-time","root","space","value",""]}`},
}

var formats = map[string]func(string) bool{
	"date": regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])$`).MatchString,
	"time": regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d:[0-5]\d(\.\d{3})?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)$`).MatchString,
	"date-time": func(s string) bool {
		date, clock, ok := strings.Cut(s, "T")
		return ok && len(date) == len(time.DateOnly) && clock != ""
	},
	"uuid": regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`).MatchString,
}

func canonical(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	return out
}

func isType(v any, typ string) bool {
	switch x := v.(type) {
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
		f, _ := x.Float64()
		return typ == "number" || typ == "integer" && f == math.Trunc(f)
	}
	return false
}

// fits is a small validator for the keywords the cases above use.
func fits(root, s map[string]any, v any, at string) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%s: "+format, append([]any{at}, args...)...)
	}
	if ref, ok := s["$ref"].(string); ok {
		parts := strings.Split(strings.TrimPrefix(ref, "#/"), "/")
		return fits(root, root[parts[0]].(map[string]any)[parts[1]].(map[string]any), v, at)
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		if alts, ok := s[key].([]any); ok {
			if !slices.ContainsFunc(alts, func(a any) bool { return fits(root, a.(map[string]any), v, at) == nil }) {
				return fail("fits no %s", key)
			}
		}
	}
	if all, ok := s["allOf"].([]any); ok {
		for _, part := range all {
			if err := fits(root, part.(map[string]any), v, at); err != nil {
				return err
			}
		}
	}
	if typ, ok := s["type"].(string); ok && !isType(v, typ) {
		return fail("%v is not a %s", v, typ)
	}
	if list, ok := s["type"].([]any); ok && !slices.ContainsFunc(list, func(t any) bool { return isType(v, t.(string)) }) {
		return fail("%v is none of %v", v, list)
	}
	same := func(want any) bool { return reflect.DeepEqual(canonical(want), canonical(v)) }
	if enum, ok := s["enum"].([]any); ok && !slices.ContainsFunc(enum, same) {
		return fail("%v is not in the enum", v)
	}
	if want, ok := s["const"]; ok && !same(want) {
		return fail("%v is not the const", v)
	}
	switch x := v.(type) {
	case json.Number:
		n, _ := x.Float64()
		for key, ok := range map[string]func(float64) bool{
			"minimum":          func(b float64) bool { return n >= b },
			"maximum":          func(b float64) bool { return n <= b },
			"exclusiveMinimum": func(b float64) bool { return n > b },
			"exclusiveMaximum": func(b float64) bool { return n < b },
		} {
			if b, set := s[key].(float64); set && !ok(b) {
				return fail("%v breaks %s %v", x, key, b)
			}
		}
	case string:
		n := float64(utf8.RuneCountInString(x))
		if m, ok := s["minLength"].(float64); ok && n < m {
			return fail("%q is too short", x)
		}
		if m, ok := s["maxLength"].(float64); ok && n > m {
			return fail("%q is too long", x)
		}
		if f, ok := s["format"].(string); ok && !formats[f](x) {
			return fail("%q is not a %s", x, f)
		}
		if p, ok := s["pattern"].(string); ok && !regexp.MustCompile(p).MatchString(x) {
			return fail("%q does not match %s", x, p)
		}
	case []any:
		if m, ok := s["minItems"].(float64); ok && float64(len(x)) < m {
			return fail("too few items")
		}
		if m, ok := s["maxItems"].(float64); ok && float64(len(x)) > m {
			return fail("too many items")
		}
		tuple, _ := s["prefixItems"].([]any)
		if tuple != nil && len(x) != len(tuple) {
			return fail("%d items, want %d", len(x), len(tuple))
		}
		for i, item := range x {
			var sub map[string]any
			if tuple != nil {
				sub = tuple[i].(map[string]any)
			} else {
				sub, _ = s["items"].(map[string]any)
			}
			if err := fits(root, sub, item, fmt.Sprintf("%s[%d]", at, i)); err != nil {
				return err
			}
		}
	case map[string]any:
		required, _ := s["required"].([]any)
		for _, name := range required {
			if _, ok := x[name.(string)]; !ok {
				return fail("%q is missing", name)
			}
		}
		props, _ := s["properties"].(map[string]any)
		for name, value := range x {
			sub, declared := props[name].(map[string]any)
			if !declared {
				extra := s["additionalProperties"]
				if extra == false {
					return fail("%q is not allowed", name)
				}
				sub, _ = extra.(map[string]any)
			}
			if err := fits(root, sub, value, at+"."+name); err != nil {
				return err
			}
		}
	}
	return nil
}
