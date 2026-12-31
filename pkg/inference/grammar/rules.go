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

// The built-in rules, verbatim from llama.cpp so that the grammars match what
// its server would make of the same schema.

const (
	rootName  = "root"
	spaceName = "space"
	spaceRule = `| " " | "\n"{1,2} [ \t]{0,20}`
)

type builtin struct {
	body string
	deps []string
}

var builtins = map[string]builtin{
	"boolean":       {body: `("true" | "false")`},
	"decimal-part":  {body: `[0-9]{1,16}`},
	"integral-part": {body: `[0] | [1-9] [0-9]{0,15}`},
	"number":        {`("-"? integral-part) ("." decimal-part)? ([eE] [-+]? integral-part)?`, []string{"integral-part", "decimal-part"}},
	"integer":       {`("-"? integral-part)`, []string{"integral-part"}},
	"value":         {`object | array | string | number | boolean | null`, []string{"object", "array", "string", "number", "boolean", "null"}},
	"object":        {`"{" space ( string ":" space value ("," space string ":" space value)* )? space "}"`, []string{"string", "value"}},
	"array":         {`"[" space ( value ("," space value)* )? space "]"`, []string{"value"}},
	"uuid":          {body: `"\"" [0-9a-fA-F]{8} "-" [0-9a-fA-F]{4} "-" [0-9a-fA-F]{4} "-" [0-9a-fA-F]{4} "-" [0-9a-fA-F]{12} "\""`},
	"char":          {body: `[^"\\\x7F\x00-\x1F] | [\\] (["\\bfnrt] | "u" [0-9a-fA-F]{4})`},
	"string":        {`"\"" char* "\""`, []string{"char"}},
	"null":          {body: `"null"`},

	"date":             {body: `[0-9]{4} "-" ( "0" [1-9] | "1" [0-2] ) "-" ( "0" [1-9] | [1-2] [0-9] | "3" [0-1] )`},
	"time":             {body: `([01] [0-9] | "2" [0-3]) ":" [0-5] [0-9] ":" [0-5] [0-9] ( "." [0-9]{3} )? ( "Z" | ( "+" | "-" ) ( [01] [0-9] | "2" [0-3] ) ":" [0-5] [0-9] )`},
	"date-time":        {`date "T" time`, []string{"date", "time"}},
	"date-string":      {`"\"" date "\""`, []string{"date"}},
	"time-string":      {`"\"" time "\""`, []string{"time"}},
	"date-time-string": {`"\"" date-time "\""`, []string{"date-time"}},
}

func isReserved(name string) bool {
	_, ok := builtins[name]
	return ok || name == rootName || name == spaceName
}

// builtinRule adds the built-in named key, and what it refers to, under name.
func (b *Builder) builtinRule(name, key string) string {
	rule := builtins[key]
	got := b.insert(name, rule.body)
	for _, dep := range rule.deps {
		if _, ok := b.rules[dep]; !ok {
			b.builtinRule(dep, dep)
		}
	}
	return got
}
