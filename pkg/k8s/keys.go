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
	"context"
	"slices"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// KeyLister lists the keys of the objects the options select, decoding no
// object: the manager's client for a library kind, from the store's rows and
// index tables (the ADR-0025 batch, E5).
type KeyLister interface {
	ListKeys(ctx context.Context, list client.ObjectList, opts ...client.ListOption) ([]types.NamespacedName, error)
}

// MetadataLister lists the name, namespace, labels, uid and resource
// version of the objects the options select, decoding no whole object.
type MetadataLister interface {
	ListMetadata(ctx context.Context, list client.ObjectList, opts ...client.ListOption) ([]metav1.PartialObjectMetadata, error)
}

// Keys lists the keys of the objects the options select through r: from
// r's own key read when it has one, else through Metadata. list names the
// kind and is otherwise unused.
func Keys(ctx context.Context, r client.Reader, list client.ObjectList, opts ...client.ListOption) ([]types.NamespacedName, error) {
	if kl, ok := r.(KeyLister); ok {
		return kl.ListKeys(ctx, list, opts...)
	}
	metas, err := Metadata(ctx, r, list, opts...)
	if err != nil {
		return nil, err
	}
	keys := make([]types.NamespacedName, len(metas))
	for i := range metas {
		keys[i] = types.NamespacedName{Namespace: metas[i].Namespace, Name: metas[i].Name}
	}
	return keys, nil
}

// Metadata lists the metadata of the objects the options select through
// r: from r's own metadata read when it has one, else through List with
// the deep copy off, read down to name, namespace, labels, uid and resource
// version. list names the kind and is otherwise unused.
func Metadata(ctx context.Context, r client.Reader, list client.ObjectList, opts ...client.ListOption) ([]metav1.PartialObjectMetadata, error) {
	if ml, ok := r.(MetadataLister); ok {
		return ml.ListMetadata(ctx, list, opts...)
	}
	return MetadataThroughList(ctx, r, list, opts...)
}

// MetadataThroughList is Metadata through r's List.
func MetadataThroughList(ctx context.Context, r client.Reader, list client.ObjectList, opts ...client.ListOption) ([]metav1.PartialObjectMetadata, error) {
	if err := r.List(ctx, list, append(slices.Clone(opts), client.UnsafeDisableDeepCopy)...); err != nil {
		return nil, err
	}
	var out []metav1.PartialObjectMetadata
	err := apimeta.EachListItem(list, func(o runtime.Object) error {
		m, err := apimeta.Accessor(o)
		if err != nil {
			return err
		}
		out = append(out, metav1.PartialObjectMetadata{
			TypeMeta:   metav1.TypeMeta{APIVersion: o.GetObjectKind().GroupVersionKind().GroupVersion().String(), Kind: o.GetObjectKind().GroupVersionKind().Kind},
			ObjectMeta: metav1.ObjectMeta{Namespace: m.GetNamespace(), Name: m.GetName(), Labels: m.GetLabels(), UID: m.GetUID(), ResourceVersion: m.GetResourceVersion()},
		})
		return nil
	})
	return out, err
}
