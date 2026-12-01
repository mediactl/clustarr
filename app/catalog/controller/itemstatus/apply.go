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

// Package itemstatus is the remediation loop's one item status write (loop
// spec §3.12, applyItemStatus): the status of any of the eight item kinds --
// a Movie's, Episode's, Album's, Book's, Audiobook's or Issue's, and the
// grab owners Series' and Comic's -- under catalog, preconditioned on the
// object the reconcile planned from. It lives apart from rollup, which the
// catalog agent links, so a catalog write is reachable from the manager
// alone (split spec §5.15, TestEveryFieldManagerHasItsHome).
package itemstatus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/mediactl/clustarr/app/catalog/controller/itempass"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// ConflictRequeue is how soon an item whose apply met a newer object is
// reconciled again (loop spec §3.12).
const ConflictRequeue = time.Second

// Apply applies ac -- the item's complete status, from its one renderer --
// under k8s.ManagerCatalog with item's resourceVersion as a precondition:
// k8s.PatchStatusCAS's single attempt over the planned view, without the
// read, since the view is item itself. conflicted reports that the
// apiserver holds a newer object (catalog-grab, catalog-metadata or
// catalog-series wrote since the cache read), so the caller requeues in
// ConflictRequeue and plans again from the newer cache instead of rolling
// that write back with an apply seeded from a stale read.
//
// An item apply is never skipped on a comparison with the cached item: the
// loop does not own the whole item status, and the cache strips
// managedFields. It is kept back in the one case that needs neither -- the
// pass remembers (itempass.Applies) that this same declaration is what left
// the item at the resourceVersion it is read at, so nothing has written
// since and the apply would change nothing.
//
// When it lands inside a staged pass (itempass.From(ctx) non-nil) it reports
// the applied object's resourceVersion to the pass, which chains the other
// managers' sets on it (ADR-0019 §7.0); a kept apply reports item's own.
func Apply[A k8s.CASApplyConfiguration[A]](ctx context.Context, c client.Client, item client.Object, ac A) (conflicted bool, err error) {
	p := itempass.From(ctx)
	// Digested before the precondition is set and before the apiserver's
	// answer is decoded into ac: the declaration alone.
	digest, remembered := declaration(p, item, ac)
	if remembered && p.Applies.Unchanged(item.GetUID(), item.GetResourceVersion(), digest) {
		p.Kept(item.GetResourceVersion())
		countApply(item, k8s.ManagerCatalog, applyKept)
		return false, nil
	}
	applied, err := k8s.PatchStatus(ctx, c, k8s.ManagerCatalog, ac.WithResourceVersion(item.GetResourceVersion()))
	if err != nil {
		if apierrors.IsConflict(err) {
			countApply(item, k8s.ManagerCatalog, applyConflict)
			return true, nil
		}
		return false, err
	}
	rv := resourceVersionOf(applied)
	// An apply that changes nothing leaves the version where it was, in the
	// apiserver and in the library store alike: sent, merged, and no write.
	if rv != "" && rv == item.GetResourceVersion() {
		countApply(item, k8s.ManagerCatalog, applyUnchanged)
	} else {
		countApply(item, k8s.ManagerCatalog, applyWritten)
		p.MarkWrote()
		p.MarkMoved(MovedFields(item, typedLike(item, applied)))
	}
	if remembered && rv != "" {
		p.Applies.Applied(item.GetUID(), rv, digest)
	}
	if p != nil {
		p.Landed(rv)
	}
	return false, nil
}

// declaration is the digest of ac as it will be sent, less its precondition,
// and whether the pass remembers applies at all: not outside a staged pass,
// without a memory, or for an item with no uid or resourceVersion to know it
// by.
func declaration(p *itempass.Pass, item client.Object, ac any) (digest [sha256.Size]byte, remembered bool) {
	if p == nil || p.Applies == nil || item.GetUID() == "" || item.GetResourceVersion() == "" {
		return digest, false
	}
	b, err := json.Marshal(ac)
	if err != nil {
		return digest, false
	}
	return sha256.Sum256(b), true
}

