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
package guards

import (
	"go/types"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// uiListAllowed are the module packages cmd/ui links that import
// container/list, each with why it is not a cache of library data.
var uiListAllowed = map[string]string{
	mod + "pkg/cardigann": "an LRU of compiled regular expressions (regex.go), keyed by pattern: no library data",
}

// TestTheUIHoldsNoArtworkIndexOrCache holds the stateless ui's artwork half
// (the stateless ui design, 2026-12-03, phase 5): /art chooses a variant
// with Info per request and redirects to the public host or reads the blob
// once, so cmd/ui links no pkg/events/objindex (the whole store's KV index,
// ~49,000 records) and no container/list -- the LRU the byte cache was --
// except where uiListAllowed says what the list is for.
func TestTheUIHoldsNoArtworkIndexOrCache(t *testing.T) {
	g := depsGraph(t, mod+"cmd/ui", linuxStatic...)
	g.Require(t, mod+"ui", "anchor: the ui is linked")
	assert.False(t, g.Has(mod+"pkg/events/objindex"), "cmd/ui links pkg/events/objindex: the ui follows no index of the artwork store: %v",
		g.Chain(mod+"pkg/events/objindex"))
	for _, p := range g.Packages() {
		if !strings.HasPrefix(p, mod) {
			continue
		}
		if _, ok := uiListAllowed[p]; ok {
			continue
		}
		for _, imp := range g.Imports(p) {
			assert.NotEqual(t, "container/list", imp, "%s imports container/list: the ui keeps no LRU cache (%v)", p, g.Chain(p))
		}
	}
	for p := range uiListAllowed {
		require.True(t, g.Has(p), "%s is allowed but no longer linked: drop it from uiListAllowed", p)
	}
}

// uiHeldMessages are the fields and package-level variables of the ui's
// packages that do hold a collection of the data service's messages, each
// with why it is not a copy of the library. Key is "<package>.<Type>.<field>"
// or "<package>.<var>".
var uiHeldMessages = map[string]string{}

// TestTheUIHoldsNoCollectionOfTheLibrary: no field of ui.Server and no
// package-level variable of any package under ui/ is, or holds, a slice,
// array or map of pkg/data/pb messages (or of a type that does) -- the shape
// a mirror, a projection or a cache of the library takes. A single message
// field is not a collection. A sync.Map or an interface hides its contents
// from the type, so the guard cannot see into one; uiHeldMessages and this
// comment name the ones that exist (ui.Server.settingsForms holds the
// settings kinds' forms by slug: configuration schema, not library rows).
func TestTheUIHoldsNoCollectionOfTheLibrary(t *testing.T) {
	pkgs := typeCheckClosure(t, mod+"cmd/ui", linuxStatic, func(p string) bool {
		return p == mod+"ui" || strings.HasPrefix(p, mod+"ui/")
	})
	require.NotEmpty(t, pkgs)
	seenServer := false
	for _, tp := range pkgs {
		scope := tp.pkg.Scope()
		for _, name := range scope.Names() {
			switch obj := scope.Lookup(name).(type) {
			case *types.Var:
				if holdsMessageCollection(obj.Type(), map[types.Type]bool{}) {
					key := tp.path + "." + name
					if _, ok := uiHeldMessages[key]; !ok {
						assert.Fail(t, "the ui holds library messages", "package variable %s (%s) holds a collection of pkg/data/pb messages: "+
							"the ui keeps no copy of the library", key, obj.Type())
					}
				}
			case *types.TypeName:
				if tp.path != mod+"ui" || name != "Server" {
					continue
				}
				st, ok := obj.Type().Underlying().(*types.Struct)
				require.True(t, ok)
				seenServer = true
				for i := range st.NumFields() {
					f := st.Field(i)
					if holdsMessageCollection(f.Type(), map[types.Type]bool{}) {
						key := tp.path + ".Server." + f.Name()
						if _, ok := uiHeldMessages[key]; !ok {
							assert.Fail(t, "the ui holds library messages", "ui.Server.%s (%s) holds a collection of pkg/data/pb messages: "+
								"the ui keeps no copy of the library", f.Name(), f.Type())
						}
					}
				}
			}
		}
	}
	require.True(t, seenServer, "anchor: ui.Server was found")
}

// holdsMessageCollection reports whether t is, or contains, a slice, array
// or map whose elements are, or contain, a pkg/data/pb message.
func holdsMessageCollection(t types.Type, seen map[types.Type]bool) bool {
	if seen[t] {
		return false
	}
	seen[t] = true
	switch t := t.(type) {
	case *types.Pointer:
		return holdsMessageCollection(t.Elem(), seen)
	case *types.Named:
		return holdsMessageCollection(t.Underlying(), seen)
	case *types.Slice:
		return containsMessage(t.Elem(), map[types.Type]bool{}) || holdsMessageCollection(t.Elem(), seen)
	case *types.Array:
		return containsMessage(t.Elem(), map[types.Type]bool{}) || holdsMessageCollection(t.Elem(), seen)
	case *types.Map:
		return containsMessage(t.Key(), map[types.Type]bool{}) || containsMessage(t.Elem(), map[types.Type]bool{}) ||
			holdsMessageCollection(t.Elem(), seen)
	case *types.Struct:
		for i := range t.NumFields() {
			if holdsMessageCollection(t.Field(i).Type(), seen) {
				return true
			}
		}
	}
	return false
}

// containsMessage reports whether t is, or contains, a pkg/data/pb message.
func containsMessage(t types.Type, seen map[types.Type]bool) bool {
	if seen[t] {
		return false
	}
	seen[t] = true
	switch t := t.(type) {
	case *types.Pointer:
		return containsMessage(t.Elem(), seen)
	case *types.Named:
		// A message is a struct; pb's enums (ResourceKind and the rest) are
		// integers a list of kinds is made of.
		if _, isStruct := t.Underlying().(*types.Struct); isStruct {
			if pkg := t.Obj().Pkg(); pkg != nil && pkg.Path() == mod+"pkg/data/pb" {
				return true
			}
		}
		return containsMessage(t.Underlying(), seen)
	case *types.Slice:
		return containsMessage(t.Elem(), seen)
	case *types.Array:
		return containsMessage(t.Elem(), seen)
	case *types.Map:
		return containsMessage(t.Key(), seen) || containsMessage(t.Elem(), seen)
	case *types.Struct:
		for i := range t.NumFields() {
			if containsMessage(t.Field(i).Type(), seen) {
				return true
			}
		}
	}
	return false
}
