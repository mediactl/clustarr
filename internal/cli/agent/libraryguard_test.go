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

package agent

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/internal/cli/librarycli"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/library"
)

// TestNoAgentControllerWatchesALibraryKindThroughTheCache (the architect's
// guard 2, widened to the agents): every domain that reads the library,
// built as Run builds it -- its manager options, the store's read-only
// wiring, the domain's registration -- registers no controller that watches
// a library kind through the cache, which holds none (cacheguard.Guarded): a
// watch of one would be refused at start, every retry, until its cache
// sync timeout stopped the agent. The registered sources are read, not the
// code. No API server and no database: nothing starts. Falsify with a
// domain controller that has For(&catalogv1alpha1.Episode{}).
func TestNoAgentControllerWatchesALibraryKindThroughTheCache(t *testing.T) {
	store, err := library.Open(t.Context(), "postgres://clustarr@127.0.0.1:1/none?sslmode=disable", library.Options{Lazy: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	bus := membus.New(clockwork.NewRealClock())
	require.NoError(t, bus.Ensure(context.Background(), events.Default()))
	for _, d := range libraryDomains {
		t.Run(d, func(t *testing.T) {
			if d == "import" {
				requireFFmpeg(t)
			}
			o := domainOptions(t, d)
			opts := managerOptions(o)
			_, err := librarycli.WireReadOnly(&opts, store)
			require.NoError(t, err)
			mgr, err := ctrl.NewManager(&rest.Config{Host: "http://127.0.0.1:1"}, opts)
			require.NoError(t, err)
			rec := &recordingManager{Manager: mgr}
			reg, err := domains[d](context.Background(), rec, bus, o)
			require.NoError(t, err)
			if reg.Close != nil {
				t.Cleanup(func() { _ = reg.Close() })
			}
			for _, f := range libraryWatches(t, rec, store) {
				assert.Failf(t, "a library kind watched through the cache", "%s's %s; read it from the store", d, f)
			}
		})
	}
}

// libraryWatches is every controller rec registered that watches a library
// kind through the cache, as "controller X watches Kind".
func libraryWatches(t *testing.T, rec *recordingManager, store *library.Store) []string {
	t.Helper()
	rows := map[reflect.Type]string{}
	for _, sch := range store.Schemas().Sorted() {
		obj, err := rec.GetScheme().New(sch.GVK)
		require.NoError(t, err)
		rows[reflect.TypeOf(obj)] = sch.GVK.Kind
	}
	var found []string
	for _, r := range rec.added {
		c := reflect.ValueOf(r)
		if c.Kind() != reflect.Pointer || c.Elem().Kind() != reflect.Struct {
			continue
		}
		watches := c.Elem().FieldByName("startWatches")
		if !watches.IsValid() {
			continue
		}
		name := c.Elem().FieldByName("Name").String()
		for i := range watches.Len() {
			src := watches.Index(i).Elem()
			if src.Kind() != reflect.Pointer || src.Elem().Kind() != reflect.Struct || !strings.HasPrefix(src.Elem().Type().Name(), "Kind[") {
				continue
			}
			typ := src.Elem().FieldByName("Type")
			require.True(t, typ.IsValid(), "controller-runtime's source.Kind has no Type field: this guard reads a layout that moved")
			if typ.Kind() == reflect.Interface {
				typ = typ.Elem()
			}
			if kind, ok := rows[typ.Type()]; ok {
				found = append(found, "controller "+name+" watches "+kind)
			}
		}
	}
	return found
}

// TestTheAgentGuardFindsALibraryKindWatch proves the guard above can fail:
// a controller with For(&Episode{}) on an agent's manager is found. It also
// fails if controller-runtime moves the fields the guard reads, which would
// otherwise let the guard pass by reading nothing.
func TestTheAgentGuardFindsALibraryKindWatch(t *testing.T) {
	store, err := library.Open(t.Context(), "postgres://clustarr@127.0.0.1:1/none?sslmode=disable", library.Options{Lazy: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	opts := managerOptions(domainOptions(t, "events"))
	_, err = librarycli.WireReadOnly(&opts, store)
	require.NoError(t, err)
	mgr, err := ctrl.NewManager(&rest.Config{Host: "http://127.0.0.1:1"}, opts)
	require.NoError(t, err)
	rec := &recordingManager{Manager: mgr}
	require.NoError(t, ctrl.NewControllerManagedBy(rec).Named("planted").For(&catalogv1alpha1.Episode{}).
		Complete(reconcile.Func(func(context.Context, reconcile.Request) (reconcile.Result, error) { return reconcile.Result{}, nil })))
	assert.Equal(t, []string{"controller planted watches Episode"}, libraryWatches(t, rec, store))
}
