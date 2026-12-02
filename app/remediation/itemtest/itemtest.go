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

// Package itemtest runs the remediation loop's item path without its file
// planners, for the item packages' envtests (loop spec §3.12). It is test
// support: only _test.go files import it, so no binary links it.
package itemtest

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/test/librarytest"
)

// Start registers on mgr one controller, "itemtest", that runs items exactly
// as the loop runs them -- remediation.ItemReconciler's sources (each item's
// Watches and the item arm of the MediaFile source) and its dispatch -- and
// none of the loop's file planners, so a test may write a MediaFile's status
// itself and watch the item follow. The name check is skipped, so every
// test in a binary may start one. The caller registers the indexes the
// items read (mfindex.Register and the item packages' RegisterIndexes) and
// starts mgr.
func Start(mgr manager.Manager, items map[remediation.KeyKind]rollup.Item) error {
	// The item path follows the library kinds' feeds, from the store of
	// the manager's control plane.
	store, err := librarytest.StoreFor(mgr.GetConfig())
	if err != nil {
		return err
	}
	// Its floors are the heads now, before the test writes what it must see.
	floors, err := librarytest.Floors(context.Background(), store)
	if err != nil {
		return err
	}
	ir := &remediation.ItemReconciler{Items: items, Library: store, FeedFloors: floors}
	b, err := ir.Watch(mgr, builder.TypedControllerManagedBy[remediation.Key](mgr).Named("itemtest"), map[string]bool{})
	if err != nil {
		return err
	}
	return b.WithOptions(controller.TypedOptions[remediation.Key]{SkipNameValidation: new(true), RecoverPanic: new(true)}).
		Complete(ir)
}
