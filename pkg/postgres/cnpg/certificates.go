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

package cnpg

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// cert-manager's API, and the two resources a declaration makes of it
// (cloudnative-pg.io/docs/1.31/certificates, "User-provided certificates
// mode"). A ClusterIssuer is only ever named.
const (
	CertManagerGroup   = "cert-manager.io"
	CertManagerVersion = "v1"

	KindCertificate   = "Certificate"
	KindIssuer        = "Issuer"
	KindClusterIssuer = "ClusterIssuer"
)

const (
	// replicationUser is the role a Cluster's replicas connect as, which
	// the client certificate's common name is unless the file says another
	// (and maps it, in the Cluster's pg_ident).
	replicationUser = "streaming_replica"
	// caDuration is how long a certificate authority the declaration makes
	// is valid: ten years. cert-manager's own default is ninety days, the
	// same as a certificate's, and a certificate issued late in its
	// authority's life would outlive it.
	caDuration = "87600h"
	// caKeyAlgorithm and caKeySize are the key of an authority the
	// declaration makes: the curve the operator's page uses for one.
	caKeyAlgorithm = "ECDSA"
	caKeySize      = int64(384)
)

// certificateRequests are cert-manager's requests, one per issuance of a
// Certificate, each named for it in an annotation. They are read, for the
// reason a certificate is not issued, and never written.
var certificateRequests = schema.GroupVersionResource{Group: CertManagerGroup, Version: CertManagerVersion, Resource: "certificaterequests"}

const certificateNameAnnotation = "cert-manager.io/certificate-name"

// The keys of a Secret cert-manager issues that CloudNativePG reads: the
// certificate and its key, and the certificate of the authority that
// signed it.
var issuedKeys = []string{corev1.TLSCertKey, corev1.TLSPrivateKeyKey, corev1.ServiceAccountRootCAKey}

// CertManager has cert-manager issue a Cluster's certificates, in place of
// the ones CloudNativePG makes for itself: the server's always, and the
// one its replicas connect with when Client is set. The Cluster the
// declaration makes then names their Secrets in spec.certificates, and is
// not applied before each is issued: a Cluster that names a Secret that is
// not there cannot be reconciled.
//
// CloudNativePG follows a renewal by the label the Secrets carry
// ([ReloadLabel]).
type CertManager struct {
	// IssuerRef names an Issuer or ClusterIssuer that is there, which every
	// certificate is asked of; it is not touched. It must give the
	// certificate of its authority with what it issues (ca.crt), which an
	// ACME issuer does not.
	//
	// With none the declaration makes the issuers: a self-signed one, and
	// from it an authority of the Cluster's own for the server's
	// certificate, and another for the client's.
	IssuerRef *IssuerRef `json:"issuerRef,omitempty"`
	// Server is the server's certificate: its Spec is what the Certificate
	// holds beyond what is written for it (duration, renewBefore,
	// privateKey, further dnsNames), and its Name the Certificate's and its
	// Secret's, the Cluster's name with -server-cert when it has none.
	Server Object `json:"server,omitzero"`
	// Client, when set, is the certificate the replicas connect with, and
	// its authority the one PostgreSQL trusts for every client
	// certificate: with an IssuerRef, whoever that issuer gives a
	// certificate to can connect as the role its common name says.
	Client *Object `json:"client,omitempty"`
}

// IssuerRef is a certificate's issuerRef.
type IssuerRef struct {
	Name string `json:"name"`
	// Kind is Issuer or ClusterIssuer; empty is Issuer.
	Kind string `json:"kind,omitempty"`
	// Group is the issuer's API group; empty is cert-manager's own.
	Group string `json:"group,omitempty"`
}

func (r IssuerRef) spec() map[string]any {
	return map[string]any{
		"name":  r.Name,
		"kind":  orText(r.Kind, KindIssuer),
		"group": orText(r.Group, CertManagerGroup),
	}
}

func (m *CertManager) clone() *CertManager {
	if m == nil {
		return nil
	}
	out := &CertManager{Server: m.Server.clone()}
	if m.IssuerRef != nil {
		ref := *m.IssuerRef
		out.IssuerRef = &ref
	}
	if m.Client != nil {
		client := m.Client.clone()
		out.Client = &client
	}
	return out
}

// serverCertificate and clientCertificate are the names of the two
// Certificates, which are their Secrets' names too.
func (d Declaration) serverCertificate() string {
	return orText(d.CertManager.Server.Metadata.Name, d.Cluster.Metadata.Name+"-server-cert")
}

