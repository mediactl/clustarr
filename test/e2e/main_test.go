//go:build e2e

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

// Package e2e is the end-to-end suite: real CRs, real controllers, real NATS
// and real files on a real kind cluster's /data mount. It is the only thing
// that satisfies the project's standing rule that nothing is finished until
// it is proven end to end (CLAUDE.md; the remaining-work plan's Phase H).
//
// # How it reaches the cluster
//
// The test binary runs on the HOST, against the kind kubeconfig context. It
// can reach exactly two things: the API server, and the host directory kind
// mounts at /data. There are no extraPortMappings for NATS (4222/8222) or
// for any Service, so a scenario observes the system only through the
// Kubernetes API and through files under $CLUSTARR_DATA_DIR. Nothing here
// dials NATS or a fixture Service; NATS readiness is read from its
// StatefulSet's status, mirroring hack/kind.sh's own wait_for_nats.
//
// # What it refuses to do
//
// A scenario never installs anything. TestMain gates on the cluster already
// being complete -- 27 CRDs, a ready NATS StatefulSet, every Clustarr
// Deployment Available -- and exits non-zero with an explanation otherwise.
// That gate is structurally impossible to exercise under envtest, which runs
// no kube-controller-manager and therefore never populates
// Deployment.status.conditions (docs/research/k8s.md §8); hack/e2e.sh is what
// makes it true.
package e2e

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/client/config"

	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/fixtures/seed"
)

// KubeContext is the kind context hack/kind.sh creates: kind-clustarr, or
// kind-$KIND_CLUSTER_NAME, the cluster hack/e2e.sh brought up and loaded.
// A suite run against a cluster other than the one hack/e2e.sh prepared
// tests workloads it did not deploy (2026-12-02: a second cluster's run
// asserted against the first's).
var KubeContext = "kind-" + cmp.Or(os.Getenv("KIND_CLUSTER_NAME"), "clustarr")

const (
	// Namespace is where every Clustarr Deployment and every CR this suite
	// creates lives; config/default declares exactly one namespace.
	Namespace = "clustarr-system"

	// PartOfLabel selects everything config/crd, config/manager and
	// config/e2e label as belonging to Clustarr.
	PartOfLabel = "app.kubernetes.io/part-of"

	// PartOfValue is that label's value.
	PartOfValue = "clustarr"

	// QualityProfileName is the profile config/e2e/quality-profile.yaml
	// installs and every scenario's Movie/Series references.
	QualityProfileName = "e2e-any"

	// gateTimeout bounds each individual readiness poll.
	gateTimeout = 5 * time.Minute

	// gatePollInterval is how often each readiness poll re-checks.
	gatePollInterval = 2 * time.Second
)

// k8sClient is built once in TestMain and only read afterwards.
var k8sClient client.Client

// libraryStore is the store k8sClient's library kinds live in: a scenario that
// asserts what the rows hold (typed columns, index rows) reads it with SQL.
var libraryStore *library.Store

func TestMain(m *testing.M) {
	// gate() owns every deferred cleanup, because os.Exit skips defers:
	// TestMain itself does nothing but translate its verdict into an exit
	// code and, when the cluster is ready, hand off to m.Run.
	if code := gate(); code != 0 {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// gate builds the client and refuses to let any scenario run against an
// incomplete cluster. It returns 0 when the suite may proceed.
func gate() int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*gateTimeout)
	defer cancel()

	cfg, err := ctrlconfig.GetConfigWithContext(KubeContext)
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e: kubeconfig context %q not reachable: %v\n", KubeContext, err)
		fmt.Fprintln(os.Stderr, "e2e: run hack/e2e.sh, not `go test` directly, unless a kind cluster named clustarr is already up")
		return 1
	}

	scheme := k8s.MustNewScheme()
	// pkg/k8s's scheme covers every group a MANAGER needs; the CRD-count
	// gate is the one thing only a test asks for, so apiextensions is added
	// here rather than widening the production scheme.
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: register apiextensions scheme: %v\n", err)
		return 1
	}
	// networking/v1 likewise, for egress_test.go's NetworkPolicy check.
	if err := networkingv1.AddToScheme(scheme); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: register networking scheme: %v\n", err)
		return 1
	}

	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e: build client: %v\n", err)
		return 1
	}
	// The library kinds (ADR-0024) are rows in the cluster's library store,
	// not resources of its apiserver: the suite reads and writes them where
	// the manager does. hack/e2e.sh forwards the store's primary and exports
	// its address.
	dsn := os.Getenv(library.EnvDSN)
	if dsn == "" {
		fmt.Fprintf(os.Stderr, "e2e: $%s is unset: hack/e2e.sh forwards the library store and exports its address before `make e2e` runs\n", library.EnvDSN)
		return 1
	}
	store, err := library.Open(ctx, dsn, library.Options{})
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e: open the library store: %v\n", err)
		return 1
	}
	k8sClient = readwrite.NewClient(c, store, false, ownership.DefaultOwner)
	libraryStore = store

	if err := checkDataDir(); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: %v\n", err)
		fmt.Fprintln(os.Stderr, "e2e: hack/e2e.sh must export CLUSTARR_DATA_DIR and seed the fixture clip before `make e2e` runs")
		return 1
	}

	if err := waitReady(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: cluster not ready: %v\n", err)
		fmt.Fprintln(os.Stderr, "e2e: a scenario never installs anything itself -- hack/e2e.sh must finish CRDs, NATS and every Deployment before `make e2e` runs")
		return 1
	}

	return 0
}

