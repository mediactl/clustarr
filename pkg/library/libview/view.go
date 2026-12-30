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

// Package libview is a process's in-memory view of the library kinds, fed
// by the store's change feeds: what the ui reads its pages from (the
// owner's ruling of 2026-12-02 that every library-kind informer goes).
//
// Each kind starts from one snapshot -- its rows and its head read in one
// repeatable-read transaction (Store.Snapshot) -- and then follows its feed
// from that head (libfeed.Follower, woken by the store's notifications and
// its poll); a follow that falls behind the feed's trim takes a new
// snapshot. The position is the view's alone, never recorded: a restart
// takes a snapshot again.
//
// Its rules (the architect, 2026-12-02):
//   - a change is in the view -- its object and its indexes -- before a
//     change hook runs, so a reader woken by one reads it;
//   - an object never changes in place: a change swaps in a newly decoded
//     object, so one already handed out stays as it was, and a reader
//     iterating shared objects (UnsafeDisableDeepCopy) sees each whole;
//   - an object is replaced only by a higher version, so a snapshot, a
//     feed window and a write this process made (Wrote) can overlap;
//   - a feed window, or a snapshot, runs the hooks once.
package libview

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// Index is a field a List may match on: an index of one kind, kept in
// memory with the view's objects.
type Index struct {
	Object  client.Object
	Field   string
	Extract client.IndexerFunc
}

// Options configure a View.
type Options struct {
	Store  *library.Store
	Scheme *runtime.Scheme
	// Indexes are the fields a List may match on.
	Indexes []Index
	// Consumer names the view's followers in the feed's metrics and logs;
	// empty is "view".
	Consumer string
	// Poll is each follower's fallback read; zero is the store's default.
	Poll time.Duration
	// Retry is how long a failed snapshot waits before the next; zero is
	// 5 s. A lazy store's first snapshot waits so for the database.
	Retry time.Duration
}

// View holds every library kind of its store in memory.
type View struct {
	o     Options
	kinds map[schema.GroupVersionKind]*kind

	hooksMu sync.Mutex
	hooks   []func()
}

// held is one object and the version it was read at.
type held struct {
	obj     client.Object
	version int64
}

// kind is one kind's objects and indexes.
type kind struct {
	sch     *library.Schema
	gvk     schema.GroupVersionKind
	extract map[string]client.IndexerFunc

	mu     sync.RWMutex
	objs   map[types.NamespacedName]held
	ix     map[string]map[string]map[types.NamespacedName]struct{} // field, value, keys
	synced chan struct{}                                           // closed at the first snapshot
	once   sync.Once
}

// New is a view of every kind o.Store holds.
func New(o Options) (*View, error) {
	if o.Store == nil || o.Scheme == nil {
		return nil, fmt.Errorf("libview: a view needs a store and a scheme")
	}
	if o.Consumer == "" {
		o.Consumer = "view"
	}
	if o.Retry <= 0 {
		o.Retry = 5 * time.Second
	}
	v := &View{o: o, kinds: map[schema.GroupVersionKind]*kind{}}
	for _, sch := range o.Store.Schemas().Sorted() {
		v.kinds[sch.GVK] = &kind{
			sch: sch, gvk: sch.GVK, extract: map[string]client.IndexerFunc{}, synced: make(chan struct{}),
			objs: map[types.NamespacedName]held{}, ix: map[string]map[string]map[types.NamespacedName]struct{}{},
		}
	}
	for _, ix := range o.Indexes {
		gvk, err := apiutil.GVKForObject(ix.Object, o.Scheme)
		if err != nil {
			return nil, fmt.Errorf("libview: index %s: %w", ix.Field, err)
		}
		k, ok := v.kinds[gvk]
		if !ok {
			return nil, fmt.Errorf("libview: index %s: %s is no library kind", ix.Field, gvk.Kind)
		}
		k.extract[ix.Field] = ix.Extract
	}
	return v, nil
}

// OnChange adds fn to the hooks a change runs, after the view holds it.
func (v *View) OnChange(fn func()) {
	v.hooksMu.Lock()
	v.hooks = append(v.hooks, fn)
	v.hooksMu.Unlock()
}

func (v *View) changed() {
	v.hooksMu.Lock()
	hooks := slices.Clone(v.hooks)
	v.hooksMu.Unlock()
	for _, fn := range hooks {
		fn()
	}
}