func (d Declaration) clientCertificate() string {
	return orText(d.CertManager.Client.Metadata.Name, d.Cluster.Metadata.Name+"-client-cert")
}

// validate reports what makes d's certificates undeclarable.
func (m *CertManager) validate(d Declaration) []error {
	if m == nil {
		return nil
	}
	var errs []error
	if ref := m.IssuerRef; ref != nil {
		if ref.Name == "" {
			errs = append(errs, errors.New("certManager.issuerRef.name is empty: leave issuerRef out to have the issuers made"))
		}
		if ref.Kind != "" && ref.Kind != KindIssuer && ref.Kind != KindClusterIssuer && orText(ref.Group, CertManagerGroup) == CertManagerGroup {
			errs = append(errs, fmt.Errorf("certManager.issuerRef.kind is %q: cert-manager has %s and %s", ref.Kind, KindIssuer, KindClusterIssuer))
		}
	}
	if m.Client != nil && d.serverCertificate() == d.clientCertificate() {
		errs = append(errs, fmt.Errorf("certManager: the server's certificate and the client's are both called %q", d.serverCertificate()))
	}
	return errs
}

// certify names the certificates' Secrets in the spec of the Cluster s
// makes. The file's own spec may not name them too, and a Cluster that is
// someone else's is given its certificates where it is declared. A Cluster
// that was there with other certificates is given these, with a note of
// what its clients then need.
func certify(s *Settled, live Live, errs *[]error) {
	if s.CertManager == nil {
		return
	}
	if s.Cluster.Spec == nil {
		*errs = append(*errs, errors.New("certManager: the Cluster has no spec here, so it is someone else's, and its certificates are named where it is declared"))
		return
	}
	names := map[string]string{
		"serverTLSSecret": s.serverCertificate(),
		"serverCASecret":  s.serverCertificate(),
	}
	if s.CertManager.Client != nil {
		names["replicationTLSSecret"] = s.clientCertificate()
		names["clientCASecret"] = s.clientCertificate()
	}
	certificates, _ := s.Cluster.Spec["certificates"].(map[string]any)
	if certificates == nil {
		certificates = map[string]any{}
	}
	for _, key := range slices.Sorted(maps.Keys(names)) {
		if _, set := certificates[key]; set {
			*errs = append(*errs, fmt.Errorf("certManager: cluster.spec.certificates.%s is set, and is the Secret of the certificate cert-manager is asked for", key))
			continue
		}
		certificates[key] = names[key]
	}
	s.Cluster.Spec["certificates"] = certificates
	if live.Cluster == nil {
		return
	}
	// A Cluster that was there with another certificate is given this one,
	// which is a change its clients can see: said, never done silently.
	had, _ := live.Cluster["certificates"].(map[string]any)
	if was := text(had, "serverTLSSecret"); was != names["serverTLSSecret"] {
		note(s, "the Cluster %s was there with %s: it is given the server certificate cert-manager issues, and a client that verifies the server (sslmode=verify-ca or verify-full) connects again once it trusts ca.crt of the Secret %s",
			s.Cluster.Metadata.Name, orText(was, "a server certificate CloudNativePG made"), names["serverTLSSecret"])
	}
	if name, asked := names["clientCASecret"]; asked {
		if was := text(had, "clientCASecret"); was != name {
			note(s, "the Cluster %s was there with %s: PostgreSQL then trusts the client certificates of the authority in ca.crt of the Secret %s and no other, so a client that logs in with a certificate needs one of that authority",
				s.Cluster.Metadata.Name, orText(was, "a client authority CloudNativePG made"), name)
		}
	}
}

// certManager are the resources of cert-manager d declares in namespace,
// in the order they are applied: the issuers when d makes them, each
// before the certificate that is asked of it, then the certificates the
// Cluster names. Nothing when CloudNativePG makes its own.
func (d Declaration) certManager(namespace string) []*unstructured.Unstructured {
	m := d.CertManager
	if m == nil {
		return nil
	}
	var out []*unstructured.Unstructured
	var server, client IssuerRef
	if m.IssuerRef != nil {
		server, client = *m.IssuerRef, *m.IssuerRef
	} else {
		selfSigned := IssuerRef{Name: d.Cluster.Metadata.Name + "-selfsigned"}
		out = append(out, d.certManagerObject(KindIssuer, namespace, selfSigned.Name, nil, map[string]any{"selfSigned": map[string]any{}}))
		server = IssuerRef{Name: d.Cluster.Metadata.Name + "-server-ca"}
		out = append(out, d.authority(namespace, server.Name, selfSigned)...)
		if m.Client != nil {
			client = IssuerRef{Name: d.Cluster.Metadata.Name + "-client-ca"}
			out = append(out, d.authority(namespace, client.Name, selfSigned)...)
		}
	}
	out = append(out, d.certificate(namespace, d.serverCertificate(), m.Server, server, nil, map[string]any{
		"usages":   []any{"server auth"},
		"dnsNames": d.serverNames(namespace, m.Server.Spec["dnsNames"]),
	}))
	if m.Client != nil {
		out = append(out, d.certificate(namespace, d.clientCertificate(), *m.Client, client,
			map[string]any{"commonName": replicationUser},
			map[string]any{"usages": []any{"client auth"}}))
	}
	return out
}

