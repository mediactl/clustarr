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

package dataserver_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// secretRecorder records the Secret writes asked of it, answering a create
// as existing when exists, and failing a patch's ownership test (a 422 with
// no field, as the apiserver does) when foreign.
type secretRecorder struct {
	client.Client
	exists, foreign bool
	creates         []*corev1.Secret
	patches         []string
	fieldManagers   []string
	reads           int
}

func (r *secretRecorder) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	s, ok := obj.(*corev1.Secret)
	if !ok {
		return r.Client.Create(ctx, obj, opts...)
	}
	r.creates = append(r.creates, s.DeepCopy())
	r.fieldManagers = append(r.fieldManagers, (&client.CreateOptions{}).ApplyOptions(opts).FieldManager)
	if r.exists {
		return apierrors.NewAlreadyExists(schema.GroupResource{Resource: "secrets"}, s.Name)
	}
	return nil
}

func (r *secretRecorder) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	if _, ok := obj.(*corev1.Secret); !ok {
		return r.Client.Patch(ctx, obj, patch, opts...)
	}
	raw, err := patch.Data(obj)
	if err != nil {
		return err
	}
	if patch.Type() != types.JSONPatchType {
		return apierrors.NewBadRequest("not a JSON patch")
	}
	r.patches = append(r.patches, string(raw))
	if r.foreign {
		return apierrors.NewInvalid(schema.GroupKind{Kind: "Secret"}, obj.GetName(), nil)
	}
	return nil
}

func (r *secretRecorder) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*corev1.Secret); ok {
		r.reads++
	}
	return r.Client.Get(ctx, key, obj, opts...)
}

func secretServer(t *testing.T, r *secretRecorder) pb.SecretServiceClient {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	r.Client = fake.NewClientBuilder().WithScheme(scheme).Build()
	return datatest.Serve(t, r, datatest.Options{Namespace: "media", Origin: "ui"}).Secrets
}

// TestASecretIsWrittenAndNeverRead (ADR-0019, ADR-0028): the credentials a
// settings form collects are written by the manager, the one writer of
// every Secret, and never read back. A new Secret is made marked as the
// asking client's, its entries as stringData; one that exists is sent the
// entries given alone, in a JSON Patch whose first operation tests that
// mark, so a Secret another made is refused and nothing is written into
// it. A name or a key no Secret can take, and nothing to write, are
// refused before any write.
func TestASecretIsWrittenAndNeverRead(t *testing.T) {
	ctx := t.Context()
	r := &secretRecorder{}
	secrets := secretServer(t, r)
	_, err := secrets.WriteSecret(ctx, &pb.WriteSecretRequest{Name: "rarbg-credentials", Data: map[string]string{"apikey": "k1"}})
	require.NoError(t, err)
	require.Len(t, r.creates, 1)
	s := r.creates[0]
	assert.Equal(t, "media", s.Namespace)
	assert.Equal(t, "rarbg-credentials", s.Name)
	assert.Equal(t, map[string]string{"apikey": "k1"}, s.StringData)
	assert.Empty(t, s.Data, "entries travel as stringData")
	assert.Equal(t, "ui", s.Labels["clustarr.io/origin"])
	assert.Equal(t, dataserver.FieldManager, r.fieldManagers[0])
	assert.Empty(t, r.patches)

	r = &secretRecorder{exists: true}
	secrets = secretServer(t, r)
	_, err = secrets.WriteSecret(ctx, &pb.WriteSecretRequest{Name: "rarbg-credentials", Data: map[string]string{"password": "p2"}})
	require.NoError(t, err)
	require.Len(t, r.patches, 1)
	assert.JSONEq(t, `[
		{"op":"test","path":"/metadata/labels/clustarr.io~1origin","value":"ui"},
		{"op":"add","path":"/stringData","value":{"password":"p2"}}
	]`, r.patches[0], "the patch first tests the Secret is the asker's, then adds only the given entries")

	r = &secretRecorder{exists: true, foreign: true}
	secrets = secretServer(t, r)
	_, err = secrets.WriteSecret(ctx, &pb.WriteSecretRequest{Name: "helm-made", Data: map[string]string{"password": "p2"}})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "%v", err)

	r = &secretRecorder{}
	secrets = secretServer(t, r)
	for name, req := range map[string]*pb.WriteSecretRequest{
		"nothing to write":       {Name: "x", Data: map[string]string{}},
		"no name":                {Data: map[string]string{"a": "b"}},
		"a name no Secret takes": {Name: "Not A Name", Data: map[string]string{"a": "b"}},
		"a key no Secret holds":  {Name: "x", Data: map[string]string{"not/a key": "b"}},
	} {
		_, err := secrets.WriteSecret(ctx, req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s: %v", name, err)
	}
	assert.Empty(t, r.creates, "refused before any write")
	assert.Zero(t, r.reads, "a Secret is never read")
}
