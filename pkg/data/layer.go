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

// Package data is the manager's data layer (ADR-0028, design
// docs/superpowers/specs/2026-12-02-data-service-design.md): every kind the
// manager serves, read, written and followed one way, whether it is a row of
// the library store or a custom resource in the apiserver.
//
// It has two faces over one client. In process, a controller keeps the
// client.Client it has (pkg/library/readwrite's): the typed face. [Layer]
// is the byte face of that same client -- the same store, byte cache and
// index tables -- where an object is the JSON the store and the cache hold,
// so a cached read is handed on without a decode. The gRPC service
// (pkg/data/dataserver, clustarr.data.v1) is the byte face on the wire, and
// pkg/data/dataclient reads it back as a client.Reader.
//
// A library kind is read from the store through the byte cache. Any other
// kind is read from the apiserver through the manager's cache, until it has
// a mirror table (the design's phase 2). A write goes through the manager's
// client either way, so the byte cache drops what a write changed whoever
// asked for it (pkg/library/readwrite; the store and the cache are as
// ADR-0024 and ADR-0025 built them). The layer has no status write: status
// is written in process, by the manager.
package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	utiljson "k8s.io/apimachinery/pkg/util/json"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crdbases "github.com/mediactl/clustarr/config/crd/bases"
	"github.com/mediactl/clustarr/pkg/library"
)

// Object is one object on the byte face.
type Object struct {
	GVK             schema.GroupVersionKind
	Namespace, Name string
	// ResourceVersion is the version JSON was read or written at.
	ResourceVersion string
	// JSON is the object: its metadata, spec and status, without its
	// ownership records. It may be the byte cache's own: a reader copies or
	// decodes it and never changes it.
	JSON []byte
}

// Order orders a list by the value at a path of the object.
type Order = library.RowOrder

// Match picks the objects whose value at a path, read as text, is one of
// its values, or (OrAbsent) that hold nothing there.
type Match = library.RowMatch

// Query picks, orders, pages and cuts the objects of a kind.
type Query struct {
	// Namespace is the one namespace read; empty reads every namespace.
	Namespace string
	Labels    labels.Selector
	// Fields names metadata.name, metadata.namespace, a selectable field of
	// the kind, or one of its indexes by equality.
	Fields fields.Selector
	// Search picks the objects holding it, in any letter case, at one of
	// SearchPaths.
	Search      string
	SearchPaths []string
	// Where picks the objects every match holds.
	Where []Match
	// OrderBy orders the list; namespace and name break ties.
	OrderBy []Order
	// Limit is the most objects answered; 0 answers all. Continue is the
	// token a limited list answered, for the objects after it.
	Limit    int64
	Continue string
	// Mask is the paths of each object to keep; none keeps it whole.
	Mask []string
}

// ListMeta is what a list answers beside its objects.
type ListMeta struct {
	ResourceVersion string
	// Continue is the token for the objects after a limit; empty at the end.
	Continue string
}

// PatchType is how a patch's bytes are read.
type PatchType int

const (
	// MergePatch is a JSON merge patch (RFC 7386).
	MergePatch PatchType = iota + 1
	// JSONPatch is a JSON patch (RFC 6902).
	JSONPatch
	// ApplyPatch is a server-side apply of a partial object.
	ApplyPatch
)

// WriteOptions are what a write may say of itself.
type WriteOptions struct {
	// FieldManager is the write's field manager; the client's own when empty.
	FieldManager string
	// Force takes the fields another manager owns (an apply only).
	Force bool
	// DryRun asks the apiserver to check the write and store nothing; a
	// library kind does not serve it.
	DryRun bool
}

// Preconditions are what a delete may require of the object it removes.
type Preconditions struct {
	UID             types.UID
	ResourceVersion string
}

