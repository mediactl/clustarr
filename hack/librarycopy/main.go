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

// Command librarycopy copies the library kinds from a cluster where they are
// still custom resources into the library store (ADR-0024; the cutover
// runbook, docs/runbooks/library-store-cutover.md). It is the one-time tool
// of that cutover and is deleted after it: no release carries a migration
// (owner, 2026-10-07), and a rescan could not restore what the objects hold
// -- a file's probe and transcode provenance, its markers and subtitles, an
// item's grab history (owner, 2026-11-26: "Copy").
//
// Each object is written as it stands: its uid, its creation time, its
// generation, its finalizers, its owners, its spec and its status, and its
// ownership records, so the manager's first apply to it merges with what
// the apiserver recorded and releases nothing. The store's trigger gives it
// a version. A row that is already there is left alone, so the copy can be
// run again after a failure.
//
// It reads with the kubeconfig's context and pages each kind (--page), so
// the manager must be stopped first: an object written after its page was
// read would be copied stale.
//
// Movie, Series, Artist, Author and Comic are the second use of it (ADR-0030,
// docs/runbooks/declared-kinds-into-postgres.md): --kind takes a list and
// defaults to those five, the kinds whose custom resources still exist. The
// real copy refuses to run while the manager holds its lease (it would
// copy objects it is still changing), and removes the library.event rows
// the copy's own inserts wrote: an INSERT that gives an evented column a
// value counts as a move from NULL, and the relay would publish a
// "download-phase" event for every copied row the day the manager starts.
//
// A kind whose table already holds rows is refused unless --replace, which
// deletes them first: a copy made again must not keep a row the apiserver
// no longer has. The copy finishes a kind by writing a row to library.copied;
// the manager of the build that holds the five as rows refuses to start
// while their CRDs are served and a kind has none. The event rows are
// removed even when a kind's copy fails.
//
// --reparent is the way back after the CRDs were deleted (step 9) and
// restored from the dump: they come back under new uids, and the old
// release's collector deletes every child whose owner it finds under
// another uid. Given the dump (old uid by kind and name) and the restored
// objects (new uid by name), it rewrites each row's owner references, in
// every table, from the old uid to the new one, before the old release
// starts. It is a dry run unless --write.
//
//	CLUSTARR_LIBRARY_DSN=... go run ./hack/librarycopy --namespace clustarr-system [--kind Movie,Series] [--dry-run] [--replace]
//	CLUSTARR_LIBRARY_DSN=... go run ./hack/librarycopy --reparent --dump declared-kinds.json [--write]
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
)

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "librarycopy:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	namespace := flag.String("namespace", "", "the namespace to copy; empty copies every namespace")
	only := flag.String("kind", strings.Join(declaredKinds, ","), "the kinds to copy, comma separated (any kind the store holds; verify takes the same list)")
	page := flag.Int64("page", 500, "objects per list page")
	dryRun := flag.Bool("dry-run", false, "read and count; write nothing")
	verify := flag.Bool("verify", false, "read the store alone: decode every row as the manager will and report what a write of it would be refused for")
	leaseNamespace := flag.String("lease-namespace", "clustarr-system", "the namespace of the manager's lease")
	allowRunning := flag.Bool("allow-running-manager", false, "copy although the manager's lease is held (for a rehearsal on a cluster nobody uses)")
	replace := flag.Bool("replace", false, "copy over a kind whose table already holds rows: delete them first (a copy made again after a failure, or after going back); without it a kind with rows is refused")
	reparentMode := flag.Bool("reparent", false, "the way back after the CRDs were deleted and restored under new uids: rewrite the owner references of the rows from the dump's uids to the restored objects' (dry run unless --write; needs --dump)")
	dump := flag.String("dump", "", "reparent: the off-cluster dump (kubectl get ... -o json) taken before the CRDs were deleted")
	write := flag.Bool("write", false, "reparent: write the new owner references (without it, count what would change); a write also deletes the copy markers of the kinds, see --forget-copy")
	expectEmpty := flag.String("expect-empty", "", "the kinds that really hold no objects (Comic on talos), comma separated: a real copy of any other kind that reads 0 is refused, so a wrong --namespace cannot mark an empty table copied")
	forget := flag.Bool("forget-copy", false, "the way back: delete the library.copied markers of --kind (in --namespace, else every namespace's), so the manager's start guard refuses while their CRDs are served until the kinds are copied again (--replace); use it whenever the custom resources become the truth again")
	flag.Parse()

	dsn := os.Getenv(library.EnvDSN)
	if dsn == "" {
		return fmt.Errorf("set $%s to the library store's address (the manager's role)", library.EnvDSN)
	}
	// Migrate: the copy may run before any manager of the new build has.
	store, err := library.Open(ctx, dsn, library.Options{Migrate: !*dryRun && !*verify && !*reparentMode && !*forget})
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	kinds, err := parseKinds(*only, store.Schemas())
	if err != nil {
		return err
	}
	if *verify {
		return verifyRows(ctx, store, *namespace, kinds)
	}
	if *forget && *dryRun {
		return fmt.Errorf("--forget-copy has no dry run")
	}
	if *reparentMode && *dump == "" {
		return fmt.Errorf("--reparent needs --dump")
	}
	cfg, err := ctrl.GetConfig()
	if err != nil {
		return fmt.Errorf("kubeconfig: %w", err)
	}
	if writesRows(*dryRun, *reparentMode, *write, *forget) && !*allowRunning {
		// The copy, the way back's markers and the reparent all write rows
		// the manager is still changing while it holds its lease.
		kc, err := kubernetes.NewForConfig(cfg)
		if err != nil {
			return err
		}
		holder, held, err := managerRunning(ctx, kc, *leaseNamespace, "manager.clustarr.io", time.Now())
		if err != nil {
			return err
		}
		if held {
			return fmt.Errorf("the manager holds its lease (%s): scale it to 0 and wait for the lease to lapse, or pass --allow-running-manager", holder)
		}
	}
	if *forget {
		names := make([]string, 0, len(kinds))
		for _, sch := range kinds {
			names = append(names, sch.GVK.Kind)
		}
		if err := store.ForgetCopied(ctx, *namespace, names...); err != nil {
			return err
		}
		fmt.Printf("forgot the copy markers of %s\n", strings.Join(names, ", "))
		return nil
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return err
	}
	if *reparentMode {
		return reparent(ctx, dyn, store, kinds, reparentOptions{dump: *dump, namespace: *namespace, page: *page, write: *write, out: os.Stdout})
	}
	empty := map[string]bool{}
	for _, k := range strings.Split(*expectEmpty, ",") {
		if k = strings.TrimSpace(k); k != "" {
			empty[k] = true
		}
	}
	for k := range empty {
		known := false
		for _, sch := range kinds {
			known = known || sch.GVK.Kind == k
		}
		if !known {
			return fmt.Errorf("--expect-empty %q is not among the kinds being copied (case matters)", k)
		}
	}

	return copyKinds(ctx, dyn, store, kinds, copyOptions{
		namespace: *namespace, page: *page, dryRun: *dryRun, replace: *replace, expectEmpty: empty, out: os.Stdout,
	})
}

