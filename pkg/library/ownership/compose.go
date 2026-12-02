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

package ownership

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// Op is the kind of write.
type Op uint8

const (
	// OpCreate makes an object: any field, under the creator's share.
	OpCreate Op = iota
	// OpApply declares the writer's whole share of its subresource; an
	// apply that finds no live object is a create.
	OpApply
	// OpMergePatch writes the fields it names; null removes one.
	OpMergePatch
	// OpUpdate sends the whole object back; it is judged on what it
	// changes. A JSON patch is composed as the update it results in.
	OpUpdate
)

func (o Op) String() string {
	switch o {
	case OpCreate:
		return "create"
	case OpApply:
		return "apply"
	case OpMergePatch:
		return "merge-patch"
	case OpUpdate:
		return "update"
	}
	return "unknown"
}

// Write is one write to an object: the share writing it, and its body --
// the applied configuration, the merge patch document, or the whole object
// of an update -- undefaulted, as the writer sent it.
type Write struct {
	Op    Op
	Share Share
	Body  map[string]any
}

// Holders are the shares holding each shared path, by the shared rule's
// path.
type Holders map[string][]Share

// NotOwner is a path a write sent outside its share.
type NotOwner struct {
	Kind  string
	Share Share
	Path  string
}

func (n NotOwner) Error() string {
	sub := n.Share.Subresource
	if sub == "" {
		sub = "main"
	}
	return fmt.Sprintf("ownership: %s %s/%s may not write %s", n.Kind, n.Share.Manager, sub, n.Path)
}

// Compose is what static ownership makes of w on live: the object, the
// shared paths' holders after it, and every path w sent outside its share.
// It composes as if each refused path had not been sent, so an observer
// sees all of a write's refusals at once. It applies no defaults: the
// writer's paths are judged as sent (the native-columns design, §3.2).
func Compose(t *Table, kind string, live *unstructured.Unstructured, h Holders, w Write) (*unstructured.Unstructured, Holders, []NotOwner, error) {
	if _, ok := t.kinds[kind]; !ok {
		return nil, nil, nil, fmt.Errorf("ownership: %s is no library kind", kind)
	}
	c := &composer{t: t, kind: kind, w: w, holders: Holders{}}
	for p, s := range h {
		c.holders[p] = slices.Clone(s)
	}
	if live == nil || w.Op == OpCreate {
		out := runtime.DeepCopyJSON(w.Body)
		c.holdEverySharedPath(out)
		return &unstructured.Unstructured{Object: out}, c.result(), nil, nil
	}
	out := runtime.DeepCopyJSON(live.Object)
	switch w.Op {
	case OpApply:
		c.apply(out, w.Body)
	case OpMergePatch:
		c.mergePatch(out, w.Body)
	case OpUpdate:
		c.update(out, live.Object, w.Body)
	default:
		return nil, nil, nil, fmt.Errorf("ownership: unknown op %d", w.Op)
	}
	return &unstructured.Unstructured{Object: out}, c.result(), c.refused, nil
}

type composer struct {
	t       *Table
	kind    string
	w       Write
	holders Holders
	refused []NotOwner
}

func (c *composer) result() Holders {
	for p, s := range c.holders {
		if len(s) == 0 {
			delete(c.holders, p)
		}
	}
	return c.holders
}

func (c *composer) refuse(path string) {
	c.refused = append(c.refused, NotOwner{Kind: c.kind, Share: c.w.Share, Path: path})
}

func (c *composer) status() bool { return c.w.Share.Subresource == "status" }

// trees are the parts of the object the write's subresource writes, as
// field trees; metadata's keyed fields are written by key.
func (c *composer) trees() []string {
	if c.status() {
		return []string{"status"}
	}
	return []string{"spec"}
}

func (c *composer) rule(path string) (Rule, bool) { return c.t.Rule(c.kind, path) }

// rulesBelow reports whether a rule governs a path strictly under path,
// so that path's subtree is not one rule's.
func (c *composer) rulesBelow(path string) bool {
	for _, r := range c.t.kinds[c.kind] {
		if r.Class != Keyed && strings.HasPrefix(r.Path, path+".") {
			return true
		}
	}
	return false
}

