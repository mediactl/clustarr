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

package library_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ownership"
)

var (
	ownershipSteps = flag.Int("ownership.steps", 300, "random writes per kind in TestStaticOwnershipEqualsServerSideApply")
	ownershipSeed  = flag.Uint64("ownership.seed", 1, "the seed of TestStaticOwnershipEqualsServerSideApply")
)

// TestStaticOwnershipEqualsServerSideApply is the randomized equivalence
// the architect asked for in place of the waived observation weeks (the
// native-columns plan, N0): seeded random sequences of legal writes per
// kind, drawn from the ownership table -- a share, an apply or a merge
// patch, a random subset of the share's paths with values from a small
// domain (so re-sends of the same value, holder joins, are common),
// omissions (releases), merge-patch nulls and keyed omissions -- each run
// through the kind's own server-side apply and through ownership.Compose.
// The objects and the shared paths' holder sets must be equal after every
// step. -ownership.steps and -ownership.seed run it long before the window.
func TestStaticOwnershipEqualsServerSideApply(t *testing.T) {
	schemas, err := library.Embedded()
	require.NoError(t, err)
	tab := ownership.Default()
	for _, sch := range schemas.Sorted() {
		kind := sch.GVK.Kind
		if len(tab.Rules(kind)) == 0 {
			continue // the five declared kinds (ADR-0030) have no table: static ownership is not built for them
		}
		t.Run(kind, func(t *testing.T) {
			rng := rand.New(rand.NewPCG(*ownershipSeed, uint64(len(kind))))
			g := &writeGen{tab: tab, kind: kind, rng: rng, root: sch.StructuralForTest()}
			shares := g.shares()
			require.NotEmpty(t, shares)
			live := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": sch.GVK.GroupVersion().String(), "kind": kind,
				"metadata": map[string]any{"name": "x", "namespace": "media"},
			}}
			for step := 0; step < *ownershipSteps; step++ {
				sh := shares[rng.IntN(len(shares))]
				// Each share writes by the operation it writes by: the
				// ui's spec and the Series' monitored flag by merge
				// patch, every other share by apply. Server-side apply
				// keeps an ownership record per operation, so a field a
				// manager merge-patched survives its own apply's
				// omission; static ownership keeps one share (the spec,
				// §3.2), and the census found no share that writes one
				// subresource both ways.
				merge := patchShares[sh]
				body := g.body(sh, merge)
				before, err := ownership.HoldersFromManaged(tab, kind, live.GetManagedFields())
				require.NoError(t, err)
				status := sh.Subresource == "status"
				var result *unstructured.Unstructured
				op := ownership.OpApply
				if merge {
					op = ownership.OpMergePatch
					result = sch.MergeForTest(live, body, sh.Manager, status)
				} else {
					applied := &unstructured.Unstructured{Object: body}
					applied.SetAPIVersion(live.GetAPIVersion())
					applied.SetKind(kind)
					applied.SetName("x")
					applied.SetNamespace("media")
					result, err = sch.ApplyForTest(live, applied, sh.Manager, status)
					require.NoError(t, err, "step %d: %s/%s apply %v", step, sh.Manager, sh.Subresource, body)
				}
				out, next, refused, err := ownership.Compose(tab, kind, live, before, ownership.Write{Op: op, Share: sh, Body: body})
				require.NoError(t, err)
				require.Empty(t, refused, "step %d: a legal write was refused: %v", step, refused)
				composed := out.DeepCopy()
				sch.Normalize(out)
				next = ownership.TakeDefaulted(tab, kind, ownership.Write{Op: op, Share: sh, Body: body}, live, composed, out, before, next)
				want := result.DeepCopy()
				sch.Normalize(want)
				after, err := ownership.HoldersFromManaged(tab, kind, result.GetManagedFields())
				require.NoError(t, err)
				if diff := parts(sch.StructuralForTest(), out.Object, want.Object, status); diff != "" || !sameHolders(next, after) {
					t.Fatalf("seed %d, %s step %d: %s/%s %s %s\n  object differs at: %s\n  holders: static %v, server-side apply %v",
						*ownershipSeed, kind, step, sh.Manager, sh.Subresource, op, mustJSON(body), diff+"\n  live: "+trunc(mustJSON(pathsOf(live.Object, diff))), next, after)
				}
				live = result
				if !status {
					live.Object["status"] = result.Object["status"]
				}
			}
		})
	}
}