// checkDataDir proves the host side of the hostPath mount is usable before
// any scenario plants a file into it, and that hack/e2e.sh seeded the probe
// clip. Both failures are setup mistakes with unhelpful symptoms hours later
// (an empty catalog, a scan that matched nothing), so they are caught here.
func checkDataDir() error {
	dir := dataDirOrEmpty()
	if dir == "" {
		return fmt.Errorf("CLUSTARR_DATA_DIR is unset")
	}
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("CLUSTARR_DATA_DIR %q is not usable: %w", dir, err)
	}
	clip := filepath.Join(dir, fixtureDirName, seed.ClipName)
	info, err := os.Stat(clip)
	if err != nil {
		return fmt.Errorf("the seeded probe clip %q is missing: %w", clip, err)
	}
	if info.Size() < seed.MinMediaBytes {
		return fmt.Errorf(
			"the seeded probe clip %q is %d bytes, under pkg/fsops's %d-byte sample threshold: "+
				"every planted file would be classified as a sample and skipped",
			clip, info.Size(), seed.MinMediaBytes)
	}
	// The torznab-stub appends its request log here, and scenario 17 reads it
	// from the host side to prove the fixture was contacted on THIS run. The
	// directory is created by `clustarr-e2e-fixtures seed`, as the host user,
	// because the stub pod cannot create it: it runs as uid/gid 1000 against a
	// hostPath directory it does not own. A fixture image predating that
	// change leaves this absent, which would otherwise surface as an empty
	// request log and an assertion nobody can explain.
	reqDir := filepath.Join(dir, fixtureDirName, seed.TorznabDirName)
	if _, err := os.Stat(reqDir); err != nil {
		return fmt.Errorf("the torznab request-log directory %q is missing "+
			"(rebuild the fixture image: `clustarr-e2e-fixtures seed` creates it): %w", reqDir, err)
	}
	return nil
}

// waitReady is the "TestMain refuses to run" gate: 27 CRDs installed, NATS's
// StatefulSet has a ready replica, and every Clustarr Deployment reports
// Available=True. It cannot be exercised under envtest (docs/research/k8s.md
// §8: no kube-controller-manager, so Deployment.status.conditions never
// populates) -- only against a real cluster.
func waitReady(ctx context.Context) error {
	if err := wait.PollUntilContextTimeout(ctx, gatePollInterval, gateTimeout, true, crdsInstalled); err != nil {
		return fmt.Errorf("CRDs: %w", err)
	}
	if err := wait.PollUntilContextTimeout(ctx, gatePollInterval, gateTimeout, true, natsReady); err != nil {
		return fmt.Errorf("NATS: %w", err)
	}
	if err := wait.PollUntilContextTimeout(ctx, gatePollInterval, gateTimeout, true, deploymentsAvailable); err != nil {
		return fmt.Errorf("Deployments: %w", err)
	}
	return nil
}

// crdKustomization is the list of CRDs config/default installs, and
// hack/e2e.sh with it (config/e2e builds on config/default).
const crdKustomization = "../../config/crd/kustomization.yaml"

