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

// Package ownership declares, once, which field manager writes which part
// of each library kind, and composes a write under those declarations (the
// native-columns design, §3, 2026-12-01). It replaces server-side apply's
// per-object ownership records with a static table: the shares
// pkg/k8s/fieldmanager.go has always documented as disjoint, keyed by
// (kind, manager, subresource).
//
// Until the store is rebuilt on native columns, the table is only
// observed: beside every write the store still makes with server-side
// apply, the observer composes the same write under the table and counts
// what would be refused and where the two results differ.
package ownership

import (
	"slices"
	"sort"
	"strings"
)

// DefaultOwner is the client's default field owner (pkg/k8s's
// DefaultFieldOwner): every create, finalizer removal and consumed intent
// that names no manager of its own is written under it.
const DefaultOwner = "clustarr"

// Class is how a path's writers share it.
type Class uint8

const (
	// Exclusive is one share's: its apply is a complete declaration within
	// its subresource, so a field of it the apply leaves out is released.
	Exclusive Class = iota
	// Shared is held by a set of shares (server-side apply's rule, kept for
	// these paths only): a write that sends the field's value joins the
	// set, one that sends another value takes the field alone, one that
	// leaves it out leaves the set, and the field clears when the set is
	// empty.
	Shared
	// Keyed is a label, annotation or finalizer owned by key or prefix: an
	// owner's apply replaces every key under its prefixes; a merge patch
	// names keys; a consumer may remove a key it does not own.
	Keyed
)

func (c Class) String() string {
	switch c {
	case Exclusive:
		return "exclusive"
	case Shared:
		return "shared"
	case Keyed:
		return "keyed"
	}
	return "unknown"
}

// Share is one manager's writes to one subresource of an object: "" for
// the object itself, "status" for its status.
type Share struct {
	Manager     string
	Subresource string
}

// Rule declares who writes a path and its subtree. Path is dotted from the
// object's root ("spec.path", "status.metadata.selectedReleaseID"); a
// keyed rule's is "metadata.labels[<key>]", "metadata.annotations[<key>]"
// or "metadata.finalizers[<key>]", where a key ending in "*" is a prefix.
type Rule struct {
	Path  string
	Class Class
	// Shares are who may write the path: the one owner of an exclusive
	// rule, the possible holders of a shared one, the setters of a keyed
	// one.
	Shares []Share
	// Consumers may remove a keyed rule's key (or finalizer) and never set
	// it: the handler of an intent a person set.
	Consumers []Share
}

// Allows reports whether sh is among the rule's shares.
func (r Rule) Allows(sh Share) bool { return slices.Contains(r.Shares, sh) }

// Consumes reports whether sh may remove the rule's key.
func (r Rule) Consumes(sh Share) bool { return slices.Contains(r.Consumers, sh) }

// Table is the rules of each library kind.
type Table struct {
	kinds map[string][]Rule
}

// Kinds are the kinds the table declares, sorted.
func (t *Table) Kinds() []string {
	out := make([]string, 0, len(t.kinds))
	for k := range t.kinds {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Rules are a kind's rules.
func (t *Table) Rules(kind string) []Rule { return t.kinds[kind] }

// Rule is the rule that governs path on kind: of the rules whose path is
// path or an ancestor of it, the longest. A list item's marker ("[]") is
// not part of a rule's path, so a path under a list resolves through the
// list's rule. A keyed path ("metadata.labels[k]") resolves to the keyed
// rule of its key, or of the longest prefix that matches it.
func (t *Table) Rule(kind, path string) (Rule, bool) {
	if field, key, ok := keyedPath(path); ok {
		return t.keyed(kind, field, key)
	}
	path = strings.ReplaceAll(path, "[]", "")
	path = strings.ReplaceAll(path, "[*]", "")
	var best Rule
	found := false
	for _, r := range t.kinds[kind] {
		if r.Class == Keyed {
			continue
		}
		if (path == r.Path || strings.HasPrefix(path, r.Path+".")) && (!found || len(r.Path) > len(best.Path)) {
			best, found = r, true
		}
	}
	return best, found
}

func (t *Table) keyed(kind, field, key string) (Rule, bool) {
	var best Rule
	bestLen := -1
	for _, r := range t.kinds[kind] {
		if r.Class != Keyed {
			continue
		}
		rf, rk, ok := keyedPath(r.Path)
		if !ok || rf != field {
			continue
		}
		match := rk == key
		if p, isPrefix := strings.CutSuffix(rk, "*"); isPrefix {
			match = strings.HasPrefix(key, p)
		}
		if match && len(rk) > bestLen {
			best, bestLen = r, len(rk)
		}
	}
	return best, bestLen >= 0
}

// keyedPath splits "metadata.labels[k]" (and annotations, finalizers) into
// its field and key.
func keyedPath(path string) (field, key string, ok bool) {
	for _, f := range []string{"metadata.labels", "metadata.annotations", "metadata.finalizers"} {
		if rest, found := strings.CutPrefix(path, f+"["); found {
			if i := strings.LastIndex(rest, "]"); i >= 0 {
				return f, rest[:i], true
			}
		}
	}
	return "", "", false
}
