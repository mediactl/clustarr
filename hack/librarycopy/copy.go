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

package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"

	"github.com/mediactl/clustarr/pkg/library"
)

type copyOptions struct {
	namespace string
	page      int64
	dryRun    bool
	// replace deletes a kind's rows before it is copied; without it a kind
	// whose table holds rows is refused.
	replace bool
	// expectEmpty names the kinds that may legitimately read 0 objects
	// (Comic on talos). A real copy of any other kind that reads 0 is
	// refused, so a wrong --namespace cannot write a marker over an empty
	// table.
	expectEmpty map[string]bool
	out         io.Writer
}

// preflight reads the source's first object before anything is deleted or
// marked: the kind must be served (a deleted CRD answers NotFound) and, but
// for a kind named in expectEmpty, must hold something in the namespace.
func preflight(ctx context.Context, dyn dynamic.Interface, sch *library.Schema, o copyOptions) error {
	ri := dyn.Resource(sch.GVK.GroupVersion().WithResource(sch.Resource)).Namespace(o.namespace)
	list, err := ri.List(ctx, metav1.ListOptions{Limit: 1})
	if apierrors.IsNotFound(err) {
		return fmt.Errorf("the apiserver does not serve %s (its CRD is gone: restore it, or leave the kind out of --kind); nothing was deleted or copied: %w", sch.Resource, err)
	}
	if err != nil {
		return fmt.Errorf("list %s before copying: %w", sch.Resource, err)
	}
	if len(list.Items) == 0 && !o.expectEmpty[sch.GVK.Kind] {
		where := "any namespace"
		if o.namespace != "" {
			where = "namespace " + o.namespace
		}
		return fmt.Errorf("the apiserver lists no %s in %s: a copy of nothing would write a marker the manager's start guard trusts. "+
			"Check --namespace; if the kind really is empty, name it in --expect-empty. Nothing was deleted or copied", sch.Resource, where)
	}
	return nil
}

// copyKinds copies each kind in turn and stops at the first that fails.
func copyKinds(ctx context.Context, dyn dynamic.Interface, store *library.Store, kinds []*library.Schema, o copyOptions) error {
	for _, sch := range kinds {
		if err := copyOneKind(ctx, dyn, store, sch, o); err != nil {
			return fmt.Errorf("%s: %w", sch.GVK.Kind, err)
		}
	}
	return nil
}

// copyOneKind copies one kind, and whatever happens removes the outbox rows
// its inserts wrote: a copy that failed halfway has written some, and the
// relay would publish them the day the manager starts.
func copyOneKind(ctx context.Context, dyn dynamic.Interface, store *library.Store, sch *library.Schema, o copyOptions) (err error) {
	kind := sch.GVK.Kind
	if o.dryRun {
		read, _, err := copyKind(ctx, dyn, store, sch, o.namespace, o.page, true)
		fmt.Fprintf(o.out, "%-10s read %6d  wrote %6d  already there %6d\n", kind, read, 0, read)
		if err == nil && read == 0 && !o.expectEmpty[kind] {
			fmt.Fprintf(o.out, "%-10s WARNING: read 0 objects; the real copy refuses this unless the kind is named in --expect-empty (check --namespace)\n", "")
		}
		return err
	}
	if err := preflight(ctx, dyn, sch, o); err != nil {
		return err
	}
	have, err := store.RowCount(ctx, sch, o.namespace)
	if err != nil {
		return err
	}
	if have > 0 && !o.replace {
		return fmt.Errorf("the table already holds %d rows: a copy over them would keep what the apiserver no longer has; pass --replace to delete them first", have)
	}
	eventHead, err := store.EventHead(ctx, kind)
	if err != nil {
		return err
	}
	defer func() {
		dropped, derr := store.DropEventsAfter(context.WithoutCancel(ctx), eventHead, kind)
		if derr != nil {
			err = errors.Join(err, derr)
			return
		}
		fmt.Fprintf(o.out, "%-10s removed %d event rows the copy wrote\n", "", dropped)
	}()
	if have > 0 {
		n, err := store.ReplaceRows(ctx, sch, o.namespace)
		if err != nil {
			return err
		}
		fmt.Fprintf(o.out, "%-10s replaced: %d rows deleted first\n", kind, n)
	}
	read, wrote, err := copyKind(ctx, dyn, store, sch, o.namespace, o.page, false)
	fmt.Fprintf(o.out, "%-10s read %6d  wrote %6d  already there %6d\n", kind, read, wrote, read-wrote)
	if err != nil {
		return err
	}
	if read != wrote {
		return fmt.Errorf("%d of %d objects were already there on a copy that began with an empty table: something else is writing the table", read-wrote, read)
	}
	return store.MarkCopied(ctx, kind, o.namespace, int64(wrote))
}
