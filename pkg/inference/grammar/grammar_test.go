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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/inference/grammar"
)

const space = `space ::= | " " | "\n"{1,2} [ \t]{0,20}` + "\n"

func decode(t *testing.T, text string) map[string]any {
	t.Helper()
	var schema map[string]any
	require.NoError(t, json.Unmarshal([]byte(text), &schema))
	return schema
}

func TestFromSchema(t *testing.T) {
	const (
		boolean  = `boolean ::= ("true" | "false")` + "\n"
		char     = `char ::= [^"\\\x7F\x00-\x1F] | [\\] (["\\bfnrt] | "u" [0-9a-fA-F]{4})` + "\n"
		integral = `integral-part ::= [0] | [1-9] [0-9]{0,15}` + "\n"
		str      = `string ::= "\"" char* "\""` + "\n"
	)
	for _, tc := range []struct{ name, schema, want string }{
		{"boolean", `{"type":"boolean"}`, `root ::= ("true" | "false")` + "\n" + space},
		{
			"integer", `{"type":"integer","description":"d","title":"t","default":1,"examples":[1]}`,
			integral + `root ::= ("-"? integral-part)` + "\n" + space,
		},
		{"string", `{"type":"string"}`, char + `root ::= "\"" char* "\""` + "\n" + space},
		{"string length", `{"type":"string","minLength":1,"maxLength":3}`, char + `root ::= "\"" char{1,3} "\""` + "\n" + space},
		{
			"object, required in its order then the rest by name",
			`{"type":"object","properties":{"z":{"type":"boolean"},"b":{"type":"boolean"},"a":{"type":"boolean"}},"required":["z"]}`,
			`a-kv ::= "\"a\"" space ":" space boolean` + "\n" +
				`a-rest ::= ( "," space b-kv )?` + "\n" +
				`b-kv ::= "\"b\"" space ":" space boolean` + "\n" +
				boolean +
				`root ::= "{" space z-kv ( "," space ( a-kv a-rest | b-kv ) )? space "}"` + "\n" +
				space +
				`z-kv ::= "\"z\"" space ":" space boolean` + "\n",
		},
		{"closed empty object", `{"type":"object","additionalProperties":false}`, `root ::= "{" space "}"` + "\n" + space},
		{
			"array", `{"type":"array","items":{"type":"boolean"},"minItems":1,"maxItems":3}`,
			boolean + `root ::= "[" space boolean ("," space boolean){0,2} space "]"` + "\n" + space,
		},
		{
			"tuple", `{"prefixItems":[{"type":"boolean"},{"type":"null"}]}`,
			boolean + `null ::= "null"` + "\n" + `root ::= "[" space boolean "," space null space "]"` + "\n" + space,
		},
		{"enum", `{"enum":["a\n",1,null]}`, `root ::= ("\"a\\n\"" | "1" | "null")` + "\n" + space},
		{"const object", `{"const":{"b":2,"a":"<"}}`, `root ::= "{\"a\":\"<\",\"b\":2}"` + "\n" + space},
		{
			"type list", `{"type":["boolean","null"]}`,
			boolean + `null ::= "null"` + "\n" + `root ::= boolean | null` + "\n" + space,
		},
		{
			"integer range", `{"type":"integer","minimum":1,"maximum":20}`,
			`root ::= ([1-9] | ([1] [0-9] | [2] "0"))` + "\n" + space,
		},
		{
			"exclusive fraction bounds", `{"type":"integer","exclusiveMinimum":0.5,"exclusiveMaximum":5}`,
			`root ::= ([1-4])` + "\n" + space,
		},
		{
			"format", `{"type":"string","format":"date"}`,
			`date ::= [0-9]{4} "-" ( "0" [1-9] | "1" [0-2] ) "-" ( "0" [1-9] | [1-2] [0-9] | "3" [0-1] )` + "\n" +
				`date-string ::= "\"" date "\""` + "\n" + `root ::= date-string` + "\n" + space,
		},
		{
			"pattern", `{"type":"string","pattern":"^ab(c|d){2}e+$"}`,
			`root ::= "\"" ("ab" root-1{2,2} "e"+) "\""` + "\n" + `root-1 ::= ("c" | "d")` + "\n" + space,
		},
		{
			"recursive ref",
			`{"$ref":"#/$defs/n","$defs":{"n":{"type":"array","items":{"$ref":"#/$defs/n"}}}}`,
			`ref-defs-n ::= "[" space (ref-defs-n-item ("," space ref-defs-n-item)*)? space "]"` + "\n" +
				`ref-defs-n-item ::= ref-defs-n` + "\n" +
				`root ::= ref-defs-n` + "\n" + space,
		},
		{
			"additional beside a property", `{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":{"type":"string"}}`,
			`a-kv ::= "\"a\"" space ":" space string` + "\n" +
				`additional-k ::= ["] ( [a] char+ | [^\x00-\x1F\"\\a\x7F] char* )? ["]` + "\n" +
				`additional-kv ::= additional-k ":" space string` + "\n" +
				char +
				`root ::= "{" space a-kv ( "," space ( additional-kv ( "," space additional-kv )* ) )? space "}"` + "\n" +
				space + str,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := grammar.FromSchema(decode(t, tc.schema))
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnsupported(t *testing.T) {
	for _, tc := range []struct{ schema, keyword string }{
		{`{"not":{}}`, "not"},
		{`{"type":"object","patternProperties":{}}`, "patternProperties"},
		{`{"type":"array","uniqueItems":true}`, "uniqueItems"},
		{`{"type":"integer","multipleOf":2}`, "multipleOf"},
		{`{"type":"number","minimum":0}`, "minimum"},
		{`{"minimum":0}`, "minimum"},
		{`{"type":"string","format":"email"}`, "format"},
		{`{"type":"string","pattern":"abc"}`, "pattern"},
		{`{"type":"string","pattern":"^\\d$"}`, "pattern"},
		{`{"type":"string","pattern":"^(a*)*$"}`, "pattern"},
		{`{"type":"string","pattern":"^a|b$"}`, "pattern"},
		{`{"type":"string","pattern":"^a\\$"}`, "pattern"},
		{`{"type":"string","pattern":"^a$","maxLength":2}`, "maxLength"},
		{`{"type":"string","format":"date","minLength":2}`, "minLength"},
		{`{"type":"string","maxLength":2001}`, "maxLength"},
		{`{"type":"array","maxItems":1991}`, "maxItems"},
		{`{"type":"array","minItems":3,"maxItems":2}`, "maxItems"},
		{`{"items":{},"prefixItems":[{}]}`, "prefixItems"},
		{`{"$ref":"#/$defs/a","type":"object","$defs":{"a":{}}}`, "type"},
		{`{"$ref":"https://example.com/s.json"}`, "$ref"},
		{`{"$ref":"#/$defs/a","$defs":{"a":{"anyOf":[{"$ref":"#/$defs/a"},{"type":"null"}]}}}`, "$ref"},
		{`{"anyOf":[{}],"properties":{}}`, "properties"},
		{`{"enum":["a"],"maxLength":1}`, "maxLength"},
		{`{"type":"integer","enum":["a"]}`, "type"},
		{`{"type":"object","required":["a"],"additionalProperties":false}`, "required"},
		{`{"type":"object","additionalProperties":true,"properties":{"a\"b":{}}}`, "additionalProperties"},
		{`{"allOf":[{"type":"string","maxLength":2},{"type":"boolean"}]}`, "type"},
		{`{"allOf":[{"properties":{"a":{}},"additionalProperties":false},{"properties":{"b":{}}}]}`, "additionalProperties"},
		{`{"allOf":[{"properties":{"a":{"type":"null"}}},{"properties":{"a":{"type":"boolean"}}}]}`, "allOf"},
		{`{"allOf":[{"enum":[1]},{"enum":[2]}]}`, "allOf"},
		{`{"type":"object","properties":{"a":{"type":"string","contentEncoding":"base64"}}}`, "contentEncoding"},
	} {
		t.Run(tc.schema, func(t *testing.T) {
			_, err := grammar.FromSchema(decode(t, tc.schema))
			assert.ErrorContains(t, err, `unsupported keyword "`+tc.keyword+`"`)
		})
	}
}

func TestInvalid(t *testing.T) {
	for _, schema := range []string{
		`{"type":"thing"}`, `{"type":[]}`, `{"enum":[]}`, `{"anyOf":[]}`,
		`{"$ref":"#/$defs/missing"}`, `{"type":"object","properties":{"a":false}}`,
		`{"type":"string","minLength":-1}`, `{"type":"object","required":"a"}`,
	} {
		_, err := grammar.FromSchema(decode(t, schema))
		assert.Error(t, err, schema)
	}
}

func TestLiteral(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", `""`},
		{"abc é-]", `"abc é-]"`},
		{`a"b\c`, `"a\"b\\c"`},
		{"\r\n", `"\r\n"`},
		{"\t\x00\x7f", `"\x09\x00\x7F"`},
	} {
		assert.Equal(t, tc.want, grammar.Literal(tc.in), "%q", tc.in)
	}
}

func TestBuilderNames(t *testing.T) {
	b := grammar.NewBuilder()
	assert.Equal(t, "my-rule-", b.Rule("my rule!", `"a"`))
	assert.Equal(t, "my-rule-", b.Rule("my_rule_", `"a"`), "the same body shares the rule")
	assert.Equal(t, "my-rule-0", b.Rule("my rule!", `"b"`))
	assert.Equal(t, "my-rule-1", b.Rule("my rule!", `"c"`))
	assert.Equal(t, "string-", b.Rule("string", `"x"`), "a built-in's name is not given away")

	got, err := b.Schema("my-rule-", map[string]any{"const": 2})
	require.NoError(t, err)
	assert.Equal(t, "my-rule-2", got)

	root := b.Rule("root", `"call " my-rule-2`)
	assert.Equal(t, "root", root)
}

// Two documents may each have their own $defs of one name; one document given
// twice shares its rules.
func TestBuilderRefs(t *testing.T) {
	doc := func(typ string) map[string]any {
		return map[string]any{
			"type": "object", "required": []string{"v"},
			"properties": map[string]any{"v": map[string]any{"$ref": "#/$defs/x"}},
			"$defs":      map[string]any{"x": map[string]any{"type": "array", "items": map[string]any{"type": typ}}},
		}
	}
	b := grammar.NewBuilder()
	first, err := b.Schema("a", doc("boolean"))
	require.NoError(t, err)
	before := b.String()
	again, err := b.Schema("a", doc("boolean"))
	require.NoError(t, err)
	assert.Equal(t, first, again)
	assert.Equal(t, before, b.String())

	_, err = b.Schema("b", doc("null"))
	require.NoError(t, err)
	assert.Contains(t, b.String(), "ref-defs-x0 ::= ")
	assert.Contains(t, b.String(), `b-v-kv ::= "\"v\"" space ":" space b-v`)
	assert.Contains(t, b.String(), "b-v ::= ref-defs-x0\n")
}

func TestBuilderUnchangedOnError(t *testing.T) {
	b := grammar.NewBuilder()
	before := b.String()
	_, err := b.Schema("a", decode(t, `{"type":"object","properties":{"a":{"type":"string"},"b":{"not":{}}}}`))
	require.Error(t, err)
	assert.Equal(t, before, b.String())
}

func TestGoTypesAndDeterminism(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"n": map[string]any{"type": "integer", "minimum": json.Number("1"), "maximum": int64(9)},
			"s": map[string]any{"type": "string", "minLength": 1, "maxLength": float64(4)},
			"e": map[string]any{"enum": []string{"x", "y"}},
			"t": map[string]any{"type": []string{"null", "boolean"}},
		},
		"required": []string{"s", "n"},
	}
	first, err := grammar.FromSchema(schema)
	require.NoError(t, err)
	assert.Contains(t, first, `n ::= ([1-9])`)
	assert.Contains(t, first, `s ::= "\"" char{1,4} "\""`)
	assert.Contains(t, first, `"{" space s-kv "," space n-kv`)
	for range 20 {
		again, err := grammar.FromSchema(schema)
		require.NoError(t, err)
		require.Equal(t, first, again)
	}
}