// KindInfo describes a kind the layer serves.
type KindInfo struct {
	GVK schema.GroupVersionKind
	// Resource is the kind's plural, when the layer knows it.
	Resource string
	// Backend is where the kind is kept: BackendStore or BackendKube.
	Backend          string
	SelectableFields []string
	Indexes          []string
}

// The two places a kind is kept.
const (
	BackendStore = "store"
	BackendKube  = "kube"
)

// rowReader is the byte face of the manager's client for the library kinds
// (library.ReadClient's GetBytes, ListBytes and CountRows).
type rowReader interface {
	GetBytes(ctx context.Context, sch *library.Schema, key client.ObjectKey) (library.Raw, error)
	ListBytes(ctx context.Context, sch *library.Schema, q library.RowQuery, visit func(library.Raw) error) (library.RowsMeta, error)
	CountRows(ctx context.Context, sch *library.Schema, q library.RowQuery) (int64, error)
}

// Options configure a Layer.
type Options struct {
	// Client is the manager's client: every write goes through it, and
	// every read of a kind that is not a library kind.
	Client client.Client
	// Store is the library store; nil serves no library kind.
	Store *library.Store
	// Informers is the manager's cache, whose informers tell a Watch of a
	// custom resource's changes; nil serves no such Watch.
	Informers cache.Informers
	// Groups are the API groups served beside the library kinds; a kind of
	// any other group is refused.
	Groups []string
	// Indexes names the registered indexes of a kind, for Kinds; nil names
	// none.
	Indexes func(schema.GroupVersionKind) []string
	// Whole names the kinds the manager's cache keeps less than whole of (a
	// transform strips a field: IndexerDefinition's spec.yaml), and
	// APIReader reads them: a Get of one goes to the apiserver, so what is
	// read, and what an update made from it writes back, is the whole
	// object. A nil APIReader reads them through Client.
	Whole     []schema.GroupVersionKind
	APIReader client.Reader
}

// Layer is the data layer's byte face.
type Layer struct {
	o      Options
	scheme *runtime.Scheme
	rows   rowReader
	kube   map[schema.GroupVersionKind]bool
	// wide are the kinds that belong to no namespace (a quality profile, a
	// transcode profile): one is named by its name alone, whatever
	// namespace a caller names with it.
	wide map[schema.GroupKind]bool

	hub hub
}

// New is a layer over o.Client. A library kind is read by bytes when the
// client can (the manager's, pkg/library/readwrite's); a client that cannot
// reads it typed, like any other kind.
func New(o Options) (*Layer, error) {
	if o.Client == nil {
		return nil, errors.New("data: a layer needs a client")
	}
	l := &Layer{o: o, scheme: o.Client.Scheme(), kube: map[schema.GroupVersionKind]bool{}, wide: map[schema.GroupKind]bool{}}
	// A kind's scope is its definition's, read from the definitions this
	// binary embeds: the apiserver's, and the same under a test's client,
	// which knows no scope.
	for _, crd := range crdbases.All() {
		if crd.Spec.Scope == apiextensionsv1.ClusterScoped {
			l.wide[schema.GroupKind{Group: crd.Spec.Group, Kind: crd.Spec.Names.Kind}] = true
		}
	}
	if o.Store != nil {
		l.rows, _ = o.Client.(rowReader)
	}
	for gvk := range l.scheme.AllKnownTypes() {
		if !slices.Contains(o.Groups, gvk.Group) || l.schemaOf(gvk) != nil {
			continue
		}
		// An object with metadata that has a list: what a client reads. A
		// list type is no object, whatever its name ends in -- and
		// ImportList, which ends in List, is one.
		if obj, err := l.scheme.New(gvk); err != nil {
			continue
		} else if _, isObject := obj.(client.Object); !isObject {
			continue
		}
		if !l.scheme.Recognizes(gvk.GroupVersion().WithKind(gvk.Kind + "List")) {
			continue
		}
		l.kube[gvk] = true
	}
	l.hub.init(l)
	return l, nil
}