// writesRows says whether a run changes rows the manager is still changing
// while it holds its lease, and so must find the lease lapsed: the real
// copy, the marker deletion and a reparent that writes (a reparent's dry
// run only reads).
func writesRows(dryRun, reparent, write, forget bool) bool {
	switch {
	case forget:
		return true
	case reparent:
		return write
	}
	return !dryRun
}

// declaredKinds are the kinds this use of the tool copies by default.
var declaredKinds = []string{"Movie", "Series", "Artist", "Author", "Comic"}

// parseKinds resolves a comma-separated list of kind names against the
// store's schemas, in the store's order; a name no schema has is an error
// (a typo must not copy nothing).
func parseKinds(list string, all library.Schemas) ([]*library.Schema, error) {
	want := map[string]bool{}
	for _, k := range strings.Split(list, ",") {
		if k = strings.TrimSpace(k); k != "" {
			want[strings.ToLower(k)] = true
		}
	}
	var out []*library.Schema
	for _, sch := range all.Sorted() {
		if want[strings.ToLower(sch.GVK.Kind)] {
			out = append(out, sch)
			delete(want, strings.ToLower(sch.GVK.Kind))
		}
	}
	for k := range want {
		return nil, fmt.Errorf("--kind %q: the store holds no such kind", k)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("--kind names no kind")
	}
	return out, nil
}

