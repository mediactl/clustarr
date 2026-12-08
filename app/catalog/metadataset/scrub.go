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

package metadataset

import (
	"bytes"
	"encoding/json"

	"github.com/mediactl/clustarr/pkg/k8s"
)

// identityKeys are the JSON keys whose string value is an identifier, a URL
// or an enum a lookup or a list-map key reads: id, url, type, source,
// country, the external ids (keys and values), the ISBNs and ASIN. A rune an
// apply refuses in one of them is never rewritten -- a changed value would
// name something else -- so the object that holds it is dropped, as the
// other writers drop a path or name that carries one (k8s.HasUnapplyable).
var identityKeys = map[string]bool{
	"id": true, "url": true, "sourceURL": true, "sourceID": true, "type": true,
	"source": true, "country": true, "provider": true, "externalIDs": true,
	"selectedReleaseID": true, "isbn": true, "isbn13": true, "asin": true,
}

// Scrub returns the provider's status.metadata document with every runtime
// an apply refuses (k8s.Unapplyable: the C1 controls but U+0085, U+FFFE,
// U+FFFF) replaced by U+FFFD in each string, and the raw document itself
// when it held none. The apiserver and the library store both refuse such
// an apply ("control characters are not allowed"), and encoding/json leaves
// the runes raw, so one in a provider's description failed the item's
// metadata write on every retry (talos, 2026-12-03, two Books).
//
// It walks the JSON, not a kind's struct, so a field a kind adds later is
// covered; identityKeys are dropped with their object instead (see there).
// A document that is not JSON is returned as it is.
func Scrub(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return raw
	}
	var out any
	changed := false
	if root, ok := doc.(map[string]any); ok {
		// The document itself is never dropped: an identifier that cannot
		// travel drops its field, or the list element or map entry holding it.
		res := make(map[string]any, len(root))
		for key, e := range root {
			if k8s.HasUnapplyable(key) {
				changed = true
				continue
			}
			ev, c, k := scrubValue(e, identityKeys[key])
			changed = changed || c
			if k {
				res[key] = ev
			}
		}
		out = res
	} else {
		var keep bool
		out, changed, keep = scrubValue(doc, false)
		if !keep {
			return raw
		}
	}
	if !changed {
		return raw
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return raw
	}
	return json.RawMessage(bytes.TrimRight(buf.Bytes(), "\n"))
}

// scrubValue returns v scrubbed, whether it changed, and whether it is kept.
// identity is true for a string under an identity key.
func scrubValue(v any, identity bool) (out any, changed, keep bool) {
	switch t := v.(type) {
	case string:
		if !k8s.HasUnapplyable(t) {
			return t, false, true
		}
		if identity {
			return nil, true, false
		}
		return k8s.SanitizeText(t), true, true
	case []any:
		res := make([]any, 0, len(t))
		for _, e := range t {
			ev, c, k := scrubValue(e, identity)
			changed = changed || c
			if k {
				res = append(res, ev)
			}
		}
		return res, changed, true
	case map[string]any:
		res := make(map[string]any, len(t))
		for key, e := range t {
			if k8s.HasUnapplyable(key) {
				changed = true
				continue
			}
			ev, c, k := scrubValue(e, identity || identityKeys[key])
			changed = changed || c
			if !k {
				if identity {
					// An entry of an identifier map (externalIDs): only it goes.
					continue
				}
				// An identifier that cannot travel drops its whole object.
				return nil, true, false
			}
			res[key] = ev
		}
		return res, changed, true
	}
	return v, false, true
}