// resourceVersionOf reads metadata.resourceVersion off an apply
// configuration the apiserver's answer was decoded into; the generated
// configurations have a setter and no getter.
func resourceVersionOf(ac any) string {
	b, err := json.Marshal(ac)
	if err != nil {
		return ""
	}
	var m struct {
		Metadata struct {
			ResourceVersion string `json:"resourceVersion"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return ""
	}
	return m.Metadata.ResourceVersion
}

// ApplySet applies one other manager's complete set on item (ruling R5):
// an unstructured status of exactly s.Fields under s.Manager, with rv -- the
// previous apply's resourceVersion in this pass -- as a precondition, so the
// pass's applies chain (ADR-0019 §7.0). A field mapped to nil is omitted,
// which releases it if the manager owned it. conflicted reports a newer
// object; the caller ends the pass and re-renders every set next time.
func ApplySet(ctx context.Context, c client.Client, item client.Object, rv string, s itempass.Set) (newRV string, conflicted bool, err error) {
	gvk, err := apiutil.GVKForObject(item, c.Scheme())
	if err != nil {
		return "", false, err
	}
	status := map[string]any{}
	for name, v := range s.Fields {
		if v == nil {
			continue
		}
		jv, err := jsonValue(v)
		if err != nil {
			return "", false, fmt.Errorf("itemstatus: field %s: %w", name, err)
		}
		if jv == nil {
			continue
		}
		status[name] = jv
	}
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gvk.GroupVersion().String(),
		"kind":       gvk.Kind,
		"metadata": map[string]any{
			"name":      item.GetName(),
			"namespace": item.GetNamespace(),
		},
		"status": status,
	}}
	if rv != "" {
		u.SetResourceVersion(rv)
	}
	applied, err := k8s.PatchStatusUnstructured(ctx, c, s.Manager, u)
	if err != nil {
		if apierrors.IsConflict(err) {
			countApply(item, s.Manager, applyConflict)
			return "", true, nil
		}
		return "", false, err
	}
	// rv is the version this set was applied on: the same one back is a
	// set sent, merged and not written.
	if rv != "" && applied.GetResourceVersion() == rv {
		countApply(item, s.Manager, applyUnchanged)
	} else {
		countApply(item, s.Manager, applyWritten)
	}
	return applied.GetResourceVersion(), false, nil
}

// SetEqual reports whether the cached item already holds s at exactly its
// own paths: each named field's value, compared after a JSON round trip so a
// typed value and its map form compare equal; absent equals nil. A
// manager-scoped set is fully known, so equal means the apply would change
// nothing (ADR-0019 §7.0) -- the cache strips managedFields, so ownership is
// not compared, and a manager that does not yet own an equal value gains it
// on its next unequal apply.
func SetEqual(item client.Object, s itempass.Set) bool {
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(item)
	if err != nil {
		return false
	}
	status, _ := obj["status"].(map[string]any)
	for name, want := range s.Fields {
		var have any
		if status != nil {
			have = status[name]
		}
		hv, err := jsonValue(have)
		if err != nil {
			return false
		}
		wv, err := jsonValue(want)
		if err != nil {
			return false
		}
		if !equality.Semantic.DeepEqual(hv, wv) {
			return false
		}
	}
	return true
}

// SetMoved is the names of s's fields that differ from item's stored status,
// by SetEqual's reading; sorted. A set that moves none is SetEqual.
func SetMoved(item client.Object, s itempass.Set) []string {
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(item)
	if err != nil {
		return nil
	}
	status, _ := obj["status"].(map[string]any)
	var out []string
	for name, want := range s.Fields {
		var have any
		if status != nil {
			have = status[name]
		}
		hv, herr := jsonValue(have)
		wv, werr := jsonValue(want)
		if herr != nil || werr != nil || !equality.Semantic.DeepEqual(hv, wv) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// jsonValue is v as encoding/json decodes it into an interface: maps,
// slices, strings, float64s and booleans. A nil, an empty string, an empty
// list or an empty object reads as nil, since an omitempty field the
// apiserver dropped is absent.
func jsonValue(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	switch t := out.(type) {
	case nil:
		return nil, nil
	case string:
		if t == "" {
			return nil, nil
		}
	case []any:
		if len(t) == 0 {
			return nil, nil
		}
	case map[string]any:
		if len(t) == 0 {
			return nil, nil
		}
	}
	return out, nil
}

// Requeue is what a reconcile returns after an Apply that did not fail:
// ConflictRequeue after a conflict, nothing otherwise.
func Requeue(conflicted bool) reconcile.Result {
	if conflicted {
		return reconcile.Result{RequeueAfter: ConflictRequeue}
	}
	return reconcile.Result{}
}

// The results of an item's catalog apply, clustarr_item_applies_total's
// result label.
const (
	applyKept      = "kept"
	applyUnchanged = "unchanged"
	applyWritten   = "written"
	applyConflict  = "conflict"
)

// countApply counts one status apply of item under manager by what became
// of it.
func countApply(item client.Object, manager k8s.FieldManager, result string) {
	metrics.ItemAppliesTotal.WithLabelValues(itemKind(item), string(manager), result).Inc()
}

// itemKind is item's kind as its Go type names it ("Episode"): a typed
// object from a cache carries no TypeMeta to read it from.
func itemKind(item client.Object) string {
	if k := item.GetObjectKind().GroupVersionKind().Kind; k != "" {
		return k
	}
	name := fmt.Sprintf("%T", item)
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	return name
}

// typedLike is applied -- the apply configuration the apiserver or the
// store answered with -- decoded into item's own type, the form MovedFields
// compares it in. The apply configuration keeps a zero it was sent (false,
// 0, an empty list) that the typed object omits, so compared as they came,
// every such field read as moved: sets 15 and 16b logged hasFile{->false}
// and trackFileCount{->0} on every file-less Album a start wrote, where
// nothing but a condition had moved.
func typedLike(item client.Object, applied any) any {
	b, err := json.Marshal(applied)
	if err != nil {
		return applied
	}
	out, ok := reflect.New(reflect.TypeOf(item).Elem()).Interface().(client.Object)
	if !ok || json.Unmarshal(b, out) != nil {
		return applied
	}
	return out
}

// MovedFields names the top-level status fields that differ between two
// renderings of an object -- the item a pass read and the object its apply
// left, or anything else that marshals with a "status" -- a condition by
// its type ("conditions[Available]"), each with the enumerated values in it
// that moved, before and after ("transcode{reason:WaitingForSlot>PoolDraining}",
// "conditions[Ready]{status:True>False}"): a phase, a reason, a state, a
// cause, a condition's status, and only a bare identifier, so a message, a
// title or a path is never named (enumChanges). It is computed only for an
// apply that moved the object's version: a start's comparison logs it with
// a miss, which must say what moved without inferring it (the architect's
// R2, 2026-11-29: set 14's start had 35 transcode moves whose reasons only
// a guess could name).
func MovedFields(before, after any) []string {
	status := func(o any) map[string]json.RawMessage {
		b, err := json.Marshal(o)
		if err != nil {
			return nil
		}
		var m struct {
			Status map[string]json.RawMessage `json:"status"`
		}
		if json.Unmarshal(b, &m) != nil {
			return nil
		}
		return m.Status
	}
	was, now := status(before), status(after)
	var out []string
	for name := range now {
		if name == "conditions" || bytes.Equal(was[name], now[name]) {
			continue
		}
		out = append(out, name+enumChanges(name, was[name], now[name]))
	}
	for name := range was {
		if _, kept := now[name]; !kept && name != "conditions" {
			out = append(out, name+enumChanges(name, was[name], nil))
		}
	}
	conditions := func(raw json.RawMessage) map[string]json.RawMessage {
		var cs []json.RawMessage
		if json.Unmarshal(raw, &cs) != nil {
			return nil
		}
		m := map[string]json.RawMessage{}
		for _, c := range cs {
			var head struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(c, &head)
			m[head.Type] = c
		}
		return m
	}
	wc, nc := conditions(was["conditions"]), conditions(now["conditions"])
	for t, c := range nc {
		if !bytes.Equal(wc[t], c) {
			out = append(out, "conditions["+t+"]"+enumChanges("conditions", wc[t], c))
		}
	}
	for t := range wc {
		if _, kept := nc[t]; !kept {
			out = append(out, "conditions["+t+"]"+enumChanges("conditions", wc[t], nil))
		}
	}
	slices.Sort(out)
	return out
}

// enumKey reports a key whose value is an enumeration: a phase, a reason, a
// state, a cause, and a condition's status (block is "conditions").
func enumKey(block, key string) bool {
	k := strings.ToLower(key)
	switch {
	case strings.HasSuffix(k, "phase"), strings.HasSuffix(k, "reason"), strings.HasSuffix(k, "state"), k == "cause":
		return true
	case block == "conditions" && k == "status":
		return true
	}
	return false
}

// lifecycleKey reports a key naming where a block is in its life: a phase
// or a state.
func lifecycleKey(key string) bool {
	k := strings.ToLower(key)
	if i := strings.LastIndex(k, "."); i >= 0 {
		k = k[i+1:]
	}
	return strings.HasSuffix(k, "phase") || strings.HasSuffix(k, "state")
}

// identifier is what an enumerated value is: one word, no space, no path.
var identifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)

// enumChanges is the enumerated values of block that moved between was and
// now, sorted, as "{key:before>after,...}" ("" when none moved); a value
// absent on one side reads "-". It looks through nested objects to three
// levels, naming a nested key by its path ("plan.reason"). A value that is
// not an identifier is never named.
func enumChanges(block string, was, now json.RawMessage) string {
	values := func(raw json.RawMessage) map[string]string {
		out := map[string]string{}
		var v any
		if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
			return out
		}
		switch s := v.(type) {
		case string:
			if enumKey(block, block) && identifier.MatchString(s) {
				out[""] = s
			}
			return out
		case bool:
			// A top-level flag or count (hasFile, trackFileCount) says no
			// more than a phase does, and its direction is what a start's
			// comparison needs to tell a correction from a regression.
			out[""] = strconv.FormatBool(s)
			return out
		case float64:
			if s == math.Trunc(s) && math.Abs(s) < 1e15 {
				out[""] = strconv.FormatInt(int64(s), 10)
			}
			return out
		}
		var walk func(prefix string, v any, depth int)
		walk = func(prefix string, v any, depth int) {
			m, ok := v.(map[string]any)
			if !ok || depth > 3 {
				return
			}
			for k, val := range m {
				path := k
				if prefix != "" {
					path = prefix + "." + k
				}
				switch t := val.(type) {
				case string:
					if enumKey(block, k) && identifier.MatchString(t) {
						out[path] = t
					}
				case map[string]any:
					walk(path, t, depth+1)
				}
			}
		}
		walk("", v, 0)
		return out
	}
	a, b := values(was), values(now)
	var moved []string
	for k := range b {
		switch {
		case a[k] != b[k]:
			moved = append(moved, change(k, a[k], b[k]))
		case k != "" && lifecycleKey(k):
			// The block's phase or state where it did not move: the
			// position a reworded wait was in ("phase:Planned"), which a
			// start's comparison reads (remediation's livewake.go).
			moved = append(moved, k+":"+b[k])
		}
	}
	for k := range a {
		if _, kept := b[k]; !kept {
			moved = append(moved, change(k, a[k], ""))
		}
	}
	if len(moved) == 0 || !anyMoved(moved) {
		return ""
	}
	slices.Sort(moved)
	return "{" + strings.Join(moved, ",") + "}"
}

func change(key, before, after string) string {
	if before == "" {
		before = "-"
	}
	if after == "" {
		after = "-"
	}
	if key == "" {
		return before + ">" + after
	}
	return key + ":" + before + ">" + after
}

// anyMoved reports whether one of the entries is a change, not context.
func anyMoved(entries []string) bool {
	for _, e := range entries {
		if strings.Contains(e, ">") {
			return true
		}
	}
	return false
}
