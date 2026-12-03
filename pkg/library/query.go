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

package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	op "k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/library/bytecache"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// Query is how the manager reads the library kinds (the ADR-0025 batch,
// E4): from the store, with no informer, a Get through a byte cache the
// kinds' feeds keep, and a MatchingFields on a registered index through the
// kind's index table. A client with no Query reads a cache the store feeds,
// or the store itself, as before.
type Query struct {
	// Bytes is the byte cache of a Get.
	Bytes *bytecache.Cache
	// Index is a registered index of a kind, by its name: its extractor.
	Index func(gvk schema.GroupVersionKind, name string) (func(client.Object) []string, bool)
	// WaitLogAfter is how long a list waits on an index before the wait is
	// logged, once; 0 is 30 s.
	WaitLogAfter time.Duration
	// Managed keeps each object's ownership records in what a read answers:
	// for a wiring whose cache never stripped them (a test's manager); the
	// binaries' wiring omits them (Wiring.OmitManagedFields), as their
	// cache's transform did.
	Managed bool
	// Indexed, when set, waits (bounded) until this process's indexer has
	// written gvk's index rows through seq, and says whether it has: a list
	// by an index reads every write committed before it began.
	Indexed func(ctx context.Context, gvk schema.GroupVersionKind, seq int64) bool
	// Ready, when set, is the channel closed once the leader's indexer has
	// caught a kind's index rows up with its table, nil where this process
	// keeps none (it is not the leader); a list by an index waits for it, or
	// else for the index to be usable at all.
	Ready func(gvk schema.GroupVersionKind) <-chan struct{}

	ready sync.Map // kind: struct{}, once Ready closed
}

// indexWait is how often a list asks again for an index not yet usable.
const indexWait = time.Second

// indexWaitLogAfter is how long a list waits on an index before the wait is
// logged, once, unless the Query says (WaitLogAfter).
const indexWaitLogAfter = 30 * time.Second

// WithQuery makes c read the library kinds as q says.
func (c *ReadClient) WithQuery(q *Query) *ReadClient {
	c.query = q
	return c
}

// Wrote tells the client of a write this process made to a library
// object, so a Get after it reads it again; version is the write's (a
// delete: bytecache.Deleted). The feed tells the same, later.
func (c *ReadClient) Wrote(sch *Schema, namespace, name string, version int64) {
	if c.query != nil && c.query.Bytes != nil {
		c.query.Bytes.Invalidate(sch.GVK.Kind, namespace, name, version)
	}
}

// getQueried reads one object through the byte cache, filling it on a
// miss.
func (c *ReadClient) getQueried(ctx context.Context, sch *Schema, key client.ObjectKey, obj client.Object) error {
	b, kind := c.query.Bytes, sch.GVK.Kind
	read := func() (Raw, error) {
		if c.query.Managed {
			return c.store.GetRaw(ctx, sch, key.Namespace, key.Name)
		}
		return c.store.ReadBody(ctx, sch, key.Namespace, key.Name)
	}
	if b == nil {
		raw, err := read()
		if err != nil {
			return err
		}
		return fill(raw, obj)
	}
	if body, managed, version, ok := b.GetWith(kind, key.Namespace, key.Name); ok {
		return fill(Raw{Namespace: key.Namespace, Name: key.Name, Version: version, Body: body, Managed: managed}, obj)
	}
	t := b.Begin(kind, key.Namespace, key.Name)
	raw, err := read()
	if err != nil {
		b.End(t, nil, 0)
		return err
	}
	b.EndWith(t, raw.Body, raw.Managed, raw.Version)
	return fill(raw, obj)
}

// listQueried lists from the store, a requirement on a registered index
// served by the kind's index table; any other field must be one the kind
// selects by, or the list is refused (never a read of every row to filter).
func (c *ReadClient) listQueried(ctx context.Context, sch *Schema, list client.ObjectList, opts ...client.ListOption) error {
	lo := client.ListOptions{}
	lo.ApplyOptions(opts)
	memo, key, memoable := listMemoFor(ctx, list, lo)
	if memoable && memo.get(sch.GVK.Kind, key, list) {
		return nil
	}
	indexes, rest, err := c.indexed(sch, lo.FieldSelector)
	if err != nil {
		return err
	}
	if err := c.awaitIndexes(ctx, sch, indexes); err != nil {
		return err
	}
	lo.FieldSelector = rest
	if err := c.store.listInto(ctx, sch, c.Scheme(), list, lo, indexes, c.query.Managed); err != nil {
		return err
	}
	if memoable {
		memo.put(sch.GVK.Kind, key, list)
	}
	return nil
}

