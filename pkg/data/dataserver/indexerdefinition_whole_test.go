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

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	indexv1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// strippedCache is the manager's client as its cache answers it: an
// IndexerDefinition without its spec.yaml (internal/cli/manager's cache
// transform, idxclients.StripDefinitionYAML).
type strippedCache struct{ client.Client }

func (c strippedCache) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	err := c.Client.Get(ctx, key, obj, opts...)
	if d, ok := obj.(*indexv1.IndexerDefinition); ok {
		d.Spec.YAML = ""
	}
	return err
}

// An IndexerDefinition is read whole, through the API reader, though the
// manager's cache keeps it without its yaml: the service serves the yaml,
// and an update made from the read keeps it rather than writing it away.
func TestAnIndexerDefinitionIsReadWhole(t *testing.T) {
	ctx := t.Context()
	def := &indexv1.IndexerDefinition{ObjectMeta: metav1.ObjectMeta{Name: "custom"}, Spec: indexv1.IndexerDefinitionSpec{YAML: "id: custom\n"}}
	full := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(def).Build()
	c := datatest.Serve(t, strippedCache{full}, datatest.Options{Namespace: "media", Layer: func(o *data.Options) {
		o.Whole = []schema.GroupVersionKind{indexv1.GroupVersion.WithKind("IndexerDefinition")}
		o.APIReader = full
	}})

	got, err := c.IndexerDefinitions.GetIndexerDefinition(ctx, &pb.GetIndexerDefinitionRequest{Id: "custom"})
	require.NoError(t, err)
	require.Equal(t, "id: custom\n", got.GetYaml(), "the cache's copy has no yaml")

	_, err = c.IndexerDefinitions.UpdateIndexerDefinition(ctx, &pb.UpdateIndexerDefinitionRequest{
		IndexerDefinition: &pb.IndexerDefinition{Id: "custom", Replaces: proto.String("bundled")},
		UpdateMask:        &fieldmaskpb.FieldMask{Paths: []string{"replaces"}},
	})
	require.NoError(t, err)
	var after indexv1.IndexerDefinition
	require.NoError(t, full.Get(ctx, client.ObjectKey{Name: "custom"}, &after))
	require.Equal(t, "id: custom\n", after.Spec.YAML, "the update wrote the yaml away")
	require.Equal(t, "bundled", *after.Spec.Replaces)
}
