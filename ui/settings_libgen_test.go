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

package ui_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	indexv1 "github.com/mediactl/clustarr/api/index/v1alpha1"
)

// A direct download client and a Library Genesis indexer (ADR-0031) are
// made from their Settings forms as any other: the client is its direct
// member and nothing of another protocol's, the indexer is the libgen
// source alone, on the mirror asked first when none is typed.
func TestALibgenIndexerAndItsDirectClientAreCreatedFromTheirForms(t *testing.T) {
	srv, c := settingsServer(t)
	ctx := context.Background()

	rec := post(t, srv, "/settings/new/downloadclients", url.Values{
		"__name": {"http"}, "protocol": {"direct"}, "enabled": {"true"},
		"direct.maxActive": {"3"}, "direct.stallTimeout": {"45m"},
		// what a person typed before changing the protocol does not follow
		"replicas": {"2"}, "torrent.listenPort": {"51413"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var dc downloadv1.DownloadClient
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "media", Name: "http"}, &dc))
	require.Equal(t, commonv1alpha1.ProtocolDirect, dc.Spec.Protocol)
	require.NotNil(t, dc.Spec.Direct)
	require.NotNil(t, dc.Spec.Direct.MaxActive)
	require.EqualValues(t, 3, *dc.Spec.Direct.MaxActive)
	require.NotNil(t, dc.Spec.Direct.StallTimeout)
	require.Equal(t, "45m0s", dc.Spec.Direct.StallTimeout.Duration.String())
	require.Nil(t, dc.Spec.Torrent)
	require.Nil(t, dc.Spec.Usenet)
	require.Zero(t, dc.Spec.Replicas, "one engine: the form sends no count")

	// The indexer's form offers the source, and a direct client to it.
	rec = get(t, srv, "/settings/new/indexers")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	requireTag(t, body, `name="__choice.source"`)
	require.Contains(t, body, "Library Genesis (books and comics)")
	require.Contains(t, body, `data-section="Library Genesis"`)
	require.Contains(t, body, "http (direct)")

	rec = post(t, srv, "/settings/new/indexers", url.Values{
		"__name": {"libgen"}, "__choice.source": {"libgen"}, "enabled": {"true"}, "priority": {"25"},
		"downloadClientRef": {"http"},
		"baseURL":           {"https://shelf.xa"},
		"libgen.mirrors":    {"https://shelf.xc\nhttps://shelf.xb\n"},
		// a tracker's fields left in the form are not a Library Genesis indexer's
		"definition": {"1337x"}, "generic.protocol": {"usenet"}, "minimumSeeders": {"5"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var idx indexv1.Indexer
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "media", Name: "libgen"}, &idx))
	require.NotNil(t, idx.Spec.Libgen)
	require.Equal(t, []string{"https://shelf.xc", "https://shelf.xb"}, idx.Spec.Libgen.Mirrors)
	require.Equal(t, "https://shelf.xa", idx.Spec.BaseURL, "the address typed: the form has none of its own")
	require.Nil(t, idx.Spec.Definition)
	require.Nil(t, idx.Spec.DefinitionRef)
	require.Nil(t, idx.Spec.Generic)
	require.Nil(t, idx.Spec.MinimumSeeders)
	require.NotNil(t, idx.Spec.DownloadClientRef)
	require.Equal(t, "http", *idx.Spec.DownloadClientRef)
	require.False(t, idx.Spec.PollsFeed(), "the library has no feed")
}

// Editing a Library Genesis indexer shows it as one: the source is fixed,
// its mirrors are listed, and a save keeps the libgen source.
func TestALibgenIndexerIsEditedAsOne(t *testing.T) {
	srv, c := settingsServer(t,
		&indexv1.Indexer{
			ObjectMeta: metav1.ObjectMeta{Name: "libgen", Namespace: "media"},
			Spec: indexv1.IndexerSpec{
				BaseURL: "https://shelf.xa", Priority: 25,
				Libgen: &indexv1.LibgenSpec{Mirrors: []string{"https://shelf.xc"}},
			},
		},
		&downloadv1.DownloadClient{
			ObjectMeta: metav1.ObjectMeta{Name: "http", Namespace: "media"},
			Spec:       downloadv1.DownloadClientSpec{Protocol: commonv1alpha1.ProtocolDirect, Direct: &downloadv1.DirectSpec{}},
		},
	)
	rec := get(t, srv, "/settings/edit/indexers/media/libgen")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, "https://shelf.xc")
	require.Contains(t, body, `data-section="Library Genesis"`)

	rec = post(t, srv, "/settings/edit/indexers/media/libgen", url.Values{
		"__choice.source": {"libgen"}, "baseURL": {"https://shelf.xb"}, "enabled": {"true"}, "priority": {"30"},
		"downloadClientRef": {"http"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var idx indexv1.Indexer
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "media", Name: "libgen"}, &idx))
	require.NotNil(t, idx.Spec.Libgen, "a save with no mirror listed is still a Library Genesis indexer")
	require.Empty(t, idx.Spec.Libgen.Mirrors)
	require.Equal(t, "https://shelf.xb", idx.Spec.BaseURL)
	require.EqualValues(t, 30, idx.Spec.Priority)
}
