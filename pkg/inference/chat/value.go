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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ardanlabs/jinja"
)

// object is a JSON object with its keys in the order they were written. A
// template renders a tool's schema with tojson, and a model was trained on
// prompts whose keys kept their order.
type object struct {
	keys []string
	vals map[string]any
}

func (o *object) get(key string) any {
	if o == nil {
		return nil
	}
	return o.vals[key]
}

func (o *object) set(key string, v any) {
	if _, ok := o.vals[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = v
}

// ordered reads one JSON document into nil, bool, json.Number, string, []any
// and *object.
func ordered(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := orderedValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("more than one JSON document")
	}
	return v, nil
}

func orderedValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return tok, nil
	}
	switch d {
	case '[':
		list := []any{}
		for dec.More() {
			v, err := orderedValue(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		_, err := dec.Token()
		return list, err
	case '{':
		o := &object{vals: map[string]any{}}
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				return nil, err
			}
			v, err := orderedValue(dec)
			if err != nil {
				return nil, err
			}
			o.set(k.(string), v)
		}
		_, err := dec.Token()
		return o, err
	}
	return nil, fmt.Errorf("unexpected %q", d)
}

// value is v as the template engine holds it.
func value(v any) jinja.Value {
	switch v := v.(type) {
	case nil:
		return jinja.None()
	case bool:
		return jinja.NewBool(v)
	case string:
		return jinja.NewString(v)
	case json.Number:
		return jinja.FromGoValue(v)
	case []any:
		items := make([]jinja.Value, len(v))
		for i, item := range v {
			items[i] = value(item)
		}
		return jinja.NewList(items)
	case *object:
		d := jinja.NewDict()
		dict := d.AsDict()
		for _, k := range v.keys {
			dict.Set(k, value(v.vals[k]))
		}
		return d
	}
	return jinja.FromGoValue(v)
}

// write is v as compact JSON, its keys in their order.
func write(out *strings.Builder, v any) {
	switch v := v.(type) {
	case []any:
		out.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				out.WriteByte(',')
			}
			write(out, item)
		}
		out.WriteByte(']')
	case *object:
		out.WriteByte('{')
		for i, k := range v.keys {
			if i > 0 {
				out.WriteByte(',')
			}
			out.WriteString(quote(k))
			out.WriteByte(':')
			write(out, v.vals[k])
		}
		out.WriteByte('}')
	case json.Number:
		out.WriteString(v.String())
	default:
		b, _ := json.Marshal(v)
		out.Write(b)
	}
}

// quote is s as a JSON string, written as it reads: no HTML escapes.
func quote(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}
