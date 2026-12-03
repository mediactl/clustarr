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

package dataserver

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
)

// settings are the calls every settings kind answers the same way: an
// object read, listed by name, made, replaced and removed as its message
// (mapping.Kind). A settings object is small, few and edited whole, so an
// update replaces its settings with the message's, where an item of the
// library is patched by a mask.
type settings[T any, PT mapping.Object[T], M proto.Message] struct {
	mapping.Kind[T, PT, M]
}

func settingsOf[T any, PT mapping.Object[T], M proto.Message](k mapping.Kind[T, PT, M]) settings[T, PT, M] {
	return settings[T, PT, M]{Kind: k}
}

func (k settings[T, PT, M]) get(ctx context.Context, s *Server, id string) (M, error) {
	obj := PT(new(T))
	if err := s.read(ctx, k.GVK, id, obj); err != nil {
		var none M
		return none, refusal(err)
	}
	return k.Message(obj), nil
}

// page is a list request's paging.
type page interface {
	GetPageSize() int32
	GetPageToken() string
}

// list reads a page of the kind's objects by name, the ones where picks.
func (k settings[T, PT, M]) list(ctx context.Context, s *Server, p page, where ...data.Match) ([]M, string, error) {
	q := data.Query{
		Namespace: s.namespace, Where: where, OrderBy: []data.Order{{Path: "metadata.name"}},
		Limit: pageSize(p.GetPageSize()), Continue: p.GetPageToken(),
	}
	var out []M
	meta, err := s.layer.List(ctx, k.GVK, q, func(o data.Object) error {
		obj := PT(new(T))
		if err := decodeObject(o, obj); err != nil {
			return err
		}
		out = append(out, k.Message(obj))
		return nil
	})
	return out, meta.Continue, refusal(err)
}

func (k settings[T, PT, M]) create(ctx context.Context, s *Server, msg M) (M, error) {
	return k.createChecked(ctx, s, msg, false)
}

// createChecked is create, or with validateOnly the apiserver's check of
// it, storing nothing.
func (k settings[T, PT, M]) createChecked(ctx context.Context, s *Server, msg M, validateOnly bool) (M, error) {
	var none M
	if !msg.ProtoReflect().IsValid() {
		return none, status.Errorf(codes.InvalidArgument, "the request carries no %s", k.GVK.Kind)
	}
	obj, err := k.New(msg, s.namespace)
	if err != nil {
		return none, refusal(err)
	}
	if err := s.createChecked(ctx, k.GVK, obj, validateOnly); err != nil {
		return none, refusal(err)
	}
	return k.Message(obj), nil
}

// update replaces the settings of the object msg names with msg's: the
// ones mask names, or every one for no mask. The object is read, changed
// and written at the version read, so a setting the message does not expose
// and a change another writer made meanwhile are both kept: with a version
// in msg a change made since it was read refuses the update, and with none
// the update is made again over the newer object.
func (k settings[T, PT, M]) update(ctx context.Context, s *Server, msg M, mask []string) (M, error) {
	return k.updateChecked(ctx, s, msg, mask, false)
}

// updateChecked is update, or with validateOnly the apiserver's check of
// it, storing nothing.
func (k settings[T, PT, M]) updateChecked(ctx context.Context, s *Server, msg M, mask []string, validateOnly bool) (M, error) {
	var none M
	if !msg.ProtoReflect().IsValid() {
		return none, status.Errorf(codes.InvalidArgument, "the request carries no %s", k.GVK.Kind)
	}
	obj := PT(new(T))
	change := func() error {
		if err := s.read(ctx, k.GVK, mapping.ID(msg), obj); err != nil {
			return err
		}
		// An update that says which settings it read is refused when they
		// changed since: a page's edit is never written over another's.
		if read := mapping.Generation(msg); read != 0 && read != obj.GetGeneration() {
			return status.Errorf(codes.Aborted,
				"%s %s: its settings changed since they were read (generation %d, now %d); read it again",
				k.GVK.Kind, obj.GetName(), read, obj.GetGeneration())
		}
		if err := k.ApplyMasked(msg, obj, mask); err != nil {
			return err
		}
		if v := mapping.Version(msg); v != "" {
			obj.SetResourceVersion(v)
		}
		obj.GetObjectKind().SetGroupVersionKind(k.GVK)
		// A setting set to zero is written out where the schema would
		// otherwise default it back (mapping.Kind.Document).
		doc, err := k.Document(obj)
		if err != nil {
			return status.Errorf(codes.Internal, "encode the %s: %v", k.GVK.Kind, err)
		}
		got, err := s.layer.Update(ctx, k.GVK, doc, data.WriteOptions{FieldManager: FieldManager, DryRun: validateOnly})
		if err != nil {
			return err
		}
		return decodeObject(got, obj)
	}
	var err error
	if mapping.Version(msg) != "" {
		err = change()
	} else {
		err = retried(change)
	}
	if err != nil {
		return none, refusal(err)
	}
	return k.Message(obj), nil
}

func (k settings[T, PT, M]) remove(ctx context.Context, s *Server, id string) error {
	if id == "" {
		return status.Error(codes.InvalidArgument, "the request names no id")
	}
	return refusal(s.layer.Delete(ctx, k.GVK, client.ObjectKey{Namespace: s.namespace, Name: id}, data.Preconditions{}))
}

// patched applies a merge patch to the object id names and answers it as
// it then stands: the requests of a settings object that are an annotation.
func (k settings[T, PT, M]) patched(ctx context.Context, s *Server, id string, patch []byte, err error) (M, error) {
	var none M
	if err != nil {
		return none, refusal(err)
	}
	obj := PT(new(T))
	if err := s.patch(ctx, k.GVK, id, patch, obj); err != nil {
		return none, refusal(err)
	}
	return k.Message(obj), nil
}
