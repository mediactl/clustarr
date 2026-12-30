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

package cnpg_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
)

// certified is a declaration whose Cluster's certificates cert-manager
// issues.
const certified = `
labels:
  app.kubernetes.io/name: clustarr
cluster:
  metadata:
    name: clustarr-postgres
  spec:
    instances: 1
    storage:
      size: 1Gi
    certificates:
      serverAltDNSNames:
      - postgres.example.internal
certManager: {}
`

// kindsOf are objs as kind/name, in their order.
func kindsOf(objs []*unstructured.Unstructured) []string {
	var out []string
	for _, o := range objs {
		out = append(out, o.GetKind()+"/"+o.GetName())
	}
	return out
}

func specOf(t *testing.T, objs []*unstructured.Unstructured, kind, name string) map[string]any {
	t.Helper()
	obj := byKind(objs, kind, name)
	require.NotNil(t, obj, "%s %s", kind, name)
	assert.Equal(t, "cert-manager.io/v1", obj.GetAPIVersion())
	return obj.Object["spec"].(map[string]any)
}

// With no issuer named, the manifests are the ones CloudNativePG's sample
// for cert-manager has (docs/src/samples/cluster-example-cert-manager.yaml,
// release 1.31): a self-signed Issuer, an authority of the Cluster's own
// and its Issuer, and the server's certificate, whose Secret the Cluster
// names as both its certificate and its authority's.
func TestCertificatesAreDeclaredAsCloudNativePGsSampleHasThem(t *testing.T) {
	objs := first(t, parse(t, certified).With(cnpg.Need{Database: "clustarr", Owner: "clustarr"})).Objects("media")
	assert.Equal(t, []string{
		"Issuer/clustarr-postgres-selfsigned",
		"Certificate/clustarr-postgres-server-ca",
		"Issuer/clustarr-postgres-server-ca",
		"Certificate/clustarr-postgres-server-cert",
		"Cluster/clustarr-postgres",
		"Database/clustarr-postgres-clustarr",
	}, kindsOf(objs), "what issues a certificate is declared before it, and the Cluster that names it after")

	assert.Equal(t, map[string]any{"selfSigned": map[string]any{}}, specOf(t, objs, cnpg.KindIssuer, "clustarr-postgres-selfsigned"))
	assert.Equal(t, map[string]any{
		"isCA":       true,
		"commonName": "clustarr-postgres-server-ca",
		"secretName": "clustarr-postgres-server-ca",
		"duration":   "87600h",
		"privateKey": map[string]any{"algorithm": "ECDSA", "size": int64(384)},
		"issuerRef":  map[string]any{"name": "clustarr-postgres-selfsigned", "kind": "Issuer", "group": "cert-manager.io"},
	}, specOf(t, objs, cnpg.KindCertificate, "clustarr-postgres-server-ca"))
	assert.Equal(t, map[string]any{"ca": map[string]any{"secretName": "clustarr-postgres-server-ca"}},
		specOf(t, objs, cnpg.KindIssuer, "clustarr-postgres-server-ca"))
	assert.Equal(t, map[string]any{
		"secretName": "clustarr-postgres-server-cert",
		"secretTemplate": map[string]any{"labels": map[string]any{
			"app.kubernetes.io/name": "clustarr",
			"cnpg.io/reload":         "true",
		}},
		"usages": []any{"server auth"},
		"dnsNames": []any{
			"clustarr-postgres-rw", "clustarr-postgres-rw.media", "clustarr-postgres-rw.media.svc",
			"clustarr-postgres-r", "clustarr-postgres-r.media", "clustarr-postgres-r.media.svc",
			"clustarr-postgres-ro", "clustarr-postgres-ro.media", "clustarr-postgres-ro.media.svc",
		},
		"issuerRef": map[string]any{"name": "clustarr-postgres-server-ca", "kind": "Issuer", "group": "cert-manager.io"},
	}, specOf(t, objs, cnpg.KindCertificate, "clustarr-postgres-server-cert"))

	cluster := byKind(objs, cnpg.KindCluster, "clustarr-postgres")
	certificates, _, _ := unstructured.NestedMap(cluster.Object, "spec", "certificates")
	assert.Equal(t, map[string]any{
		"serverTLSSecret":   "clustarr-postgres-server-cert",
		"serverCASecret":    "clustarr-postgres-server-cert",
		"serverAltDNSNames": []any{"postgres.example.internal"},
	}, certificates, "the client's certificates stay the operator's, and what the file says of the rest stays")
}