// Run holds every kind until ctx ends: a snapshot, then its feed.
func (v *View) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	for _, k := range v.kinds {
		wg.Go(func() { v.follow(ctx, k) })
	}
	wg.Wait()
	return nil
}

// follow takes k's first snapshot, retrying until the store answers, and
// follows its feed from the snapshot's head; a follow behind the trim takes
// a new one.
func (v *View) follow(ctx context.Context, k *kind) {
	log := logging.FromContext(ctx).With("kind", k.gvk.Kind)
	var head int64
	for {
		var err error
		if head, err = v.snapshot(ctx, k); err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		log.Warn("libview: a kind's snapshot failed; trying again", "err", err, "retryIn", v.o.Retry)
		select {
		case <-ctx.Done():
			return
		case <-time.After(v.o.Retry):
		}
	}
	f := &libfeed.Follower{
		Store: v.o.Store, Schema: k.sch, Consumer: v.o.Consumer, Poll: v.o.Poll,
		Handle: func(_ context.Context, changes []library.Change, _ int64) error {
			if v.apply(k, changes) {
				v.changed()
			}
			return nil
		},
		Expired: func(ctx context.Context) (int64, error) { return v.snapshot(ctx, k) },
	}
	f.Run(ctx, head)
}

// snapshot reads one snapshot of k's rows into the view in place, and
// answers the head it was read at: each row replaces the held object only
// when it is newer, so an unchanged object is never decoded twice into the
// view, and a key the snapshot does not hold is dropped once it is read --
// unless a write this process made since (Wrote) is newer than the head. A
// re-list after the feed's trim therefore never holds two copies of the
// kind (the architect, 2026-12-02: at 248 MB a doubled view would OOM the
// ui), only the old map and the row being read.
func (v *View) snapshot(ctx context.Context, k *kind) (int64, error) {
	seen := map[types.NamespacedName]struct{}{}
	head, err := v.o.Store.Snapshot(ctx, k.sch, "", func(raw library.Raw) error {
		key := types.NamespacedName{Namespace: raw.Namespace, Name: raw.Name}
		seen[key] = struct{}{}
		k.mu.RLock()
		h, had := k.objs[key]
		k.mu.RUnlock()
		if had && h.version >= raw.Version {
			return nil // held already, or newer
		}
		obj, err := v.decode(k, raw)
		if err != nil {
			return err
		}
		k.mu.Lock()
		if h, had := k.objs[key]; !had || h.version < raw.Version {
			if had {
				k.unindex(key, h.obj)
			}
			k.objs[key] = held{obj: obj, version: raw.Version}
			k.index(key, obj)
		}
		k.mu.Unlock()
		return nil
	})
	if err != nil {
		return 0, err
	}
	k.mu.Lock()
	for key, h := range k.objs {
		if _, ok := seen[key]; !ok && h.version <= head {
			k.unindex(key, h.obj)
			delete(k.objs, key)
		}
	}
	k.mu.Unlock()
	k.once.Do(func() { close(k.synced) })
	v.changed()
	return head, nil
}

