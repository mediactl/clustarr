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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/mediactl/clustarr/app/remediation/childsync"
	remediationmanager "github.com/mediactl/clustarr/app/remediation/manager"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// crdSchemaGroups are the API groups whose kinds the remediation loop
// applies status to as custom resources (Movie, Series, Artist, Author,
// Comic): their schemas are the cluster's CRDs, not this build's files.
var crdSchemaGroups = []string{"catalog.clustarr.io"}

// How often, and how far apart, the leader tries to open the apply memory
// before it runs without one.
const (
	appliedOpenAttempts = 6
	appliedOpenRetry    = 5 * time.Second
)

// newApplied is the catalog manager's memory of its own status applies,
// kept in the library store so that a manager that starts knows what the
// last one's applies left (ADR-0025, part 5). It is opened and written
// under the lease: a replica of another build must not forget, or write
// into, the memory the leader is using. Until it is open every apply is
// sent, as before there was a memory; if it cannot be opened it stays so.
func newApplied(mgr ctrl.Manager, store *library.Store, cfg *rest.Config) (*readwrite.Applied, error) {
	a := &readwrite.Applied{DB: store.DB(), Manager: string(k8s.ManagerCatalog)}
	err := mgr.Add(k8s.LeaderOnly(func(ctx context.Context) error {
		log := logging.FromContext(ctx)
		var err error
		// The apiserver publishes a group's OpenAPI document a moment after
		// its CRDs are established: a manager started with them asks again.
		for attempt := 0; attempt < appliedOpenAttempts; attempt++ {
			var schemas string
			if schemas, err = appliedSchemas(cfg, store.Storage()); err == nil {
				a.Schemas = schemas
				err = a.Open(ctx)
			}
			if err == nil {
				break
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(appliedOpenRetry):
			}
		}
		if err != nil {
			log.Warn("the apply memory is not used by this manager: every item's apply is sent, as before there was one", "err", err)
			<-ctx.Done()
			return nil
		}
		return a.Run(ctx)
	}))
	if err != nil {
		return nil, fmt.Errorf("manager: add the apply memory: %w", err)
	}
	return a, nil
}

// newChildSync is the containers' child fan-out memo (childsync) kept in
// the library store: a Series, an Artist, an Author or a Comic the last
// manager fanned out is not asked of the metadata gateway again by this
// one (ADR-0025; 5,823 worker-seconds of a start on talos, 2026-11-28). It
// is the apply memory's table under a name of its own, opened under
// childsync.Version and written under the lease, as that memory is; until
// it is open, or if it cannot be opened, each container fans out once in
// this process, as before there was one.
func newChildSync(mgr ctrl.Manager, store *library.Store) (*readwrite.Applied, error) {
	a := &readwrite.Applied{DB: store.DB(), Manager: remediationmanager.ChildSyncManager, Schemas: "childsync/" + childsync.Version}
	err := mgr.Add(k8s.LeaderOnly(func(ctx context.Context) error {
		if err := a.Open(ctx); err != nil {
			logging.FromContext(ctx).Warn("the child fan-out memo is not kept by this manager: each container asks for its list once, as before there was one", "err", err)
			<-ctx.Done()
			return nil
		}
		return a.Run(ctx)
	}))
	if err != nil {
		return nil, fmt.Errorf("manager: add the child fan-out memo: %w", err)
	}
	return a, nil
}

// appliedSchemas names what an apply's result depends on beside its
// declaration: this build's library schemas and the version of the store's
// write code under its storage (library.ApplySemanticsOf), the apiserver's version, and
// the cluster's CRDs of crdSchemaGroups as the apiserver publishes them. The apiserver names each group version's
// OpenAPI document by a hash of its content, so one request tells whether
// any CRD of the group has changed since the memory was made; the manager
// needs no right to read a CustomResourceDefinition for it.
func appliedSchemas(cfg *rest.Config, storage library.Storage) (string, error) {
	lib, err := library.EmbeddedDigest()
	if err != nil {
		return "", err
	}
	dc, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return "", fmt.Errorf("manager: the apply memory's schemas: %w", err)
	}
	paths, err := dc.OpenAPIV3().Paths()
	if err != nil {
		return "", fmt.Errorf("manager: the apply memory's schemas: %w", err)
	}
	var crds []string
	for path, gv := range paths {
		for _, group := range crdSchemaGroups {
			if strings.HasPrefix(path, "apis/"+group+"/") {
				crds = append(crds, path+"="+gv.ServerRelativeURL())
			}
		}
	}
	if len(crds) == 0 {
		return "", fmt.Errorf("manager: the apply memory's schemas: the apiserver publishes no OpenAPI document for %v", crdSchemaGroups)
	}
	sort.Strings(crds)
	// How an apply's result is computed, beside the schemas: this build's
	// store code for a library kind, and the apiserver's for a custom
	// resource (an upgrade can change server-side apply).
	server, err := dc.ServerVersion()
	if err != nil {
		return "", fmt.Errorf("manager: the apply memory's schemas: %w", err)
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\nstore-apply=%d\napiserver=%s\n%s", lib, library.ApplySemanticsOf(storage), server.GitVersion, strings.Join(crds, "\n")))
	return hex.EncodeToString(sum[:]), nil
}
