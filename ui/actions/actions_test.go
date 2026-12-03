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

package actions_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clustarrv1alpha1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/ui/actions"
)

// fakeWriter records every call and returns err from each.
type fakeWriter struct {
	err       error
	createErr error // returned by Create alone, when set
	creates   []createCall
	patches   []patchCall
	deletes   []client.Object
	// deleteOpts are each delete's options, in deletes' order.
	deleteOpts []client.DeleteOptions
}

type createCall struct {
	obj  client.Object
	opts client.CreateOptions
}

type patchCall struct {
	obj       client.Object
	patchType types.PatchType
	data      []byte
	opts      client.PatchOptions
}

func (f *fakeWriter) Create(_ context.Context, obj client.Object, opts ...client.CreateOption) error {
	var o client.CreateOptions
	o.ApplyOptions(opts)
	f.creates = append(f.creates, createCall{obj: obj, opts: o})
	if f.createErr != nil {
		return f.createErr
	}
	return f.err
}

func (f *fakeWriter) Delete(_ context.Context, obj client.Object, opts ...client.DeleteOption) error {
	var o client.DeleteOptions
	o.ApplyOptions(opts)
	f.deletes = append(f.deletes, obj)
	f.deleteOpts = append(f.deleteOpts, o)
	return f.err
}

func (f *fakeWriter) Patch(_ context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	data, err := patch.Data(obj)
	if err != nil {
		return err
	}
	var o client.PatchOptions
	o.ApplyOptions(opts)
	f.patches = append(f.patches, patchCall{obj: obj, patchType: patch.Type(), data: data, opts: o})
	return f.err
}

// TestTheOriginLabelIsTheManagers pins the origin label the ui reads and
// its value to the API's, which the data service labels what it makes
// with.
func TestTheOriginLabelIsTheManagers(t *testing.T) {
	require.Equal(t, clustarrv1alpha1.LabelOrigin, actions.LabelOrigin)
	require.Equal(t, clustarrv1alpha1.OriginUI, actions.OriginUI)
}