// indexed takes the requirements on a registered index out of sel: each
// must be an equality, as an informer's index answered only those.
func (c *ReadClient) indexed(sch *Schema, sel fields.Selector) ([]indexReq, fields.Selector, error) {
	if sel == nil || sel.Empty() || c.query.Index == nil {
		return nil, sel, nil
	}
	var indexes []indexReq
	var rest []fields.Selector
	for _, r := range sel.Requirements() {
		fn, ok := c.query.Index(sch.GVK, r.Field)
		if !ok {
			switch r.Operator {
			case op.NotEquals:
				rest = append(rest, fields.OneTermNotEqualSelector(r.Field, r.Value))
			default:
				rest = append(rest, fields.OneTermEqualSelector(r.Field, r.Value))
			}
			continue
		}
		if r.Operator != op.Equals && r.Operator != op.DoubleEquals {
			return nil, nil, apierrors.NewBadRequest(fmt.Sprintf("the %s index %s answers equality only, not %s", sch.GVK.Kind, r.Field, r.Operator))
		}
		indexes = append(indexes, indexReq{ix: r.Field, value: r.Value, fn: fn})
	}
	if len(rest) == 0 {
		return indexes, nil, nil
	}
	return indexes, fields.AndSelectors(rest...), nil
}

// awaitIndexes waits until a list's indexes can be read and hold every
// write of the kind committed before the list began: each index built
// (waitIndex), and the leader's indexer through the kind's head, at most
// its bound -- the order an informer kept by indexing an object before any
// reader saw it. A wait at its bound reads anyway and is counted.
func (c *ReadClient) awaitIndexes(ctx context.Context, sch *Schema, indexes []indexReq) error {
	if len(indexes) == 0 {
		return nil
	}
	for _, r := range indexes {
		if err := c.waitIndex(ctx, sch, r.ix); err != nil {
			return err
		}
	}
	if c.query.Indexed == nil {
		return nil
	}
	head, err := c.store.Head(ctx, sch)
	if err != nil {
		return err
	}
	if !c.query.Indexed(ctx, sch.GVK, head) && ctx.Err() == nil {
		metrics.LibraryFeedIndexWaitTimeouts.WithLabelValues(sch.GVK.Kind).Inc()
	}
	return ctx.Err()
}

// waitIndex waits until the kind's index can be read: the leader's
// indexer has caught it up, or, off the leader, it is usable at all.
func (c *ReadClient) waitIndex(ctx context.Context, sch *Schema, ix string) error {
	kind := sch.GVK.Kind
	if _, ok := c.query.ready.Load(kind); ok {
		return nil
	}
	// A wait that says nothing looks like a hang: after indexWaitLogAfter it
	// is said once, naming the index (the architect, 2026-12-02). Off the
	// leader it lasts until the manager's indexer first builds the index --
	// on a fresh install, the manager's first start.
	after := c.query.WaitLogAfter
	if after <= 0 {
		after = indexWaitLogAfter
	}
	say := time.After(after)
	waiting := func() {
		say = nil
		logging.FromContext(ctx).Info("library: a list waits for an index the manager's indexer has not built yet",
			"kind", kind, "index", ix, "after", after.String())
	}
	if c.query.Ready != nil {
		if ch := c.query.Ready(sch.GVK); ch != nil {
			for {
				select {
				case <-ch:
					c.query.ready.Store(kind, struct{}{})
					return nil
				case <-say:
					waiting()
				case <-ctx.Done():
					return fmt.Errorf("library: the %s index %s was not caught up: %w", kind, ix, ctx.Err())
				}
			}
		}
	}
	for {
		usable, err := c.store.IndexUsable(ctx, sch, ix)
		if err != nil {
			return err
		}
		if usable {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("library: the %s index %s was not built: %w", kind, ix, ctx.Err())
		case <-say:
			waiting()
		case <-time.After(indexWait):
		}
	}
}

// ReadBody reads one object as a reader of a cache gets it: its body and
// status, with no ownership records.
func (s *Store) ReadBody(ctx context.Context, sch *Schema, namespace, name string) (Raw, error) {
	r := Raw{Namespace: namespace, Name: name}
	err := s.db.QueryRowContext(ctx, `SELECT version, `+objectSQL("")+` FROM library.`+sch.Table+` WHERE namespace = $1 AND name = $2`,
		namespace, name).Scan(&r.Version, &r.Body)
	if errors.Is(err, sql.ErrNoRows) {
		return Raw{}, notFound(sch, name)
	}
	if err != nil {
		return Raw{}, fmt.Errorf("library: read %s %s/%s: %w", sch.GVK.Kind, namespace, name, err)
	}
	return r, nil
}

