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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1alpha1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	subtitlev1alpha1 "github.com/mediactl/clustarr/api/subtitle/v1alpha1"
	transcodev1alpha1 "github.com/mediactl/clustarr/api/transcode/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/actions"
)

// The kinds the Settings page and Live TV's pages configure (settings CRUD
// design, 2026-09-24), each with the group, kind and resource its role
// names, whether it is namespaced and the message the data service
// carries it in.
func TestConfigKindsAreTheSettingsPageKinds(t *testing.T) {
	kinds := actions.ConfigKinds()
	bySlug := map[string]actions.ConfigKind{}
	for _, k := range kinds {
		bySlug[k.Slug] = k
	}
	want := map[string]struct {
		group, kind, resource, message string
		namespaced                     bool
	}{
		"rootfolders":       {"catalog.clustarr.io", "RootFolder", "rootfolders", "RootFolder", true},
		"qualityprofiles":   {"catalog.clustarr.io", "QualityProfile", "qualityprofiles", "QualityProfile", false},
		"metadataproviders": {"catalog.clustarr.io", "MetadataProvider", "metadataproviders", "MetadataProvider", true},
		"importlists":       {"catalog.clustarr.io", "ImportList", "importlists", "ImportList", true},
		"indexers":          {"index.clustarr.io", "Indexer", "indexers", "Indexer", true},
		"indexerproxies":    {"index.clustarr.io", "IndexerProxy", "indexerproxies", "IndexerProxy", true},
		"downloadclients":   {"download.clustarr.io", "DownloadClient", "downloadclients", "DownloadClient", true},
		"subtitleproviders": {"subtitle.clustarr.io", "SubtitleProvider", "subtitleproviders", "SubtitleProvider", true},
		"subtitleprofiles":  {"subtitle.clustarr.io", "SubtitleProfile", "subtitleprofiles", "SubtitleProfile", false},
		"transcodeprofiles": {"transcode.clustarr.io", "TranscodeProfile", "transcodeprofiles", "TranscodeProfile", false},
		"iptvproviders":     {"clustarr.io", "IPTVProvider", "iptvproviders", "IptvProvider", true},
		"iptvchannels":      {"clustarr.io", "IPTVChannel", "iptvchannels", "IptvChannel", true},
	}
	require.Len(t, kinds, len(want))
	for slug, w := range want {
		k, ok := bySlug[slug]
		require.True(t, ok, slug)
		assert.Equal(t, w.group, k.Group, slug)
		assert.Equal(t, w.kind, k.Kind, slug)
		assert.Equal(t, w.resource, k.Resource, slug)
		assert.Equal(t, w.namespaced, k.Namespaced, slug)
		assert.Equal(t, w.message, k.Message, slug)
		assert.Equal(t, "v1alpha1", k.Version, slug)
		got, ok := actions.ConfigKindBySlug(slug)
		require.True(t, ok)
		assert.Equal(t, k, got)
	}
	_, ok := actions.ConfigKindBySlug("secrets")
	assert.False(t, ok, "a Secret is not a settings kind; WriteSecret is its own action")
}

// configScheme holds every settings kind and Secrets.
func configScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, catalogv1alpha1.AddToScheme, clustarrv1alpha1.AddToScheme, downloadv1alpha1.AddToScheme,
		indexv1alpha1.AddToScheme, subtitlev1alpha1.AddToScheme, transcodev1alpha1.AddToScheme,
	} {
		require.NoError(t, add(scheme))
	}
	return scheme
}

// configActions are the actions over the data service served on c in
// namespace media, as the ui asks it.
func configActions(t *testing.T, c client.Client) *actions.Actions {
	t.Helper()
	return (*actions.Actions)(nil).WithData(actions.DataOf(datatest.Serve(t, c, datatest.Options{Namespace: "media", Origin: actions.OriginUI})))
}

