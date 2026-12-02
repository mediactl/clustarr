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
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// A pass's list memo (the architect, 2026-12-02). On talos 41% of the
// settled manager's allocation was a remediation pass listing one series'
// Episodes again and again: the search stage's season facts, the grab and
// downloads stages' covered episodes, and the Episode's own pass (mapSeries,
// reconcileNormal) each read and decoded the same rows. Within a context
// WithListMemo made, a queried List of a library kind with the same options
// is answered from the first one's decode: a pass is one instant, as the
// pass reader already holds for a Get (app/remediation, passReader), and a
// change made meanwhile wakes the key again by its feed. Each caller gets
// its own items -- the list and every item struct are its own copy, while
// what an item holds beneath (maps, slices, pointers) is shared, so a
// caller never mutates what it read beneath an item, as the row cache's
// readers never did. Any write through the store in the context forgets
// what was read, and once done is called every List reads. A list of
// unstructured or metadata-only objects is never kept: their items are
// maps or carry them at the top.

type listMemoKey struct {
	typ                reflect.Type
	ns, labels, fields string
}

type listMemo struct {
	mu    sync.Mutex
	done  bool
	lists map[listMemoKey]reflect.Value
	// kept is each kept list's digest and the caller that listed it, while
	// CheckListMemos is on.
	kept map[listMemoKey]keptList
}

type keptList struct {
	kind, caller string
	digest       [sha256.Size]byte
}

// The memo's check (the architect, 2026-12-02): what a pass's lists share
// beneath their item structs must never be written. With CheckListMemos on
// (librarytest turns it on; production never does), the memo keeps each
// kept list's digest and compares it when the pass's lists are dropped -- a
// write through the store or the pass's end -- recording each that changed
// with the kind and the caller that listed it.
var (
	listMemoCheck      atomic.Bool
	listMemoViolations struct {
		mu    sync.Mutex
		found []string
	}
)

// CheckListMemos turns the memo's check on for the process.
func CheckListMemos() { listMemoCheck.Store(true) }

// ListMemoViolations is every kept list found changed since the last call,
// which it forgets.
func ListMemoViolations() []string {
	listMemoViolations.mu.Lock()
	defer listMemoViolations.mu.Unlock()
	found := listMemoViolations.found
	listMemoViolations.found = nil
	return found
}

// digestOf is v's JSON's digest.
func digestOf(v reflect.Value) [sha256.Size]byte {
	data, err := json.Marshal(v.Interface())
	if err != nil {
		return [sha256.Size]byte{}
	}
	return sha256.Sum256(data)
}

// listCaller is the first frame outside this package and controller-runtime:
// what listed.
func listCaller() string {
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)])
	for {
		f, more := frames.Next()
		if !strings.Contains(f.Function, "mediactl/clustarr/pkg/library.") && !strings.Contains(f.Function, "controller-runtime") {
			return fmt.Sprintf("%s (%s:%d)", f.Function, f.File, f.Line)
		}
		if !more {
			return "unknown"
		}
	}
}

// verify records each kept list whose digest moved; m.mu is held.
func (m *listMemo) verify() {
	for k, kl := range m.kept {
		if v, ok := m.lists[k]; ok && digestOf(v) != kl.digest {
			listMemoViolations.mu.Lock()
			listMemoViolations.found = append(listMemoViolations.found,
				fmt.Sprintf("a %s list kept for a pass was written beneath its items before the pass let it go; listed by %s", kl.kind, kl.caller))
			listMemoViolations.mu.Unlock()
		}
	}
	clear(m.kept)
}

type listMemoCtxKey struct{}

// WithListMemo returns a context whose library Lists are kept until done is
// called (a remediation pass's context).
func WithListMemo(ctx context.Context) (memoCtx context.Context, done func()) {
	m := &listMemo{lists: map[listMemoKey]reflect.Value{}}
	return context.WithValue(ctx, listMemoCtxKey{}, m), m.close
}

// ListMemoActive reports whether ctx keeps the library's lists: within a
// pass, before its done.
func ListMemoActive(ctx context.Context) bool {
	m := listMemoOf(ctx)
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.done
}

func listMemoOf(ctx context.Context) *listMemo {
	m, _ := ctx.Value(listMemoCtxKey{}).(*listMemo)
	return m
}

func (m *listMemo) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.verify()
	m.done, m.lists = true, nil
}

// forgetLists drops every list ctx's memo holds: a write through the store.
func forgetLists(ctx context.Context) {
	if m := listMemoOf(ctx); m != nil {
		m.mu.Lock()
		m.verify()
		clear(m.lists)
		m.mu.Unlock()
	}
}

// listMemoFor is ctx's memo and list's key in it, when the list may be kept:
// a typed list read whole (no limit, no continue).
func listMemoFor(ctx context.Context, list client.ObjectList, lo client.ListOptions) (*listMemo, listMemoKey, bool) {
	m := listMemoOf(ctx)
	if m == nil || lo.Limit > 0 || lo.Continue != "" {
		return nil, listMemoKey{}, false
	}
	switch list.(type) {
	case *unstructured.UnstructuredList, *metav1.PartialObjectMetadataList:
		return nil, listMemoKey{}, false
	}
	k := listMemoKey{typ: reflect.TypeOf(list), ns: lo.Namespace}
	if lo.LabelSelector != nil {
		k.labels = lo.LabelSelector.String()
	}
	if lo.FieldSelector != nil {
		k.fields = lo.FieldSelector.String()
	}
	return m, k, true
}

// get answers list from the memo, its own copy, when it holds k.
func (m *listMemo) get(kind string, k listMemoKey, list client.ObjectList) bool {
	m.mu.Lock()
	v, ok := m.lists[k]
	done := m.done
	m.mu.Unlock()
	if done {
		return false
	}
	if !ok {
		metrics.LibraryListMemoTotal.WithLabelValues(kind, "read").Inc()
		return false
	}
	dst := reflect.ValueOf(list).Elem()
	dst.Set(v)
	ownItems(dst)
	metrics.LibraryListMemoTotal.WithLabelValues(kind, "memo").Inc()
	return true
}

// put keeps a copy of list, a kind's, under k.
func (m *listMemo) put(kind string, k listMemoKey, list client.ObjectList) {
	src := reflect.ValueOf(list).Elem()
	v := reflect.New(src.Type()).Elem()
	v.Set(src)
	ownItems(v)
	var kl keptList
	check := listMemoCheck.Load()
	if check {
		kl = keptList{kind: kind, caller: listCaller(), digest: digestOf(v)}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.done {
		return
	}
	m.lists[k] = v
	if check {
		if m.kept == nil {
			m.kept = map[listMemoKey]keptList{}
		}
		m.kept[k] = kl
	}
}

// ownItems gives the list value v its own Items slice: a copy of each item
// struct.
func ownItems(v reflect.Value) {
	items := v.FieldByName("Items")
	if !items.IsValid() || items.Kind() != reflect.Slice || items.IsNil() {
		return
	}
	c := reflect.MakeSlice(items.Type(), items.Len(), items.Len())
	reflect.Copy(c, items)
	items.Set(c)
}
