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

package mapping

import (
	"encoding/json"
	"reflect"
	"strings"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	crdbases "github.com/mediactl/clustarr/config/crd/bases"
)

// Document is obj as the document an update writes: its JSON, with every
// setting written out that the JSON of its Go type leaves out for being
// zero and the kind's schema would then set to its default.
//
// The custom resources' types mark most settings omitempty, and a schema
// defaults a setting that is absent. Written through the type, a cutoff
// score, a priority or a threshold a person set to 0 is absent, and reads
// back as 10000, 50 or 90: the update is silently undone. An update's
// object was read as it stands, defaults and all, and then set to what the
// message says, so a zero in it is a zero someone means. Only a setting
// the schema allows to be zero is written out (a count whose minimum is 1
// is absent because it is unset, never because it is 0), and only numbers
// and switches (an empty string is no value of a setting with a default).
// A kind with no embedded schema -- a library row, which the store
// defaults -- is its plain JSON.
func (k Kind[T, PT, M]) Document(obj PT) ([]byte, error) {
	doc, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	schema := specSchema(k.GVK.Group, k.GVK.Kind, k.GVK.Version)
	if schema == nil {
		return doc, nil
	}
	var whole map[string]any
	if err := json.Unmarshal(doc, &whole); err != nil {
		return nil, err
	}
	spec, _ := whole["spec"].(map[string]any)
	if spec == nil || !writeZeros(reflect.ValueOf(obj).Elem().FieldByName("Spec"), spec, schema) {
		return doc, nil
	}
	return json.Marshal(whole)
}

// specSchema is the schema of a kind's spec, nil for a kind with none
// embedded.
func specSchema(group, kind, version string) *apiextensionsv1.JSONSchemaProps {
	crd, err := crdbases.Load(group, kind)
	if err != nil {
		return nil
	}
	return crdbases.SpecSchema(crd, version)
}

// writeZeros writes into doc, the JSON object of the struct v, every zero
// number and switch its JSON left out that schema would default to
// something else, and says whether it wrote any.
func writeZeros(v reflect.Value, doc map[string]any, schema *apiextensionsv1.JSONSchemaProps) bool {
	wrote := false
	t := v.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		fv := v.Field(i)
		if name == "" {
			// An embedded struct's settings are its parent's.
			if f.Anonymous && fv.Kind() == reflect.Struct {
				wrote = writeZeros(fv, doc, schema) || wrote
			}
			continue
		}
		prop, ok := schema.Properties[name]
		if !ok {
			continue
		}
		for fv.Kind() == reflect.Pointer && !fv.IsNil() {
			fv = fv.Elem()
		}
		switch fv.Kind() {
		case reflect.Struct:
			if child, ok := doc[name].(map[string]any); ok {
				wrote = writeZeros(fv, child, &prop) || wrote
			}
		case reflect.Slice:
			items, _ := doc[name].([]any)
			if prop.Items == nil || prop.Items.Schema == nil || fv.Type().Elem().Kind() != reflect.Struct {
				continue
			}
			for j := 0; j < fv.Len() && j < len(items); j++ {
				if child, ok := items[j].(map[string]any); ok {
					wrote = writeZeros(fv.Index(j), child, prop.Items.Schema) || wrote
				}
			}
		case reflect.Bool, reflect.Int, reflect.Int32, reflect.Int64:
			if !strings.Contains(opts, "omitempty") || !fv.IsZero() || !defaultsAway(&prop) {
				continue
			}
			if fv.Kind() == reflect.Bool {
				doc[name] = false
			} else {
				doc[name] = 0
			}
			wrote = true
		}
	}
	return wrote
}

// defaultsAway says a schema gives an absent setting a default that is not
// its zero, and lets the setting be zero.
func defaultsAway(prop *apiextensionsv1.JSONSchemaProps) bool {
	if prop.Default == nil {
		return false
	}
	switch strings.TrimSpace(string(prop.Default.Raw)) {
	case "0", "false", "null", "":
		return false
	}
	return prop.Minimum == nil || *prop.Minimum <= 0
}