// apply applies one feed window to k, and says whether it changed it.
func (v *View) apply(k *kind, changes []library.Change) bool {
	type decoded struct {
		key     types.NamespacedName
		obj     client.Object // nil: a delete
		version int64
	}
	// Decoded before the lock: a reader waits for the swap, never the
	// decode.
	out := make([]decoded, 0, len(changes))
	for _, c := range changes {
		d := decoded{key: types.NamespacedName{Namespace: c.Namespace, Name: c.Name}, version: c.Version}
		if c.Op != 'D' {
			obj, err := v.decode(k, c.Raw)
			if err != nil {
				continue // a row the scheme cannot read: the next snapshot says so
			}
			d.obj = obj
		}
		out = append(out, d)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	changed := false
	for _, d := range out {
		h, ok := k.objs[d.key]
		if ok && h.version >= d.version {
			continue // already newer (a write this process made, Wrote)
		}
		if ok {
			k.unindex(d.key, h.obj)
		}
		if d.obj == nil {
			if ok {
				delete(k.objs, d.key)
				changed = true
			}
			continue
		}
		k.objs[d.key] = held{obj: d.obj, version: d.version}
		k.index(d.key, d.obj)
		changed = true
	}
	return changed
}

// Wrote puts obj, which this process has just written (its answer), in the
// view at once, so a page the person reloads shows their own write before
// the feed brings it. A copy is held, with no ownership records; an older
// version than the view's is dropped.
func (v *View) Wrote(obj client.Object) {
	gvk, err := apiutil.GVKForObject(obj, v.o.Scheme)
	if err != nil {
		return
	}
	k, ok := v.kinds[gvk]
	if !ok {
		return
	}
	version, err := strconv.ParseInt(obj.GetResourceVersion(), 10, 64)
	if err != nil {
		return
	}
	cp, ok := obj.DeepCopyObject().(client.Object)
	if !ok {
		return
	}
	cp.SetManagedFields(nil)
	key := client.ObjectKeyFromObject(cp)
	k.mu.Lock()
	h, had := k.objs[key]
	if had && h.version >= version {
		k.mu.Unlock()
		return
	}
	if had {
		k.unindex(key, h.obj)
	}
	k.objs[key] = held{obj: cp, version: version}
	k.index(key, cp)
	k.mu.Unlock()
	v.changed()
}

func (v *View) decode(k *kind, raw library.Raw) (client.Object, error) {
	o, err := v.o.Scheme.New(k.gvk)
	if err != nil {
		return nil, fmt.Errorf("libview: %w", err)
	}
	obj, ok := o.(client.Object)
	if !ok {
		return nil, fmt.Errorf("libview: %s is not an object", k.gvk.Kind)
	}
	if err := library.Decode(raw, obj); err != nil {
		return nil, err
	}
	obj.GetObjectKind().SetGroupVersionKind(k.gvk)
	return obj, nil
}

func (k *kind) index(key types.NamespacedName, obj client.Object) {
	for field, fn := range k.extract {
		for _, value := range fn(obj) {
			byValue := k.ix[field]
			if byValue == nil {
				byValue = map[string]map[types.NamespacedName]struct{}{}
				k.ix[field] = byValue
			}
			keys := byValue[value]
			if keys == nil {
				keys = map[types.NamespacedName]struct{}{}
				byValue[value] = keys
			}
			keys[key] = struct{}{}
		}
	}
}

func (k *kind) unindex(key types.NamespacedName, obj client.Object) {
	for field, fn := range k.extract {
		for _, value := range fn(obj) {
			if keys := k.ix[field][value]; keys != nil {
				delete(keys, key)
				if len(keys) == 0 {
					delete(k.ix[field], value)
				}
			}
		}
	}
}

// Holds says obj (an object or a list) is of a kind the view holds.
func (v *View) Holds(obj runtime.Object) bool {
	_, ok := v.kindOf(obj)
	return ok
}

func (v *View) kindOf(obj runtime.Object) (*kind, bool) {
	gvk, err := apiutil.GVKForObject(obj, v.o.Scheme)
	if err != nil {
		return nil, false
	}
	gvk.Kind = strings.TrimSuffix(gvk.Kind, "List")
	k, ok := v.kinds[gvk]
	return k, ok
}

// HasSynced says every kind holds its first snapshot.
func (v *View) HasSynced() bool {
	for _, k := range v.kinds {
		select {
		case <-k.synced:
		default:
			return false
		}
	}
	return true
}

// WaitForSync waits until every kind holds its first snapshot, false when
// ctx ends first.
func (v *View) WaitForSync(ctx context.Context) bool {
	for _, k := range v.kinds {
		select {
		case <-k.synced:
		case <-ctx.Done():
			return false
		}
	}
	return true
}

// Get reads one object of a held kind, as a copy unless the options say
// client.UnsafeDisableDeepCopy; it waits for the kind's first snapshot.
func (v *View) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	k, ok := v.kindOf(obj)
	if !ok {
		return fmt.Errorf("libview: %T is no library kind", obj)
	}
	if err := k.wait(ctx); err != nil {
		return err
	}
	k.mu.RLock()
	h, found := k.objs[key]
	k.mu.RUnlock()
	if !found {
		return apierrors.NewNotFound(schema.GroupResource{Group: k.gvk.Group, Resource: k.sch.Resource}, key.Name)
	}
	src := h.obj
	if !unsafeGet(opts) {
		src = src.DeepCopyObject().(client.Object)
	}
	out := reflect.ValueOf(obj)
	in := reflect.ValueOf(src)
	if out.Type() != in.Type() {
		return fmt.Errorf("libview: %s read into %T", k.gvk.Kind, obj)
	}
	out.Elem().Set(in.Elem())
	return nil
}

