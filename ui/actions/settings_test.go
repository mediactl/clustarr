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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	subtitlev1alpha1 "github.com/mediactl/clustarr/api/subtitle/v1alpha1"
	transcodev1alpha1 "github.com/mediactl/clustarr/api/transcode/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/ui/actions"
)

// TestTheSettingsPagesQuickEditsChangeOnlyTheirOwnSettings (Task G3-4): a
// row's own form on the Settings page changes the one or two settings it
// shows -- asked of the kind's service in the data service (ADR-0028) as
// an update of those settings alone -- and every other setting of the
// object stays as it was. A switch turned off is off: false is written,
// where a setting merely left out would come back as its default.
func TestTheSettingsPagesQuickEditsChangeOnlyTheirOwnSettings(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		catalogv1alpha1.AddToScheme, indexv1alpha1.AddToScheme, downloadv1alpha1.AddToScheme,
		subtitlev1alpha1.AddToScheme, transcodev1alpha1.AddToScheme,
	} {
		require.NoError(t, add(scheme))
	}
	at := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: "media"} }
	// A profile belongs to no namespace: it is the cluster's.
	wide := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name} }
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&catalogv1alpha1.RootFolder{ObjectMeta: at("movies"), Spec: catalogv1alpha1.RootFolderSpec{Path: "/data/movies", Kind: catalogv1alpha1.RootFolderKindMovie}},
		&catalogv1alpha1.QualityProfile{ObjectMeta: wide("hd"), Spec: catalogv1alpha1.QualityProfileSpec{UpgradeAllowed: new(true), CutoffFormatScore: 400}},
		&indexv1alpha1.Indexer{ObjectMeta: at("geek"), Spec: indexv1alpha1.IndexerSpec{Enabled: new(true), Priority: 25, DefinitionRef: new("newznab")}},
		&downloadv1alpha1.DownloadClient{ObjectMeta: at("usenet"), Spec: downloadv1alpha1.DownloadClientSpec{Enabled: new(true), Priority: 1, Replicas: 1}},
		&catalogv1alpha1.MetadataProvider{ObjectMeta: at("tmdb"), Spec: catalogv1alpha1.MetadataProviderSpec{Enabled: new(true), Priority: 50, Language: "en"}},
		&subtitlev1alpha1.SubtitleProvider{ObjectMeta: at("opensubtitles"), Spec: subtitlev1alpha1.SubtitleProviderSpec{Enabled: new(true), Priority: 50, Type: "opensubtitles"}},
		&subtitlev1alpha1.SubtitleProfile{ObjectMeta: wide("english"), Spec: subtitlev1alpha1.SubtitleProfileSpec{Languages: []subtitlev1alpha1.LanguageItem{{Key: "en", Language: "en"}}}},
		&transcodev1alpha1.TranscodeProfile{ObjectMeta: wide("hevc"), Spec: transcodev1alpha1.TranscodeProfileSpec{Priority: 50, Default: true}},
	).Build()
	a := (*actions.Actions)(nil).WithData(actions.DataOf(datatest.Serve(t, c, datatest.Options{Namespace: "media"})))
	read := func(name string, obj client.Object) {
		t.Helper()
		key := types.NamespacedName{Namespace: "media", Name: name}
		switch obj.(type) {
		case *catalogv1alpha1.QualityProfile, *subtitlev1alpha1.SubtitleProfile, *transcodev1alpha1.TranscodeProfile:
			key.Namespace = ""
		}
		require.NoError(t, c.Get(ctx, key, obj))
	}

	require.NoError(t, a.SetRootFolderScanSchedule(ctx, "movies", "0 4 * * *"))
	var rf catalogv1alpha1.RootFolder
	read("movies", &rf)
	assert.Equal(t, catalogv1alpha1.RootFolderSpec{Path: "/data/movies", Kind: catalogv1alpha1.RootFolderKindMovie, ScanSchedule: "0 4 * * *"}, rf.Spec)
	require.NoError(t, a.SetRootFolderScanSchedule(ctx, "movies", ""))
	read("movies", &rf)
	assert.Empty(t, rf.Spec.ScanSchedule, "no schedule: scanned only when asked")

	require.NoError(t, a.SetQualityProfileUpgradeAllowed(ctx, "hd", false))
	var qp catalogv1alpha1.QualityProfile
	read("hd", &qp)
	assert.Equal(t, new(false), qp.Spec.UpgradeAllowed, "off is written, not left out")
	assert.Equal(t, int32(400), qp.Spec.CutoffFormatScore)

	require.NoError(t, a.SetIndexerSettings(ctx, "geek", false, 7))
	var ix indexv1alpha1.Indexer
	read("geek", &ix)
	assert.Equal(t, indexv1alpha1.IndexerSpec{Enabled: new(false), Priority: 7, DefinitionRef: new("newznab")}, ix.Spec)

	require.NoError(t, a.SetDownloadClientSettings(ctx, "usenet", false, 3))
	var dc downloadv1alpha1.DownloadClient
	read("usenet", &dc)
	assert.Equal(t, new(false), dc.Spec.Enabled)
	assert.Equal(t, int32(3), dc.Spec.Priority)
	assert.Equal(t, int32(1), dc.Spec.Replicas)

	require.NoError(t, a.SetMetadataProviderSettings(ctx, "tmdb", false, 9))
	var mp catalogv1alpha1.MetadataProvider
	read("tmdb", &mp)
	assert.Equal(t, new(false), mp.Spec.Enabled)
	assert.Equal(t, int32(9), mp.Spec.Priority)
	assert.Equal(t, "en", mp.Spec.Language)

	require.NoError(t, a.SetSubtitleProviderSettings(ctx, "opensubtitles", false, 11))
	var sp subtitlev1alpha1.SubtitleProvider
	read("opensubtitles", &sp)
	assert.Equal(t, new(false), sp.Spec.Enabled)
	assert.Equal(t, int32(11), sp.Spec.Priority)
	assert.EqualValues(t, "opensubtitles", sp.Spec.Type)
	require.NoError(t, a.SetSubtitleProviderSettings(ctx, "opensubtitles", true, 11))
	read("opensubtitles", &sp)
	assert.Equal(t, new(true), sp.Spec.Enabled)

	require.NoError(t, a.SetSubtitleProfileDefault(ctx, "english", true))
	var prof subtitlev1alpha1.SubtitleProfile
	read("english", &prof)
	assert.True(t, prof.Spec.Default)
	assert.Len(t, prof.Spec.Languages, 1, "the profile's languages are kept")

	require.NoError(t, a.SetTranscodeProfilePriority(ctx, "hevc", 80))
	var tp transcodev1alpha1.TranscodeProfile
	read("hevc", &tp)
	assert.Equal(t, int32(80), tp.Spec.Priority)
	assert.True(t, tp.Spec.Default, "the profile's other settings are kept")

	// What is not there, and no data service to ask.
	for name, do := range map[string]func(*actions.Actions) error{
		"a root folder":       func(a *actions.Actions) error { return a.SetRootFolderScanSchedule(ctx, "nothing", "") },
		"a quality profile":   func(a *actions.Actions) error { return a.SetQualityProfileUpgradeAllowed(ctx, "nothing", true) },
		"an indexer":          func(a *actions.Actions) error { return a.SetIndexerSettings(ctx, "nothing", true, 1) },
		"a download client":   func(a *actions.Actions) error { return a.SetDownloadClientSettings(ctx, "nothing", true, 1) },
		"a metadata provider": func(a *actions.Actions) error { return a.SetMetadataProviderSettings(ctx, "nothing", true, 1) },
		"a subtitle provider": func(a *actions.Actions) error { return a.SetSubtitleProviderSettings(ctx, "nothing", true, 1) },
		"a subtitle profile":  func(a *actions.Actions) error { return a.SetSubtitleProfileDefault(ctx, "nothing", true) },
		"a transcode profile": func(a *actions.Actions) error { return a.SetTranscodeProfilePriority(ctx, "nothing", 1) },
	} {
		require.ErrorIs(t, do(a), actions.ErrNotFound, name)
		require.ErrorIs(t, do(nil), actions.ErrNoWriter, name)
		require.ErrorIs(t, do(actions.New(actions.Data{})), actions.ErrNoWriter, name)
	}
}
