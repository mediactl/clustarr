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

package remediation

import (
	"context"
	"io"
	"reflect"
	"sync"

	"github.com/mediactl/clustarr/pkg/k8s"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	k8sevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/events"
)

// A complete record of what a pass wrote (the resumable-reconcile design
// §9, "the judge's blind spot"; the architect's ruling of 2026-11-28). The
// record a start's comparison holds a pass to was told of the status
// applies that moved a version and of the stages' and planners' effects,
// and of nothing a kind's own code does: a task it publishes, a child it
// creates, an Event it emits. A kind awaiting its document published its
// refresh task on every pass and the record said the pass wrote nothing.
//
// So the handles a kind is given note their writes themselves, in the
// record of the pass whose context they are called with: the client, the
// bus with its buckets and object stores, the event recorder. A noted
// write leaves the process; nothing here is a judgement of whether it was
// needed. A handle used outside a pass notes nothing.

// NotedClient is c with every write noted in the record of the pass that
// makes it. A create or a delete is a write. An update, a patch or an
// apply is one when it moved the object's version: the version before is
// the object's own where the call carries it, else the cache's, and an
// object whose version cannot be told before counts as written.
func NotedClient(c client.Client) client.Client { return &notedClient{Client: c} }

type notedClient struct{ client.Client }

func (n *notedClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	err := n.Client.Create(ctx, obj, opts...)
	if err == nil {
		notePassWrote(ctx, "create")
	}
	return err
}

func (n *notedClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	err := n.Client.Delete(ctx, obj, opts...)
	if err == nil {
		notePassWrote(ctx, "delete")
	}
	return err
}

func (n *notedClient) DeleteAllOf(ctx context.Context, obj client.Object, opts ...client.DeleteAllOfOption) error {
	err := n.Client.DeleteAllOf(ctx, obj, opts...)
	if err == nil {
		notePassWrote(ctx, "delete")
	}
	return err
}

func (n *notedClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	before := obj.GetResourceVersion()
	err := n.Client.Update(ctx, obj, opts...)
	n.moved(ctx, err, before, obj.GetResourceVersion(), "update")
	return err
}

func (n *notedClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	before := obj.GetResourceVersion()
	err := n.Client.Patch(ctx, obj, patch, opts...)
	n.moved(ctx, err, before, obj.GetResourceVersion(), "patch")
	return err
}

func (n *notedClient) Apply(ctx context.Context, ac runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
	before := n.versionBefore(ctx, ac)
	err := n.Client.Apply(ctx, ac, opts...)
	n.moved(ctx, err, before, appliedVersion(ac), "apply")
	return err
}

func (n *notedClient) Status() client.SubResourceWriter {
	return &notedSubResource{SubResourceWriter: n.Client.Status(), c: n}
}

func (n *notedClient) SubResource(name string) client.SubResourceClient {
	sub := n.Client.SubResource(name)
	return &notedSubResourceClient{SubResourceClient: sub, w: &notedSubResource{SubResourceWriter: sub, c: n}}
}

// moved notes a write that succeeded and left the object at another
// version than before, or whose version before is unknown.
func (n *notedClient) moved(ctx context.Context, err error, before, after, by string) {
	if err == nil && (before == "" || before != after) {
		notePassWrote(ctx, by)
	}
}

// versionBefore is the version of the object ac names, before ac is
// applied: the one ac carries, else the cache's; "" when neither tells.
func (n *notedClient) versionBefore(ctx context.Context, ac runtime.ApplyConfiguration) string {
	u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(ac)
	if err != nil {
		return ""
	}
	md, _ := u["metadata"].(map[string]any)
	if rv, _ := md["resourceVersion"].(string); rv != "" {
		return rv
	}
	apiVersion, _ := u["apiVersion"].(string)
	kind, _ := u["kind"].(string)
	name, _ := md["name"].(string)
	namespace, _ := md["namespace"].(string)
	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil || kind == "" || name == "" {
		return ""
	}
	o, err := n.Scheme().New(gv.WithKind(kind))
	if err != nil {
		return ""
	}
	obj, ok := o.(client.Object)
	if !ok {
		return ""
	}
	if err := n.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, obj); err != nil {
		return ""
	}
	return obj.GetResourceVersion()
}