// List lists a held kind: in a namespace, by labels, and by fields that are
// indexes (Options.Indexes) or the object's name and namespace; any other
// field is refused, as the cache refused it. The objects are copies unless
// the options say client.UnsafeDisableDeepCopy; it waits for the kind's
// first snapshot.
func (v *View) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	k, ok := v.kindOf(list)
	if !ok {
		return fmt.Errorf("libview: %T is no list of a library kind", list)
	}
	if err := k.wait(ctx); err != nil {
		return err
	}
	lo := client.ListOptions{}
	lo.ApplyOptions(opts)
	var reqs []fields.Requirement
	if lo.FieldSelector != nil {
		reqs = lo.FieldSelector.Requirements()
		for _, r := range reqs {
			if r.Operator != selection.Equals && r.Operator != selection.DoubleEquals {
				return fmt.Errorf("libview: %s: field %s %s: only equality is answered", k.gvk.Kind, r.Field, r.Operator)
			}
			if _, ok := k.extract[r.Field]; !ok && r.Field != "metadata.name" && r.Field != "metadata.namespace" {
				return fmt.Errorf("libview: %s: no index with name %s", k.gvk.Kind, r.Field)
			}
		}
	}
	k.mu.RLock()
	var keys []types.NamespacedName
	if r, ok := firstIndexed(k, reqs); ok {
		for key := range k.ix[r.Field][r.Value] {
			keys = append(keys, key)
		}
	} else {
		keys = make([]types.NamespacedName, 0, len(k.objs))
		for key := range k.objs {
			keys = append(keys, key)
		}
	}
	objs := make([]client.Object, 0, len(keys))
	for _, key := range keys {
		if lo.Namespace != "" && key.Namespace != lo.Namespace {
			continue
		}
		h, found := k.objs[key]
		if !found || !matches(k, h.obj, reqs, lo) {
			continue
		}
		objs = append(objs, h.obj)
	}
	k.mu.RUnlock()
	slices.SortFunc(objs, func(a, b client.Object) int {
		if c := strings.Compare(a.GetNamespace(), b.GetNamespace()); c != 0 {
			return c
		}
		return strings.Compare(a.GetName(), b.GetName())
	})
	if lo.Limit > 0 && int64(len(objs)) > lo.Limit {
		objs = objs[:lo.Limit]
	}
	unsafe := lo.UnsafeDisableDeepCopy != nil && *lo.UnsafeDisableDeepCopy
	items := make([]runtime.Object, len(objs))
	for i, o := range objs {
		if unsafe {
			items[i] = o
		} else {
			items[i] = o.DeepCopyObject()
		}
	}
	if err := meta.SetList(list, items); err != nil {
		return fmt.Errorf("libview: %w", err)
	}
	return nil
}

// firstIndexed is the first requirement that is an index.
func firstIndexed(k *kind, reqs []fields.Requirement) (fields.Requirement, bool) {
	for _, r := range reqs {
		if _, ok := k.extract[r.Field]; ok {
			return r, true
		}
	}
	return fields.Requirement{}, false
}

// matches says obj passes every field requirement and the labels.
func matches(k *kind, obj client.Object, reqs []fields.Requirement, lo client.ListOptions) bool {
	if lo.LabelSelector != nil && !lo.LabelSelector.Matches(labels.Set(obj.GetLabels())) {
		return false
	}
	for _, r := range reqs {
		switch r.Field {
		case "metadata.name":
			if obj.GetName() != r.Value {
				return false
			}
		case "metadata.namespace":
			if obj.GetNamespace() != r.Value {
				return false
			}
		default:
			if !slices.Contains(k.extract[r.Field](obj), r.Value) {
				return false
			}
		}
	}
	return true
}

func (k *kind) wait(ctx context.Context) error {
	select {
	case <-k.synced:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("libview: %s not read yet: %w", k.gvk.Kind, ctx.Err())
	}
}

func unsafeGet(opts []client.GetOption) bool {
	o := client.GetOptions{}
	o.ApplyOptions(opts)
	return o.UnsafeDisableDeepCopy != nil && *o.UnsafeDisableDeepCopy
}