// authority is a certificate authority called name and the Issuer that
// signs with it, as CloudNativePG's sample for cert-manager has them
// (docs/src/samples/cluster-example-cert-manager.yaml).
func (d Declaration) authority(namespace, name string, from IssuerRef) []*unstructured.Unstructured {
	return []*unstructured.Unstructured{
		d.certManagerObject(KindCertificate, namespace, name, nil, map[string]any{
			"isCA":       true,
			"commonName": name,
			"secretName": name,
			"duration":   caDuration,
			"privateKey": map[string]any{"algorithm": caKeyAlgorithm, "size": caKeySize},
			"issuerRef":  from.spec(),
		}),
		d.certManagerObject(KindIssuer, namespace, name, nil, map[string]any{
			"ca": map[string]any{"secretName": name},
		}),
	}
}

// certificate is the Certificate called name that o describes, asked of
// issuer: o's spec over unless, and own over that. Its Secret has its
// name, and the label CloudNativePG follows a Secret's changes by.
func (d Declaration) certificate(namespace, name string, o Object, issuer IssuerRef, unless, own map[string]any) *unstructured.Unstructured {
	labels := map[string]any{}
	for k, v := range merged(d.Labels, o.Metadata.Labels) {
		labels[k] = v
	}
	labels[ReloadLabel] = "true"
	spec := copyMap(unless)
	if spec == nil {
		spec = map[string]any{}
	}
	lay(spec, copyMap(o.Spec))
	lay(spec, own)
	lay(spec, map[string]any{
		"secretName":     name,
		"secretTemplate": map[string]any{"labels": labels},
		"issuerRef":      issuer.spec(),
	})
	return d.certManagerObject(KindCertificate, namespace, name, &o.Metadata, spec)
}

// serverNames are the names a server's certificate is for: the ones the
// file adds, then the Cluster's three Services by each name a client in
// the Kubernetes cluster may call them (the ones the operator's page
// lists; a client that says the cluster's domain too needs that name
// added).
func (d Declaration) serverNames(namespace string, added any) []any {
	var out []any
	seen := map[string]bool{}
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	if list, ok := added.([]any); ok {
		for _, n := range list {
			name, _ := n.(string)
			add(name)
		}
	}
	for _, service := range []string{"-rw", "-r", "-ro"} {
		host := d.Cluster.Metadata.Name + service
		add(host)
		add(host + "." + namespace)
		add(host + "." + namespace + ".svc")
	}
	return out
}

func (d Declaration) certManagerObject(kind, namespace, name string, meta *Metadata, spec map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": CertManagerGroup + "/" + CertManagerVersion,
		"kind":       kind,
		"spec":       spec,
	}}
	u.SetName(name)
	u.SetNamespace(namespace)
	labels := maps.Clone(d.Labels)
	if meta != nil {
		labels = merged(d.Labels, meta.Labels)
		if len(meta.Annotations) > 0 {
			u.SetAnnotations(maps.Clone(meta.Annotations))
		}
	}
	if len(labels) > 0 {
		u.SetLabels(labels)
	}
	return u
}