// in is the namespace an object of gvk is named in, given the one a caller
// names: none for a kind that belongs to no namespace.
func (l *Layer) in(gvk schema.GroupVersionKind, namespace string) string {
	if l.wide[gvk.GroupKind()] {
		return ""
	}
	return namespace
}

// ReadsRowsByBytes says the layer reads the library kinds by their stored
// JSON, through the client's byte cache: the manager's client does.
func (l *Layer) ReadsRowsByBytes() bool { return l.rows != nil }

// schemaOf is the library schema of gvk, nil when it is no library kind.
func (l *Layer) schemaOf(gvk schema.GroupVersionKind) *library.Schema {
	if l.o.Store == nil {
		return nil
	}
	return l.o.Store.Schemas().For(gvk)
}

// errNotServed refuses a kind the layer does not serve, as the apiserver
// refuses a resource it does not have.
func errNotServed(gvk schema.GroupVersionKind) error {
	return apierrors.NewNotFound(schema.GroupResource{Group: gvk.Group, Resource: gvk.Kind}, "")
}

// served is gvk's library schema (nil for a custom resource), or an error
// when the layer does not serve the kind.
func (l *Layer) served(gvk schema.GroupVersionKind) (*library.Schema, error) {
	if sch := l.schemaOf(gvk); sch != nil {
		return sch, nil
	}
	if l.kube[gvk] {
		return nil, nil
	}
	return nil, errNotServed(gvk)
}

// Kinds are the kinds the layer serves, in the order of their names.
func (l *Layer) Kinds() []KindInfo {
	var out []KindInfo
	if l.o.Store != nil {
		for _, sch := range l.o.Store.Schemas().Sorted() {
			out = append(out, KindInfo{
				GVK: sch.GVK, Resource: sch.Resource, Backend: BackendStore,
				SelectableFields: slices.Clone(sch.SelectableFields), Indexes: l.indexes(sch.GVK),
			})
		}
	}
	for gvk := range l.kube {
		info := KindInfo{GVK: gvk, Backend: BackendKube, Indexes: l.indexes(gvk)}
		if m, err := l.o.Client.RESTMapper().RESTMapping(gvk.GroupKind(), gvk.Version); err == nil {
			info.Resource = m.Resource.Resource
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].GVK, out[j].GVK
		if a.Group != b.Group {
			return a.Group < b.Group
		}
		return a.Kind < b.Kind
	})
	return out
}

func (l *Layer) indexes(gvk schema.GroupVersionKind) []string {
	if l.o.Indexes == nil {
		return nil
	}
	names := l.o.Indexes(gvk)
	sort.Strings(names)
	return names
}

// Get reads one object; a mask cuts it to the paths named.
func (l *Layer) Get(ctx context.Context, gvk schema.GroupVersionKind, key client.ObjectKey, mask []string) (Object, error) {
	sch, err := l.served(gvk)
	if err != nil {
		return Object{}, err
	}
	key.Namespace = l.in(gvk, key.Namespace)
	var obj Object
	if sch != nil && l.rows != nil {
		raw, err := l.rows.GetBytes(ctx, sch, key)
		if err != nil {
			return Object{}, err
		}
		obj = rowObject(gvk, raw)
	} else {
		typed, err := l.newObject(gvk)
		if err != nil {
			return Object{}, err
		}
		reader := client.Reader(l.o.Client)
		if l.o.APIReader != nil && slices.Contains(l.o.Whole, gvk) {
			reader = l.o.APIReader
		}
		if err := reader.Get(ctx, key, typed); err != nil {
			return Object{}, err
		}
		if obj, err = typedObject(gvk, typed); err != nil {
			return Object{}, err
		}
	}
	if len(mask) > 0 {
		if obj.JSON, err = library.MaskJSON(obj.JSON, mask); err != nil {
			return Object{}, err
		}
	}
	return obj, nil
}

