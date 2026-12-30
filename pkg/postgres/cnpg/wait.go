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
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Wait returns once the operator has made what d, a declaration
// [Client.Declare] applied, declares: the Cluster has
// a primary, and every role and database reads applied at the generation
// that was declared; and, when the Client names one, once the Secret key
// the Cluster's clients take its address from holds one ([Client.Address]).
// Until then it says what it waits for, the operator's own message with
// it, and looks again; it ends with ctx.
//
// It does not wait for the Cluster to be healthy. A Cluster of three with
// an instance down is not Ready and serves all the same, and a process that
// waited for Ready would not start where it starts today. A database that
// reads applied has been made by a running primary, which is what the
// caller is about to connect to.
func (c Client) Wait(ctx context.Context, d Settled) error {
	said := newSayer(c.info)
	waits := "a first look"
	for {
		pending, unread := c.pending(ctx, d)
		if err := ctx.Err(); err != nil {
			// A look that ctx cut short says less than the one before it.
			return fmt.Errorf("cnpg: waiting for %s: %w", waits, err)
		}
		switch {
		case unread != nil:
			// So does a look the API did not answer: what is waited
			// for is what the last whole look found.
			said.say("cannot read what CloudNativePG has made", "err", unread.Error())
		case len(pending) == 0:
			return nil
		default:
			waits = strings.Join(pending, "; ")
			said.say("waiting for CloudNativePG", "for", waits)
		}
		if err := sleep(ctx, c.every()); err != nil {
			return fmt.Errorf("cnpg: waiting for %s: %w", waits, err)
		}
	}
}

// pending is what of d the operator has not made yet, one line each; empty
// when it has made everything. unread is the error of a read the API did
// not answer, which makes the look no look at all: an object that is not
// there is an answer, and is one of the lines.
func (c Client) pending(ctx context.Context, d Settled) (out []string, unread error) {
	out, unread = c.noPrimary(ctx, d.Cluster.Metadata.Name)
	add := func(lines []string, err error) {
		out = append(out, lines...)
		unread = errors.Join(unread, err)
	}
	add(c.unsynced(ctx, d.Declaration))
	add(c.noAddress(ctx))
	for _, r := range d.Roles {
		add(c.unapplied(ctx, KindDatabaseRole, d.roleObject(r)))
	}
	for _, db := range d.Databases {
		add(c.unapplied(ctx, KindDatabase, d.databaseObject(db)))
	}
	return out, unread
}

// noAddress is the line for [Client.Address] while its Secret is not there
// or its key holds nothing. Whoever writes the Secret (the operator, for a
// Cluster's own application Secret; External Secrets; a declaration's own
// password), the process that starts after the wait reads its address from
// that key, and a container whose reference to it is optional is started
// with no address when the key is not there: the kubelet does not hold it.
// The line never holds what the key holds.
func (c Client) noAddress(ctx context.Context) ([]string, error) {
	a := c.Address
	if a.Name == "" {
		return nil, nil
	}
	if c.Secrets == nil {
		return nil, fmt.Errorf("cnpg: secret %s: the client reaches no Secrets", a.Name)
	}
	got, err := c.Secrets.Secrets(c.Namespace).Get(ctx, a.Name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return []string{fmt.Sprintf("Secret %s: not found (the address is read from its key %s)", a.Name, a.Key)}, nil
	case err != nil:
		return nil, fmt.Errorf("cnpg: secret %s: %w", a.Name, err)
	case len(got.Data[a.Key]) == 0:
		return []string{fmt.Sprintf("Secret %s: no key %s yet", a.Name, a.Key)}, nil
	}
	return nil, nil
}

// noPrimary is the one line that says cluster has no primary to connect
// to, or nothing when it has one.
func (c Client) noPrimary(ctx context.Context, cluster string) ([]string, error) {
	got, err := c.get(ctx, KindCluster, cluster)
	switch {
	case apierrors.IsNotFound(err):
		return []string{fmt.Sprintf("Cluster %s: not found", cluster)}, nil
	case err != nil:
		return nil, fmt.Errorf("read Cluster %s: %w", cluster, err)
	}
	if primary, _, _ := unstructured.NestedString(got.Object, "status", "currentPrimary"); primary != "" {
		return nil, nil
	}
	phase, _, _ := unstructured.NestedString(got.Object, "status", "phase")
	return []string{fmt.Sprintf("Cluster %s: no primary yet (%s)", cluster, orText(phase, "no phase reported"))}, nil
}

// unapplied is the one line that says the role or database called name is
// not applied yet, or nothing when it is.
func (c Client) unapplied(ctx context.Context, kind, name string) ([]string, error) {
	got, err := c.get(ctx, kind, name)
	switch {
	case apierrors.IsNotFound(err):
		return []string{fmt.Sprintf("%s %s: not found", kind, name)}, nil
	case err != nil:
		return nil, fmt.Errorf("read %s %s: %w", kind, name, err)
	}
	if applied(got) {
		return nil, nil
	}
	message, _, _ := unstructured.NestedString(got.Object, "status", "message")
	return []string{fmt.Sprintf("%s %s: %s", kind, name, orText(message, "not reconciled yet"))}, nil
}

// applied reports whether the operator has made obj as it is declared now:
// status.applied, at the object's own generation. A status from an earlier
// generation says nothing about this one.
func applied(obj *unstructured.Unstructured) bool {
	ok, _, _ := unstructured.NestedBool(obj.Object, "status", "applied")
	seen, _, _ := unstructured.NestedInt64(obj.Object, "status", "observedGeneration")
	return ok && seen == obj.GetGeneration()
}

func (c Client) get(ctx context.Context, kind, name string) (*unstructured.Unstructured, error) {
	return c.Objects.Resource(resources[kind]).Namespace(c.Namespace).Get(ctx, name, metav1.GetOptions{})
}

func orText(s, otherwise string) string {
	if s == "" {
		return otherwise
	}
	return s
}
