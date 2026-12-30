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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
)

// The Issuers and Certificates are applied to an apiserver serving
// cert-manager's own CustomResourceDefinitions (test/data/certmanager), so
// what is declared is held to its schema. cert-manager does not run: where
// a test needs a certificate issued, the test writes the status and the
// Secret cert-manager would.

var (
	gvrCertificate = schema.GroupVersionResource{Group: cnpg.CertManagerGroup, Version: cnpg.CertManagerVersion, Resource: "certificates"}
	gvrIssuer      = schema.GroupVersionResource{Group: cnpg.CertManagerGroup, Version: cnpg.CertManagerVersion, Resource: "issuers"}
	gvrRequest     = schema.GroupVersionResource{Group: cnpg.CertManagerGroup, Version: cnpg.CertManagerVersion, Resource: "certificaterequests"}
)

// request makes the CertificateRequest cert-manager would for a
// Certificate, not answered, with the reason it gives.
func (a api) request(t *testing.T, ns, certificate, issuer, why string) {
	t.Helper()
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": cnpg.CertManagerGroup + "/" + cnpg.CertManagerVersion,
		"kind":       "CertificateRequest",
		"metadata": map[string]any{
			"generateName": certificate + "-", "namespace": ns,
			"annotations": map[string]any{"cert-manager.io/certificate-name": certificate},
		},
		"spec": map[string]any{
			"request":   "LS0tLS1CRUdJTiBDRVJUSUZJQ0FURSBSRVFVRVNULS0tLS0K",
			"issuerRef": map[string]any{"name": issuer, "kind": cnpg.KindClusterIssuer, "group": cnpg.CertManagerGroup},
		},
	}}
	made, err := a.objects.Resource(gvrRequest).Namespace(ns).Create(context.Background(), obj, metav1.CreateOptions{})
	require.NoError(t, err)
	made.Object["status"] = map[string]any{"conditions": []any{map[string]any{
		"type": "Ready", "status": "False", "reason": "Pending", "message": why,
		"lastTransitionTime": time.Now().UTC().Format(time.RFC3339),
	}}}
	_, err = a.objects.Resource(gvrRequest).Namespace(ns).UpdateStatus(context.Background(), made, metav1.UpdateOptions{FieldManager: "cert-manager"})
	require.NoError(t, err)
}

// ready writes a Certificate's Ready condition.
func (a api) ready(t *testing.T, ns, name string, ready bool, message string) {
	t.Helper()
	obj := a.get(t, gvrCertificate, ns, name)
	status := "False"
	if ready {
		status = "True"
	}
	obj.Object["status"] = map[string]any{"conditions": []any{map[string]any{
		"type": "Ready", "status": status, "reason": "Test", "message": message,
		"observedGeneration": obj.GetGeneration(),
		"lastTransitionTime": time.Now().UTC().Format(time.RFC3339),
	}}}
	_, err := a.objects.Resource(gvrCertificate).Namespace(ns).UpdateStatus(context.Background(), obj, metav1.UpdateOptions{FieldManager: "cert-manager"})
	require.NoError(t, err)
}

// issue makes a Certificate's Secret with keys, as cert-manager would on
// issuing it, and writes the Certificate ready.
func (a api) issue(t *testing.T, ns, name string, keys ...string) {
	t.Helper()
	data := map[string][]byte{}
	for _, k := range keys {
		data[k] = []byte("pem of " + k)
	}
	secrets := a.core.CoreV1().Secrets(ns)
	_ = secrets.Delete(context.Background(), name, metav1.DeleteOptions{})
	_, err := secrets.Create(context.Background(), &corev1.Secret{Name: name, Namespace: ns, Type: corev1.SecretTypeTLS, Data: data}, metav1.CreateOptions{})
	require.NoError(t, err)
	a.ready(t, ns, name, true, "Certificate is up to date and has not expired")
}

// soon is a Declare that is given a moment: what it ends with while a
// certificate is not issued says what it waits for.
func soon(c cnpg.Client, d cnpg.Declaration) error {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	return declare(ctx, c, d)
}

