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

package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// Package observe is the library's ownership observe mode: beside each
// write today's store makes, what static ownership would make of it. It is
// apart from package ownership so that the store may import ownership.
//
// observer is observe mode (the native-columns design, §3.4): beside each
// write today's store makes with server-side apply, it composes the same
// write under the table and counts what would be refused and where the
// two results differ. It refuses nothing and changes nothing.
type observer struct{ t *ownership.Table }

// New is observe mode over t, for library.Options.Observer.
func New(t *ownership.Table) library.Observer { return &observer{t: t} }

func (o *observer) Observe(ctx context.Context, sch *library.Schema, w library.ObservedWrite, live, result *unstructured.Unstructured) {
	kind := sch.GVK.Kind
	if len(o.t.Rules(kind)) == 0 {
		// A kind the table does not declare is not observed: refusing every
		// path of it would say nothing of a writer. The five declared kinds
		// (ADR-0030) have no census, and static ownership is not built for
		// them.
		return
	}
	share := ownership.Share{Manager: w.Manager}
	sub := "main"
	if w.Status {
		share.Subresource, sub = "status", "status"
	}
	metrics.LibraryOwnershipChecked.WithLabelValues(kind, w.Manager, sub).Inc()
	if w.Op == library.WriteCreate || live == nil {
		return // a create may set any field
	}
	log := logging.FromContext(logging.Subsystem(ctx, "library.ownership"))
	fail := func(msg string, err error) {
		metrics.LibraryOwnershipErrors.WithLabelValues(kind).Inc()
		record(Finding{What: "error", Kind: kind, Manager: w.Manager, Subresource: sub, Error: err.Error()})
		log.Warn(msg, "kind", kind, "manager", w.Manager, "subresource", sub, "err", err)
	}
	h, err := ownership.HoldersFromManaged(o.t, kind, live.GetManagedFields())
	if err != nil {
		fail("library: the ownership observer could not read the live object's records", err)
		return
	}
	out, next, refused, err := ownership.Compose(o.t, kind, live, h, ownership.Write{Op: opOf(w.Op), Share: share, Body: w.Body})
	if err != nil {
		fail("library: the ownership observer could not compose the write", err)
		return
	}
	if len(refused) > 0 {
		paths := make([]string, len(refused))
		for i, r := range refused {
			paths[i] = r.Path
		}
		metrics.LibraryOwnershipViolations.WithLabelValues(kind, w.Manager, sub).Inc()
		record(Finding{What: "violation", Kind: kind, Manager: w.Manager, Subresource: sub, Namespace: live.GetNamespace(), Name: live.GetName(), Paths: paths})
		log.Info("library: a write outside its share", "kind", kind, "manager", w.Manager, "subresource", sub,
			"name", live.GetName(), "paths", strings.Join(paths, " "))
	}
	composed := out.DeepCopy()
	sch.Normalize(out)
	next = ownership.TakeDefaulted(o.t, kind, ownership.Write{Op: opOf(w.Op), Share: share, Body: w.Body}, live, composed, out, h, next)
	want := result.DeepCopy()
	sch.Normalize(want)
	diff := differing(out.Object, want.Object, w.Status)
	// The holder sets static ownership would keep after the write, against
	// the ones server-side apply recorded: the shared paths' rule is proved
	// write by write, not only through the object.
	after, err := ownership.HoldersFromManaged(o.t, kind, result.GetManagedFields())
	if err != nil {
		// Unread, the holders are unchecked: counted, as the live side is.
		fail("library: the ownership observer could not read the written object's records", err)
	} else {
		diff = append(diff, holdersDiffer(next, after)...)
	}
	if len(diff) > 0 {
		metrics.LibraryOwnershipDivergences.WithLabelValues(kind, w.Manager, sub).Inc()
		record(Finding{What: "divergence", Kind: kind, Manager: w.Manager, Subresource: sub, Namespace: live.GetNamespace(), Name: live.GetName(), Paths: diff})
		log.Info("library: static ownership composes a write differently from server-side apply",
			"kind", kind, "manager", w.Manager, "subresource", sub, "name", live.GetName(), "paths", strings.Join(diff, " "))
	}
}

// holdersDiffer are the shared paths whose holder sets differ, as
// "holders(<path>)".
func holdersDiffer(a, b ownership.Holders) []string {
	paths := map[string]bool{}
	for p := range a {
		paths[p] = true
	}
	for p := range b {
		paths[p] = true
	}
	var out []string
	for p := range paths {
		if !sameShares(a[p], b[p]) {
			out = append(out, "holders("+p+")")
		}
	}
	sort.Strings(out)
	return out
}

func sameShares(a, b []ownership.Share) bool {
	if len(a) != len(b) {
		return false
	}
	for _, s := range a {
		found := false
		for _, t := range b {
			found = found || s == t
		}
		if !found {
			return false
		}
	}
	return true
}

func opOf(op library.WriteOp) ownership.Op {
	switch op {
	case library.WriteApply:
		return ownership.OpApply
	case library.WriteMergePatch:
		return ownership.OpMergePatch
	case library.WriteUpdate:
		return ownership.OpUpdate
	}
	return ownership.OpCreate
}

func keyPath(field, key string) string { return "metadata." + field + "[" + key + "]" }

// equalJSON compares two JSON values as their encodings.
func equalJSON(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// differing are the leaf paths where a and b differ in what a write of the
// subresource writes: status, or the spec and the keyed metadata.
func differing(a, b map[string]any, status bool) []string {
	var out []string
	if status {
		diffPaths(a["status"], b["status"], "status", &out)
	} else {
		diffPaths(a["spec"], b["spec"], "spec", &out)
		am, _ := a["metadata"].(map[string]any)
		bm, _ := b["metadata"].(map[string]any)
		for _, f := range []string{"labels", "annotations"} {
			ak, _ := am[f].(map[string]any)
			bk, _ := bm[f].(map[string]any)
			keys := map[string]bool{}
			for k := range ak {
				keys[k] = true
			}
			for k := range bk {
				keys[k] = true
			}
			for k := range keys {
				if !equalJSON(ak[k], bk[k]) {
					out = append(out, keyPath(f, k))
				}
			}
		}
		if !equalJSON(am["finalizers"], bm["finalizers"]) {
			out = append(out, "metadata.finalizers")
		}
		if !equalJSON(am["ownerReferences"], bm["ownerReferences"]) {
			out = append(out, "metadata.ownerReferences")
		}
	}
	sort.Strings(out)
	return out
}

func diffPaths(a, b any, path string, out *[]string) {
	am, aIsMap := a.(map[string]any)
	bm, bIsMap := b.(map[string]any)
	if aIsMap && bIsMap {
		keys := map[string]bool{}
		for k := range am {
			keys[k] = true
		}
		for k := range bm {
			keys[k] = true
		}
		for k := range keys {
			diffPaths(am[k], bm[k], path+"."+k, out)
		}
		return
	}
	if !equalJSON(runtime.DeepCopyJSONValue(nilIfEmpty(a)), runtime.DeepCopyJSONValue(nilIfEmpty(b))) {
		*out = append(*out, path)
	}
}

// nilIfEmpty reads an empty map as absent: the two stores may leave an
// emptied container in place or remove it, and neither is a value.
func nilIfEmpty(v any) any {
	if m, ok := v.(map[string]any); ok && len(m) == 0 {
		return nil
	}
	return v
}
