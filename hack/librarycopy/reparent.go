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
	"encoding/json"
	"fmt"
	"io"
	"os"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"

	"github.com/mediactl/clustarr/pkg/library"
)

type reparentOptions struct {
	dump      string
	namespace string
	page      int64
	write     bool
	out       io.Writer
}

type objectKey struct{ kind, namespace, name string }

// readDump reads the uid of every object of a `kubectl get ... -o json`
// list (or one object) by kind, namespace and name.
func readDump(path string) (map[objectKey]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list struct {
		Kind  string `json:"kind"`
		Items []struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
				UID       string `json:"uid"`
			} `json:"metadata"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("read the dump %s: %w", path, err)
	}
	if len(list.Items) == 0 {
		return nil, fmt.Errorf("the dump %s holds no items", path)
	}
	out := make(map[objectKey]string, len(list.Items))
	for _, it := range list.Items {
		if it.Metadata.UID == "" {
			return nil, fmt.Errorf("the dump holds %s %s/%s with no uid: it was not made by kubectl get -o json", it.Kind, it.Metadata.Namespace, it.Metadata.Name)
		}
		out[objectKey{it.Kind, it.Metadata.Namespace, it.Metadata.Name}] = it.Metadata.UID
	}
	return out, nil
}

// reparent rewrites, in every table of the store, the owner references that
// name an object of kinds under the uid the dump holds, to name the
// restored object under the uid the apiserver gave it. Nothing is written
// unless o.write; either way it says what it found.
func reparent(ctx context.Context, dyn dynamic.Interface, store *library.Store, kinds []*library.Schema, o reparentOptions) error {
	old, err := readDump(o.dump)
	if err != nil {
		return err
	}
	verb := "would rewrite"
	if o.write {
		verb = "rewrote"
	}
	var total int64
	for _, parent := range kinds {
		ri := dyn.Resource(parent.GVK.GroupVersion().WithResource(parent.Resource)).Namespace(o.namespace)
		restored := map[objectKey]string{}
		opts := metav1.ListOptions{Limit: o.page}
		for {
			list, err := ri.List(ctx, opts)
			if apierrors.IsNotFound(err) {
				return fmt.Errorf("the apiserver does not serve %s: restore its CRD and the objects first", parent.Resource)
			}
			if err != nil {
				return fmt.Errorf("%s: list: %w", parent.GVK.Kind, err)
			}
			for _, it := range list.Items {
				restored[objectKey{parent.GVK.Kind, it.GetNamespace(), it.GetName()}] = string(it.GetUID())
			}
			if list.GetContinue() == "" {
				break
			}
			opts.Continue = list.GetContinue()
		}
		var mapped, same, missing int
		var rewritten int64
		for key, oldUID := range old {
			if key.kind != parent.GVK.Kind {
				continue
			}
			newUID, ok := restored[key]
			switch {
			case !ok:
				missing++
				continue
			case newUID == oldUID:
				same++
				continue
			}
			mapped++
			for _, child := range store.Schemas().Sorted() {
				n, err := store.Reparent(ctx, child, library.OwnerRef{Namespace: key.namespace, Kind: key.kind, Name: key.name, UID: oldUID}, newUID, o.write)
				if err != nil {
					return err
				}
				if n > 0 {
					fmt.Fprintf(o.out, "  %s %s/%s: %s %d %s rows from %s to %s\n", key.kind, key.namespace, key.name, verb, n, child.GVK.Kind, oldUID, newUID)
				}
				rewritten += n
			}
		}
		total += rewritten
		if o.write {
			// The restored objects are under new uids: the rows' marker said
			// they were the apiserver's under their old ones. Going forward
			// again needs --replace, which copies the restored objects.
			if err := store.ForgetCopied(ctx, o.namespace, parent.GVK.Kind); err != nil {
				return err
			}
		}
		fmt.Fprintf(o.out, "%-10s restored under a new uid %6d  same uid %6d  in the dump, not restored %6d  child rows %s %6d\n",
			parent.GVK.Kind, mapped, same, missing, verb, rewritten)
	}
	if !o.write {
		fmt.Fprintf(o.out, "dry run: %d child rows would change; pass --write to rewrite them\n", total)
	}
	return nil
}
