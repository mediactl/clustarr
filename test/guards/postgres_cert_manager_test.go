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

package guards

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
	"github.com/mediactl/clustarr/test/installtest"
)

// A declared Cluster's certificates issued by cert-manager
// (postgres.cnpg.certManager, ADR-0033). Like the Cluster, the Certificates
// and the Issuers are the manager's to declare and not the chart's to
// render, so these guards go through both, as postgres_declared_test.go's
// do.

// certifiedOn is declaredOn with the Cluster's certificates handed to
// cert-manager.
func certifiedOn(args ...string) []string {
	return declaredOn(append([]string{"--set", "postgres.cnpg.certManager.enabled=true"}, args...)...)
}

// ofCertManager are the rendered objects cert-manager would act on.
func ofCertManager(t *testing.T, out []byte) []string {
	t.Helper()
	var got []string
	for _, o := range installtest.Objects(t, out) {
		if o.GetObjectKind().GroupVersionKind().Group == cnpg.CertManagerGroup {
			got = append(got, o.GetKind()+"/"+o.GetName())
		}
	}
	return got
}

// postgresRole is what the manager's pod may do to declare its databases.
func postgresRole(t *testing.T, out []byte) map[installtest.Grant]bool {
	t.Helper()
	role := &rbacv1.Role{}
	require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(object(t, out, "Role", "clustarr-manager-postgres").Object, role))
	return installtest.GrantsOf(role.Rules)
}

// The chart renders no Certificate and no Issuer: it says, in the
// declaration, that cert-manager issues the Cluster's certificates, and the
// manager declares them before the Cluster. With no issuer named that is
// the whole chain of CloudNativePG's sample: a self-signed Issuer, an
// authority of the Cluster's own, the Issuer that signs with it, and the
// server's certificate, whose Secret the Cluster names twice.
func TestCertificatesAreDeclaredByTheManagerAndNotRendered(t *testing.T) {
	out := installtest.RenderChart(t, certifiedOn()...)
	assert.Empty(t, ofCertManager(t, out), "the chart renders nothing cert-manager acts on")

	objs := managerDeclares(t, declarations(t, out)["postgres.yaml"])
	for _, key := range []string{
		"Issuer/clustarr-postgres-selfsigned",
		"Certificate/clustarr-postgres-server-ca",
		"Issuer/clustarr-postgres-server-ca",
		"Certificate/clustarr-postgres-server-cert",
	} {
		require.NotNil(t, objs[key], key)
		assert.Equal(t, cnpg.CertManagerGroup+"/"+cnpg.CertManagerVersion, objs[key].GetAPIVersion(), key)
	}
	for key := range objs {
		assert.NotContains(t, key, "client", "the replicas' certificate stays CloudNativePG's unless asked for")
	}

	server := objs["Certificate/clustarr-postgres-server-cert"]
	assert.Equal(t, "clustarr-postgres-server-cert", nested(t, server.Object, "spec", "secretName"))
	assert.Equal(t, "clustarr-postgres-server-ca", nested(t, server.Object, "spec", "issuerRef", "name"))
	assert.Equal(t, "Issuer", nested(t, server.Object, "spec", "issuerRef", "kind"))
	assert.Equal(t, []any{"server auth"}, nested(t, server.Object, "spec", "usages"))
	assert.Equal(t, "true", nested(t, server.Object, "spec", "secretTemplate", "labels", cnpg.ReloadLabel),
		"CloudNativePG reloads a Secret it did not make only when it carries this")
	names := nested(t, server.Object, "spec", "dnsNames").([]any)
	for _, name := range []string{"clustarr-postgres-rw", "clustarr-postgres-rw.default", "clustarr-postgres-rw.default.svc", "clustarr-postgres-r", "clustarr-postgres-ro.default.svc"} {
		assert.Contains(t, names, name, "every name the Cluster's Services answer to")
	}

	cluster := objs["Cluster/clustarr-postgres"]
	require.NotNil(t, cluster)
	assert.Equal(t, map[string]any{
		"serverTLSSecret": "clustarr-postgres-server-cert",
		"serverCASecret":  "clustarr-postgres-server-cert",
	}, nested(t, cluster.Object, "spec", "certificates"), "one Secret of cert-manager's is both the certificate and its authority")

	// The manager's pod may apply and read them, and only them: a
	// ClusterIssuer is named, never made.
	grants := postgresRole(t, out)
	for _, resource := range []string{"certificates", "issuers"} {
		for _, verb := range []string{"create", "get", "patch"} {
			assert.True(t, grants[installtest.Grant{Group: cnpg.CertManagerGroup, Resource: resource, Verb: verb}], "%s %s", verb, resource)
		}
	}
	assert.True(t, grants[installtest.Grant{Group: cnpg.CertManagerGroup, Resource: "certificaterequests", Verb: "list"}],
		"read for the reason a certificate is not issued")
	for grant := range grants {
		assert.NotEqual(t, "clusterissuers", grant.Resource)
		if grant.Group == cnpg.CertManagerGroup {
			assert.NotEqual(t, "delete", grant.Verb, "nothing is deleted")
		}
	}
}

