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

package manager

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
)

// registeredOffline is the manager exactly as register builds it, with a
// library store that never connects (library.Options.Lazy), so every
// controller takes its library branch, and no API server: nothing starts.
// It answers the recording manager and the remediation loop.
func registeredOffline(t *testing.T) (*recordingManager, *remediation.Reconciler, *library.Store) {
	t.Helper()
	store, err := library.Open(t.Context(), "postgres://clustarr@127.0.0.1:1/none?sslmode=disable", library.Options{Lazy: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	o := testOptions()
	o.Autoscale = false
	o.libraryStore = store
	// The loop's record of its passes, as Run makes it: the loop has its
	// start plan, so it follows each library kind's feed from its head.
	o.progress = &readwrite.Progress{DB: store.DB()}
	var loop *remediation.Reconciler
	o.loop = func(r *remediation.Reconciler) { loop = r }
	mgr, err := ctrl.NewManager(&rest.Config{Host: "http://127.0.0.1:1"}, ctrl.Options{
		Scheme: k8s.MustNewScheme(), Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0",
		// Each test registers the whole manager again in one binary.
		Controller: config.Controller{SkipNameValidation: ptr.To(true)},
	})
	require.NoError(t, err)
	rec := newRecordingManager(mgr)
	_, err = register(t.Context(), rec, membus.New(clockwork.NewRealClock()), o, nil)
	require.NoError(t, err)
	require.NotNil(t, loop, "register built no remediation loop")
	return rec, loop, store
}

// TestEveryLibraryKindSourceAnswersAFeed (the architect's guard 1 on the
// ADR-0025 batch's first envtest round): the remediation loop exactly as
// register builds it -- every planner's, actuator's and item kind's
// sources -- answers a change feed for each source of a library kind: a
// map handler under projector predicates, or a Feed of its own. One that
// does not fails its kind's watch, which stopped the manager 1.35 s after
// it took the lease (2026-12-02: the artist's rollup watch of Album, a
// hand-written predicate.Funcs; the intent sources of Album, Book and
// Audiobook). Falsify with a predicate.Funcs on a library kind's watch.
func TestEveryLibraryKindSourceAnswersAFeed(t *testing.T) {
	_, loop, _ := registeredOffline(t)
	for _, err := range loop.FeedErrors() {
		assert.NoError(t, err)
	}
}

// TestNoManagerControllerWatchesALibraryKindThroughTheCache (the
// architect's guard 2): no controller the manager registers watches a
// library kind through the cache -- a For, Owns, Watches or source.Kind of
// one -- since the manager's cache holds none (E5): its informer is refused
// at start, retried, and fails the controller at its cache sync timeout,
// stopping the manager every two minutes (2026-12-02: librarydelete's For
// of Album, Book and Audiobook). A library kind is watched through its
// change feed (libfeed). The registered sources are read, not the code, so
// an object built at run time (librarydelete's k.newObject()) is seen.
// Falsify by restoring librarydelete's For on its library kinds.
func TestNoManagerControllerWatchesALibraryKindThroughTheCache(t *testing.T) {
	rec, _, store := registeredOffline(t)
	rows := map[reflect.Type]string{}
	scheme := rec.GetScheme()
	for _, sch := range store.Schemas().Sorted() {
		obj, err := scheme.New(sch.GVK)
		require.NoError(t, err)
		rows[reflect.TypeOf(obj)] = sch.GVK.Kind
	}
	controllers := 0
	for _, r := range rec.runnable {
		c := reflect.ValueOf(r)
		if c.Kind() != reflect.Pointer || c.Elem().Kind() != reflect.Struct {
			continue
		}
		watches := c.Elem().FieldByName("startWatches")
		if !watches.IsValid() {
			continue
		}
		controllers++
		name := c.Elem().FieldByName("Name").String()
		for i := range watches.Len() {
			src := watches.Index(i).Elem() // the source behind the interface
			if src.Kind() != reflect.Pointer || src.Elem().Kind() != reflect.Struct || !strings.HasPrefix(src.Elem().Type().Name(), "Kind[") {
				continue
			}
			typ := src.Elem().FieldByName("Type")
			require.True(t, typ.IsValid(), "controller-runtime's source.Kind has no Type field: this guard reads a layout that moved")
			if typ.Kind() == reflect.Interface {
				typ = typ.Elem()
			}
			if kind, ok := rows[typ.Type()]; ok {
				assert.Failf(t, "a library kind watched through the cache", "controller %s watches %s through the manager's cache; follow its change feed (libfeed)", name, kind)
			}
		}
	}
	require.Greater(t, controllers, 20, "no registered controller was read: controller-runtime's controller layout moved")
}
