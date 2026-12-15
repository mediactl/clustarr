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
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/test/librarytest"
	"github.com/mediactl/clustarr/ui/actions"
)

// TestThePlexUserKindsAdmitWhatTheUsersPageWrites runs the Users page's
// writes, through the data service, against an apiserver holding the
// generated CRDs: what the page saves is admitted, and the CEL and schema
// rules refuse what Plex could not hold
// (docs/superpowers/specs/2026-12-02-plex-users-design.md).
func TestThePlexUserKindsAdmitWhatTheUsersPageWrites(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	env := &envtest.Environment{CRDInstallOptions: envtest.CRDInstallOptions{Paths: []string{
		"../../config/crd/bases/catalog.clustarr.io_plexusers.yaml",
		"../../config/crd/bases/catalog.clustarr.io_plexinvites.yaml",
		"../../config/crd/bases/catalog.clustarr.io_plexsharings.yaml",
	}}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1alpha1.AddToScheme(scheme))
	c, err := librarytest.NewClient(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	ctx := t.Context()
	const ns = "default"
	a := (*actions.Actions)(nil).WithData(actions.DataOf(datatest.Serve(t, c, datatest.Options{Namespace: ns, Origin: actions.OriginUI})))

	full := &pb.PlexShare{
		Libraries: []string{"Movies", "TV Shows"}, AllowDownloads: true, AllowLiveTv: true,
		Restrictions: &pb.PlexRestrictions{
			Movies:     &pb.PlexContentFilter{AllowRatings: []string{"G", "PG"}},
			Television: &pb.PlexContentFilter{ExcludeRatings: []string{"TV-MA"}, ExcludeLabels: []string{"private"}},
			Music:      &pb.PlexContentFilter{AllowLabels: []string{"family"}},
		},
	}
	fullCR := catalogv1alpha1.PlexShare{
		Libraries: []string{"Movies", "TV Shows"}, AllowDownloads: true, AllowLiveTV: true,
		Restrictions: &catalogv1alpha1.PlexRestrictions{
			Movies:     &catalogv1alpha1.PlexContentFilter{AllowRatings: []string{"G", "PG"}},
			Television: &catalogv1alpha1.PlexContentFilter{ExcludeRatings: []string{"TV-MA"}, ExcludeLabels: []string{"private"}},
			Music:      &catalogv1alpha1.PlexContentFilter{AllowLabels: []string{"family"}},
		},
	}

	t.Run("a user", func(t *testing.T) {
		u, err := a.CreatePlexUser(ctx, &pb.PlexUser{Account: "alice@example.com", Share: full})
		require.NoError(t, err)
		var got catalogv1alpha1.PlexUser
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: u.GetId()}, &got))
		assert.Equal(t, fullCR, got.Spec.Share)
		err = a.UpdatePlexUser(ctx, got.Name, got.Generation, &pb.PlexUser{Account: "someone-else"})
		require.ErrorContains(t, err, "account is immutable")
		edited := proto.Clone(u).(*pb.PlexUser)
		edited.Share.AllowCameraUpload = true
		require.NoError(t, a.UpdatePlexUser(ctx, got.Name, got.Generation, edited))
		require.ErrorIs(t, a.UpdatePlexUser(ctx, got.Name, got.Generation, edited), actions.ErrConflict, "a stale generation is refused")
	})

	// An app password reset raises the generation alone, and a save from the
	// editor -- which holds no generation -- keeps it (2026-12-15 Plex
	// sign-in design §2.4): a revoked password never comes back.
	t.Run("an app password reset outlives an edit", func(t *testing.T) {
		u, err := a.CreatePlexUser(ctx, &pb.PlexUser{Account: "bob@example.com", Share: full})
		require.NoError(t, err)
		require.NoError(t, a.ResetAppPassword(ctx, ns+"/"+u.GetId()))
		var got catalogv1alpha1.PlexUser
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: u.GetId()}, &got))
		assert.EqualValues(t, 1, got.Spec.OPDSGeneration)
		assert.Equal(t, fullCR, got.Spec.Share, "a reset changes nothing else")
		require.NoError(t, a.UpdatePlexUser(ctx, got.Name, got.Generation, &pb.PlexUser{Account: "bob@example.com", Share: full, Admin: true}))
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: u.GetId()}, &got))
		assert.EqualValues(t, 1, got.Spec.OPDSGeneration, "the editor keeps the generation")
		assert.True(t, got.Spec.Admin, "the editor sets admin")
	})

	for name, tc := range map[string]struct {
		share *pb.PlexShare
		want  string
	}{
		"music by rating": {&pb.PlexShare{Restrictions: &pb.PlexRestrictions{
			Music: &pb.PlexContentFilter{AllowRatings: []string{"G"}},
		}}, "Plex filters music by labels only"},
		"a separator in a rating": {&pb.PlexShare{Restrictions: &pb.PlexRestrictions{
			Movies: &pb.PlexContentFilter{ExcludeRatings: []string{"R,NC-17"}},
		}}, "allowRatings"},
		"a separator in a label": {&pb.PlexShare{Restrictions: &pb.PlexRestrictions{
			Television: &pb.PlexContentFilter{AllowLabels: []string{"a|b"}},
		}}, "allowLabels"},
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			_, err := a.CreatePlexUser(ctx, &pb.PlexUser{Account: "refused-" + strings.ReplaceAll(name, " ", "-"), Share: tc.share})
			require.Error(t, err)
			if !strings.Contains(err.Error(), tc.want) {
				// The pattern's message names the field it failed on.
				assert.Contains(t, err.Error(), "should match")
			}
		})
	}

	t.Run("an invite", func(t *testing.T) {
		inv, err := a.CreatePlexInvite(ctx, &pb.PlexInvite{Share: full, MaxUses: 3})
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(inv.GetId(), "invite-"), inv.GetId())
		assert.Len(t, inv.GetCode(), 16)
		edited := proto.Clone(inv).(*pb.PlexInvite)
		edited.Code = "Differentcode234"
		require.ErrorContains(t, a.UpdatePlexInvite(ctx, inv.GetId(), inv.GetGeneration(), edited), "code is immutable")
		edited = proto.Clone(inv).(*pb.PlexInvite)
		edited.MaxUses = 5
		require.NoError(t, a.UpdatePlexInvite(ctx, inv.GetId(), inv.GetGeneration(), edited))
		_, err = a.CreatePlexInvite(ctx, &pb.PlexInvite{Code: "short"})
		require.Error(t, err, "a code is 8 to 64 letters and digits")
	})

	t.Run("sharing", func(t *testing.T) {
		require.NoError(t, a.EnsurePlexSharing(ctx))
		require.NoError(t, a.EnsurePlexSharing(ctx), "an existing one is left as it is")
		var ps catalogv1alpha1.PlexSharing
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: actions.PlexSharingName}, &ps))
		require.NoError(t, a.UpdatePlexSharing(ctx, ps.Name, ps.Generation, full))
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: actions.PlexSharingName}, &ps))
		assert.Equal(t, fullCR, ps.Spec.Defaults)

		require.NoError(t, a.ResetAppPassword(ctx, ""), "the owner's is the sharing's")
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: actions.PlexSharingName}, &ps))
		assert.EqualValues(t, 1, ps.Spec.OPDSGeneration)
		require.NoError(t, a.UpdatePlexSharing(ctx, ps.Name, ps.Generation, &pb.PlexShare{AllowDownloads: true}))
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: actions.PlexSharingName}, &ps))
		assert.EqualValues(t, 1, ps.Spec.OPDSGeneration, "the defaults editor keeps the owner's generation")
	})
}