// With a client certificate the replicas connect by cert-manager's too,
// under an authority of its own: the one PostgreSQL then trusts for every
// client certificate.
func TestAClientCertificateHasAnAuthorityOfItsOwn(t *testing.T) {
	d := parse(t, certified)
	d.CertManager.Client = &cnpg.Object{}
	objs := first(t, d).Objects("media")
	assert.Equal(t, []string{
		"Issuer/clustarr-postgres-selfsigned",
		"Certificate/clustarr-postgres-server-ca",
		"Issuer/clustarr-postgres-server-ca",
		"Certificate/clustarr-postgres-client-ca",
		"Issuer/clustarr-postgres-client-ca",
		"Certificate/clustarr-postgres-server-cert",
		"Certificate/clustarr-postgres-client-cert",
		"Cluster/clustarr-postgres",
	}, kindsOf(objs))
	assert.Equal(t, map[string]any{
		"secretName": "clustarr-postgres-client-cert",
		"secretTemplate": map[string]any{"labels": map[string]any{
			"app.kubernetes.io/name": "clustarr",
			"cnpg.io/reload":         "true",
		}},
		"usages":     []any{"client auth"},
		"commonName": "streaming_replica",
		"issuerRef":  map[string]any{"name": "clustarr-postgres-client-ca", "kind": "Issuer", "group": "cert-manager.io"},
	}, specOf(t, objs, cnpg.KindCertificate, "clustarr-postgres-client-cert"))

	certificates, _, _ := unstructured.NestedMap(byKind(objs, cnpg.KindCluster, "clustarr-postgres").Object, "spec", "certificates")
	assert.Equal(t, "clustarr-postgres-client-cert", certificates["replicationTLSSecret"])
	assert.Equal(t, "clustarr-postgres-client-cert", certificates["clientCASecret"])
	assert.Equal(t, "clustarr-postgres-server-cert", certificates["serverTLSSecret"])
}

// An issuer that is there is named and not declared: only the certificates
// are.
func TestAnIssuerThatIsThereIsNamedAndNotDeclared(t *testing.T) {
	d := parse(t, certified)
	d.CertManager.IssuerRef = &cnpg.IssuerRef{Name: "internal-ca", Kind: cnpg.KindClusterIssuer}
	d.CertManager.Client = &cnpg.Object{}
	objs := first(t, d).Objects("media")
	assert.Equal(t, []string{
		"Certificate/clustarr-postgres-server-cert",
		"Certificate/clustarr-postgres-client-cert",
		"Cluster/clustarr-postgres",
	}, kindsOf(objs))
	ref := map[string]any{"name": "internal-ca", "kind": "ClusterIssuer", "group": "cert-manager.io"}
	assert.Equal(t, ref, specOf(t, objs, cnpg.KindCertificate, "clustarr-postgres-server-cert")["issuerRef"])
	assert.Equal(t, ref, specOf(t, objs, cnpg.KindCertificate, "clustarr-postgres-client-cert")["issuerRef"])

	d.CertManager.IssuerRef = &cnpg.IssuerRef{Name: "vault", Kind: "VaultIssuer", Group: "example.io"}
	assert.Equal(t, map[string]any{"name": "vault", "kind": "VaultIssuer", "group": "example.io"},
		specOf(t, first(t, d).Objects("media"), cnpg.KindCertificate, "clustarr-postgres-server-cert")["issuerRef"],
		"an issuer of another group is named as the file names it")
}

// What the file says of a certificate is kept, and what makes it the one
// the Cluster names is not the file's to change.
func TestACertificatesSpecIsLaidUnderWhatTheClusterNeeds(t *testing.T) {
	d := parse(t, certified)
	d.CertManager.Server = cnpg.Object{
		Metadata: cnpg.Metadata{Name: "pg-tls", Annotations: map[string]string{"note": "kept"}},
		Spec: map[string]any{
			"duration":   "2160h",
			"privateKey": map[string]any{"algorithm": "ECDSA", "size": int64(384)},
			"dnsNames":   []any{"postgres.example.internal", "clustarr-postgres-rw"},
			"secretName": "another",
			"usages":     []any{"client auth"},
			"issuerRef":  map[string]any{"name": "another"},
		},
	}
	d.CertManager.Client = &cnpg.Object{Spec: map[string]any{"commonName": "replica.example.internal"}}
	objs := first(t, d).Objects("media")
	server := specOf(t, objs, cnpg.KindCertificate, "pg-tls")
	assert.Equal(t, "2160h", server["duration"])
	assert.Equal(t, map[string]any{"algorithm": "ECDSA", "size": int64(384)}, server["privateKey"])
	assert.Equal(t, "pg-tls", server["secretName"], "the Secret is the certificate's name, which the Cluster names")
	assert.Equal(t, []any{"server auth"}, server["usages"])
	assert.Equal(t, "clustarr-postgres-server-ca", server["issuerRef"].(map[string]any)["name"])
	names := server["dnsNames"].([]any)
	assert.Equal(t, "postgres.example.internal", names[0], "a name the file adds")
	assert.Len(t, names, 10, "beside the Services', each once")
	assert.Equal(t, map[string]string{"note": "kept"}, byKind(objs, cnpg.KindCertificate, "pg-tls").GetAnnotations())

	client := specOf(t, objs, cnpg.KindCertificate, "clustarr-postgres-client-cert")
	assert.Equal(t, "replica.example.internal", client["commonName"], "another common name is the file's to give, with the pg_ident map that reads it")

	certificates, _, _ := unstructured.NestedMap(byKind(objs, cnpg.KindCluster, "clustarr-postgres").Object, "spec", "certificates")
	assert.Equal(t, "pg-tls", certificates["serverTLSSecret"])
	assert.Equal(t, "pg-tls", certificates["serverCASecret"])

	// The file's own maps are not written into.
	assert.Equal(t, "another", d.CertManager.Server.Spec["secretName"])
	assert.NotContains(t, d.Cluster.Spec["certificates"], "serverTLSSecret")
}