func (c *composer) holdEverySharedPath(obj map[string]any) {
	for _, r := range c.t.kinds[c.kind] {
		if r.Class != Shared {
			continue
		}
		if _, found, _ := unstructured.NestedFieldNoCopy(obj, strings.Split(r.Path, ".")...); found {
			c.holders[r.Path] = []Share{c.w.Share}
		}
	}
}

// --- apply ---

func (c *composer) apply(out, body map[string]any) {
	for _, top := range c.trees() {
		bv, bh := body[top]
		c.prune(out, top, bv, bh, top)
		if bh {
			c.set(out, top, bv, top)
		}
	}
	if c.status() {
		return
	}
	bodyMeta, _ := body["metadata"].(map[string]any)
	for _, f := range []string{"labels", "annotations"} {
		sent, _ := bodyMeta[f].(map[string]any)
		c.applyKeys(out, f, sent)
	}
	sentFin, hasFin := bodyMeta["finalizers"]
	c.applyFinalizers(out, toStrings(sentFin), hasFin)
	if refs, ok := bodyMeta["ownerReferences"]; ok {
		c.leaf(metaMap(out), "ownerReferences", refs, "metadata.ownerReferences")
	}
}

// prune releases what the apply left out of its share under parent[key].
func (c *composer) prune(parent map[string]any, key string, body any, bodyHas bool, path string) {
	v, has := parent[key]
	if !has {
		return
	}
	if bm, ok := body.(map[string]any); bodyHas && ok && len(bm) == 0 {
		bodyHas = false // an applied empty object is no field (set does the same)
	}
	if bodyHas {
		vm, isMap := v.(map[string]any)
		bm, bIsMap := body.(map[string]any)
		if isMap && bIsMap {
			for _, k := range sortedKeys(vm) {
				bv, bh := bm[k]
				c.prune(vm, k, bv, bh, path+"."+k)
			}
		}
		return
	}
	if vm, isMap := v.(map[string]any); isMap && c.rulesBelow(path) {
		for _, k := range sortedKeys(vm) {
			c.prune(vm, k, nil, false, path+"."+k)
		}
		if hollow(vm) && path != "spec" && path != "status" {
			// Left empty where the apply wrote nothing: no field holds it
			// up (server-side apply removes a container its applier held
			// through a child once the child is released; an empty list or
			// map in it is owned by no one and goes with it).
			delete(parent, key)
		}
		return
	}
	r, ok := c.rule(path)
	if !ok {
		return
	}
	switch r.Class {
	case Exclusive:
		if r.Shares[0] == c.w.Share {
			delete(parent, key)
		}
	case Shared:
		if slices.Contains(c.holders[r.Path], c.w.Share) {
			c.holders[r.Path] = slices.DeleteFunc(c.holders[r.Path], func(s Share) bool { return s == c.w.Share })
			if len(c.holders[r.Path]) == 0 {
				delete(parent, key)
			}
		}
	}
}

// set writes what the apply sent under parent[key].
func (c *composer) set(parent map[string]any, key string, body any, path string) {
	if bm, ok := body.(map[string]any); ok && len(bm) > 0 {
		child, isMap := parent[key].(map[string]any)
		if !isMap {
			child = map[string]any{}
		}
		for _, k := range sortedKeys(bm) {
			c.set(child, k, bm[k], path+"."+k)
		}
		if len(child) > 0 || isMap {
			parent[key] = child
		}
		return
	}
	if bm, ok := body.(map[string]any); ok && len(bm) == 0 {
		return // an applied empty object is no field, as server-side apply has it
	}
	c.leaf(parent, key, body, path)
}