// rowObject is a library row as an object of the byte face.
func rowObject(gvk schema.GroupVersionKind, raw library.Raw) Object {
	return Object{GVK: gvk, Namespace: raw.Namespace, Name: raw.Name, ResourceVersion: strconv.FormatInt(raw.Version, 10), JSON: raw.Body}
}

func (l *Layer) newObject(gvk schema.GroupVersionKind) (client.Object, error) {
	o, err := l.scheme.New(gvk)
	if err != nil {
		return nil, fmt.Errorf("data: %w", err)
	}
	obj, ok := o.(client.Object)
	if !ok {
		return nil, fmt.Errorf("data: %s is not an object", gvk.Kind)
	}
	return obj, nil
}

// typedObject is a typed object, as a client read it, on the byte face: its
// JSON names its kind (a typed read leaves the kind off) and carries no
// ownership records.
func typedObject(gvk schema.GroupVersionKind, obj client.Object) (Object, error) {
	if len(obj.GetManagedFields()) > 0 {
		// The object may be a cache's own: the copy loses the records.
		cp, ok := obj.DeepCopyObject().(client.Object)
		if !ok {
			return Object{}, fmt.Errorf("data: %s is not an object", gvk.Kind)
		}
		cp.SetManagedFields(nil)
		obj = cp
	}
	doc, err := json.Marshal(obj)
	if err != nil {
		return Object{}, fmt.Errorf("data: encode %s %s/%s: %w", gvk.Kind, obj.GetNamespace(), obj.GetName(), err)
	}
	if obj.GetObjectKind().GroupVersionKind().Empty() {
		doc = withTypeMeta(doc, gvk)
	}
	return Object{GVK: gvk, Namespace: obj.GetNamespace(), Name: obj.GetName(), ResourceVersion: obj.GetResourceVersion(), JSON: doc}, nil
}

// withTypeMeta puts the kind's apiVersion and kind at the head of an
// object's JSON that has neither.
func withTypeMeta(doc []byte, gvk schema.GroupVersionKind) []byte {
	if len(doc) < 2 || doc[0] != '{' {
		return doc
	}
	head, _ := json.Marshal(metav1.TypeMeta{APIVersion: gvk.GroupVersion().String(), Kind: gvk.Kind})
	out := make([]byte, 0, len(head)+len(doc))
	out = append(out, head[:len(head)-1]...)
	if len(doc) > 2 {
		out = append(out, ',')
	}
	return append(out, doc[1:]...)
}

// List hands visit each object of gvk that q picks and answers the list's
// version and the token for what a limit left. A list with neither order
// nor limit comes in no order.
func (l *Layer) List(ctx context.Context, gvk schema.GroupVersionKind, q Query, visit func(Object) error) (ListMeta, error) {
	sch, err := l.served(gvk)
	if err != nil {
		return ListMeta{}, err
	}
	q.Namespace = l.in(gvk, q.Namespace)
	if sch != nil && l.rows != nil {
		meta, err := l.rows.ListBytes(ctx, sch, rowQuery(q), func(raw library.Raw) error { return visit(rowObject(gvk, raw)) })
		if err != nil {
			return ListMeta{}, err
		}
		return ListMeta{ResourceVersion: strconv.FormatInt(meta.Version, 10), Continue: meta.Continue}, nil
	}
	return l.listTyped(ctx, gvk, q, visit)
}

// Count is how many objects of gvk q picks, its order, limit and mask aside.
func (l *Layer) Count(ctx context.Context, gvk schema.GroupVersionKind, q Query) (int64, error) {
	sch, err := l.served(gvk)
	if err != nil {
		return 0, err
	}
	q.Namespace = l.in(gvk, q.Namespace)
	if sch != nil && l.rows != nil {
		return l.rows.CountRows(ctx, sch, rowQuery(q))
	}
	var n int64
	_, err = l.listTyped(ctx, gvk, Query{Namespace: q.Namespace, Labels: q.Labels, Fields: q.Fields, Search: q.Search, SearchPaths: q.SearchPaths, Where: q.Where},
		func(Object) error { n++; return nil })
	return n, err
}