// A Cluster that names a Secret that is not there cannot be reconciled by
// its operator, so the Cluster is declared when its certificate is issued
// and not before: by a Certificate that is ready, in a Secret that holds
// the certificate, its key and its authority's certificate.
func TestDeclareAppliesNoClusterBeforeItsCertificateIsIssued(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "certified")
	d := parse(t, certified).With(need)
	const cert = "clustarr-postgres-server-cert"

	err := soon(c, d)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "waiting for cert-manager")
	require.ErrorContains(t, err, "Certificate "+cert+": not issued yet")
	a.absent(t, cnpg.KindCluster, c.Namespace, "clustarr-postgres")

	// What was asked of cert-manager, under the declaration's manager.
	for _, name := range []string{"clustarr-postgres-selfsigned", "clustarr-postgres-server-ca"} {
		assert.Equal(t, map[string]string{"clustarr-postgres": "Apply"}, managers(a.get(t, gvrIssuer, c.Namespace, name)), name)
	}
	authority := a.get(t, gvrCertificate, c.Namespace, "clustarr-postgres-server-ca")
	isCA, _, _ := unstructured.NestedBool(authority.Object, "spec", "isCA")
	assert.True(t, isCA)
	leaf := a.get(t, gvrCertificate, c.Namespace, cert)
	assert.Equal(t, map[string]string{"clustarr-postgres": "Apply"}, managers(leaf))
	names, _, _ := unstructured.NestedStringSlice(leaf.Object, "spec", "dnsNames")
	assert.Contains(t, names, "clustarr-postgres-rw.certified.svc")

	// cert-manager's own word for why not.
	a.ready(t, c.Namespace, cert, false, "Issuing certificate as Secret does not exist")
	require.ErrorContains(t, soon(c, d), "Certificate "+cert+": Issuing certificate as Secret does not exist")

	a.ready(t, c.Namespace, cert, true, "")
	require.ErrorContains(t, soon(c, d), "Certificate "+cert+": its Secret is not there yet")

	// An issuer that gives no certificate of its authority: the Cluster
	// could verify nothing by this Secret.
	a.issue(t, c.Namespace, cert, corev1.TLSCertKey, corev1.TLSPrivateKeyKey)
	require.ErrorContains(t, soon(c, d), "its Secret has no ca.crt")
	a.absent(t, cnpg.KindCluster, c.Namespace, "clustarr-postgres")

	a.issue(t, c.Namespace, cert, corev1.TLSCertKey, corev1.TLSPrivateKeyKey, corev1.ServiceAccountRootCAKey)
	require.NoError(t, soon(c, d))
	cluster := a.get(t, gvrCluster, c.Namespace, "clustarr-postgres")
	certificates, _, _ := unstructured.NestedMap(cluster.Object, "spec", "certificates")
	assert.Equal(t, map[string]any{
		"serverTLSSecret":   cert,
		"serverCASecret":    cert,
		"serverAltDNSNames": []any{"postgres.example.internal"},
	}, certificates)

	// At a later start the Cluster names the Secret already. A certificate
	// that is late to renew then keeps nothing from starting: the Secret is
	// the operator's to read, as it stands.
	a.ready(t, c.Namespace, cert, false, "Renewing certificate as renewal was scheduled")
	a.serving(t, c.Namespace, "clustarr-postgres")
	c.Postgres = newServer(t).connect
	require.NoError(t, soon(c, d))
	assert.Equal(t, leaf.GetGeneration(), a.get(t, gvrCertificate, c.Namespace, cert).GetGeneration(), "and the same declaration changes no certificate")
}