// An issuer that is there already is asked for the certificate, and none is
// declared: an Issuer of the namespace or a ClusterIssuer, as the values
// say.
func TestCertificatesAreAskedOfAnIssuerThatIsThere(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  []string
		want map[string]any
	}{
		{
			name: "a ClusterIssuer",
			set:  []string{"--set", "postgres.cnpg.certManager.issuerRef.name=internal-ca", "--set", "postgres.cnpg.certManager.issuerRef.kind=ClusterIssuer"},
			want: map[string]any{"name": "internal-ca", "kind": "ClusterIssuer", "group": "cert-manager.io"},
		},
		{
			name: "an Issuer, which is the kind unless another is said",
			set:  []string{"--set", "postgres.cnpg.certManager.issuerRef.name=media-ca"},
			want: map[string]any{"name": "media-ca", "kind": "Issuer", "group": "cert-manager.io"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := installtest.RenderChart(t, certifiedOn(tc.set...)...)
			objs := managerDeclares(t, declarations(t, out)["postgres.yaml"])
			for key := range objs {
				assert.False(t, strings.HasPrefix(key, "Issuer/"), "an issuer that is there is not declared: %s", key)
				assert.NotContains(t, key, "-ca", "and no authority is made: %s", key)
			}
			server := objs["Certificate/clustarr-postgres-server-cert"]
			require.NotNil(t, server, "the certificate is declared in either mode")
			assert.Equal(t, tc.want, nested(t, server.Object, "spec", "issuerRef"))
		})
	}
}

// The replicas' certificate is cert-manager's too when asked for, with an
// authority of its own, and what an operator sets of either certificate's
// spec reaches the manager as it was written: names are added, never
// replaced.
func TestCertificatesTakeTheClientAndSpecTheOperatorSets(t *testing.T) {
	out := installtest.RenderChart(t, certifiedOn(
		"--set", "postgres.cnpg.certManager.client.enabled=true",
		"--set", "postgres.cnpg.certManager.client.spec.duration=720h",
		"--set", "postgres.cnpg.certManager.server.spec.duration=2160h",
		"--set-json", `postgres.cnpg.certManager.server.spec.dnsNames=["clustarr-postgres-rw.default.svc.cluster.local"]`,
	)...)
	objs := managerDeclares(t, declarations(t, out)["postgres.yaml"])

	server := objs["Certificate/clustarr-postgres-server-cert"]
	require.NotNil(t, server)
	assert.Equal(t, "2160h", nested(t, server.Object, "spec", "duration"))
	names := nested(t, server.Object, "spec", "dnsNames").([]any)
	assert.Contains(t, names, "clustarr-postgres-rw.default.svc.cluster.local")
	assert.Contains(t, names, "clustarr-postgres-rw", "beside the Services' names")

	client := objs["Certificate/clustarr-postgres-client-cert"]
	require.NotNil(t, client)
	assert.Equal(t, "streaming_replica", nested(t, client.Object, "spec", "commonName"), "the role the replicas connect as")
	assert.Equal(t, []any{"client auth"}, nested(t, client.Object, "spec", "usages"))
	assert.Equal(t, "720h", nested(t, client.Object, "spec", "duration"))
	assert.Equal(t, "clustarr-postgres-client-ca", nested(t, client.Object, "spec", "issuerRef", "name"),
		"an authority that signs nothing but this Cluster's clients")
	require.NotNil(t, objs["Issuer/clustarr-postgres-client-ca"])
	require.NotNil(t, objs["Certificate/clustarr-postgres-client-ca"])

	assert.Equal(t, map[string]any{
		"serverTLSSecret":      "clustarr-postgres-server-cert",
		"serverCASecret":       "clustarr-postgres-server-cert",
		"replicationTLSSecret": "clustarr-postgres-client-cert",
		"clientCASecret":       "clustarr-postgres-client-cert",
	}, nested(t, objs["Cluster/clustarr-postgres"].Object, "spec", "certificates"))
}

