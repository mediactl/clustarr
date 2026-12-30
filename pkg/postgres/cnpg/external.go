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
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// External Secrets' API, and the two resources a declaration makes of it
// (cloudnative-pg.io/docs/1.31/cncf-projects/external-secrets).
const (
	ExternalSecretsGroup   = "external-secrets.io"
	ExternalSecretsVersion = "v1"
	GeneratorsGroup        = "generators.external-secrets.io"
	GeneratorsVersion      = "v1alpha1"

	KindExternalSecret = "ExternalSecret"
	KindPassword       = "Password"
)

const (
	// generated is the key a Password generator answers with, as an
	// ExternalSecret's template reads it.
	generated = "password"
	// drawn stands for the password where [Password.data] builds a Secret's
	// keys, so that an ExternalSecret's template has the keys a Secret made
	// here has. It is its own percent-encoding.
	drawn = "clustarrDrawnPassword"
	// inPlace and inAddress are the password in a template: as it is, and
	// percent-encoded for the address's userinfo. urlquery writes a space
	// as a plus sign, which userinfo reads as a plus sign; a plus sign of
	// the password's own is %2B by then, so every one left is a space.
	inPlace   = `{{ .` + generated + ` }}`
	inAddress = `{{ .` + generated + ` | urlquery | replace "+" "%20" }}`
	// delimiter opens an action in a template.
	delimiter = "{{"
)

// ExternalSecrets has External Secrets make a declaration's password
// Secrets, in place of the passwords drawn here: each of
// [Declaration.Secrets] is then an ExternalSecret of the Secret's name,
// whose template holds the keys the Secret made here would, and whose
// password a Password generator draws.
//
// A Secret that is there already, with no ExternalSecret of its name, is
// left as it is and no ExternalSecret is declared for it: External Secrets
// writes a generated password over whatever a Secret holds on its first
// sync, and a role's password would change under the processes that hold
// the old one. Delete the Secret to have it made again.
type ExternalSecrets struct {
	// Generator is the Password generator
	// (generators.external-secrets.io/v1alpha1) the passwords are drawn by.
	// With a Spec it is declared; with none it is someone else's, named and
	// not touched.
	Generator Object `json:"generator"`
	// Spec is what every ExternalSecret's spec holds beyond what is written
	// for it, as External Secrets takes it: refreshInterval, refreshPolicy,
	// target.creationPolicy, further keys of target.template.data. With
	// neither refreshPolicy nor refreshInterval a password is made once
	// (refreshPolicy: CreatedOnce): nothing restarts a process that read
	// the Secret when it started, so a password that changes on a schedule
	// locks such a process out at its next connection.
	Spec map[string]any `json:"spec,omitempty"`
}

func (e *ExternalSecrets) clone() *ExternalSecrets {
	if e == nil {
		return nil
	}
	return &ExternalSecrets{Generator: e.Generator.clone(), Spec: copyMap(e.Spec)}
}

// validate reports what makes d's external secrets undeclarable. A role or
// database is written into a template, so one that would open an action in
// it is refused.
func (e *ExternalSecrets) validate(d Declaration) []error {
	if e == nil {
		return nil
	}
	var errs []error
	if e.Generator.Metadata.Name == "" {
		errs = append(errs, errors.New("externalSecrets.generator.metadata.name is empty"))
	}
	for _, p := range d.Secrets {
		if strings.Contains(p.Role, delimiter) || strings.Contains(p.Database, delimiter) {
			errs = append(errs, fmt.Errorf("secret %q: a role or database with %q in it cannot be written into an ExternalSecret's template", p.Name, delimiter))
		}
	}
	return errs
}

// external are the resources of External Secrets d declares in namespace
// when no Secret is there yet: the generator when d makes it, then an
// ExternalSecret for each of d's Secrets. Nothing when d draws its
// passwords itself.
func (d Declaration) external(namespace string) []*unstructured.Unstructured {
	if d.ExternalSecrets == nil || len(d.Secrets) == 0 {
		return nil
	}
	var out []*unstructured.Unstructured
	if g := d.generator(namespace); g != nil {
		out = append(out, g)
	}
	for _, p := range d.Secrets {
		out = append(out, d.externalSecret(namespace, p))
	}
	return out
}

// generator is the Password generator d declares, nil when the generator
// is someone else's.
func (d Declaration) generator(namespace string) *unstructured.Unstructured {
	g := d.ExternalSecrets.Generator
	if g.Spec == nil {
		return nil
	}
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": GeneratorsGroup + "/" + GeneratorsVersion,
		"kind":       KindPassword,
		"spec":       copyMap(g.Spec),
	}}
	u.SetName(g.Metadata.Name)
	u.SetNamespace(namespace)
	if labels := merged(d.Labels, g.Metadata.Labels); len(labels) > 0 {
		u.SetLabels(labels)
	}
	if len(g.Metadata.Annotations) > 0 {
		u.SetAnnotations(maps.Clone(g.Metadata.Annotations))
	}
	return u
}