// certificates has cert-manager issue what d's Cluster names, before the
// Cluster is applied: it applies the issuers and the certificates, each
// tried again like any apply while cert-manager is not there to take it,
// and waits until each certificate's Secret holds what CloudNativePG reads.
//
// A Secret the Cluster that is there names already is not waited for:
// CloudNativePG has it, and a certificate that is late to renew does not
// keep the caller from starting.
func (c Client) certificates(ctx context.Context, d Declaration, live Live) error {
	if d.CertManager == nil {
		return nil
	}
	for _, obj := range d.certManager(c.Namespace) {
		if err := c.apply(ctx, obj, c.manager()); err != nil {
			return err
		}
	}
	waited := map[string]string{"serverTLSSecret": d.serverCertificate()}
	if d.CertManager.Client != nil {
		waited["replicationTLSSecret"] = d.clientCertificate()
	}
	said := newSayer(c.info)
	for _, key := range slices.Sorted(maps.Keys(waited)) {
		name := waited[key]
		if named, _ := nested(live.Cluster, "certificates", key); named == name {
			continue
		}
		waits := "a first look"
		for {
			line, err := c.unissued(ctx, name)
			if ended := ctx.Err(); ended != nil {
				// A look that ctx cut short says less than the one before it.
				return fmt.Errorf("cnpg: waiting for cert-manager: %w: %s", ended, waits)
			}
			switch {
			case err != nil:
				said.say("cannot read what cert-manager has issued", "err", err.Error())
			case line == "":
				c.info("issued", "kind", KindCertificate, "name", name)
			default:
				waits = line
				said.say("waiting for cert-manager", "for", waits)
			}
			if err == nil && line == "" {
				break
			}
			if ended := sleep(ctx, c.every()); ended != nil {
				return fmt.Errorf("cnpg: waiting for cert-manager: %w: %s", ended, waits)
			}
		}
	}
	return nil
}

// unissued is the line that says the Certificate called name is not issued
// yet, with cert-manager's own message, or nothing when its Secret holds
// everything CloudNativePG reads of it. A read the API did not answer is
// an error.
func (c Client) unissued(ctx context.Context, name string) (string, error) {
	if c.Secrets == nil {
		return "", fmt.Errorf("cnpg: %s %s: the client reaches no Secrets", KindCertificate, name)
	}
	got, err := c.get(ctx, KindCertificate, name)
	if apierrors.IsNotFound(err) {
		return fmt.Sprintf("%s %s: not found", KindCertificate, name), nil
	}
	if err != nil {
		return "", fmt.Errorf("cnpg: read %s %s: %w", KindCertificate, name, err)
	}
	if ready, message := conditionTrue(got, "Ready"); !ready {
		line := fmt.Sprintf("%s %s: %s", KindCertificate, name, orText(message, "not issued yet"))
		if why := c.requested(ctx, name); why != "" {
			line += " (" + why + ")"
		}
		return line, nil
	}
	secret, err := c.Secrets.Secrets(c.Namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return fmt.Sprintf("%s %s: its Secret is not there yet", KindCertificate, name), nil
	}
	if err != nil {
		return "", fmt.Errorf("cnpg: secret %s: %w", name, err)
	}
	for _, key := range issuedKeys {
		if len(secret.Data[key]) > 0 {
			continue
		}
		if key == corev1.ServiceAccountRootCAKey {
			return fmt.Sprintf("%s %s: its Secret has no %s: the issuer gives no certificate of its authority, which CloudNativePG verifies the certificate by (an ACME issuer gives none)",
				KindCertificate, name, key), nil
		}
		return fmt.Sprintf("%s %s: its Secret has no %s", KindCertificate, name, key), nil
	}
	return "", nil
}

// requested is what cert-manager says of the request it last made for the
// Certificate called name, while that request is not answered: an issuer
// that is not there, or one that refused, is said there and not on the
// Certificate, whose own message is only that it is being issued. Nothing
// when the request is answered, when there is none, or when the requests
// cannot be read: it is a reason added to a line, never one to stop for.
func (c Client) requested(ctx context.Context, name string) string {
	list, err := c.Objects.Resource(certificateRequests).Namespace(c.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return ""
	}
	var last *unstructured.Unstructured
	for i := range list.Items {
		r := &list.Items[i]
		if r.GetAnnotations()[certificateNameAnnotation] != name {
			continue
		}
		if made := r.GetCreationTimestamp(); last == nil || last.GetCreationTimestamp().Time.Before(made.Time) {
			last = r
		}
	}
	if last == nil {
		return ""
	}
	if ready, message := conditionTrue(last, "Ready"); !ready {
		return message
	}
	return ""
}

// conditionTrue reports whether obj's condition of the type is true, at
// the object's own generation where the condition says which it saw. With
// it comes the condition's message.
func conditionTrue(obj *unstructured.Unstructured, kind string) (bool, string) {
	conditions, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, c := range conditions {
		condition, ok := c.(map[string]any)
		if !ok || text(condition, "type") != kind {
			continue
		}
		if seen, has := condition["observedGeneration"].(int64); has && seen != obj.GetGeneration() {
			return false, ""
		}
		return text(condition, "status") == string(metav1.ConditionTrue), text(condition, "message")
	}
	return false, ""
}