// Every kind has its four calls on the data service, and an empty message
// of its own to fill; with no data service there is none.
func TestEveryConfigKindIsAskedOfItsService(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(configScheme(t)).Build()
	a := configActions(t, c)
	for _, k := range actions.ConfigKinds() {
		m := a.NewConfig(k)
		require.NotNil(t, m, k.Slug)
		assert.Equal(t, k.Message, string(m.ProtoReflect().Descriptor().Name()), k.Slug)
		_, err := a.GetConfig(t.Context(), k, "nothing")
		assert.ErrorIs(t, err, actions.ErrNotFound, "%s is read of its service", k.Slug)
		assert.ErrorIs(t, a.DeleteConfig(t.Context(), k, "nothing"), actions.ErrNotFound, k.Slug)
	}

	var none *actions.Actions
	dc, _ := actions.ConfigKindBySlug("downloadclients")
	assert.Nil(t, none.NewConfig(dc))
	_, err := none.GetConfig(t.Context(), dc, "x")
	assert.ErrorIs(t, err, actions.ErrNoWriter)
	assert.ErrorIs(t, none.CreateConfig(t.Context(), dc, "x", &pb.DownloadClient{}, false), actions.ErrNoWriter)
	assert.ErrorIs(t, none.UpdateConfig(t.Context(), dc, "x", &pb.DownloadClient{}, []string{"priority"}, false), actions.ErrNoWriter)
	assert.ErrorIs(t, none.DeleteConfig(t.Context(), dc, "x"), actions.ErrNoWriter)
	assert.ErrorIs(t, none.SetConfigEnabled(t.Context(), dc, "x", true), actions.ErrNoWriter)
	assert.ErrorIs(t, none.WriteSecret(t.Context(), "x", map[string]string{"a": "b"}), actions.ErrNoWriter)
}

// A settings object is made, checked, changed and deleted by its message:
// a check stores nothing, a create is the ui's, an update replaces the
// settings its mask names and keeps the rest, an empty mask sends nothing,
// the enabled switch is that setting alone, and what is refused is said as
// the actions' own errors.
func TestConfigWritesAreTheKindsMessages(t *testing.T) {
	ctx := t.Context()
	c := fake.NewClientBuilder().WithScheme(configScheme(t)).Build()
	a := configActions(t, c)
	k, _ := actions.ConfigKindBySlug("downloadclients")
	stored := func() *downloadv1alpha1.DownloadClient {
		t.Helper()
		var dc downloadv1alpha1.DownloadClient
		if err := c.Get(ctx, types.NamespacedName{Namespace: "media", Name: "qbit"}, &dc); apierrors.IsNotFound(err) {
			return nil
		} else {
			require.NoError(t, err)
		}
		return &dc
	}
	msg := &pb.DownloadClient{
		Protocol: pb.Protocol_PROTOCOL_TORRENT, Priority: 3, Categories: map[string]string{"movie": "films"},
		Torrent: &pb.TorrentSettings{ListenPort: 51413},
	}

	require.NoError(t, a.CreateConfig(ctx, k, "qbit", msg, true))
	require.Nil(t, stored(), "a check stores nothing")
	require.NoError(t, a.CreateConfig(ctx, k, "qbit", msg, false))
	dc := stored()
	require.NotNil(t, dc)
	assert.Equal(t, actions.OriginUI, dc.Labels[actions.LabelOrigin], "what the ui makes is marked the ui's")
	assert.EqualValues(t, 3, dc.Spec.Priority)
	assert.EqualValues(t, 51413, dc.Spec.Torrent.ListenPort)
	assert.Empty(t, msg.GetId(), "the caller's message is left as it was")

	got, err := a.GetConfig(ctx, k, "qbit")
	require.NoError(t, err)
	assert.Equal(t, "qbit", got.(*pb.DownloadClient).GetId())
	assert.Equal(t, map[string]string{"movie": "films"}, got.(*pb.DownloadClient).GetCategories())

	// The mask's settings are replaced, the rest kept.
	change := &pb.DownloadClient{Priority: 9}
	require.NoError(t, a.UpdateConfig(ctx, k, "qbit", change, []string{"priority", "categories"}, true))
	assert.EqualValues(t, 3, stored().Spec.Priority, "a check changes nothing")
	require.NoError(t, a.UpdateConfig(ctx, k, "qbit", change, []string{"priority", "categories"}, false))
	dc = stored()
	assert.EqualValues(t, 9, dc.Spec.Priority)
	assert.Empty(t, dc.Spec.Categories, "a masked setting the message leaves out is cleared")
	assert.EqualValues(t, 51413, dc.Spec.Torrent.ListenPort, "a setting the mask does not name is kept")
	before := dc.ResourceVersion
	require.NoError(t, a.UpdateConfig(ctx, k, "qbit", &pb.DownloadClient{Priority: 1}, nil, false))
	assert.Equal(t, before, stored().ResourceVersion, "an empty mask sends nothing")

	require.NoError(t, a.SetConfigEnabled(ctx, k, "qbit", false))
	dc = stored()
	require.NotNil(t, dc.Spec.Enabled)
	assert.False(t, *dc.Spec.Enabled)
	assert.EqualValues(t, 9, dc.Spec.Priority, "the switch is enabled alone")
	qp, _ := actions.ConfigKindBySlug("qualityprofiles")
	assert.ErrorIs(t, a.SetConfigEnabled(ctx, qp, "hd", true), actions.ErrInvalid, "a profile is not switched on or off")

	assert.ErrorIs(t, a.CreateConfig(ctx, k, "qbit", msg, false), actions.ErrConflict, "a name taken")
	assert.ErrorIs(t, a.CreateConfig(ctx, k, "Bad Name", msg, false), actions.ErrInvalid, "a name the apiserver refuses")
	assert.ErrorIs(t, a.CreateConfig(ctx, k, "other", &pb.QualityProfile{}, false), actions.ErrInvalid, "another kind's message")
	assert.ErrorIs(t, a.UpdateConfig(ctx, k, "nothing", change, []string{"priority"}, false), actions.ErrNotFound)

	require.NoError(t, a.DeleteConfig(ctx, k, "qbit"))
	assert.Nil(t, stored())

	// A cluster-scoped kind is named without a namespace.
	sp, _ := actions.ConfigKindBySlug("subtitleprofiles")
	require.NoError(t, a.CreateConfig(ctx, sp, "english", &pb.SubtitleProfile{Languages: []*pb.SubtitleLanguage{{Key: "en", Language: "en"}}}, false))
	var profile subtitlev1alpha1.SubtitleProfile
	require.NoError(t, c.Get(ctx, types.NamespacedName{Name: "english"}, &profile))
	assert.Equal(t, actions.OriginUI, profile.Labels[actions.LabelOrigin])
}

