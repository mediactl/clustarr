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
	"context"
	"slices"
	"strconv"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// StoreIndexCheck is the audit's index check (remediation.IndexChecker;
// the ADR-0025 batch, C4, the architect's condition on D-2): the object an
// audit pass read, run through every extractor registered for its kind,
// against the index rows the leader's indexer stored for it.
func StoreIndexCheck(store *library.Store, reg *libindex.Registry, scheme *runtime.Scheme) remediation.IndexChecker {
	if store == nil {
		return nil
	}
	return storeIndexCheck{store: store, reg: reg, scheme: scheme}
}

type storeIndexCheck struct {
	store  *library.Store
	reg    *libindex.Registry
	scheme *runtime.Scheme
}

// CheckIndex counts each index of obj whose stored values differ from its
// extractor's. Rows computed from another version of the object (the
// indexer behind, or the object written since it was read) say nothing
// and are left.
func (c storeIndexCheck) CheckIndex(ctx context.Context, obj client.Object) {
	gvk, err := apiutil.GVKForObject(obj, c.scheme)
	if err != nil {
		return
	}
	sch := c.store.Schemas().For(gvk)
	fns := c.reg.Registered(gvk)
	if sch == nil || len(fns) == 0 {
		return
	}
	read, err := strconv.ParseInt(obj.GetResourceVersion(), 10, 64)
	if err != nil {
		return
	}
	stored, version, err := c.store.IndexValues(ctx, sch, obj.GetNamespace(), obj.GetName())
	if err != nil {
		logging.FromContext(ctx).Warn("remediation: the audit could not read an object's index rows", "kind", gvk.Kind, "err", err)
		return
	}
	if version != read {
		return
	}
	for name, fn := range fns {
		want := slices.Clone(fn(obj))
		slices.Sort(want)
		want = slices.Compact(want)
		got := stored[name]
		if !slices.Equal(want, got) && (len(want) > 0 || len(got) > 0) {
			metrics.LibraryIndexDrift.WithLabelValues(gvk.Kind, name).Inc()
			logging.FromContext(ctx).Info("remediation: drift: an object's index rows are not its extractor's", "kind", gvk.Kind, "index", name,
				"namespace", obj.GetNamespace(), "name", obj.GetName())
		}
	}
}