func rowQuery(q Query) library.RowQuery {
	return library.RowQuery{
		Namespace: q.Namespace, Labels: q.Labels, Fields: q.Fields, Search: q.Search, SearchPaths: q.SearchPaths, Where: q.Where,
		OrderBy: q.OrderBy, Limit: q.Limit, Continue: q.Continue, Mask: q.Mask,
	}
}

// listTyped lists a kind through the client's typed List -- a custom
// resource, from the manager's cache -- and searches, orders, pages and
// cuts in memory what the database does for a library kind.
func (l *Layer) listTyped(ctx context.Context, gvk schema.GroupVersionKind, q Query, visit func(Object) error) (ListMeta, error) {
	o, err := l.scheme.New(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	if err != nil {
		return ListMeta{}, fmt.Errorf("data: %w", err)
	}
	list, ok := o.(client.ObjectList)
	if !ok {
		return ListMeta{}, fmt.Errorf("data: %sList is not a list", gvk.Kind)
	}
	// The object's name and namespace are fields of every kind, which the
	// manager's cache does not index: they are applied here, and the cache
	// is asked for the rest.
	namespace, rest, keep := q.Namespace, []fields.Selector(nil), func(client.Object) bool { return true }
	if q.Fields != nil {
		for _, r := range q.Fields.Requirements() {
			negate := r.Operator == selection.NotEquals
			switch r.Field {
			case "metadata.name", "metadata.namespace":
				prev, field, value := keep, r.Field, r.Value
				keep = func(o client.Object) bool {
					got := o.GetName()
					if field == "metadata.namespace" {
						got = o.GetNamespace()
					}
					return prev(o) && (got == value) != negate
				}
				if field == "metadata.namespace" && !negate && namespace == "" {
					namespace = value
				}
			default:
				if negate {
					rest = append(rest, fields.OneTermNotEqualSelector(r.Field, r.Value))
				} else {
					rest = append(rest, fields.OneTermEqualSelector(r.Field, r.Value))
				}
			}
		}
	}
	opts := []client.ListOption{client.UnsafeDisableDeepCopy}
	if namespace != "" {
		opts = append(opts, client.InNamespace(namespace))
	}
	if q.Labels != nil && !q.Labels.Empty() {
		opts = append(opts, client.MatchingLabelsSelector{Selector: q.Labels})
	}
	if len(rest) > 0 {
		opts = append(opts, client.MatchingFieldsSelector{Selector: fields.AndSelectors(rest...)})
	}
	if err := l.o.Client.List(ctx, list, opts...); err != nil {
		var status apierrors.APIStatus
		if errors.As(err, &status) || ctx.Err() != nil {
			return ListMeta{}, err
		}
		// The cache refuses a field it does not index with a plain error.
		return ListMeta{}, apierrors.NewBadRequest(err.Error())
	}
	var objs []Object
	err = meta.EachListItem(list, func(item runtime.Object) error {
		typed, ok := item.(client.Object)
		if !ok {
			return fmt.Errorf("data: a %s is not an object", gvk.Kind)
		}
		if !keep(typed) {
			return nil
		}
		obj, err := typedObject(gvk, typed)
		if err != nil {
			return err
		}
		objs = append(objs, obj)
		return nil
	})
	if err != nil {
		return ListMeta{}, err
	}
	page, more, err := arrange(objs, q)
	if err != nil {
		return ListMeta{}, err
	}
	out := ListMeta{ResourceVersion: list.GetResourceVersion(), Continue: more}
	for _, obj := range page {
		if len(q.Mask) > 0 {
			if obj.JSON, err = library.MaskJSON(obj.JSON, q.Mask); err != nil {
				return ListMeta{}, err
			}
		}
		if err := visit(obj); err != nil {
			return ListMeta{}, err
		}
	}
	return out, nil
}

// Cached hands visit each object of a custom resource kind in namespace as
// the manager's cache holds it: the cache's own, never copied or encoded,
// which visit reads and neither keeps nor changes. It is the cheap read of
// a whole kind for a caller that keeps its own derivation of each object by
// its resource version (the library's cards); a library kind, which the
// cache does not hold, is refused -- List reads it.
func (l *Layer) Cached(ctx context.Context, gvk schema.GroupVersionKind, namespace string, visit func(client.Object) error) error {
	if sch, err := l.served(gvk); err != nil {
		return err
	} else if sch != nil {
		return apierrors.NewBadRequest(fmt.Sprintf("data: a %s is a row of the library store, not a cached object", gvk.Kind))
	}
	o, err := l.scheme.New(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}
	list, ok := o.(client.ObjectList)
	if !ok {
		return fmt.Errorf("data: %sList is not a list", gvk.Kind)
	}
	opts := []client.ListOption{client.UnsafeDisableDeepCopy}
	if ns := l.in(gvk, namespace); ns != "" {
		opts = append(opts, client.InNamespace(ns))
	}
	if err := l.o.Client.List(ctx, list, opts...); err != nil {
		return err
	}
	return meta.EachListItem(list, func(item runtime.Object) error {
		typed, ok := item.(client.Object)
		if !ok {
			return fmt.Errorf("data: a %s is not an object", gvk.Kind)
		}
		return visit(typed)
	})
}

// decode reads an object's JSON as the object a write takes, named with gvk.
func decode(gvk schema.GroupVersionKind, doc []byte) (*unstructured.Unstructured, error) {
	u := &unstructured.Unstructured{Object: map[string]any{}}
	if len(doc) > 0 {
		if err := utiljson.Unmarshal(doc, &u.Object); err != nil {
			return nil, apierrors.NewBadRequest(fmt.Sprintf("data: the object is not JSON: %v", err))
		}
	}
	if got := u.GroupVersionKind(); !got.Empty() && got != gvk {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("data: the object is a %s, not the %s the request names", got, gvk))
	}
	u.SetGroupVersionKind(gvk)
	return u, nil
}