// appliedVersion is the version the apiserver's answer left in ac.
func appliedVersion(ac runtime.ApplyConfiguration) string {
	u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(ac)
	if err != nil {
		return ""
	}
	md, _ := u["metadata"].(map[string]any)
	rv, _ := md["resourceVersion"].(string)
	return rv
}

type notedSubResource struct {
	client.SubResourceWriter
	c *notedClient
}

func (s *notedSubResource) Create(ctx context.Context, obj client.Object, sub client.Object, opts ...client.SubResourceCreateOption) error {
	err := s.SubResourceWriter.Create(ctx, obj, sub, opts...)
	if err == nil {
		notePassWrote(ctx, "create")
	}
	return err
}

func (s *notedSubResource) Update(ctx context.Context, obj client.Object, opts ...client.SubResourceUpdateOption) error {
	before := obj.GetResourceVersion()
	err := s.SubResourceWriter.Update(ctx, obj, opts...)
	s.c.moved(ctx, err, before, obj.GetResourceVersion(), "update")
	return err
}

func (s *notedSubResource) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
	before := obj.GetResourceVersion()
	err := s.SubResourceWriter.Patch(ctx, obj, patch, opts...)
	s.c.moved(ctx, err, before, obj.GetResourceVersion(), "patch")
	return err
}

func (s *notedSubResource) Apply(ctx context.Context, ac runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
	before := s.c.versionBefore(ctx, ac)
	err := s.SubResourceWriter.Apply(ctx, ac, opts...)
	s.c.moved(ctx, err, before, appliedVersion(ac), statusApplyWriter(opts))
	return err
}

// writerChildProvider is a pass's write of its children's provider fields:
// a status apply under catalog-series (an Episode's title, air date, ...)
// or catalog-fanout (an Issue's), which write nothing else.
const writerChildProvider = "child-provider"

// statusApplyWriter names a status apply in the pass's record: a child's
// provider fields by their field manager, any other "apply".
func statusApplyWriter(opts []client.SubResourceApplyOption) string {
	var o client.SubResourceApplyOptions
	o.ApplyOpts(opts)
	switch k8s.FieldManager(o.FieldManager) {
	case k8s.ManagerCatalogSeries, k8s.ManagerCatalogFanout:
		return writerChildProvider
	}
	return "apply"
}

type notedSubResourceClient struct {
	client.SubResourceClient
	w *notedSubResource
}

func (s *notedSubResourceClient) Create(ctx context.Context, obj client.Object, sub client.Object, opts ...client.SubResourceCreateOption) error {
	return s.w.Create(ctx, obj, sub, opts...)
}

func (s *notedSubResourceClient) Update(ctx context.Context, obj client.Object, opts ...client.SubResourceUpdateOption) error {
	return s.w.Update(ctx, obj, opts...)
}

func (s *notedSubResourceClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
	return s.w.Patch(ctx, obj, patch, opts...)
}

func (s *notedSubResourceClient) Apply(ctx context.Context, ac runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
	return s.w.Apply(ctx, ac, opts...)
}

// NotedBus is b with every publish, every write of a bucket and every
// write of an object store noted in the record of the pass that makes it.
func NotedBus(b events.Bus) events.Bus { return &notedBus{Bus: b} }

type notedBus struct{ events.Bus }

func (n *notedBus) Publish(ctx context.Context, subject string, e *events.Envelope, opts ...events.PublishOption) (events.Receipt, error) {
	r, err := n.Bus.Publish(ctx, subject, e, opts...)
	if err == nil {
		notePassWrote(ctx, "publish")
	}
	return r, err
}

func (n *notedBus) KV(bucket string) events.KV { return &notedKV{KV: n.Bus.KV(bucket)} }