// expectedCRDs is the number of CRDs the tree declares: config/crd's
// kustomization's "- bases/..." entries. Counted, not restated: a constant
// fell behind the tree (26 against 29 when the Plex sharing kinds were
// added, 2026-12-02), and every run's gate then waited out its timeout.
func expectedCRDs() (int, error) {
	b, err := os.ReadFile(crdKustomization)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", crdKustomization, err)
	}
	n := 0
	for line := range strings.Lines(string(b)) {
		if strings.HasPrefix(strings.TrimSpace(line), "- bases/") {
			n++
		}
	}
	return n, nil
}

func crdsInstalled(ctx context.Context) (bool, error) {
	want, err := expectedCRDs()
	if err != nil {
		return false, err
	}
	var list apiextensionsv1.CustomResourceDefinitionList
	if err := k8sClient.List(ctx, &list, client.MatchingLabels{PartOfLabel: PartOfValue}); err != nil {
		//nolint:nilerr // keep polling: the apiserver may still be settling
		return false, nil
	}
	return len(list.Items) == want, nil
}

// natsReady mirrors hack/kind.sh's wait_for_nats (`rollout status
// statefulset/nats`) through the API rather than dialing 4222, which the
// test process cannot reach: kind publishes no port for it.
func natsReady(ctx context.Context) (bool, error) {
	var sts appsv1.StatefulSet
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: "nats"}, &sts); err != nil {
		//nolint:nilerr // keep polling
		return false, nil
	}
	return sts.Status.ReadyReplicas >= 1, nil
}

// deploymentRoster is every Deployment config/e2e must produce: the nine
// Clustarr workloads (config/manager/*.yaml -- the manager, the six agents,
// markers and the ui; the services the manager-agent split replaced are
// gone, and a roster still naming them refused every run, smoke
// re-verification 2026-10-08) plus every fixture stub Deployment the
// overlay adds (config/e2e/*.yaml). It is checked BY NAME,
// not just counted, for the reason deploymentsAvailable's own doc comment
// below gives: Available=True on its own cannot tell "the roster is
// complete" from "the roster is short one Deployment nobody noticed was
// missing or scaled to zero". Kept in one place, alongside hack/e2e.sh's
// WORKLOADS array (a shell array cannot import this constant, so the two
// are kept in sync by hand; a name added to one belongs in the other).
var deploymentRoster = []string{
	"manager", "agent-catalog", "agent-events", "agent-metadata",
	"agent-import", "agent-index", "agent-caption", "markers", "ui",
	"tmdb-stub", "tvdb-stub", "torznab-stub", "seeder", "nntp-stub-a", "nntp-stub-b",
	"opensubtitles-stub", "gestdown-stub", "cardigann-stub", "importlist-stub",
	"nonvideo-stub", "httpproxy-stub", "iptv-stub",
}

// deploymentsAvailable reports whether every Deployment named in
// deploymentRoster exists in Namespace AND carries Available=True.
//
// Available=True alone is not enough. Kubernetes reports Available=True for
// replicas: 0 (verified against a real cluster -- `kubectl scale
// deployment/ui --replicas=0` leaves Available=True, Progressing=True),
// because zero of zero replicas are indeed available -- so a Deployment an
// overlay mis-scaled to zero sails through a bare Available check. And a
// Deployment missing from the cluster ENTIRELY (a kustomization.yaml that
// forgot to list a new fixture's manifest, the exact mistake this file's
// own history records -- see the package doc comment's "What it can reach"
// discussion) is indistinguishable from "everything deployed is healthy"
// to a check that only iterates whatever the List call happened to return:
// zero unhealthy items among zero relevant items is vacuously true. Both
// gaps need a roster to check names against, not a count or a condition;
// deploymentRoster above is that roster.
func deploymentsAvailable(ctx context.Context) (bool, error) {
	var list appsv1.DeploymentList
	if err := k8sClient.List(ctx, &list, client.InNamespace(Namespace), client.MatchingLabels{PartOfLabel: PartOfValue}); err != nil {
		//nolint:nilerr // keep polling
		return false, nil
	}
	byName := make(map[string]*appsv1.Deployment, len(list.Items))
	for i := range list.Items {
		byName[list.Items[i].Name] = &list.Items[i]
	}
	for _, name := range deploymentRoster {
		d, ok := byName[name]
		if !ok || !deploymentAvailable(d) {
			return false, nil
		}
	}
	return true, nil
}

func deploymentAvailable(d *appsv1.Deployment) bool {
	for _, c := range d.Status.Conditions {
		if c.Type == appsv1.DeploymentAvailable && c.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}