// written is the object a write answered, on the byte face.
func written(gvk schema.GroupVersionKind, u *unstructured.Unstructured) (Object, error) {
	unstructured.RemoveNestedField(u.Object, "metadata", "managedFields")
	u.SetGroupVersionKind(gvk)
	doc, err := json.Marshal(u.Object)
	if err != nil {
		return Object{}, fmt.Errorf("data: encode %s %s/%s: %w", gvk.Kind, u.GetNamespace(), u.GetName(), err)
	}
	return Object{GVK: gvk, Namespace: u.GetNamespace(), Name: u.GetName(), ResourceVersion: u.GetResourceVersion(), JSON: doc}, nil
}

// Create stores a new object of gvk from its JSON.
func (l *Layer) Create(ctx context.Context, gvk schema.GroupVersionKind, doc []byte, o WriteOptions) (Object, error) {
	if _, err := l.served(gvk); err != nil {
		return Object{}, err
	}
	u, err := decode(gvk, doc)
	if err != nil {
		return Object{}, err
	}
	u.SetNamespace(l.in(gvk, u.GetNamespace()))
	var opts []client.CreateOption
	if o.FieldManager != "" {
		opts = append(opts, client.FieldOwner(o.FieldManager))
	}
	if o.DryRun {
		opts = append(opts, client.DryRunAll)
	}
	if err := l.o.Client.Create(ctx, u, opts...); err != nil {
		return Object{}, err
	}
	return written(gvk, u)
}