func TestCertificatesThatCannotBeDeclaredAreRefused(t *testing.T) {
	theirs := parse(t, certified)
	theirs.Cluster.Spec = nil
	_, err := theirs.Settle(cnpg.Live{})
	require.ErrorContains(t, err, "someone else's", "a Cluster that is only named is given its certificates where it is declared")

	twice := parse(t, certified)
	twice.Cluster.Spec["certificates"] = map[string]any{"serverTLSSecret": "by-hand"}
	_, err = twice.Settle(cnpg.Live{})
	require.ErrorContains(t, err, "cluster.spec.certificates.serverTLSSecret is set")

	// The client's are the file's to name while cert-manager is asked for
	// the server's alone.
	hybrid := parse(t, certified)
	hybrid.Cluster.Spec["certificates"] = map[string]any{"clientCASecret": "by-hand", "replicationTLSSecret": "by-hand"}
	_, err = hybrid.Settle(cnpg.Live{})
	require.NoError(t, err)
	hybrid.CertManager.Client = &cnpg.Object{}
	_, err = hybrid.Settle(cnpg.Live{})
	require.ErrorContains(t, err, "cluster.spec.certificates.clientCASecret is set")

	unnamed := parse(t, certified)
	unnamed.CertManager.IssuerRef = &cnpg.IssuerRef{Kind: cnpg.KindClusterIssuer}
	_, err = unnamed.Settle(cnpg.Live{})
	require.ErrorContains(t, err, "certManager.issuerRef.name is empty")

	misspelt := parse(t, certified)
	misspelt.CertManager.IssuerRef = &cnpg.IssuerRef{Name: "ca", Kind: "clusterissuer"}
	_, err = misspelt.Settle(cnpg.Live{})
	require.ErrorContains(t, err, `certManager.issuerRef.kind is "clusterissuer"`)

	same := parse(t, certified)
	same.CertManager.Server.Metadata.Name = "pg"
	same.CertManager.Client = &cnpg.Object{Metadata: cnpg.Metadata{Name: "pg"}}
	_, err = same.Settle(cnpg.Live{})
	require.ErrorContains(t, err, `both called "pg"`)
}

// Without the key a declaration is what it was: the operator makes the
// Cluster's certificates, and nothing of cert-manager is declared.
func TestADeclarationWithoutCertManagerDeclaresNone(t *testing.T) {
	d := parse(t, certified)
	d.CertManager = nil
	objs := first(t, d).Objects("media")
	assert.Equal(t, []string{"Cluster/clustarr-postgres"}, kindsOf(objs))
	certificates, _, _ := unstructured.NestedMap(objs[0].Object, "spec", "certificates")
	assert.Equal(t, map[string]any{"serverAltDNSNames": []any{"postgres.example.internal"}}, certificates)
}

// cert-manager may come up beside everything else: until its resources are
// served and its webhook answers, what it is asked for is offered again,
// and a declare that runs out of time says who it waited on.
func TestDeclareTriesAgainWhileCertManagerIsNotThere(t *testing.T) {
	c, sent := answering(errNotServed)
	c.Secrets = kubefake.NewClientset().CoreV1()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := declare(ctx, c, parse(t, certified))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "Issuer clustarr-postgres-selfsigned")
	require.ErrorContains(t, err, "cert-manager had not taken it")
	assert.Greater(t, *sent, 1)
}

func TestAClusterThatWasThereIsToldItsCertificateChanges(t *testing.T) {
	t.Parallel()
	d, err := cnpg.Parse([]byte(certified))
	require.NoError(t, err)

	fresh, err := d.Settle(cnpg.Live{})
	require.NoError(t, err)
	assert.Empty(t, fresh.Notes, "a Cluster that is made has no client to tell")

	was, err := d.Settle(cnpg.Live{Cluster: map[string]any{"instances": int64(1)}})
	require.NoError(t, err)
	require.Len(t, was.Notes, 1)
	assert.Contains(t, was.Notes[0], "a server certificate CloudNativePG made")
	assert.Contains(t, was.Notes[0], "ca.crt of the Secret clustarr-postgres-server-cert")

	again, err := d.Settle(cnpg.Live{Cluster: map[string]any{"certificates": map[string]any{
		"serverTLSSecret": "clustarr-postgres-server-cert", "serverCASecret": "clustarr-postgres-server-cert",
	}}})
	require.NoError(t, err)
	assert.Empty(t, again.Notes, "said once, when it changes")
}
