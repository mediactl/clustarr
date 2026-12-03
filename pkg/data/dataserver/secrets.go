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

package dataserver

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// SecretWriter is what the secret service asks of the cluster: a create
// and a patch of a Secret, never a read of one.
type SecretWriter interface {
	Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error
	Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error
}

type secretService struct {
	pb.UnimplementedSecretServiceServer
	*Server
}

// originPointer is the origin label as an RFC 6901 JSON Pointer into
// metadata.labels: its "/" escaped "~1" ("~" would be "~0", first).
var originPointer = "/metadata/labels/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(clustarrv1.LabelOrigin)

// WriteSecret implements clustarr.v1.SecretService. The Secret is made
// labelled with the asking client's origin; when one exists the entries
// are sent as a JSON Patch whose first operation tests that label, which
// the apiserver applies atomically, so a Secret another made fails the
// test and is not written at all -- ownership proved without reading the
// Secret. Values travel as stringData, which the apiserver folds into data.
func (s secretService) WriteSecret(ctx context.Context, req *pb.WriteSecretRequest) (*pb.WriteSecretResponse, error) {
	if s.secrets == nil {
		return nil, status.Error(codes.Unimplemented, "this data service writes no Secret")
	}
	name, data := req.GetName(), req.GetData()
	if len(validation.IsDNS1123Subdomain(name)) > 0 {
		return nil, status.Errorf(codes.InvalidArgument, "%q is no Secret's name", name)
	}
	if len(data) == 0 {
		return nil, status.Errorf(codes.InvalidArgument, "nothing to write into Secret %s", name)
	}
	keys := make([]string, 0, len(data))
	for k := range data {
		// A bad key would be the apiserver's Invalid too, but refused here
		// it can never be mistaken for the failed ownership test below.
		if errs := validation.IsConfigMapKey(k); len(errs) > 0 {
			return nil, status.Errorf(codes.InvalidArgument, "Secret key %q: %s", k, strings.Join(errs, "; "))
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	by := origin(ctx)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: s.namespace, Name: name, Labels: map[string]string{clustarrv1.LabelOrigin: by}},
		StringData: data,
	}
	err := s.secrets.Create(ctx, secret, client.FieldOwner(FieldManager))
	if apierrors.IsAlreadyExists(err) {
		// stringData is write-only, never stored, so an existing Secret has
		// none and "add" sets the whole of it.
		raw, mErr := json.Marshal([]map[string]any{
			{"op": "test", "path": originPointer, "value": by},
			{"op": "add", "path": "/stringData", "value": data},
		})
		if mErr != nil {
			return nil, status.Errorf(codes.Internal, "encode the Secret's patch: %v", mErr)
		}
		obj := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: s.namespace, Name: name}}
		err = s.secrets.Patch(ctx, obj, client.RawPatch(types.JSONPatchType, raw), client.FieldOwner(FieldManager))
		if failedPatchTest(err) {
			return nil, status.Errorf(codes.FailedPrecondition,
				"Secret %s has no %s=%s label, so %s did not make it and will not write into it; edit it with kubectl, or name a new Secret",
				name, clustarrv1.LabelOrigin, by, by)
		}
	}
	if err != nil {
		return nil, refusal(err)
	}
	logging.FromContext(ctx).Info("data: secret written", "secret", name, "keys", keys, "origin", by)
	return &pb.WriteSecretResponse{}, nil
}

// failedPatchTest reports whether err is the apiserver failing to apply a
// JSON Patch: a 422 Invalid naming no field, as against a validation
// error of the patched object, whose every cause names the field it
// rejects (an immutable Secret's data, say). The write's only operation
// that can fail to apply is its test, and its keys are checked before.
func failedPatchTest(err error) bool {
	var st *apierrors.StatusError
	if !apierrors.IsInvalid(err) || !errors.As(err, &st) {
		return false
	}
	if details := st.ErrStatus.Details; details != nil {
		for _, cause := range details.Causes {
			if cause.Field != "" {
				return false
			}
		}
	}
	return true
}