// A Secret is written, never read: made marked the ui's, written into
// again with exactly the entries given, and refused when it is another's;
// a Secret with no name or nothing to hold is refused before any call.
func TestWriteSecretIsAskedOfTheDataService(t *testing.T) {
	ctx := t.Context()
	var patches int
	c := interceptor.NewClient(fake.NewClientBuilder().WithScheme(configScheme(t)).WithObjects(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "helm-made"}},
	).Build(), interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			patches++
			if obj.GetName() == "helm-made" {
				// The apiserver's answer to a JSON Patch whose test fails.
				return apierrors.NewInvalid(schema.GroupKind{Kind: "Secret"}, obj.GetName(), nil)
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	})
	a := configActions(t, c)

	require.NoError(t, a.WriteSecret(ctx, "eweka-credentials", map[string]string{"username": "u", "password": "p"}))
	var s corev1.Secret
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "media", Name: "eweka-credentials"}, &s))
	assert.Equal(t, actions.OriginUI, s.Labels[actions.LabelOrigin])
	assert.Equal(t, map[string]string{"username": "u", "password": "p"}, s.StringData)
	assert.Zero(t, patches, "a new Secret is made, not patched")

	require.NoError(t, a.WriteSecret(ctx, "eweka-credentials", map[string]string{"password": "q"}))
	assert.Equal(t, 1, patches, "an existing one is written into")

	err := a.WriteSecret(ctx, "helm-made", map[string]string{"password": "q"})
	require.ErrorIs(t, err, actions.ErrSecretNotFromUI)
	require.ErrorIs(t, err, actions.ErrInvalid)

	for name, data := range map[string]map[string]string{"": {"a": "b"}, "empty": nil} {
		assert.ErrorIs(t, a.WriteSecret(ctx, name, data), actions.ErrInvalid, "%q", name)
	}
	assert.Equal(t, 2, patches, "a refused write makes no call")
}

func TestGrantsCoverTheSettingsWritesAndOnlyWriteSecrets(t *testing.T) {
	have := map[actions.Grant]bool{}
	for _, g := range actions.Grants() {
		have[g] = true
	}
	for _, k := range actions.ConfigKinds() {
		for _, verb := range []string{"create", "patch", "delete"} {
			require.True(t, have[actions.Grant{Group: k.Group, Resource: k.Resource, Verb: verb}], "%s %s", verb, k.Resource)
		}
	}
	require.True(t, have[actions.Grant{Group: "", Resource: "secrets", Verb: "create"}])
	require.True(t, have[actions.Grant{Group: "", Resource: "secrets", Verb: "patch"}])
	for _, verb := range []string{"get", "list", "watch", "delete", "update"} {
		require.False(t, have[actions.Grant{Group: "", Resource: "secrets", Verb: verb}], "the UI never %ss a Secret", verb)
	}
	require.False(t, have[actions.Grant{Group: "catalog.clustarr.io", Resource: "movies", Verb: "delete"}], "delete stays on the settings kinds only")
}
