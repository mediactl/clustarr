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
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
)

const (
	// DefaultManager is the field manager a declaration is applied under
	// when a [Client] names none.
	DefaultManager = "postgres-declaration"
	// ReloadLabel is the label CloudNativePG follows a Secret's changes by.
	ReloadLabel = "cnpg.io/reload"
	// port is the port every CloudNativePG instance listens on.
	port = "5432"
	// defaultEvery is how long a Client waits between two tries.
	defaultEvery = 5 * time.Second
	// repeatAfter is how long the same wait is left unsaid before it is
	// logged again.
	repeatAfter = time.Minute
)

// Client applies a [Declaration] in one namespace and waits for it.
type Client struct {
	// Objects reaches CloudNativePG's resources.
	Objects dynamic.Interface
	// Secrets reaches the password Secrets; nil is enough for a
	// declaration that names none.
	Secrets corev1client.SecretsGetter
	// Postgres reaches the Cluster's server, to read what it holds
	// before a declaration is laid over it; nil is enough for a
	// declaration that makes its Cluster, the first time.
	Postgres Connect
	// Address names the Secret key the Cluster's clients take its address
	// from. [Client.Wait] ends only when the key holds one, so a process
	// started after the wait finds its address there; the zero value
	// waits for no Secret.
	Address SecretKey
	// Namespace is where everything a declaration names is.
	Namespace string
	// Manager is the field manager the resources are applied under;
	// empty is [DefaultManager].
	Manager string
	// Adopter is the field manager an adopted role's attributes are
	// recorded under; empty is Manager with "-adopted" after it.
	Adopter string
	// Log takes what is waited for; nil discards it.
	Log *slog.Logger
	// Every is the pause between two tries of an apply the operator is
	// not there for yet, and between two looks at what is waited for;
	// zero is five seconds.
	Every time.Duration
}

// SecretKey names one key of a Secret in a [Client]'s namespace.
type SecretKey struct {
	Name, Key string
}

// Declare lays d over what is there ([Declaration.Settle]) and applies it:
// it makes the Secrets d names that are not there, and applies the
// resources by server-side apply, forcing. The declaration is the say on
// every field it sets, whoever set it before, which is also how an object
// an installer made earlier is taken over; a field it does not set is left
// to whoever owns it. It returns what it applied, for [Client.Wait].
//
// A Cluster that was there before this call may hold roles and databases
// no object declares, so its server is asked what it holds first, once it
// has a primary. A role it holds gets, before the declaration's own
// DatabaseRole, one applied under [Client.Adopter] that states the
// attributes the role has: the declaration then changes only what it
// states, on this run and on every later one, when the object is there
// and nothing is adopted.
//
// An apply the operator is not there to take (its resources not served yet,
// its admission webhook not answering) is tried again until ctx ends, and
// so is a server that does not answer; what the apiserver refuses is
// returned. A declaration that cannot be settled is refused before anything
// is written.
func (c Client) Declare(ctx context.Context, d Declaration) (Settled, error) {
	if _, err := d.Settle(Live{}); err != nil {
		return Settled{}, err
	}
	live, err := c.look(ctx, d.Cluster.Metadata.Name)
	if err != nil {
		return Settled{}, err
	}
	// Over the objects alone: what is refused for them is refused here,
	// with nothing applied yet. The Cluster is this one's, since what its
	// bootstrap says depends on whether it was there.
	over, err := d.Settle(live)
	if err != nil {
		return Settled{}, err
	}
	if err := c.passwords(ctx, d); err != nil {
		return Settled{}, err
	}
	// Before the Cluster that names them: one that names a Secret that is
	// not there cannot be reconciled.
	if err := c.certificates(ctx, d, live); err != nil {
		return Settled{}, err
	}
	// Before the Cluster that reads them: its first instance waits for a
	// ConfigMap that is not there, and this way it never has to.
	for _, obj := range over.scripts(c.Namespace) {
		if err := c.apply(ctx, obj, c.manager()); err != nil {
			return Settled{}, err
		}
	}
	if cluster := over.cluster(c.Namespace); cluster != nil {
		if err := c.apply(ctx, cluster, c.manager()); err != nil {
			return Settled{}, err
		}
	}
	if a := d.asks(live); a.any() && (live.Cluster != nil || d.Cluster.Spec == nil) {
		if live.Postgres, err = c.held(ctx, d.Cluster.Metadata.Name, a); err != nil {
			return Settled{}, err
		}
	}
	settled, err := d.Settle(live)
	if err != nil {
		return Settled{}, err
	}
	for _, note := range settled.Notes {
		c.info(note)
	}
	for _, obj := range settled.adoptions(c.Namespace) {
		if err := c.apply(ctx, obj, c.adopter()); err != nil {
			return Settled{}, err
		}
	}
	for _, obj := range settled.inCluster(c.Namespace) {
		if err := c.apply(ctx, obj, c.manager()); err != nil {
			return Settled{}, err
		}
	}
	return settled, nil
}