// ListKeys implements k8s.KeyLister: for a library kind on a queried
// client, the keys of the rows the options select, read from the rows'
// columns and the index tables with no body read (E5); an index requirement
// is answered by the table, which follows the rows by the feed, as an
// informer's index followed its watch. Any other kind's through its List.
func (c *ReadClient) ListKeys(ctx context.Context, list client.ObjectList, opts ...client.ListOption) ([]types.NamespacedName, error) {
	sch, lo, indexes, err := c.queriedList(ctx, list, opts...)
	if err != nil {
		return nil, err
	}
	if sch == nil {
		metas, err := c.metadataThroughList(ctx, list, opts...)
		if err != nil {
			return nil, err
		}
		keys := make([]types.NamespacedName, len(metas))
		for i := range metas {
			keys[i] = types.NamespacedName{Namespace: metas[i].Namespace, Name: metas[i].Name}
		}
		return keys, nil
	}
	return c.store.keysOf(ctx, sch, lo.Namespace, selection{labels: lo.LabelSelector, fields: lo.FieldSelector, indexes: indexes})
}

// ListMetadata implements k8s.MetadataLister: for a library kind on a
// queried client, the name, namespace, labels, uid and version of the rows
// the options select, with only each body's metadata read (E5).
func (c *ReadClient) ListMetadata(ctx context.Context, list client.ObjectList, opts ...client.ListOption) ([]metav1.PartialObjectMetadata, error) {
	sch, lo, indexes, err := c.queriedList(ctx, list, opts...)
	if err != nil {
		return nil, err
	}
	if sch == nil {
		return c.metadataThroughList(ctx, list, opts...)
	}
	return c.store.metadataOf(ctx, sch, lo.Namespace, selection{labels: lo.LabelSelector, fields: lo.FieldSelector, indexes: indexes})
}

// queriedList is a list's kind, when it is a library kind a queried client
// reads from the store (nil otherwise), its options and its index
// requirements, the indexes waited for.
func (c *ReadClient) queriedList(ctx context.Context, list client.ObjectList, opts ...client.ListOption) (*Schema, client.ListOptions, []indexReq, error) {
	lo := client.ListOptions{}
	lo.ApplyOptions(opts)
	sch := c.store.SchemaForList(c.Scheme(), list)
	if sch == nil || c.query == nil {
		return nil, lo, nil, nil
	}
	indexes, rest, err := c.indexed(sch, lo.FieldSelector)
	if err != nil {
		return nil, lo, nil, err
	}
	if err := c.awaitIndexes(ctx, sch, indexes); err != nil {
		return nil, lo, nil, err
	}
	lo.FieldSelector = rest
	return sch, lo, indexes, nil
}

// metadataThroughList is the metadata of a list through the client's List,
// the deep copy off.
func (c *ReadClient) metadataThroughList(ctx context.Context, list client.ObjectList, opts ...client.ListOption) ([]metav1.PartialObjectMetadata, error) {
	if err := c.List(ctx, list, append(slices.Clone(opts), client.UnsafeDisableDeepCopy)...); err != nil {
		return nil, err
	}
	var out []metav1.PartialObjectMetadata
	err := meta.EachListItem(list, func(o runtime.Object) error {
		m, err := meta.Accessor(o)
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

// metadataOf is the metadata of the rows a selection picks, read from each
// body's metadata alone: a selector the database cannot apply in full is
// refused, as a key read's is.
func (s *Store) metadataOf(ctx context.Context, sch *Schema, namespace string, sel selection) ([]metav1.PartialObjectMetadata, error) {
	q, args, err := sch.keysQuery(namespace, sel)
	if err != nil {
		return nil, err
	}
	q = strings.Replace(q, `SELECT namespace, name FROM`, `SELECT namespace, name, version, body->'metadata'->>'uid', body->'metadata'->'labels' FROM`, 1)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("library: metadata of %s: %w", sch.GVK.Kind, err)
	}
	defer func() { _ = rows.Close() }()
	tm := metav1.TypeMeta{APIVersion: sch.GVK.GroupVersion().String(), Kind: sch.GVK.Kind}
	var out []metav1.PartialObjectMetadata
	for rows.Next() {
		var (
			m       = metav1.PartialObjectMetadata{TypeMeta: tm}
			version int64
			uid     sql.NullString
			labels  []byte
		)
		if err := rows.Scan(&m.Namespace, &m.Name, &version, &uid, &labels); err != nil {
			return nil, fmt.Errorf("library: metadata of %s: %w", sch.GVK.Kind, err)
		}
		m.ResourceVersion = strconv.FormatInt(version, 10)
		m.UID = types.UID(uid.String)
		if len(labels) > 0 && string(labels) != "null" {
			if err := json.Unmarshal(labels, &m.Labels); err != nil {
				return nil, fmt.Errorf("library: the labels of %s %s/%s: %w", sch.GVK.Kind, m.Namespace, m.Name, err)
			}
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("library: metadata of %s: %w", sch.GVK.Kind, err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Namespace+"/"+out[i].Name < out[j].Namespace+"/"+out[j].Name })
	return out, nil
}