func (n *notedBus) ObjectStore(bucket string) events.ObjectStore {
	return &notedObjects{ObjectStore: n.Bus.ObjectStore(bucket)}
}

type notedKV struct{ events.KV }

func (k *notedKV) Create(ctx context.Context, key string, val []byte, opts ...events.KVOption) (uint64, error) {
	rev, err := k.KV.Create(ctx, key, val, opts...)
	if err == nil {
		notePassWrote(ctx, "record")
	}
	return rev, err
}

func (k *notedKV) Update(ctx context.Context, key string, val []byte, rev uint64) (uint64, error) {
	out, err := k.KV.Update(ctx, key, val, rev)
	if err == nil {
		notePassWrote(ctx, "record")
	}
	return out, err
}

func (k *notedKV) Put(ctx context.Context, key string, val []byte) (uint64, error) {
	rev, err := k.KV.Put(ctx, key, val)
	if err == nil {
		notePassWrote(ctx, "record")
	}
	return rev, err
}

func (k *notedKV) Delete(ctx context.Context, key string) error {
	err := k.KV.Delete(ctx, key)
	if err == nil {
		notePassWrote(ctx, "record")
	}
	return err
}

func (k *notedKV) DeleteRevision(ctx context.Context, key string, rev uint64) error {
	err := k.KV.DeleteRevision(ctx, key, rev)
	if err == nil {
		notePassWrote(ctx, "record")
	}
	return err
}

type notedObjects struct{ events.ObjectStore }

func (o *notedObjects) Put(ctx context.Context, name string, r io.Reader, meta events.ObjectMeta) (events.ObjectInfo, error) {
	info, err := o.ObjectStore.Put(ctx, name, r, meta)
	if err == nil {
		notePassWrote(ctx, "object")
	}
	return info, err
}

func (o *notedObjects) SetMeta(ctx context.Context, name string, meta events.ObjectMeta) error {
	err := o.ObjectStore.SetMeta(ctx, name, meta)
	if err == nil {
		notePassWrote(ctx, "object")
	}
	return err
}

func (o *notedObjects) Delete(ctx context.Context, name string) error {
	err := o.ObjectStore.Delete(ctx, name)
	if err == nil {
		notePassWrote(ctx, "object")
	}
	return err
}

// EventNotes counts the Events recorded about each object. A recorder has
// no context to say which pass it is called from, so an Event is laid to
// the pass by the object it is about: an item's passes do not overlap, and
// the loop reads the count as a pass of the item begins and ends.
type EventNotes struct {
	mu sync.Mutex
	n  map[types.UID]uint64
}

// NewEventNotes is an empty count.
func NewEventNotes() *EventNotes { return &EventNotes{n: map[types.UID]uint64{}} }

// Recorder is r with each Event it records counted against the object the
// Event is about.
func (e *EventNotes) Recorder(r k8sevents.EventRecorder) k8sevents.EventRecorder {
	if e == nil || r == nil {
		return r
	}
	return &notedRecorder{EventRecorder: r, notes: e}
}

// of is how many Events have been recorded about uid.
func (e *EventNotes) of(uid types.UID) uint64 {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.n[uid]
}

type notedRecorder struct {
	k8sevents.EventRecorder
	notes *EventNotes
}

func (r *notedRecorder) Eventf(regarding runtime.Object, related runtime.Object, eventtype, reason, action, note string, args ...any) {
	if o, ok := regarding.(client.Object); ok && !reflect.ValueOf(o).IsNil() {
		r.notes.mu.Lock()
		r.notes.n[o.GetUID()]++
		r.notes.mu.Unlock()
	}
	r.EventRecorder.Eventf(regarding, related, eventtype, reason, action, note, args...)
}

// Noted reports whether h is a client, a bus or an event recorder that
// notes its writes in the pass's record.
func Noted(h any) bool {
	switch h.(type) {
	case *notedClient, *notedBus, *notedRecorder:
		return true
	}
	return false
}