// Plex's database is declared by the manager too, from a file of its own
// with keys of its own: its certificates are cert-manager's when its own
// key says so, named for its Cluster.
func TestCertificatesAreIssuedForPlexDatabaseToo(t *testing.T) {
	out := installtest.RenderChart(t, declaredOn(
		"--set", "cluster-plex.enabled=true",
		"--set", "plexDatabase.cnpg.certManager.enabled=true",
		"--set", "plexDatabase.cnpg.certManager.issuerRef.name=internal-ca",
		"--set", "plexDatabase.cnpg.certManager.issuerRef.kind=ClusterIssuer",
	)...)
	assert.Empty(t, ofCertManager(t, out))
	objs := managerDeclares(t, declarations(t, out)["plex-db.yaml"], "--database=")
	server := objs["Certificate/clustarr-plex-db-server-cert"]
	require.NotNil(t, server)
	assert.Equal(t, "ClusterIssuer", nested(t, server.Object, "spec", "issuerRef", "kind"))
	assert.Contains(t, nested(t, server.Object, "spec", "dnsNames"), "clustarr-plex-db-rw.default.svc")
	assert.Equal(t, "clustarr-plex-db-server-cert", nested(t, objs["Cluster/clustarr-plex-db"].Object, "spec", "certificates", "serverTLSSecret"))

	// The manager's own stays as it was: each declaration has its own key.
	own, err := cnpg.Parse([]byte(declarations(t, out)["postgres.yaml"]))
	require.NoError(t, err)
	assert.Nil(t, own.CertManager)
	assert.True(t, postgresRole(t, out)[installtest.Grant{Group: cnpg.CertManagerGroup, Resource: "certificates", Verb: "patch"}])
}

// Off, which is the default, nothing of it is in an install: no key in the
// declaration, no certificates in the Cluster's spec, no right to
// cert-manager's resources.
func TestCertManagerIsOffByDefault(t *testing.T) {
	out := installtest.RenderChart(t, declaredOn("--set", "cluster-plex.enabled=true")...)
	assert.Empty(t, ofCertManager(t, out))
	for file, flags := range map[string][]string{"postgres.yaml": nil, "plex-db.yaml": {"--database="}} {
		decl, err := cnpg.Parse([]byte(declarations(t, out)[file]))
		require.NoError(t, err)
		assert.Nil(t, decl.CertManager, file)
		for key, obj := range managerDeclares(t, declarations(t, out)[file], flags...) {
			assert.NotEqual(t, cnpg.CertManagerGroup, obj.GroupVersionKind().Group, key)
			if obj.GetKind() == cnpg.KindCluster {
				_, has := obj.Object["spec"].(map[string]any)["certificates"]
				assert.False(t, has, "%s: CloudNativePG makes its own", key)
			}
		}
	}
	for grant := range postgresRole(t, out) {
		assert.NotEqual(t, cnpg.CertManagerGroup, grant.Group)
	}
}

// The certificates are the manager's to declare: where it declares no
// database, the chart has nobody to hand them to, and says so.
func TestCertManagerIsRefusedWhereTheManagerDeclaresNothing(t *testing.T) {
	stderr, failed := renderErr(t, "--set", "postgres.cnpg.certManager.enabled=true")
	require.True(t, failed)
	assert.Contains(t, stderr, "postgres.cnpg.enabled=true", "the refusal names the way out")
}

// The values' schema holds the key's shape: a misspelt switch is refused
// at render, not found out when no certificate appears.
func TestCertManagerValuesAreHeldToTheirSchema(t *testing.T) {
	stderr, failed := renderErr(t, certifiedOn("--set", "postgres.cnpg.certManager.clusterIssuer=internal-ca")...)
	require.True(t, failed)
	assert.Contains(t, stderr, "clusterIssuer")
}