// patchShares write by merge patch; every other share applies.
var patchShares = map[ownership.Share]bool{
	{Manager: "clustarr-ui"}: true, {Manager: "catalog-series"}: true,
}

// writeGen draws legal writes for one kind from the table and the schema.
type writeGen struct {
	tab  *ownership.Table
	kind string
	rng  *rand.Rand
	root *structuralschema.Structural
	// pinned are the paths a rule holds to their old value, with the
	// value the object was made with: a write sends that or nothing.
	pinned map[string]any
}

// pin records in g.pinned each path under s (at path, in seed) that an
// x-kubernetes-validations rule holds to its old value: one on the node
// itself, or one on its parent that names oldSelf.<field>.
func (g *writeGen) pin(s *structuralschema.Structural, path string, seed any) {
	if s == nil {
		return
	}
	if g.pinned == nil {
		g.pinned = map[string]any{}
	}
	for _, r := range s.XValidations {
		if strings.Contains(r.Rule, "oldSelf") && seed != nil {
			if strings.Contains(r.Rule, "oldSelf.") {
				for n := range s.Properties {
					if v, ok := seed.(map[string]any)[n]; ok && strings.Contains(r.Rule, "oldSelf."+n) {
						g.pinned[path+"."+n] = v
					}
				}
				continue
			}
			g.pinned[path] = seed
			return
		}
	}
	m, _ := seed.(map[string]any)
	for n, p := range s.Properties {
		g.pin(&p, path+"."+n, m[n])
	}
}

// shares are the kind's non-create shares that write a field.
func (g *writeGen) shares() []ownership.Share {
	seen := map[ownership.Share]bool{}
	var out []ownership.Share
	for _, r := range g.tab.Rules(g.kind) {
		if r.Class == ownership.Keyed && !strings.HasPrefix(r.Path, "metadata.labels") {
			continue
		}
		for _, sh := range r.Shares {
			if sh.Manager == ownership.DefaultOwner || seen[sh] {
				continue
			}
			seen[sh] = true
			out = append(out, sh)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Manager+out[i].Subresource < out[j].Manager+out[j].Subresource })
	return out
}

// body is a random write of sh: an applied configuration, or a merge patch
// (merge) whose fields may be null.
func (g *writeGen) body(sh ownership.Share, merge bool) map[string]any {
	top := "spec"
	if sh.Subresource == "status" {
		top = "status"
	}
	body := map[string]any{}
	if s, ok := g.root.Properties[top]; ok {
		if v, ok := g.node(&s, top, sh, merge); ok {
			body[top] = v
		}
	}
	if sh.Subresource == "" {
		labels := map[string]any{}
		for _, r := range g.tab.Rules(g.kind) {
			if r.Class != ownership.Keyed || !strings.HasPrefix(r.Path, "metadata.labels[") || !r.Allows(sh) {
				continue
			}
			prefix := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(r.Path, "metadata.labels["), "]"), "*")
			for _, k := range []string{"a", "b"} {
				switch {
				case merge && g.rng.IntN(4) == 0:
					labels[prefix+k] = nil // a merge patch removes the label
				case g.rng.IntN(2) == 0:
					labels[prefix+k] = []string{"x", "y"}[g.rng.IntN(2)]
				}
			}
		}
		if len(labels) > 0 {
			body["metadata"] = map[string]any{"labels": labels}
		}
	}
	return body
}

// node draws a value of s at path, keeping only what sh may write.
func (g *writeGen) node(s *structuralschema.Structural, path string, sh ownership.Share, merge bool) (any, bool) {
	if v, ok := g.pinned[path]; ok {
		if r, ok := g.tab.Rule(g.kind, path); ok && r.Allows(sh) && r.Class != ownership.Keyed {
			return runtime.DeepCopyJSONValue(v), true
		}
		return nil, false
	}
	if s.Type == "object" && len(s.Properties) > 0 {
		out := map[string]any{}
		names := make([]string, 0, len(s.Properties))
		for n := range s.Properties {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			if g.rng.IntN(3) == 0 && !required(s, n) {
				continue
			}
			p := s.Properties[n]
			if v, ok := g.node(&p, path+"."+n, sh, merge); ok {
				out[n] = v
			}
		}
		return out, len(out) > 0
	}
	r, ok := g.tab.Rule(g.kind, path)
	if !ok || !r.Allows(sh) || r.Class == ownership.Keyed {
		return nil, false
	}
	if merge && g.rng.IntN(5) == 0 {
		return nil, true // a merge patch's null
	}
	return g.value(s), true
}

