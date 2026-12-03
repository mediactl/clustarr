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

package bundle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	indexac "github.com/mediactl/clustarr/api/applyconfiguration/index/v1alpha1"
	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/pkg/cardigann"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// LabelBundled marks an IndexerDefinition the loader created from the
// bundle, and so may update. See the package doc.
const LabelBundled = "index.clustarr.io/bundled"

// Loader applies a bundle directory's definitions as IndexerDefinitions.
type Loader struct {
	// Client reads and writes IndexerDefinitions.
	Client client.Client

	// Dir is the bundle directory (--cardigann-definitions-dir).
	Dir string

	// FS overrides Dir for a test; nil reads Dir from disk.
	FS fs.FS
}

// Result counts one SyncOnce.
type Result struct {
	Applied   int // created or updated
	Unchanged int // already the bundle's definition, byte for byte: nothing sent
	Kept      int // an operator's same-named object, left alone
	Refused   int // files LoadBundle refused, or ids with no valid name
}

// Run syncs the bundle once, then waits for ctx: a bundle changes with a
// redeploy, and a restart reloads it. A directory that cannot be read ends
// the Run with an error, which stops the manager.
func (l *Loader) Run(ctx context.Context) error {
	res, err := l.SyncOnce(ctx)
	if err != nil {
		return err
	}
	logging.FromContext(ctx).Info("bundle: Cardigann definitions loaded",
		"dir", l.Dir, "applied", res.Applied, "unchanged", res.Unchanged, "kept", res.Kept, "refused", res.Refused)
	<-ctx.Done()
	return nil
}

// loadBundle is cardigann.LoadBundle, swapped by the test that counts the
// parses.
var loadBundle = cardigann.LoadBundle

// SyncOnce loads the bundle and applies every accepted definition -- unless
// every one is already applied (applied), when it parses nothing.
func (l *Loader) SyncOnce(ctx context.Context) (Result, error) {
	ctx, span := tracing.Start(ctx, "bundle.Loader.SyncOnce")
	defer span.End()
	log := logging.FromContext(ctx)

	fsys := l.FS
	if fsys == nil {
		fsys = os.DirFS(l.Dir)
	}
	if res, ok, err := l.applied(ctx, fsys); err != nil || ok {
		if err != nil {
			tracing.RecordError(span, err)
		}
		return res, err
	}
	defs, issues, err := loadBundle(fsys)
	if err != nil {
		tracing.RecordError(span, err)
		return Result{}, fmt.Errorf("bundle: load %s: %w", l.Dir, err)
	}

	var res Result
	for _, issue := range issues {
		res.Refused++
		log.Warn("bundle: refused a definition", "file", issue.File, "reason", issue.Err.Error())
	}
	seen := map[string]string{}
	for _, def := range defs {
		name := cardigann.ObjectName(def.ID())
		if name == "" {
			res.Refused++
			log.Warn("bundle: refused a definition whose id yields no object name", "file", def.File, "id", def.ID())
			continue
		}
		if first, dup := seen[name]; dup {
			res.Refused++
			log.Warn("bundle: refused a definition whose object name another already has",
				"file", def.File, "name", name, "first", first)
			continue
		}
		seen[name] = def.File

		var existing indexv1alpha1.IndexerDefinition
		err := l.Client.Get(ctx, client.ObjectKey{Name: name}, &existing)
		switch {
		case err == nil && existing.Labels[LabelBundled] != "true":
			res.Kept++
			log.Info("bundle: an IndexerDefinition of this name is not the bundle's; leaving it",
				"name", name, "file", def.File)
			continue
		case err != nil && !apierrors.IsNotFound(err):
			tracing.RecordError(span, err)
			return res, fmt.Errorf("bundle: get IndexerDefinition %s: %w", name, err)
		case err == nil && current(&existing, def.YAML):
			// The bundle's own object already says this, so an apply would
			// change nothing and still cost the apiserver a request and a
			// merge: 752 of them at every leader start on talos, with the
			// bundle changing only at a redeploy (ADR-0025, part 4). The
			// read is the manager's cache, which costs the apiserver
			// nothing.
			res.Unchanged++
			continue
		}

		ac := indexac.IndexerDefinition(name).
			WithLabels(map[string]string{LabelBundled: "true"}).
			WithSpec(indexac.IndexerDefinitionSpec().WithYAML(string(def.YAML)))
		if _, err := k8s.Apply(ctx, l.Client, k8s.ManagerIndex, ac); err != nil {
			tracing.RecordError(span, err)
			return res, fmt.Errorf("bundle: apply IndexerDefinition %s: %w", name, err)
		}
		res.Applied++
	}
	return res, nil
}

// current reports whether existing already says yaml: its spec.yaml, or --
// in the manager, whose cache keeps no spec.yaml
// (clients.StripDefinitionYAML) -- the digest its reconciler recorded for
// the generation it holds. A digest of an older generation is not current:
// the apply goes ahead, as it would have for a differing spec.
func current(existing *indexv1alpha1.IndexerDefinition, yaml []byte) bool {
	if existing.Spec.YAML != "" {
		return existing.Spec.YAML == string(yaml)
	}
	sum := sha256.Sum256(yaml)
	return existing.Status.Sha256 != "" && existing.Status.ObservedGeneration == existing.Generation &&
		existing.Status.Sha256 == hex.EncodeToString(sum[:])
}

// applied reports whether every definition the bundle would apply is
// already its IndexerDefinition, byte for byte -- or an operator's object of
// that name, which the load would leave alone -- so the start parses none
// of it: the files are matched to their objects by the id line alone
// (cardigann.ScanBundle), and only a definition that differs, or has no
// object, sends the start down the whole load. The bundle changes only with
// a build; parsing and validating all 752 definitions at every start was
// 24% of a manager start's CPU on talos (the architect, 2026-12-02), and the
// embedded corpus is validated at build time instead
// (TestEveryEmbeddedDefinitionLoads). An id the line misreads names another
// object, whose bytes differ: the whole load, never a skip. The reads are
// the manager's cache.
func (l *Loader) applied(ctx context.Context, fsys fs.FS) (Result, bool, error) {
	scanned, dups, ok, err := cardigann.ScanBundle(fsys)
	if err != nil {
		return Result{}, false, fmt.Errorf("bundle: scan %s: %w", l.Dir, err)
	}
	if !ok {
		return Result{}, false, nil
	}
	res := Result{Refused: dups}
	seen := make(map[string]bool, len(scanned))
	for _, d := range scanned {
		name := cardigann.ObjectName(d.ID)
		if name == "" || seen[name] {
			return Result{}, false, nil
		}
		seen[name] = true
		var existing indexv1alpha1.IndexerDefinition
		err := l.Client.Get(ctx, client.ObjectKey{Name: name}, &existing)
		switch {
		case apierrors.IsNotFound(err):
			return Result{}, false, nil
		case err != nil:
			return Result{}, false, fmt.Errorf("bundle: get IndexerDefinition %s: %w", name, err)
		case existing.Labels[LabelBundled] != "true":
			res.Kept++
		case current(&existing, d.YAML):
			res.Unchanged++
		default:
			return Result{}, false, nil
		}
	}
	return res, true, nil
}