// leaf writes one value the write sent, if the write's share may.
func (c *composer) leaf(parent map[string]any, key string, value any, path string) {
	r, ok := c.rule(path)
	if !ok {
		c.refuse(path)
		return
	}
	switch r.Class {
	case Exclusive:
		if r.Shares[0] != c.w.Share {
			c.refuse(path)
			return
		}
	case Shared:
		if !r.Allows(c.w.Share) {
			c.refuse(path)
			return
		}
		cur, has := parent[key]
		switch {
		case has && equalJSON(cur, value) && c.w.Op == OpApply:
			// An apply of the value that stands joins the holders.
			if !slices.Contains(c.holders[r.Path], c.w.Share) {
				c.holders[r.Path] = append(c.holders[r.Path], c.w.Share)
			}
		case has && equalJSON(cur, value):
			// A patch or an update that changes nothing moves no one's
			// ownership.
		default:
			c.holders[r.Path] = []Share{c.w.Share}
		}
	case Keyed:
		c.refuse(path)
		return
	}
	parent[key] = runtime.DeepCopyJSONValue(value)
}

// applyKeys replaces every key of metadata[field] under the share's prefixes
// with what the apply sent.
func (c *composer) applyKeys(out map[string]any, field string, sent map[string]any) {
	meta := metaMap(out)
	cur, _ := meta[field].(map[string]any)
	if cur == nil {
		cur = map[string]any{}
	}
	for _, k := range sortedKeys(cur) {
		if _, kept := sent[k]; kept {
			continue
		}
		if r, ok := c.rule(keyPath(field, k)); ok && r.Allows(c.w.Share) {
			delete(cur, k)
		}
	}
	for _, k := range sortedKeys(sent) {
		path := keyPath(field, k)
		if r, ok := c.rule(path); !ok || !r.Allows(c.w.Share) {
			c.refuse(path)
			continue
		}
		cur[k] = sent[k]
	}
	setMeta(meta, field, cur)
}

func (c *composer) applyFinalizers(out map[string]any, sent []string, sentHas bool) {
	meta := metaMap(out)
	cur := toStrings(meta["finalizers"])
	var next []string
	for _, f := range cur {
		if slices.Contains(sent, f) {
			next = append(next, f)
			continue
		}
		if r, ok := c.rule(keyPath("finalizers", f)); ok && r.Allows(c.w.Share) && sentHas {
			continue // the owner's apply left it out: released
		}
		next = append(next, f)
	}
	for _, f := range sent {
		if slices.Contains(next, f) {
			continue
		}
		if r, ok := c.rule(keyPath("finalizers", f)); !ok || !r.Allows(c.w.Share) {
			c.refuse(keyPath("finalizers", f))
			continue
		}
		next = append(next, f)
	}
	setFinalizers(meta, next)
}

// --- merge patch ---

func (c *composer) mergePatch(out, patch map[string]any) {
	for _, top := range c.trees() {
		if pv, ok := patch[top]; ok {
			c.patch(out, top, pv, top)
		}
	}
	if c.status() {
		return
	}
	pm, _ := patch["metadata"].(map[string]any)
	for _, f := range []string{"labels", "annotations"} {
		v, ok := pm[f]
		if !ok {
			continue
		}
		keys, _ := v.(map[string]any)
		if v == nil {
			keys = map[string]any{}
			for k := range metaMap(out)[f].(map[string]any) {
				keys[k] = nil
			}
		}
		c.patchKeys(out, f, keys)
	}
	if v, ok := pm["finalizers"]; ok {
		c.changeFinalizers(out, toStrings(v))
	}
	if refs, ok := pm["ownerReferences"]; ok {
		c.leaf(metaMap(out), "ownerReferences", refs, "metadata.ownerReferences")
	}
}

func (c *composer) patch(parent map[string]any, key string, pv any, path string) {
	if pv == nil {
		c.remove(parent, key, path)
		return
	}
	if pm, ok := pv.(map[string]any); ok {
		child, isMap := parent[key].(map[string]any)
		if !isMap {
			child = map[string]any{}
		}
		for _, k := range sortedKeys(pm) {
			c.patch(child, k, pm[k], path+"."+k)
		}
		parent[key] = child // RFC 7386: a patched object stands, empty or not
		return
	}
	c.leaf(parent, key, pv, path)
}

