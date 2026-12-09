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

package downloadclient_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	"github.com/mediactl/clustarr/app/grab/controller/downloadclient"
	"github.com/mediactl/clustarr/pkg/binpath"
)

// A direct DownloadClient (ADR-0031) is reconciled into a StatefulSet of one
// engine running the agent's direct-engine domain, as a torrent or usenet
// client's is, and its status names the workload.
func TestReconcileDirectClientCreatesStatefulSet(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t)

	dc := &downloadv1alpha1.DownloadClient{
		ObjectMeta: metav1.ObjectMeta{Name: "http", Namespace: "default"},
		Spec: downloadv1alpha1.DownloadClientSpec{
			Protocol: commonv1alpha1.ProtocolDirect,
			Direct:   &downloadv1alpha1.DirectSpec{},
		},
	}
	require.NoError(t, c.Create(ctx, dc))

	r := downloadclient.NewReconciler(c, events.NewFakeRecorder(10), "/data", "/scratch", "ghcr.io/x/engine:dev")
	engineFreeBytes(t, r, dc, 50<<30)
	reconcileOK(t, r, "default", "http")

	var sts appsv1.StatefulSet
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "default", Name: "http-engine"}, &sts))
	require.Len(t, sts.OwnerReferences, 1)
	require.Equal(t, "http", sts.OwnerReferences[0].Name)
	require.Equal(t, int32(1), *sts.Spec.Replicas)
	require.Len(t, sts.Spec.Template.Spec.Containers, 1)
	ctr := sts.Spec.Template.Spec.Containers[0]
	require.Equal(t, "ghcr.io/x/engine:dev", ctr.Image)
	require.Equal(t, []string{binpath.Agent}, ctr.Command)
	require.Subset(t, ctr.Args, []string{"--domain=direct-engine", "--engine=http-0", "--data-dir=/data", "--scratch-dir=/scratch"})
	var volumes []string
	for _, v := range sts.Spec.Template.Spec.Volumes {
		volumes = append(volumes, v.Name)
	}
	require.Equal(t, []string{"data", "scratch", "tmp"}, volumes)

	var got downloadv1alpha1.DownloadClient
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "default", Name: "http"}, &got))
	require.NotNil(t, got.Status.Engine)
	require.Equal(t, "http-engine", got.Status.Engine.WorkloadRef)
}

// The CRD holds a direct client to its own member and to one engine.
func TestTheAPIValidatesADirectClient(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t)
	mk := func(name string, mutate func(*downloadv1alpha1.DownloadClient)) error {
		dc := &downloadv1alpha1.DownloadClient{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec: downloadv1alpha1.DownloadClientSpec{
				Protocol: commonv1alpha1.ProtocolDirect,
				Direct:   &downloadv1alpha1.DirectSpec{},
			},
		}
		mutate(dc)
		return c.Create(ctx, dc)
	}
	require.NoError(t, mk("direct-ok", func(*downloadv1alpha1.DownloadClient) {}))
	require.NoError(t, mk("direct-one", func(dc *downloadv1alpha1.DownloadClient) { dc.Spec.Replicas = 1 }))

	err := mk("direct-two", func(dc *downloadv1alpha1.DownloadClient) { dc.Spec.Replicas = 2 })
	require.ErrorContains(t, err, "a direct client runs one engine")

	err = mk("direct-bare", func(dc *downloadv1alpha1.DownloadClient) { dc.Spec.Direct = nil })
	require.ErrorContains(t, err, "exactly the member named by protocol must be set")

	err = mk("direct-and-torrent", func(dc *downloadv1alpha1.DownloadClient) {
		dc.Spec.Torrent = &downloadv1alpha1.TorrentSpec{}
	})
	require.ErrorContains(t, err, "exactly the member named by protocol must be set")

	err = mk("torrent-with-direct", func(dc *downloadv1alpha1.DownloadClient) {
		dc.Spec.Protocol = commonv1alpha1.ProtocolTorrent
	})
	require.ErrorContains(t, err, "exactly the member named by protocol must be set")
}