// look reads the objects that are there for cluster: the Cluster, and the
// DatabaseRole and Database objects that name it. A resource that is not
// served has no objects.
func (c Client) look(ctx context.Context, cluster string) (Live, error) {
	live := Live{Roles: map[string]string{}, Databases: map[string]string{}}
	switch got, err := c.get(ctx, KindCluster, cluster); {
	case err == nil:
		spec, _, _ := unstructured.NestedMap(got.Object, "spec")
		if spec == nil {
			spec = map[string]any{}
		}
		live.Cluster = spec
	case !apierrors.IsNotFound(err):
		return Live{}, fmt.Errorf("cnpg: read Cluster %s: %w", cluster, err)
	}
	for kind, into := range map[string]map[string]string{KindDatabaseRole: live.Roles, KindDatabase: live.Databases} {
		list, err := c.Objects.Resource(resources[kind]).Namespace(c.Namespace).List(ctx, metav1.ListOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return Live{}, fmt.Errorf("cnpg: list every %s: %w", kind, err)
		}
		declares := map[string]*unstructured.Unstructured{}
		for i := range list.Items {
			obj := &list.Items[i]
			if of, _, _ := unstructured.NestedString(obj.Object, "spec", "cluster", "name"); of != cluster {
				continue
			}
			name, _, _ := unstructured.NestedString(obj.Object, "spec", "name")
			if prior, taken := declares[name]; !taken || declaresBefore(obj, prior) {
				declares[name] = obj
			}
		}
		for name, obj := range declares {
			into[name] = obj.GetName()
		}
	}
	return live, nil
}

// declaresBefore reports whether, of two objects for one role or database,
// a is the one that declares it: the operator applies one and refuses the
// other, so the applied one, and with neither applied the first by name.
func declaresBefore(a, b *unstructured.Unstructured) bool {
	if applied(a) != applied(b) {
		return applied(a)
	}
	return a.GetName() < b.GetName()
}

// held asks cluster's server for what a names, once the Cluster has a
// primary to ask, and again until it answers.
func (c Client) held(ctx context.Context, cluster string, a asks) (*Held, error) {
	if c.Postgres == nil {
		return nil, fmt.Errorf("cnpg: Cluster %s was there before this declaration, and the client reaches no PostgreSQL to ask what it holds: "+
			"nothing is declared over a server that was not looked at", cluster)
	}
	said := newSayer(c.info)
	waits := "a first look"
	for {
		lines, err := c.noPrimary(ctx, cluster)
		switch {
		case ctx.Err() != nil:
			// A look that ctx cut short says less than the one before it.
		case err != nil:
			waits = err.Error()
		case len(lines) > 0:
			waits = lines[0]
		default:
			held, err := hold(ctx, c.Postgres, a)
			if err == nil {
				return held, nil
			}
			if ctx.Err() == nil {
				waits = err.Error()
			}
		}
		said.say("waiting to read what PostgreSQL holds", "for", waits)
		if ended := sleep(ctx, c.every()); ended != nil {
			return nil, fmt.Errorf("cnpg: read what Cluster %s holds: %w: %s", cluster, ended, waits)
		}
	}
}

func (c Client) apply(ctx context.Context, obj *unstructured.Unstructured, manager string) error {
	res := c.Objects.Resource(resources[obj.GetKind()]).Namespace(c.Namespace)
	said := newSayer(c.info)
	for {
		_, err := res.Apply(ctx, obj.GetName(), obj, metav1.ApplyOptions{FieldManager: manager, Force: true})
		if err == nil {
			c.info("declared", "kind", obj.GetKind(), "name", obj.GetName(), "manager", manager)
			return nil
		}
		if !notThereYet(err) {
			return fmt.Errorf("cnpg: apply %s %s: %w", obj.GetKind(), obj.GetName(), err)
		}
		said.say(operator(obj.GetKind())+" does not take the declaration yet", "kind", obj.GetKind(), "name", obj.GetName(), "err", err.Error())
		if ended := sleep(ctx, c.every()); ended != nil {
			return fmt.Errorf("cnpg: apply %s %s: %w, and %s had not taken it: %w", obj.GetKind(), obj.GetName(), ended, operator(obj.GetKind()), err)
		}
	}
}

