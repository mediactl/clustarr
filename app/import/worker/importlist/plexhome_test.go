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

package importlist

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	pkgimportlist "github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/importlist/plex"
	"github.com/mediactl/clustarr/test/fixtures/importliststub"
)

// A Plex list is its token's own watchlist unless it says managed; said,
// it is built on the same Secret's token as a list of the Home's managed
// members, and both of its hosts follow the agent's overrides: the fetch
// below reaches the stub as plex.tv (the Home, a token for each member) and
// as Discover (each member's watchlist).
func TestAPlexListOfManagedMembersIsBuiltOnTheListsTokenAndBothHosts(t *testing.T) {
	stub := httptest.NewServer(importliststub.NewHandler("../../../../test/data/importlist", slog.New(slog.DiscardHandler)))
	t.Cleanup(stub.Close)
	secret := &corev1.Secret{
		Name: "plex-token", Namespace: "clustarr-system",
		Data: map[string][]byte{"token": []byte("the-owners-token"), "pins": []byte("Jo: " + importliststub.HomeMemberPIN)},
	}
	reader := fake.NewClientBuilder().WithObjects(secret).Build()
	opts := ProviderOptions{PlexBaseURL: stub.URL, PlexTVBaseURL: stub.URL}
	list := func(w *catalogv1alpha1.PlexWatchlist) *catalogv1alpha1.ImportList {
		return &catalogv1alpha1.ImportList{
			Name: "plex", Namespace: "clustarr-system",
			Spec: catalogv1alpha1.ImportListSpec{
				Kinds: []string{"movie"}, SecretRef: &corev1.LocalObjectReference{Name: "plex-token"}, Plex: w,
			},
		}
	}

	for _, own := range []*catalogv1alpha1.PlexWatchlist{{}, {Accounts: catalogv1alpha1.PlexAccountsOwn}} {
		p, err := BuildProvider(t.Context(), reader, list(own), commonv1.MediaKindMovie, nil, opts)
		require.NoError(t, err)
		assert.IsType(t, &plex.Watchlist{}, p, "%+v", own)
	}

	p, err := BuildProvider(t.Context(), reader, list(&catalogv1alpha1.PlexWatchlist{Accounts: catalogv1alpha1.PlexAccountsManaged}), commonv1.MediaKindMovie, nil, opts)
	require.NoError(t, err)
	require.IsType(t, &plex.Home{}, p)
	items, err := p.Fetch(t.Context())
	require.NoError(t, err)
	var titles []string
	for _, it := range items {
		titles = append(titles, it.Title)
	}
	assert.Equal(t, []string{"Dune", "Paddington 2", "Coco", "Up"}, titles,
		"the member behind a PIN is read too, with the PIN the Secret holds under pins")
	assert.Equal(t, []string{"Sam", "Jo"}, items[2].RequestedBy, "a title says whose watchlists hold it")

	named := &catalogv1alpha1.PlexWatchlist{Accounts: catalogv1alpha1.PlexAccountsManaged, Members: []string{"Robin"}}
	p, err = BuildProvider(t.Context(), reader, list(named), commonv1.MediaKindMovie, nil, opts)
	require.NoError(t, err)
	items, err = p.Fetch(t.Context())
	require.NoError(t, err)
	assert.Len(t, items, 2, "the members the list names are the ones read")

	_, err = BuildProvider(t.Context(), reader, list(named), commonv1.MediaKindAlbum, nil, opts)
	require.ErrorIs(t, err, ErrUnsupportedProviderKind)

	// The Secret's pins are read as the list is built: without Jo's the
	// fetch stops at Jo, with another plex.tv refuses it, and pins that do
	// not read are refused before anything is asked.
	everyone := list(&catalogv1alpha1.PlexWatchlist{Accounts: catalogv1alpha1.PlexAccountsManaged})
	with := func(pins string) (pkgimportlist.ImportList, error) {
		data := map[string][]byte{"token": []byte("the-owners-token")}
		if pins != "" {
			data["pins"] = []byte(pins)
		}
		c := fake.NewClientBuilder().WithObjects(&corev1.Secret{Name: "plex-token", Namespace: "clustarr-system", Data: data}).Build()
		return BuildProvider(t.Context(), c, everyone, commonv1.MediaKindMovie, nil, opts)
	}
	p, err = with("")
	require.NoError(t, err)
	_, err = p.Fetch(t.Context())
	require.ErrorIs(t, err, plex.ErrProtected)
	p, err = with("Jo: 0000")
	require.NoError(t, err)
	_, err = p.Fetch(t.Context())
	require.ErrorIs(t, err, plex.ErrPIN)
	assert.NotContains(t, err.Error(), "0000")
	_, err = with("0000")
	require.ErrorIs(t, err, plex.ErrPINs)

	// With no token there is nobody to ask as.
	empty := fake.NewClientBuilder().WithObjects(&corev1.Secret{Name: "plex-token", Namespace: "clustarr-system"}).Build()
	_, err = BuildProvider(t.Context(), empty, list(named), commonv1.MediaKindMovie, nil, opts)
	require.Error(t, err)
}

// A list of the token's own watchlist names that account on every item it
// reads, and a list of managed members names the members: the recommender
// matches the names to its people.
func TestAnOwnPlexListNamesTheTokensAccountOnEveryItem(t *testing.T) {
	inner := importliststub.NewHandler("../../../../test/data/importlist", slog.New(slog.DiscardHandler))
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/user" {
			assert.Equal(t, "the-owners-token", r.Header.Get("X-Plex-Token"))
			_, _ = w.Write([]byte(`{"id":1,"username":"robin","title":"Robin R."}`))
			return
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(stub.Close)
	reader := fake.NewClientBuilder().WithObjects(&corev1.Secret{
		Name: "plex-token", Namespace: "clustarr-system", Data: map[string][]byte{"token": []byte("the-owners-token")},
	}).Build()
	list := &catalogv1alpha1.ImportList{
		Name: "plex", Namespace: "clustarr-system",
		Spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, SecretRef: &corev1.LocalObjectReference{Name: "plex-token"}, Plex: &catalogv1alpha1.PlexWatchlist{},
		},
	}
	p, err := BuildProvider(t.Context(), reader, list, commonv1.MediaKindMovie, nil, ProviderOptions{PlexBaseURL: stub.URL, PlexTVBaseURL: stub.URL})
	require.NoError(t, err)
	items, err := p.Fetch(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, items)
	for _, it := range items {
		assert.Equal(t, []string{"robin"}, it.RequestedBy, it.Title)
	}
}