// managerRunning reports whether the lease is held and not yet lapsed: a
// holder named and its last renewal within the lease's duration. A manager
// that stopped cleanly released it; one that died holds it until it lapses.
func managerRunning(ctx context.Context, kc kubernetes.Interface, namespace, name string, now time.Time) (holder string, held bool, err error) {
	l, err := kc.CoordinationV1().Leases(namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read the manager's lease: %w", err)
	}
	if l.Spec.HolderIdentity == nil || *l.Spec.HolderIdentity == "" || l.Spec.RenewTime == nil {
		return "", false, nil
	}
	d := 15 * time.Second
	if l.Spec.LeaseDurationSeconds != nil {
		d = time.Duration(*l.Spec.LeaseDurationSeconds) * time.Second
	}
	return *l.Spec.HolderIdentity, l.Spec.RenewTime.Add(d).After(now), nil
}

func copyKind(ctx context.Context, dyn dynamic.Interface, store *library.Store, sch *library.Schema, namespace string, page int64, dryRun bool) (read, wrote int, err error) {
	ri := dyn.Resource(sch.GVK.GroupVersion().WithResource(sch.Resource)).Namespace(namespace)
	opts := metav1.ListOptions{Limit: page}
	for {
		list, err := ri.List(ctx, opts)
		if apierrors.IsNotFound(err) {
			return read, wrote, fmt.Errorf("the apiserver does not serve %s (its CRD is gone: restore it, or leave the kind out of --kind): %w", sch.Resource, err)
		}
		if err != nil {
			return read, wrote, fmt.Errorf("list: %w", err)
		}
		for i := range list.Items {
			read++
			if dryRun {
				continue
			}
			ok, err := store.CopyIn(ctx, sch, &list.Items[i])
			if err != nil {
				return read, wrote, fmt.Errorf("%s/%s: %w", list.Items[i].GetNamespace(), list.Items[i].GetName(), err)
			}
			if ok {
				wrote++
			}
		}
		if list.GetContinue() == "" {
			return read, wrote, nil
		}
		opts.Continue = list.GetContinue()
	}
}

// verifyRows reads every row of the store and answers for each kind how
// many decode into the kind's Go type, as the manager's informers decode
// them (one that does not fails the whole list), and how many a write would
// be refused for, with the first few of each.
func verifyRows(ctx context.Context, store *library.Store, namespace string, kinds []*library.Schema) error {
	scheme := runtime.NewScheme()
	if err := catalogv1.AddToScheme(scheme); err != nil {
		return err
	}
	bad := 0
	for _, sch := range kinds {
		rows, version, err := store.ListRaw(ctx, sch, namespace)
		if err != nil {
			return fmt.Errorf("%s: %w", sch.GVK.Kind, err)
		}
		undecodable, refused := 0, 0
		reasons := map[string]int{}
		for _, r := range rows {
			typed, err := scheme.New(sch.GVK)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(r.Body, typed); err != nil {
				if undecodable++; undecodable <= 5 {
					fmt.Printf("  %s %s/%s does not decode: %v\n", sch.GVK.Kind, r.Namespace, r.Name, err)
				}
				continue
			}
			var obj map[string]any
			if err := json.Unmarshal(r.Body, &obj); err != nil {
				return err
			}
			if errs := sch.Check(obj); len(errs) > 0 {
				if refused++; refused <= 5 {
					fmt.Printf("  %s %s/%s would be refused: %v\n", sch.GVK.Kind, r.Namespace, r.Name, errs.ToAggregate())
				}
				for _, e := range errs {
					reasons[e.Field+": "+string(e.Type)]++
				}
			}
		}
		fmt.Printf("%-10s rows %6d  at version %6d  undecodable %d  refused %d\n", sch.GVK.Kind, len(rows), version, undecodable, refused)
		for reason, n := range reasons {
			fmt.Printf("  %6d  %s\n", n, reason)
		}
		bad += undecodable + refused
	}
	if bad > 0 {
		return fmt.Errorf("%d rows need attention", bad)
	}
	return nil
}