// externalSecret is the ExternalSecret that makes p's Secret: of the
// Secret's name, with the labels and the keys [Client.ensurePassword] gives
// one it makes, the password a template's action in each key that holds it.
func (d Declaration) externalSecret(namespace string, p Password) *unstructured.Unstructured {
	e := d.ExternalSecrets
	labels := merged(d.Labels, p.Labels)
	templateLabels := map[string]any{}
	for k, v := range labels {
		templateLabels[k] = v
	}
	templateLabels[ReloadLabel] = "true"
	data := map[string]any{}
	for key, value := range p.data(d.Cluster.Metadata.Name, namespace, drawn) {
		as := inPlace
		if key == "uri" {
			as = inAddress
		}
		data[key] = strings.ReplaceAll(value, drawn, as)
	}

	spec := map[string]any{"target": map[string]any{"creationPolicy": "CreateOrMerge"}}
	_, policy := e.Spec["refreshPolicy"]
	_, interval := e.Spec["refreshInterval"]
	if !policy && !interval {
		spec["refreshPolicy"] = "CreatedOnce"
	}
	lay(spec, copyMap(e.Spec))
	lay(spec, map[string]any{
		"target": map[string]any{
			"name": p.Name,
			"template": map[string]any{
				"type":     string(corev1.SecretTypeBasicAuth),
				"metadata": map[string]any{"labels": templateLabels},
				"data":     data,
			},
		},
		"dataFrom": []any{map[string]any{"sourceRef": map[string]any{"generatorRef": map[string]any{
			"apiVersion": GeneratorsGroup + "/" + GeneratorsVersion,
			"kind":       KindPassword,
			"name":       e.Generator.Metadata.Name,
		}}}},
	})

	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": ExternalSecretsGroup + "/" + ExternalSecretsVersion,
		"kind":       KindExternalSecret,
		"spec":       spec,
	}}
	u.SetName(p.Name)
	u.SetNamespace(namespace)
	if len(labels) > 0 {
		u.SetLabels(labels)
	}
	return u
}

// lay puts over on under key by key: a map is laid on a map, and anything
// else, a list among it, replaces what was there.
func lay(under, over map[string]any) {
	for k, v := range over {
		if on, ok := under[k].(map[string]any); ok {
			if with, ok := v.(map[string]any); ok {
				lay(on, with)
				continue
			}
		}
		under[k] = v
	}
}

// passwords makes d's password Secrets: drawn here, each when there is
// none of its name, or with [ExternalSecrets] declared to External Secrets,
// which is tried again like any apply while that operator is not there to
// take it.
func (c Client) passwords(ctx context.Context, d Declaration) error {
	if d.ExternalSecrets == nil {
		for _, p := range d.Secrets {
			if err := c.ensurePassword(ctx, d, p); err != nil {
				return err
			}
		}
		return nil
	}
	var declared []*unstructured.Unstructured
	for _, p := range d.Secrets {
		kept, err := c.keeps(ctx, p.Name)
		if err != nil {
			return err
		}
		if kept {
			c.info("a Secret that was there is left as it is, and no ExternalSecret is declared for it: delete it to have External Secrets make it",
				"secret", p.Name, "role", p.Role)
			continue
		}
		declared = append(declared, d.externalSecret(c.Namespace, p))
	}
	if len(declared) == 0 {
		return nil
	}
	if g := d.generator(c.Namespace); g != nil {
		if err := c.apply(ctx, g, c.manager()); err != nil {
			return err
		}
	}
	for _, obj := range declared {
		if err := c.apply(ctx, obj, c.manager()); err != nil {
			return err
		}
	}
	return nil
}

// keeps reports whether the Secret called name is kept as it stands: it is
// there, and no ExternalSecret of its name is. An ExternalSecret that is
// not served is not there.
func (c Client) keeps(ctx context.Context, name string) (bool, error) {
	if c.Secrets == nil {
		return false, fmt.Errorf("cnpg: secret %s: the client reaches no Secrets", name)
	}
	if _, err := c.Secrets.Secrets(c.Namespace).Get(ctx, name, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("cnpg: secret %s: %w", name, err)
	}
	if _, err := c.get(ctx, KindExternalSecret, name); err == nil {
		return false, nil
	} else if !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("cnpg: ExternalSecret %s: %w", name, err)
	}
	return true, nil
}

// unsynced is what of d's password Secrets External Secrets has not made
// yet, one line each with the operator's own message; nothing for a
// declaration that draws its passwords itself, and nothing for a Secret
// that was kept. A read the API did not answer is an error, as it is for
// [Client.pending].
func (c Client) unsynced(ctx context.Context, d Declaration) ([]string, error) {
	if d.ExternalSecrets == nil {
		return nil, nil
	}
	var (
		out    []string
		unread error
	)
	for _, p := range d.Secrets {
		got, err := c.get(ctx, KindExternalSecret, p.Name)
		switch {
		case apierrors.IsNotFound(err):
			kept, err := c.keeps(ctx, p.Name)
			if err != nil {
				unread = errors.Join(unread, err)
			} else if !kept {
				out = append(out, fmt.Sprintf("%s %s: not found", KindExternalSecret, p.Name))
			}
		case err != nil:
			unread = errors.Join(unread, fmt.Errorf("cnpg: read %s %s: %w", KindExternalSecret, p.Name, err))
		default:
			if ready, message := synced(got); !ready {
				out = append(out, fmt.Sprintf("%s %s: %s", KindExternalSecret, p.Name, orText(message, "not synced yet")))
			}
		}
	}
	return out, unread
}

// synced reports whether External Secrets has made obj's Secret: its Ready
// condition is true. With it comes the condition's message.
func synced(obj *unstructured.Unstructured) (bool, string) {
	conditions, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, c := range conditions {
		condition, ok := c.(map[string]any)
		if !ok || text(condition, "type") != "Ready" {
			continue
		}
		return text(condition, "status") == string(metav1.ConditionTrue), text(condition, "message")
	}
	return false, ""
}

// operator names who takes an object of kind, for a wait's line.
func operator(kind string) string {
	switch kind {
	case KindExternalSecret, KindPassword:
		return "External Secrets"
	case KindConfigMap:
		return "the API server"
	}
	return "CloudNativePG"
}
