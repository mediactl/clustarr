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

package k8s

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// An apply is sent as JSON and read by the apiserver as YAML, and the two
// do not agree on what a string may hold. encoding/json writes every
// character below U+0020 as an escape, which YAML reads back; it writes the
// delete character, the C1 controls and the two noncharacters of the basic
// plane as they are, and YAML's reader refuses a document that holds one
// ("yaml: control characters are not allowed"). The refusal is of the whole
// apply and it is permanent: on 2026-12-30 one release titled with U+0092
// (a Windows-1252 apostrophe read as Latin-1) kept a Search's results from
// ever being written, and the Search read Running with nothing listed.
//
// A status carries text from outside in many places -- a release's title,
// an indexer's error, a file's name -- so the cure is here, at the one seam
// every apply goes through, and not at each producer.

// replacementRune stands where a refused character was: what encoding/json
// itself puts in place of a byte that is not UTF-8.
const replacementRune = '\uFFFD'

// refusedRune reports a character encoding/json writes unescaped and the
// apiserver's YAML reader refuses. Next line (U+0085) is the one C1 control
// YAML allows.
func refusedRune(r rune) bool {
	return r == 0x7F || (r >= 0x80 && r <= 0x9F && r != 0x85) || r == 0xFFFE || r == 0xFFFF
}

func replaceRefused(r rune) rune {
	if refusedRune(r) {
		return replacementRune
	}
	return r
}

// cleanApply replaces, in every string of ac, each character the apiserver
// would refuse the apply for. A configuration that holds none -- all but a
// very few -- is left as it is, the same values at the same addresses; one
// that does is rewritten in place from its own JSON. The characters are
// outside JSON's syntax, so replacing them in the encoded text changes
// string contents and nothing else.
func cleanApply(ac ApplyConfiguration) {
	v := reflect.ValueOf(ac)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return
	}
	data, err := json.Marshal(ac)
	if err != nil || !bytes.ContainsFunc(data, refusedRune) {
		return
	}
	fresh := reflect.New(v.Elem().Type())
	if err := json.Unmarshal(bytes.Map(replaceRefused, data), fresh.Interface()); err != nil {
		return
	}
	v.Elem().Set(fresh.Elem())
}

// cleanUnstructured is cleanApply for an unstructured object: its strings
// and its map keys, in place.
func cleanUnstructured(u *unstructured.Unstructured) {
	if u == nil {
		return
	}
	if cleaned, ok := cleanValue(u.Object).(map[string]any); ok {
		u.Object = cleaned
	}
}

func cleanValue(v any) any {
	switch t := v.(type) {
	case string:
		return cleanText(t)
	case map[string]any:
		for k, e := range t {
			ck := cleanText(k)
			if ck != k {
				delete(t, k)
			}
			t[ck] = cleanValue(e)
		}
		return t
	case []any:
		for i, e := range t {
			t[i] = cleanValue(e)
		}
		return t
	default:
		return v
	}
}

func cleanText(s string) string {
	if !strings.ContainsFunc(s, refusedRune) {
		return s
	}
	return strings.Map(replaceRefused, s)
}