// With an issuer that is there, only the certificates are asked for, the
// client's with the server's when the file has one, and the Cluster names
// all four Secrets.
func TestDeclareAsksAnIssuerThatIsThereForBothCertificates(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "certified-theirs")
	d := parse(t, certified).With(need)
	d.CertManager.IssuerRef = &cnpg.IssuerRef{Name: "internal-ca", Kind: cnpg.KindClusterIssuer}
	d.CertManager.Client = &cnpg.Object{}

	err := soon(c, d)
	require.ErrorContains(t, err, "Certificate clustarr-postgres-client-cert: not issued yet")
	issuers, err := a.objects.Resource(gvrIssuer).Namespace(c.Namespace).List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	assert.Empty(t, issuers.Items, "an issuer that is there is not declared")
	kind, _, _ := unstructured.NestedString(a.get(t, gvrCertificate, c.Namespace, "clustarr-postgres-server-cert").Object, "spec", "issuerRef", "kind")
	assert.Equal(t, "ClusterIssuer", kind)

	// One of the two is not enough.
	all := []string{corev1.TLSCertKey, corev1.TLSPrivateKeyKey, corev1.ServiceAccountRootCAKey}
	a.issue(t, c.Namespace, "clustarr-postgres-client-cert", all...)
	require.ErrorContains(t, soon(c, d), "Certificate clustarr-postgres-server-cert: not issued yet")
	a.absent(t, cnpg.KindCluster, c.Namespace, "clustarr-postgres")
	a.issue(t, c.Namespace, "clustarr-postgres-server-cert", all...)
	require.NoError(t, soon(c, d))

	certificates, _, _ := unstructured.NestedMap(a.get(t, gvrCluster, c.Namespace, "clustarr-postgres").Object, "spec", "certificates")
	assert.Equal(t, map[string]any{
		"serverTLSSecret":      "clustarr-postgres-server-cert",
		"serverCASecret":       "clustarr-postgres-server-cert",
		"replicationTLSSecret": "clustarr-postgres-client-cert",
		"clientCASecret":       "clustarr-postgres-client-cert",
		"serverAltDNSNames":    []any{"postgres.example.internal"},
	}, certificates)
}

// A Cluster that was there with the operator's own certificates is given
// cert-manager's the same way: the certificate first, then the Cluster's
// spec.
func TestDeclareGivesAClusterThatWasThereItsCertificate(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "certified-later")
	plain := parse(t, certified).With(need)
	plain.CertManager = nil
	require.NoError(t, soon(c, plain))
	a.serving(t, c.Namespace, "clustarr-postgres")
	c.Postgres = newServer(t).connect

	d := parse(t, certified).With(need)
	require.ErrorContains(t, soon(c, d), "Certificate clustarr-postgres-server-cert: not issued yet")
	_, has, _ := unstructured.NestedString(a.get(t, gvrCluster, c.Namespace, "clustarr-postgres").Object, "spec", "certificates", "serverTLSSecret")
	assert.False(t, has, "the Cluster keeps the certificates it has until the new one is issued")

	a.issue(t, c.Namespace, "clustarr-postgres-server-cert", corev1.TLSCertKey, corev1.TLSPrivateKeyKey, corev1.ServiceAccountRootCAKey)
	require.NoError(t, soon(c, d))
	named, _, _ := unstructured.NestedString(a.get(t, gvrCluster, c.Namespace, "clustarr-postgres").Object, "spec", "certificates", "serverTLSSecret")
	assert.Equal(t, "clustarr-postgres-server-cert", named)
}

// An issuer that is named and is not there is cert-manager's to find out,
// and it says so on the request, not on the Certificate: the line a person
// reads in the pod's log carries both, so a misspelt name is seen there.
func TestDeclareSaysWhyAnIssuerDoesNotAnswer(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "unanswered")
	d := parse(t, certified).With(need)
	d.CertManager.IssuerRef = &cnpg.IssuerRef{Name: "internal-ca", Kind: cnpg.KindClusterIssuer}
	const cert = "clustarr-postgres-server-cert"

	require.ErrorContains(t, soon(c, d), "Certificate "+cert+": not issued yet")
	a.ready(t, c.Namespace, cert, false, "Issuing certificate as Secret does not exist")
	a.request(t, c.Namespace, "another-certificate", "internal-ca", "somebody else's request")
	const why = `Referenced "ClusterIssuer" not found: clusterissuer.cert-manager.io "internal-ca" not found`
	a.request(t, c.Namespace, cert, "internal-ca", why)

	err := soon(c, d)
	require.ErrorContains(t, err, "Certificate "+cert+": Issuing certificate as Secret does not exist ("+why+")")
	assert.NotContains(t, err.Error(), "somebody else's")
	a.absent(t, cnpg.KindCluster, c.Namespace, "clustarr-postgres")
}
