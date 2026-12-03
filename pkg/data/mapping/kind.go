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
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Object is a pointer to a kind's Go type.
type Object[T any] interface {
	*T
	client.Object
}

// The fields every settings message has beside its settings: its id (the
// object's name), its state (the status, output only), when it was made and
// the version read.
const (
	fieldID      = "id"
	fieldState   = "state"
	fieldCreated = "created_at"
	fieldVersion = "version"
	// fieldGeneration is the count of the changes of its settings, for a
	// message that has it: what an edit made from a page is held to.
	fieldGeneration = "generation"
	// fieldUID is the object's lasting id, for a message that has it: what
	// an item's artwork is kept under.
	fieldUID = "uid"
)

var reservedFields = map[string]bool{fieldID: true, fieldState: true, fieldCreated: true, fieldVersion: true, fieldGeneration: true, fieldUID: true}

// Kind maps one kind to its message M and back, by name (convert.go): the
// message's own fields are the spec's, its state the status.
type Kind[T any, PT Object[T], M proto.Message] struct {
	GVK schema.GroupVersionKind
	// Unexposed are the JSON paths (spec.x.y, status.z) the message leaves
	// out on purpose. An update through the message keeps what a spec path
	// here holds. The package's test holds this list to what Check finds.
	Unexposed []string
	// Lifted are the fields of the status, by JSON name, that are the
	// message's own fields beside its state: an item's metadata.
	Lifted []string
	// Computed are the message's fields, by path ("files",
	// "state.downloads"), that Read or a service sets, and no field of the
	// kind is by name.
	Computed []string
	// Read sets on a message what the mapping by name does not.
	Read func(obj PT, msg M)
}

// Generation is the generation a message carries, 0 for none and for a
// message that has no such field.
func Generation(msg proto.Message) int64 {
	m := msg.ProtoReflect()
	if !m.IsValid() {
		return 0
	}
	if fd := m.Descriptor().Fields().ByName(fieldGeneration); fd != nil {
		return m.Get(fd).Int()
	}
	return 0
}

// ID is the id a message names; Version the version it carries.
func ID(msg proto.Message) string      { return text(msg, fieldID) }
func Version(msg proto.Message) string { return text(msg, fieldVersion) }

func text(msg proto.Message, name protoreflect.Name) string {
	m := msg.ProtoReflect()
	fd := m.Descriptor().Fields().ByName(name)
	if fd == nil || fd.Kind() != protoreflect.StringKind {
		return ""
	}
	return m.Get(fd).String()
}

// own are the message's fields that are not the spec's: the reserved four,
// the lifted and the computed ones.
func (k Kind[T, PT, M]) own() map[string]bool {
	var zero M
	fields := messageFields(zero.ProtoReflect().Descriptor())
	out := map[string]bool{}
	for name := range reservedFields {
		out[name] = true
	}
	for _, json := range k.Lifted {
		if fd := find(fields, json, nil); fd != nil {
			out[string(fd.Name())] = true
		}
	}
	for _, path := range k.Computed {
		if !strings.Contains(path, ".") {
			out[path] = true
		}
	}
	return out
}

// ofState are the state's fields that are computed.
func (k Kind[T, PT, M]) ofState() map[string]bool {
	out := map[string]bool{}
	for _, path := range k.Computed {
		if name, ok := strings.CutPrefix(path, fieldState+"."); ok && !strings.Contains(name, ".") {
			out[name] = true
		}
	}
	return out
}

// statusField is the field of a status a JSON name names.
func statusField(status reflect.Value, json string) (reflect.Value, bool) {
	for _, f := range goFields(status.Type()) {
		if f.json == json {
			return status.FieldByIndex(f.index), true
		}
	}
	return reflect.Value{}, false
}

// Message is obj as its message.
func (k Kind[T, PT, M]) Message(obj PT) M {
	var zero M
	m := zero.ProtoReflect().New()
	v := reflect.ValueOf(obj).Elem()
	toMessage(v.FieldByName("Spec"), m, k.own())
	fields := m.Descriptor().Fields()
	if fd := fields.ByName(fieldID); fd != nil {
		m.Set(fd, protoreflect.ValueOfString(obj.GetName()))
	}
	if fd := fields.ByName(fieldVersion); fd != nil {
		m.Set(fd, protoreflect.ValueOfString(obj.GetResourceVersion()))
	}
	if fd := fields.ByName(fieldGeneration); fd != nil {
		m.Set(fd, protoreflect.ValueOfInt64(obj.GetGeneration()))
	}
	if fd := fields.ByName(fieldUID); fd != nil {
		m.Set(fd, protoreflect.ValueOfString(string(obj.GetUID())))
	}
	if made := obj.GetCreationTimestamp(); !made.IsZero() {
		if fd := fields.ByName(fieldCreated); fd != nil {
			m.Set(fd, protoreflect.ValueOfMessage(timestamppb.New(made.Time).ProtoReflect()))
		}
	}
	status := v.FieldByName("Status")
	if fd := fields.ByName(fieldState); fd != nil {
		toMessage(status, m.Mutable(fd).Message(), k.ofState())
	}
	byName := messageFields(m.Descriptor())
	for _, json := range k.Lifted {
		if from, ok := statusField(status, json); ok {
			if fd := find(byName, json, nil); fd != nil {
				setField(m, fd, from)
			}
		}
	}
	msg := m.Interface().(M)
	if k.Read != nil {
		k.Read(obj, msg)
	}
	return msg
}