// remove deletes parent[key] if the write's share may write every path
// under it.
func (c *composer) remove(parent map[string]any, key, path string) {
	v, has := parent[key]
	if !has {
		return
	}
	if vm, isMap := v.(map[string]any); isMap && c.rulesBelow(path) {
		for _, k := range sortedKeys(vm) {
			c.remove(vm, k, path+"."+k)
		}
		if len(vm) == 0 {
			delete(parent, key)
		}
		return
	}
	r, ok := c.rule(path)
	switch {
	case !ok:
		c.refuse(path)
	case r.Class == Exclusive && r.Shares[0] == c.w.Share:
		delete(parent, key)
	case r.Class == Shared && r.Allows(c.w.Share):
		delete(c.holders, r.Path)
		delete(parent, key)
	default:
		c.refuse(path)
	}
}

func (c *composer) patchKeys(out map[string]any, field string, keys map[string]any) {
	meta := metaMap(out)
	cur, _ := meta[field].(map[string]any)
	if cur == nil {
		cur = map[string]any{}
	}
	for _, k := range sortedKeys(keys) {
		path := keyPath(field, k)
		r, ok := c.rule(path)
		if keys[k] == nil {
			if _, has := cur[k]; !has {
				continue
			}
			if !ok || !(r.Allows(c.w.Share) || r.Consumes(c.w.Share)) {
				c.refuse(path)
				continue
			}
			delete(cur, k)
			continue
		}
		if !ok || !r.Allows(c.w.Share) {
			c.refuse(path)
			continue
		}
		cur[k] = keys[k]
	}
	setMeta(meta, field, cur)
}

// changeFinalizers moves the finalizers to next, element by element: one
// added needs its setter, one removed its setter or consumer.
func (c *composer) changeFinalizers(out map[string]any, next []string) {
	meta := metaMap(out)
	cur := toStrings(meta["finalizers"])
	var result []string
	for _, f := range cur {
		if slices.Contains(next, f) {
			result = append(result, f)
			continue
		}
		path := keyPath("finalizers", f)
		if r, ok := c.rule(path); ok && (r.Allows(c.w.Share) || r.Consumes(c.w.Share)) {
			continue
		}
		c.refuse(path)
		result = append(result, f)
	}
	for _, f := range next {
		if slices.Contains(result, f) {
			continue
		}
		path := keyPath("finalizers", f)
		if r, ok := c.rule(path); !ok || !r.Allows(c.w.Share) {
			c.refuse(path)
			continue
		}
		result = append(result, f)
	}
	setFinalizers(meta, result)
}

// --- update ---

func (c *composer) update(out, live, body map[string]any) {
	for _, top := range c.trees() {
		lv, lh := live[top]
		bv, bh := body[top]
		c.diff(out, top, lv, lh, bv, bh, top)
	}
	if c.status() {
		return
	}
	liveMeta, _ := live["metadata"].(map[string]any)
	bodyMeta, _ := body["metadata"].(map[string]any)
	for _, f := range []string{"labels", "annotations"} {
		lk, _ := liveMeta[f].(map[string]any)
		bk, _ := bodyMeta[f].(map[string]any)
		keys := map[string]any{}
		for k, v := range bk {
			if lv, ok := lk[k]; !ok || !equalJSON(lv, v) {
				keys[k] = v
			}
		}
		for k := range lk {
			if _, ok := bk[k]; !ok {
				keys[k] = nil
			}
		}
		if len(keys) > 0 {
			c.patchKeys(out, f, keys)
		}
	}
	if !slices.Equal(toStrings(liveMeta["finalizers"]), toStrings(bodyMeta["finalizers"])) {
		c.changeFinalizers(out, toStrings(bodyMeta["finalizers"]))
	}
	if !equalJSON(liveMeta["ownerReferences"], bodyMeta["ownerReferences"]) {
		if refs, ok := bodyMeta["ownerReferences"]; ok {
			c.leaf(metaMap(out), "ownerReferences", refs, "metadata.ownerReferences")
		} else {
			c.remove(metaMap(out), "ownerReferences", "metadata.ownerReferences")
		}
	}
}

