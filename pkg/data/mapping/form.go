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
	"fmt"
	"reflect"
	"slices"
	"sort"

	"google.golang.org/protobuf/reflect/protoreflect"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// SettingsForms are the forms of the kinds a settings form edits, by their
// message's name.
var SettingsForms = map[string]func() (*pb.SettingField, error){
	"RootFolder":       RootFolders.SettingsForm,
	"QualityProfile":   QualityProfiles.SettingsForm,
	"MetadataProvider": MetadataProviders.SettingsForm,
	"ImportList":       ImportLists.SettingsForm,
	"Indexer":          Indexers.SettingsForm,
	"IndexerProxy":     IndexerProxies.SettingsForm,
	"DownloadClient":   DownloadClients.SettingsForm,
	"SubtitleProvider": SubtitleProviders.SettingsForm,
	"SubtitleProfile":  SubtitleProfiles.SettingsForm,
	"TranscodeProfile": TranscodeProfiles.SettingsForm,
	"IptvProvider":     IptvProviders.SettingsForm,
	"IptvChannel":      IptvChannels.SettingsForm,
	"Model":            Models.SettingsForm,
}

// SettingsForm is the form of the kind's settings (clustarr.v1
// SettingsFormService): its spec's schema, the one the apiserver checks,
// each property under the name the custom resource gives it beside the
// message field it is, an enumerated one with the message's value for each
// of its words. A property the message does not carry is left out, so a
// form drawn from it sets nothing the message cannot say.
func (k Kind[T, PT, M]) SettingsForm() (*pb.SettingField, error) {
	schema := specSchema(k.GVK.Group, k.GVK.Kind, k.GVK.Version)
	if schema == nil {
		return nil, fmt.Errorf("mapping: %s has no schema of its spec", k.GVK.Kind)
	}
	spec, ok := reflect.TypeFor[T]().FieldByName("Spec")
	if !ok {
		return nil, fmt.Errorf("mapping: %s has no spec", k.GVK.Kind)
	}
	var zero M
	root := &pb.SettingField{Type: "object", Description: schema.Description}
	formFields(root, schema, spec.Type, zero.ProtoReflect().Descriptor(), k.own())
	return root, nil
}

// formFields adds to out a field for each property of s, an object's
// schema, the Go struct t holds and the message md is.
func formFields(out *pb.SettingField, s *apiextensionsv1.JSONSchemaProps, t reflect.Type, md protoreflect.MessageDescriptor, reserved map[string]bool) {
	t = indirect(t)
	if t.Kind() != reflect.Struct {
		return
	}
	byJSON := map[string]goField{}
	for _, f := range goFields(t) {
		byJSON[f.json] = f
	}
	byName := messageFields(md)
	required := map[string]bool{}
	for _, r := range s.Required {
		required[r] = true
	}
	names := make([]string, 0, len(s.Properties))
	for n := range s.Properties {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		gf, ok := byJSON[n]
		if !ok {
			continue
		}
		fd := find(byName, n, reserved)
		if fd == nil {
			continue
		}
		prop := s.Properties[n]
		f := formField(&prop, t.FieldByIndex(gf.index).Type, fd)
		f.Name, f.Field, f.Required = n, string(fd.Name()), required[n]
		out.Fields = append(out.Fields, f)
	}
}

// formField is the field of one property: s its schema, t the Go type
// that holds it, fd the message field that is it (an array's item and a
// map's value are the field's element).
func formField(s *apiextensionsv1.JSONSchemaProps, t reflect.Type, fd protoreflect.FieldDescriptor) *pb.SettingField {
	f := &pb.SettingField{Description: s.Description, Pattern: s.Pattern, Format: s.Format, Minimum: s.Minimum, Maximum: s.Maximum}
	if s.Default != nil {
		f.DefaultJson = string(s.Default.Raw)
	}
	switch {
	case s.XIntOrString:
		f.Type = "quantity"
	case s.Type == "object" && s.AdditionalProperties != nil:
		f.Type = "map"
		if fd.IsMap() && s.AdditionalProperties.Schema != nil {
			f.Values = formField(s.AdditionalProperties.Schema, indirect(t).Elem(), fd.MapValue())
		} else {
			f.Values = &pb.SettingField{Type: "string"}
		}
	case s.Type == "object" && indirect(t) == localRefType && fd.Kind() == protoreflect.StringKind:
		// A reference, which the message holds as the name it names.
		f.Type, f.Reference = "object", true
		name := s.Properties["name"]
		f.Fields = []*pb.SettingField{{Name: "name", Type: "string", Required: true, Description: name.Description}}
	case s.Type == "object":
		f.Type = "object"
		if fd.Kind() == protoreflect.MessageKind {
			formFields(f, s, t, fd.Message(), nil)
		}
	case s.Type == "array":
		f.Type = "array"
		elem := indirect(t)
		if elem.Kind() == reflect.Slice {
			elem = elem.Elem()
		}
		if s.Items != nil && s.Items.Schema != nil {
			f.Items = formField(s.Items.Schema, elem, fd)
		} else {
			f.Items = &pb.SettingField{Type: "string"}
		}
		return f
	default:
		f.Type = s.Type
		if f.Type == "" {
			f.Type = "string"
		}
	}
	f.Enum = enumWords(s, t, fd)
	return f
}

// enumWords are an enumerated setting's words, each with the message's
// value for it: the enum's value name for a field the message holds as an
// enum, the word itself for a string.
func enumWords(s *apiextensionsv1.JSONSchemaProps, t reflect.Type, fd protoreflect.FieldDescriptor) []*pb.EnumWord {
	var words []string
	for _, e := range s.Enum {
		var w string
		if err := json.Unmarshal(e.Raw, &w); err == nil {
			words = append(words, w)
		}
	}
	table := enums[indirect(t)]
	if fd.Kind() != protoreflect.EnumKind || table == nil {
		out := make([]*pb.EnumWord, 0, len(words))
		for _, w := range words {
			out = append(out, &pb.EnumWord{Word: w, Value: w})
		}
		return out
	}
	if len(words) == 0 {
		// The schema lists none: the registered words, in the enum's order.
		nums := make([]protoreflect.EnumNumber, 0, len(table.name))
		for n := range table.name {
			nums = append(nums, n)
		}
		slices.Sort(nums)
		for _, n := range nums {
			words = append(words, table.name[n])
		}
	}
	out := make([]*pb.EnumWord, 0, len(words))
	for _, w := range words {
		if n, ok := table.number[w]; ok {
			out = append(out, &pb.EnumWord{Word: w, Value: string(fd.Enum().Values().ByNumber(n).Name())})
		}
	}
	return out
}

// indirect is t without its pointers.
func indirect(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}
