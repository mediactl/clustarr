/*
Copyright (C) 2026 The Clustarr Authors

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

package guards

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
	"github.com/mediactl/clustarr/test/installtest"
)

// Plex's tables as init SQL (ADR-0033). cluster-plex's chart ships the
// scripts and renders their ConfigMap; this chart names them in the need it
// declares Plex's database with, and the manager lays them into the
// bootstrap of a Cluster it makes. Neither chart can do it alone, so these
// guards read both.

// plexInitSQLDir is where a cluster-plex chart keeps the scripts.
const plexInitSQLDir = "files/postgres-init-sql"

// plexChartEnv names a cluster-plex chart, a directory, to test this chart
// against in place of the one it vendors: the chart of a cluster-plex
// checkout, before a version with the scripts is published and vendored.
const plexChartEnv = "CLUSTARR_TEST_CLUSTERPLEX_CHART"

// vendoredPlexInitSQL are the scripts the vendored cluster-plex chart ships,
// in the order their names give: none before its 0.6.19.
func vendoredPlexInitSQL(t *testing.T) []string {
	t.Helper()
	tarballs, err := filepath.Glob(filepath.Join(installtest.RepoRoot(t), "charts", "clustarr", "charts", "cluster-plex-*.tgz"))
	require.NoError(t, err)
	require.Len(t, tarballs, 1, "run `make chart-deps`")
	f, err := os.Open(tarballs[0])
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	require.NoError(t, err)
	var names []string
	for tr := tar.NewReader(zr); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		if path.Dir(h.Name) == "cluster-plex/"+plexInitSQLDir && path.Ext(h.Name) == ".sql" {
			names = append(names, path.Base(h.Name))
		}
	}
	sort.Strings(names)
	return names
}

// chartWithPlex is a copy of this chart whose cluster-plex subchart is the
// chart in dir, and the scripts that chart ships.
func chartWithPlex(t *testing.T, dir string) (chart string, scripts []string) {
	t.Helper()
	src := filepath.Join(installtest.RepoRoot(t), "charts", "clustarr")
	chart = filepath.Join(t.TempDir(), "clustarr")
	copyTree := func(from, to string, skip func(rel string) bool) {
		require.NoError(t, filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(from, p)
			if err != nil {
				return err
			}
			if skip != nil && skip(rel) {
				return nil
			}
			if d.IsDir() {
				return os.MkdirAll(filepath.Join(to, rel), 0o755)
			}
			body, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(to, rel), body, 0o644)
		}))
	}
	copyTree(src, chart, func(rel string) bool {
		return strings.HasPrefix(filepath.Base(rel), "cluster-plex-") && filepath.Dir(rel) == "charts"
	})
	copyTree(dir, filepath.Join(chart, "charts", "cluster-plex"), nil)
	entries, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(plexInitSQLDir)))
	require.NoError(t, err, "%s ships no init SQL: a cluster-plex chart from 0.6.19 does", dir)
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".sql" {
			scripts = append(scripts, e.Name())
		}
	}
	sort.Strings(scripts)
	require.NotEmpty(t, scripts)
	return chart, scripts
}

// plexInit is the init SQL of the need Plex's database is declared with,
// and what the manager makes of the declaration.
func plexInit(t *testing.T, out []byte) ([]cnpg.Script, map[string]*unstructured.Unstructured) {
	t.Helper()
	file := declarations(t, out)["plex-db.yaml"]
	decl, err := cnpg.Parse([]byte(file))
	require.NoError(t, err)
	require.Len(t, decl.Needs, 1)
	return decl.Needs[0].Init, managerRenders(t, file, "--database=")
}

// initSQLRefs are the ConfigMap keys a Cluster's bootstrap runs, in order.
func initSQLRefs(t *testing.T, cluster *unstructured.Unstructured) []string {
	t.Helper()
	refs, _, err := unstructured.NestedSlice(cluster.Object, "spec", "bootstrap", "initdb", "postInitApplicationSQLRefs", "configMapRefs")
	require.NoError(t, err)
	var out []string
	for _, r := range refs {
		m := r.(map[string]any)
		out = append(out, m["name"].(string)+"/"+m["key"].(string))
	}
	return out
}

// With the chart this one vendors. One from before the scripts ships none:
// Plex's database is declared as it was, with no init SQL, and its first
// pod loads the schema. One that ships them is held to the same contract as
// a checkout's is below, so vendoring a newer chart needs no new guard.
func TestPlexsInitSQLIsWhatTheVendoredChartShips(t *testing.T) {
	scripts := vendoredPlexInitSQL(t)
	render := func(args ...string) []byte {
		return installtest.RenderChart(t, declaredOn(append([]string{"--set", "cluster-plex.enabled=true"}, args...)...)...)
	}
	if len(scripts) > 0 {
		plexInitSQLContract(t, render, scripts)
		return
	}
	out := render()
	init, objs := plexInit(t, out)
	assert.Empty(t, init, "a cluster-plex chart that ships no init SQL is given none to run")
	assert.Empty(t, initSQLRefs(t, objs["Cluster/clustarr-plex-db"]))
	assert.Nil(t, object(t, out, "ConfigMap", "plex-postgres-init-sql"))
}

// With the chart of a cluster-plex checkout: the one beside this
// repository, or the one the environment names.
func TestPlexsInitSQLIsWhatAClusterPlexChartShips(t *testing.T) {
	dir := os.Getenv(plexChartEnv)
	if dir == "" {
		dir = filepath.Join(installtest.RepoRoot(t), "..", "cluster-plex", "charts", "cluster-plex")
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(plexInitSQLDir))); err != nil {
			t.Skipf("no cluster-plex chart with init SQL at %s: set %s to one (cluster-plex's charts/cluster-plex, from 0.6.19)", dir, plexChartEnv)
		}
	}
	chart, scripts := chartWithPlex(t, dir)
	plexInitSQLContract(t, func(args ...string) []byte {
		// One Plex pod: this chart's values for cluster-plex are the
		// vendored chart's, three pods with Live TV, which a newer
		// cluster-plex chart refuses.
		args = declaredOn(append([]string{"--set", "cluster-plex.enabled=true", "--set", "cluster-plex.plex.replicas=1"}, args...)...)
		return installtest.Run(t, installtest.RepoRoot(t), installtest.FindTool(t, "helm"), append([]string{"template", "clustarr", chart}, args...)...)
	}, scripts)
}

// plexInitSQLContract is what holds between the two charts when
// cluster-plex's ships scripts.
func plexInitSQLContract(t *testing.T, render func(args ...string) []byte, scripts []string) {
	t.Helper()
	out := render()
	const name = "plex-postgres-init-sql"

	// Every script the chart ships, in the files' order, from the
	// ConfigMap that chart renders; and that ConfigMap is rendered, with
	// those keys, or the Cluster would wait for ever on a volume.
	init, objs := plexInit(t, out)
	var want []cnpg.Script
	var refs []string
	for _, s := range scripts {
		want = append(want, cnpg.Script{Key: s, ConfigMap: name})
		refs = append(refs, name+"/"+s)
	}
	assert.Equal(t, want, init)
	cm := object(t, out, "ConfigMap", name)
	require.NotNil(t, cm, "the need names a ConfigMap cluster-plex's chart does not render")
	data, _, _ := unstructured.NestedStringMap(cm.Object, "data")
	assert.ElementsMatch(t, scripts, keys(data))

	// The manager lays them into the bootstrap of the Cluster it makes,
	// and makes no ConfigMap of its own for them: they are cluster-plex's.
	assert.Equal(t, refs, initSQLRefs(t, objs["Cluster/clustarr-plex-db"]))
	for key := range objs {
		assert.NotContains(t, key, "ConfigMap/")
	}
	initdb, _, _ := unstructured.NestedMap(objs["Cluster/clustarr-plex-db"].Object, "spec", "bootstrap", "initdb")
	assert.Equal(t, "plex", initdb["database"], "the scripts run in the database they are for")
	assert.Equal(t, "plex", initdb["owner"], "and make their tables its owner's")

	// The Plex pods are told, so the first one waits for the Database
	// resource and loads nothing over what came with the database.
	var told bool
	for _, o := range installtest.Objects(t, out) {
		if o.GetKind() != "StatefulSet" {
			continue
		}
		containers, _, _ := unstructured.NestedSlice(o.Object, "spec", "template", "spec", "containers")
		for _, c := range containers {
			env, _, _ := unstructured.NestedSlice(c.(map[string]any), "env")
			for _, e := range env {
				if m := e.(map[string]any); m["name"] == "CLUSTERPLEX_POSTGRES_CNPG" {
					told = m["value"] == "true"
				}
			}
		}
	}
	assert.True(t, told, "no Plex pod is told its database is declared")

	// The scripts make their tables in the schema plex: tables anywhere
	// else are the first pod's to load.
	other := render("--set", "cluster-plex.postgres.schema=media")
	init, objs = plexInit(t, other)
	assert.Empty(t, init)
	assert.Empty(t, initSQLRefs(t, objs["Cluster/clustarr-plex-db"]))
	assert.Nil(t, object(t, other, "ConfigMap", name))
}
