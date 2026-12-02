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
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Wiring points a controller-runtime manager's REST mapper and client at the
// store: the mapper answers for the library kinds, and the client reads and
// writes them there. No cache holds a library kind (pkg/library/ctrlwire's
// Guarded; the owner's ruling of 2026-12-02): a controller follows its
// change feed, and the ui holds the kinds in a view of the feeds (libview).
// A manager's options take it through pkg/library/ctrlwire.
type Wiring struct {
	Store  *Store
	Scheme *runtime.Scheme
	// Client builds the manager's client around the apiserver's. Nil is a
	// client that only reads ([NewReadClient]), an agent's; the manager and
	// the ui set pkg/library/readwrite's, which no agent links.
	Client func(inner client.Client, cached bool, owner string) client.Client
	// OmitManagedFields leaves the ownership records out of what the
	// client reads: every clustarr binary's reads hold none, as its cache's
	// transform held none.
	OmitManagedFields bool
	// Query, when set, is how the manager's client reads the library kinds:
	// from the store, through the byte cache and the index tables, with no
	// informer (the ADR-0025 batch, E4). Read when the client is built.
	Query *Query
}