// value is a random value of s, from a small domain.
func (g *writeGen) value(s *structuralschema.Structural) any {
	if s.ValueValidation != nil && len(s.ValueValidation.Enum) > 0 {
		return s.ValueValidation.Enum[g.rng.IntN(len(s.ValueValidation.Enum))].Object
	}
	switch {
	case s.XIntOrString:
		return []string{"1", "2"}[g.rng.IntN(2)]
	case s.Type == "string":
		if s.ValueValidation != nil && s.ValueValidation.Format == "date-time" {
			return []string{"2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z"}[g.rng.IntN(2)]
		}
		if s.ValueValidation != nil && s.ValueValidation.Pattern != "" {
			return g.matching(s.ValueValidation.Pattern)
		}
		return []string{"a", "b"}[g.rng.IntN(2)]
	case s.Type == "integer":
		return int64(g.rng.IntN(3))
	case s.Type == "boolean":
		return g.rng.IntN(2) == 0
	case s.Type == "array" && s.Items != nil:
		n := g.rng.IntN(3)
		out := make([]any, 0, n)
		for i := range n {
			v := g.value(s.Items)
			if m, ok := v.(map[string]any); ok {
				for _, k := range s.XListMapKeys {
					m[k] = g.key(s.Items, k, i)
				}
			}
			if s.XListType != nil && *s.XListType == "set" && contains(out, v) {
				continue
			}
			out = append(out, v)
		}
		return out
	case s.Type == "object" && len(s.Properties) > 0:
		out := map[string]any{}
		names := make([]string, 0, len(s.Properties))
		for n := range s.Properties {
			names = append(names, n)
		}
		sort.Strings(names) // a seed replays only in a fixed order
		for _, n := range names {
			if g.rng.IntN(2) == 0 || required(s, n) {
				p := s.Properties[n]
				out[n] = g.value(&p)
			}
		}
		return out
	case s.Type == "object" && s.AdditionalProperties != nil && s.AdditionalProperties.Structural != nil:
		// Never empty: an apply configuration omits an empty map, and
		// server-side apply makes an applied one null, which validation
		// refuses where static ownership has no field.
		out := map[string]any{"k1": g.value(s.AdditionalProperties.Structural)}
		if g.rng.IntN(2) == 0 {
			out["k2"] = g.value(s.AdditionalProperties.Structural)
		}
		return out
	}
	return "a"
}

// required reports whether s requires its property n.
func required(s *structuralschema.Structural, n string) bool {
	return s.ValueValidation != nil && slices.Contains(s.ValueValidation.Required, n)
}

// matching is a string the pattern takes, from a few shapes the schemas'
// patterns ask for (hashes, ids, slugs), "a" when none fits.
func (g *writeGen) matching(pattern string) string {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "a"
	}
	shapes := [][]string{
		{strings.Repeat("a", 40), strings.Repeat("b", 40)},
		{strings.Repeat("a", 64), strings.Repeat("b", 64)},
		{strings.Repeat("a", 32), strings.Repeat("b", 32)},
		{"0b7f6a2e-8f4c-4d1e-9a57-2c1d3e4f5a6b", "1b7f6a2e-8f4c-4d1e-9a57-2c1d3e4f5a6b"},
		{"a", "b"},
		{"a-1", "b-2"},
		{"1", "2"},
		{"tt0000001", "tt0000002"},
		{"en", "fr"},
		{"eng", "fra"},
		{"A", "B"},
	}
	for _, sh := range shapes {
		v := sh[g.rng.IntN(len(sh))]
		if re.MatchString(v) {
			return v
		}
	}
	return "a"
}

// key is a list-map item's key field, distinct per item.
func (g *writeGen) key(item *structuralschema.Structural, field string, i int) any {
	if p, ok := item.Properties[field]; ok {
		switch p.Type {
		case "integer":
			return int64(i)
		}
		if p.ValueValidation != nil && len(p.ValueValidation.Enum) > i {
			return p.ValueValidation.Enum[i].Object
		}
	}
	return fmt.Sprintf("k%d", i)
}