// notThereYet reports whether err is the operator's absence, which passes,
// and not the apiserver's refusal of the object, which does not.
//
// A resource that is not served answers an apply with 404: an apply creates
// what is missing, so the only thing that can be missing is the resource
// itself. An admission webhook that cannot be called is a 500 with the
// reason InternalError. A 500 with no reason is not that: it is how the
// apiserver refuses an apply with a field the schema does not have.
func notThereYet(err error) bool {
	var netErr net.Error
	return apierrors.IsNotFound(err) ||
		apierrors.ReasonForError(err) == metav1.StatusReasonInternalError ||
		apierrors.IsServiceUnavailable(err) ||
		apierrors.IsTimeout(err) ||
		apierrors.IsServerTimeout(err) ||
		apierrors.IsTooManyRequests(err) ||
		errors.As(err, &netErr)
}

// ensurePassword makes p's Secret when there is none of its name.
func (c Client) ensurePassword(ctx context.Context, d Declaration, p Password) error {
	if c.Secrets == nil {
		return fmt.Errorf("cnpg: secret %s: the client reaches no Secrets", p.Name)
	}
	secrets := c.Secrets.Secrets(c.Namespace)
	if _, err := secrets.Get(ctx, p.Name, metav1.GetOptions{}); err == nil {
		return nil
	} else if !apierrors.IsNotFound(err) {
		return fmt.Errorf("cnpg: secret %s: %w", p.Name, err)
	}
	labels := merged(d.Labels, p.Labels)
	labels[ReloadLabel] = "true"
	secret := &corev1.Secret{
		Name: p.Name, Namespace: c.Namespace, Labels: labels,
		Type:       corev1.SecretTypeBasicAuth,
		StringData: p.data(d.Cluster.Metadata.Name, c.Namespace, rand.Text()),
	}
	if _, err := secrets.Create(ctx, secret, metav1.CreateOptions{FieldManager: c.manager()}); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("cnpg: secret %s: %w", p.Name, err)
	}
	c.info("made a password", "secret", p.Name, "role", p.Role)
	return nil
}

// data is the Secret's keys for password: username and password, which is
// what CloudNativePG reads, and with a Database the keys its own
// application Secret has for a client: host, port, dbname and uri.
func (p Password) data(cluster, namespace, password string) map[string]string {
	out := map[string]string{
		corev1.BasicAuthUsernameKey: p.Role,
		corev1.BasicAuthPasswordKey: password,
	}
	if p.Database == "" {
		return out
	}
	host := cluster + "-rw"
	out["host"] = host
	out["port"] = port
	out["dbname"] = p.Database
	out["uri"] = (&url.URL{
		Scheme: "postgresql",
		User:   url.UserPassword(p.Role, password),
		Host:   net.JoinHostPort(host+"."+namespace, port),
		Path:   "/" + p.Database,
	}).String()
	return out
}

func (c Client) manager() string {
	if c.Manager == "" {
		return DefaultManager
	}
	return c.Manager
}

func (c Client) adopter() string {
	if c.Adopter == "" {
		return c.manager() + "-adopted"
	}
	return c.Adopter
}

func (c Client) every() time.Duration {
	if c.Every <= 0 {
		return defaultEvery
	}
	return c.Every
}

// info logs msg when the Client has a logger; a Client without one is silent.
func (c Client) info(msg string, args ...any) {
	if c.Log != nil {
		c.Log.Info(msg, args...)
	}
}

// sleep waits d, or returns ctx's error when it ends first.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// sayer logs a wait once, and again when what it says changes or a minute
// has gone by: a wait of an hour is sixty lines, not seven hundred.
type sayer struct {
	info func(msg string, args ...any)
	last string
	at   time.Time
}

func newSayer(info func(msg string, args ...any)) *sayer { return &sayer{info: info} }

func (s *sayer) say(msg string, args ...any) {
	line := msg + fmt.Sprint(args...)
	if line == s.last && time.Since(s.at) < repeatAfter {
		return
	}
	s.last, s.at = line, time.Now()
	s.info(msg, args...)
}