// Apply sets obj's settings to msg's: every setting the message has a
// field for, one it leaves unset cleared. The message's state, and what
// else of it is output only, is ignored; what the message does not expose
// is left as it is.
func (k Kind[T, PT, M]) Apply(msg M, obj PT) error { return k.ApplyMasked(msg, obj, nil) }

// ApplyMasked is Apply of the settings mask names alone, each by the name
// of its field in the message; of every setting for an empty mask. A path
// of names joined by dots names a part of a setting that is a message
// ("metadata_profile.min_pages"), the rest of it kept. A name that is no
// setting -- the id, a state -- and a part of what has no parts are
// refused.
func (k Kind[T, PT, M]) ApplyMasked(msg M, obj PT, mask []string) error {
	spec := reflect.ValueOf(obj).Elem().FieldByName("Spec")
	own := k.own()
	if len(mask) == 0 {
		return fromMessage(msg.ProtoReflect(), spec, own)
	}
	md := msg.ProtoReflect().Descriptor()
	byName := messageFields(md)
	settings := map[string]bool{}
	for _, f := range goFields(spec.Type()) {
		if fd := find(byName, f.json, own); fd != nil {
			settings[string(fd.Name())] = true
		}
	}
	only := fields{}
	for _, path := range mask {
		names := strings.Split(path, ".")
		if !settings[names[0]] {
			return apierrors.NewBadRequest(fmt.Sprintf("%q is no setting of a %s: a mask names settings, or parts of one", path, k.GVK.Kind))
		}
		fd := md.Fields().ByName(protoreflect.Name(names[0]))
		node := only
		for i, name := range names {
			if i > 0 {
				if fd.Kind() != protoreflect.MessageKind || fd.IsList() || fd.IsMap() {
					return apierrors.NewBadRequest(fmt.Sprintf("%q: %s has no parts", path, strings.Join(names[:i], ".")))
				}
				if fd = fd.Message().Fields().ByName(protoreflect.Name(name)); fd == nil {
					return apierrors.NewBadRequest(fmt.Sprintf("%q: %s has no part %s", path, strings.Join(names[:i], "."), name))
				}
			}
			parts, seen := node[name]
			if i == len(names)-1 {
				node[name] = nil // the whole of it, whatever else names its parts
				break
			}
			if seen && parts == nil {
				break // named whole already
			}
			if parts == nil {
				parts = fields{}
				node[name] = parts
			}
			node = parts
		}
	}
	return fromMessageOnly(msg.ProtoReflect(), spec, own, only)
}

// New is the object a create of msg asks for, named by msg's id.
func (k Kind[T, PT, M]) New(msg M, namespace string) (PT, error) {
	if ID(msg) == "" {
		return nil, apierrors.NewBadRequest("a new " + k.GVK.Kind + " names its id")
	}
	return k.Named(msg, namespace, ID(msg))
}

// Named is the object a create of msg asks for, under a name.
func (k Kind[T, PT, M]) Named(msg M, namespace, name string) (PT, error) {
	obj := PT(new(T))
	obj.GetObjectKind().SetGroupVersionKind(k.GVK)
	obj.SetNamespace(namespace)
	obj.SetName(name)
	return obj, k.Apply(msg, obj)
}

// Check compares the kind with its message: unexposed are the JSON paths
// of the spec and the status the message has no field for, problems every
// other way the two do not fit.
func (k Kind[T, PT, M]) Check() (unexposed, problems []string) {
	var zero M
	md := zero.ProtoReflect().Descriptor()
	t := reflect.TypeFor[T]()
	spec, _ := t.FieldByName("Spec")
	status, _ := t.FieldByName("Status")
	c := &checker{seen: map[reflect.Type]bool{}, skip: map[string]bool{}, computed: map[string]bool{}}
	for _, path := range k.Computed {
		c.computed[path] = true
	}
	for _, json := range k.Lifted {
		c.skip["status."+json] = true
	}
	c.check(spec.Type, md, "spec.", "", k.own())
	if fd := md.Fields().ByName(fieldState); fd != nil {
		c.check(status.Type, fd.Message(), "status.", fieldState+".", k.ofState())
	}
	if status.Type == nil {
		// A kind with no status (PlexInvite) lifts nothing.
		sort.Strings(c.unexposed)
		return c.unexposed, c.problems
	}
	// A lifted field is compared with the message's own field of its name.
	byName := messageFields(md)
	for _, f := range goFields(status.Type) {
		if !slices.Contains(k.Lifted, f.json) {
			continue
		}
		fd := find(byName, f.json, nil)
		if fd == nil {
			c.problems = append(c.problems, fmt.Sprintf("status.%s: lifted, and %s has no field for it", f.json, md.Name()))
			continue
		}
		c.field(status.Type.FieldByIndex(f.index).Type, fd, "status."+f.json, string(fd.Name())+".")
	}
	sort.Strings(c.unexposed)
	return c.unexposed, c.problems
}
