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
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
)

// answering is a Client whose applies get answers in turn, the last one
// from then on; it counts the applies it was sent. Nothing is there before:
// no Cluster, no object.
func answering(answers ...error) (cnpg.Client, *int) {
	objects := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Group: cnpg.Group, Version: cnpg.Version, Resource: "databaseroles"}: "DatabaseRoleList",
		{Group: cnpg.Group, Version: cnpg.Version, Resource: "databases"}:     "DatabaseList",
	})
	sent := 0
	objects.PrependReactor("patch", "*", func(action clienttesting.Action) (bool, runtime.Object, error) {
		err := answers[min(sent, len(answers)-1)]
		sent++
		if err != nil {
			return true, nil, err
		}
		// An apply that is taken answers with the object; nothing here
		// reads it.
		return true, &unstructured.Unstructured{Object: map[string]any{}}, nil
	})
	return cnpg.Client{Objects: objects, Namespace: "ns", Every: time.Millisecond}, &sent
}

var (
	errNotServed = apierrors.NewNotFound(schema.GroupResource{Group: cnpg.Group, Resource: "databases"}, "")
	errNoWebhook = apierrors.NewInternalError(errors.New(`failed calling webhook "mdatabase.cnpg.io": failed to call webhook: Post "https://cnpg-webhook-service.cnpg-system.svc:443/mutate": no endpoints available for service "cnpg-webhook-service"`))
	// How the apiserver answers an apply with a field its schema lacks: a
	// 500 with no reason.
	errUnknownField = &apierrors.StatusError{ErrStatus: metav1.Status{
		Status: metav1.StatusFailure, Code: http.StatusInternalServerError,
		Message: "failed to create typed patch object: .spec.nope: field not declared in schema",
	}}
	forbidden = apierrors.NewForbidden(schema.GroupResource{Group: cnpg.Group, Resource: "databases"}, "d", errors.New("no"))
)

// oneDatabase declares a Cluster and one database in it: two applies.
func oneDatabase(t *testing.T) cnpg.Declaration {
	t.Helper()
	return parse(t, `
cluster:
  metadata: {name: c}
  spec: {instances: 1, storage: {size: 1Gi}}
`).With(cnpg.Need{Database: "d", Owner: "o"})
}

func declare(ctx context.Context, c cnpg.Client, d cnpg.Declaration) error {
	_, err := c.Declare(ctx, d)
	return err
}

// A first install brings the operator up beside everything else: until its
// resources are served and its webhook answers, the declaration is offered
// again.
func TestDeclareTriesAgainWhileTheOperatorIsNotThere(t *testing.T) {
	c, sent := answering(errNotServed, errNotServed, errNoWebhook, nil)
	require.NoError(t, declare(context.Background(), c, oneDatabase(t)))
	assert.Equal(t, 5, *sent, "the Cluster offered four times, then the database")
}

func TestDeclareDoesNotTryAgainWhatWillNotPass(t *testing.T) {
	for name, answer := range map[string]error{
		"a field the schema does not have": errUnknownField,
		"no right to apply":                forbidden,
		"an invalid object":                apierrors.NewInvalid(schema.GroupKind{Group: cnpg.Group, Kind: cnpg.KindCluster}, "c", nil),
	} {
		t.Run(name, func(t *testing.T) {
			c, sent := answering(answer)
			err := declare(context.Background(), c, oneDatabase(t))
			require.ErrorIs(t, err, answer)
			assert.Equal(t, 1, *sent)
		})
	}
}

func TestDeclareThatRunsOutOfTimeSaysWhatItWaitedOn(t *testing.T) {
	c, sent := answering(errNoWebhook)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err := declare(ctx, c, oneDatabase(t))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorIs(t, err, errNoWebhook, "the operator's absence is named, not only the clock")
	assert.Greater(t, *sent, 1)
}

func TestDeclareRefusesADeclarationBeforeAnyRequest(t *testing.T) {
	c, sent := answering(nil)
	require.Error(t, declare(context.Background(), c, parse(t, "cluster: {}\n")))
	assert.Zero(t, *sent)
}

func TestDeclareWithNoSecretsClientSaysSoWhenAPasswordIsDeclared(t *testing.T) {
	c, sent := answering(nil)
	d := oneDatabase(t)
	d.Secrets = []cnpg.Password{{Name: "s", Role: "r"}}
	err := declare(context.Background(), c, d)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reaches no Secrets")
	assert.Zero(t, *sent, "nothing is applied ahead of a password that cannot be made")
}