// diff judges each leaf the update changed under parent[key].
func (c *composer) diff(parent map[string]any, key string, lv any, lh bool, bv any, bh bool, path string) {
	lm, lIsMap := lv.(map[string]any)
	bm, bIsMap := bv.(map[string]any)
	if lh && bh && lIsMap && bIsMap {
		child, _ := parent[key].(map[string]any)
		if child == nil {
			return
		}
		keys := map[string]bool{}
		for k := range lm {
			keys[k] = true
		}
		for k := range bm {
			keys[k] = true
		}
		for _, k := range sortedKeys(keys) {
			l, lhk := lm[k]
			b, bhk := bm[k]
			c.diff(child, k, l, lhk, b, bhk, path+"."+k)
		}
		return
	}
	switch {
	case lh && bh && equalJSON(lv, bv):
	case bh:
		if bIsMap && !lh && c.rulesBelow(path) {
			child := map[string]any{}
			for _, k := range sortedKeys(bm) {
				c.diff(child, k, nil, false, bm[k], true, path+"."+k)
			}
			if len(child) > 0 {
				parent[key] = child
			}
			return
		}
		c.leaf(parent, key, bv, path)
	case lh:
		c.remove(parent, key, path)
	}
}

// --- helpers ---

// hollow reports whether v holds no value: an empty map, an empty list, or
// a map of only hollow values.
func hollow(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		for _, x := range t {
			if !hollow(x) {
				return false
			}
		}
		return true
	case []any:
		return len(t) == 0
	}
	return false
}

func keyPath(field, key string) string { return "metadata." + field + "[" + key + "]" }

func metaMap(obj map[string]any) map[string]any {
	m, ok := obj["metadata"].(map[string]any)
	if !ok {
		m = map[string]any{}
		obj["metadata"] = m
	}
	return m
}

func setMeta(meta map[string]any, field string, v map[string]any) {
	if len(v) == 0 {
		delete(meta, field)
		return
	}
	meta[field] = v
}

func setFinalizers(meta map[string]any, f []string) {
	if len(f) == 0 {
		delete(meta, "finalizers")
		return
	}
	out := make([]any, len(f))
	for i, s := range f {
		out[i] = s
	}
	meta["finalizers"] = out
}

func toStrings(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// equalJSON compares two JSON values as their encodings: an int64 and a
// float64 of the same number are equal.
func equalJSON(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// TakeDefaulted settles the shared fields a merge patch's or an update's
// defaults brought back: a field absent from composed (what the write
// made, before defaults) and present in defaulted (after them) is the
// writer's alone when its value differs from live's (server-side apply's
// update owns what changed, defaults included), and keeps live's holders
// when the default restored live's value (nothing changed, so no one's
// ownership moved). An apply owns what it sent; defaults are no one's.
func TakeDefaulted(t *Table, kind string, w Write, live, composed, defaulted *unstructured.Unstructured, before, next Holders) Holders {
	if w.Op != OpMergePatch && w.Op != OpUpdate {
		return next
	}
	for _, r := range t.kinds[kind] {
		if r.Class != Shared {
			continue
		}
		segs := strings.Split(r.Path, ".")
		_, inComposed, _ := unstructured.NestedFieldNoCopy(composed.Object, segs...)
		after, inDefaulted, _ := unstructured.NestedFieldNoCopy(defaulted.Object, segs...)
		if inComposed || !inDefaulted {
			continue
		}
		if next == nil {
			next = Holders{}
		}
		var was any
		inLive := false
		if live != nil {
			was, inLive, _ = unstructured.NestedFieldNoCopy(live.Object, segs...)
		}
		if inLive && equalJSON(was, after) {
			if h := before[r.Path]; len(h) > 0 {
				next[r.Path] = slices.Clone(h)
			} else {
				delete(next, r.Path)
			}
			continue
		}
		next[r.Path] = []Share{w.Share}
	}
	return next
}