// Update replaces the main resource of an object of gvk with its JSON,
// which carries the resourceVersion it was read at.
func (l *Layer) Update(ctx context.Context, gvk schema.GroupVersionKind, doc []byte, o WriteOptions) (Object, error) {
	if _, err := l.served(gvk); err != nil {
		return Object{}, err
	}
	u, err := decode(gvk, doc)
	if err != nil {
		return Object{}, err
	}
	u.SetNamespace(l.in(gvk, u.GetNamespace()))
	var opts []client.UpdateOption
	if o.FieldManager != "" {
		opts = append(opts, client.FieldOwner(o.FieldManager))
	}
	if o.DryRun {
		opts = append(opts, client.DryRunAll)
	}
	if err := l.o.Client.Update(ctx, u, opts...); err != nil {
		return Object{}, err
	}
	return written(gvk, u)
}

// Patch changes the main resource of an object of gvk.
func (l *Layer) Patch(ctx context.Context, gvk schema.GroupVersionKind, key client.ObjectKey, pt PatchType, patch []byte, o WriteOptions) (Object, error) {
	if _, err := l.served(gvk); err != nil {
		return Object{}, err
	}
	var kind types.PatchType
	switch pt {
	case MergePatch:
		kind = types.MergePatchType
	case JSONPatch:
		kind = types.JSONPatchType
	case ApplyPatch:
		kind = types.ApplyPatchType
		if o.FieldManager == "" {
			return Object{}, apierrors.NewBadRequest("data: an apply names its field manager")
		}
	default:
		return Object{}, apierrors.NewBadRequest("data: a patch is a merge patch, a JSON patch or an apply")
	}
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	u.SetNamespace(l.in(gvk, key.Namespace))
	u.SetName(key.Name)
	var opts []client.PatchOption
	if o.FieldManager != "" {
		opts = append(opts, client.FieldOwner(o.FieldManager))
	}
	if o.Force && pt == ApplyPatch {
		opts = append(opts, client.ForceOwnership)
	}
	if o.DryRun {
		opts = append(opts, client.DryRunAll)
	}
	if err := l.o.Client.Patch(ctx, u, client.RawPatch(kind, patch), opts...); err != nil {
		return Object{}, err
	}
	return written(gvk, u)
}

// Delete removes an object of gvk.
func (l *Layer) Delete(ctx context.Context, gvk schema.GroupVersionKind, key client.ObjectKey, pre Preconditions) error {
	if _, err := l.served(gvk); err != nil {
		return err
	}
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	u.SetNamespace(l.in(gvk, key.Namespace))
	u.SetName(key.Name)
	var opts []client.DeleteOption
	if pre.UID != "" || pre.ResourceVersion != "" {
		p := client.Preconditions{}
		if pre.UID != "" {
			p.UID = &pre.UID
		}
		if pre.ResourceVersion != "" {
			p.ResourceVersion = &pre.ResourceVersion
		}
		opts = append(opts, p)
	}
	return l.o.Client.Delete(ctx, u, opts...)
}

// Start runs the layer until ctx ends: its subscriptions live under ctx,
// and end with it.
func (l *Layer) Start(ctx context.Context) error {
	l.hub.start(ctx)
	<-ctx.Done()
	l.hub.stop()
	return nil
}

// InStore reports whether gvk is a library kind the layer reads from the
// store's rows, which Cached does not read.
func (l *Layer) InStore(gvk schema.GroupVersionKind) bool { return l.schemaOf(gvk) != nil }

// Head is a library kind's sequence: the version of its latest write in
// any namespace. A reader that has applied every change up to it holds the
// kind as it stands.
func (l *Layer) Head(ctx context.Context, gvk schema.GroupVersionKind) (int64, error) {
	sch := l.schemaOf(gvk)
	if sch == nil {
		return 0, apierrors.NewBadRequest(fmt.Sprintf("data: a %s is not a row of the library store", gvk.Kind))
	}
	return l.o.Store.Head(ctx, sch)
}