func contains(list []any, v any) bool {
	for _, x := range list {
		if bytes.Equal(mustJSONb(x), mustJSONb(v)) {
			return true
		}
	}
	return false
}

// parts compares what a write of the subresource writes: status, or the
// spec and the labels. It is "" when they are equal.
func parts(root *structuralschema.Structural, a, b map[string]any, status bool) string {
	pick := func(o map[string]any) any {
		if status {
			st := root.Properties["status"]
			return dropEmpties(&st, emptyNil(o["status"]))
		}
		md, _ := o["metadata"].(map[string]any)
		sp := root.Properties["spec"]
		return map[string]any{"spec": dropEmpties(&sp, emptyNil(o["spec"])), "labels": emptyNil(md["labels"])}
	}
	var paths []string
	diffLeaves(pick(a), pick(b), "", &paths)
	sort.Strings(paths)
	return strings.Join(paths, " ")
}

// dropEmpties removes every empty list and every empty map (a schema map,
// additionalProperties): an empty slice or map and an absent one are the
// same Go value (omitempty), and structured-merge-diff keeps or drops an
// applied empty one by rules of its own. An empty struct is kept: it is a
// present pointer.
func dropEmpties(s *structuralschema.Structural, v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, x := range t {
			var child *structuralschema.Structural
			if s != nil {
				if p, ok := s.Properties[k]; ok {
					child = &p
				} else if s.AdditionalProperties != nil {
					child = s.AdditionalProperties.Structural
				}
			}
			if l, ok := x.([]any); ok && len(l) == 0 {
				continue
			}
			if m, ok := x.(map[string]any); ok && len(m) == 0 && child != nil && child.AdditionalProperties != nil {
				continue
			}
			out[k] = dropEmpties(child, x)
		}
		return out
	case []any:
		var item *structuralschema.Structural
		if s != nil {
			item = s.Items
		}
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = dropEmpties(item, x)
		}
		return out
	}
	return v
}

// diffLeaves are the paths where a and b differ, each value shown.
func diffLeaves(a, b any, path string, out *[]string) {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok && bok {
		keys := map[string]bool{}
		for k := range am {
			keys[k] = true
		}
		for k := range bm {
			keys[k] = true
		}
		for k := range keys {
			diffLeaves(am[k], bm[k], path+"."+k, out)
		}
		return
	}
	if x, y := mustJSON(a), mustJSON(b); x != y {
		*out = append(*out, fmt.Sprintf("%s (static %s, ssa %s)", path, trunc(x), trunc(y)))
	}
}

// pathsOf are live's values at the differing paths a diff names.
func pathsOf(obj map[string]any, diff string) map[string]any {
	out := map[string]any{}
	for _, f := range strings.Fields(diff) {
		if !strings.HasPrefix(f, ".") {
			continue
		}
		segs := strings.Split(strings.TrimPrefix(f, "."), ".")
		for _, top := range []string{"spec", "status"} {
			if v, ok, _ := unstructured.NestedFieldNoCopy(obj, append([]string{top}, segs...)...); ok {
				out[top+f] = v
			}
		}
		if mf := obj["metadata"].(map[string]any)["managedFields"]; mf != nil {
			out["managers"] = len(mf.([]any))
		}
	}
	return out
}

func trunc(s string) string {
	if len(s) > 1500 {
		return s[:1500] + "…"
	}
	return s
}

func emptyNil(v any) any {
	if m, ok := v.(map[string]any); ok && len(m) == 0 {
		return nil
	}
	return v
}

func sameHolders(a, b ownership.Holders) bool {
	norm := func(h ownership.Holders) string {
		out := map[string][]string{}
		for p, s := range h {
			if len(s) == 0 {
				continue
			}
			var names []string
			for _, x := range s {
				names = append(names, x.Manager+"/"+x.Subresource)
			}
			sort.Strings(names)
			out[p] = names
		}
		return mustJSON(out)
	}
	return norm(a) == norm(b)
}

func mustJSON(v any) string { return string(mustJSONb(v)) }

func mustJSONb(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
