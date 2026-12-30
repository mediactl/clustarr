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

// Package librarycli is what the manager's and the agents' commands share
// to reach the library store (ADR-0024): its address and an agent's
// read-only wiring. It is apart from pkg/k8s so that package,
// which every reconciler links, links no database driver.
package librarycli

import (
	"context"
	"errors"
	"os"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/cacheguard"
	"github.com/mediactl/clustarr/pkg/library/ctrlwire"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/postgres"
)

// Address is the library store's address, nil with none: --library-dsn,
// else $CLUSTARR_LIBRARY_DSN, and the file that holds it,
// --library-dsn-file, else $CLUSTARR_LIBRARY_DSN_FILE. With a file the
// address is read there for every connection (postgres.From), so a
// password that is rotated is followed with no restart, and the first
// stands while the file holds none. The address carries a password, so
// neither flag has a default: one would print in --help.
func Address(o k8s.Options) postgres.Address {
	dsn := strings.TrimSpace(o.LibraryDSN)
	if dsn == "" {
		dsn = os.Getenv(library.EnvDSN)
	}
	file := strings.TrimSpace(o.LibraryDSNFile)
	if file == "" {
		file = os.Getenv(library.EnvDSNFile)
	}
	return postgres.From(dsn, file)
}

// Open connects to the library store. Migrating is the manager's: it alone
// creates the schema; every other process opens what it made.
func Open(ctx context.Context, o k8s.Options, lo library.Options) (*library.Store, error) {
	at := Address(o)
	if at == nil {
		return nil, errors.New("the library store has no address: set --library-dsn or $" + library.EnvDSN +
			", or --library-dsn-file or $" + library.EnvDSNFile)
	}
	return library.OpenAt(ctx, at, lo)
}

// WireReadOnly points an agent's manager at the library store: its REST
// mapper, and a client that reads the library kinds there and refuses every
// write. The agents' ReadOnly wrapper goes outside it, so a write is
// refused and counted as a write to any kind is. The manager and the ui,
// which write the store, wire pkg/library/readwrite instead: no agent links
// that package.
//
// The agent's cache holds no library kind (cacheguard.Guarded), as the
// manager's holds none: a Get reads the store, and a List by a declared
// index reads the kind's index table, whose rows the manager's indexer
// keeps with the same extractors (the ADR-0025 batch, E4; the owner's
// ruling of 2026-12-02 that every library-kind informer goes). Its
// IndexField on a library kind only names the index (libindex), so a
// MatchingFields on it finds the extractor; it builds no informer.
func WireReadOnly(opts *ctrl.Options, store *library.Store) (*library.Wiring, error) {
	// AgentManagerOptions set the read-only constructor; it is rebuilt
	// below around the library's client.
	opts.NewClient = nil
	w := &library.Wiring{Store: store, Scheme: opts.Scheme, OmitManagedFields: true}
	// No byte cache: an agent follows no feed to keep one. No indexer
	// wait: an agent keeps no index rows, and a list waits for the index
	// to be usable.
	query := &library.Query{Index: func(gvk schema.GroupVersionKind, name string) (func(client.Object) []string, bool) {
		fn, ok := libindex.Registered(gvk)[name]
		return fn, ok
	}}
	w.Query = query
	w.Client = func(inner client.Client, cached bool, _ string) client.Client {
		return library.NewReadClient(inner, store, cached).WithQuery(query)
	}
	if err := ctrlwire.Apply(w, opts); err != nil {
		return nil, err
	}
	schemas := store.Schemas()
	opts.NewCache = libindex.NewCache(cacheguard.Guarded(opts.NewCache, schemas, opts.Scheme), opts.Scheme,
		func(gvk schema.GroupVersionKind) bool { return schemas.For(gvk) != nil }, libindex.Default)
	inner := opts.NewClient
	opts.NewClient = func(cfg *rest.Config, o client.Options) (client.Client, error) {
		c, err := inner(cfg, o)
		if err != nil {
			return nil, err
		}
		return k8s.ReadOnly(c), nil
	}
	return w, nil
}
