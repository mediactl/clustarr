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
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	indexv1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	transcodev1 "github.com/mediactl/clustarr/api/transcode/v1alpha1"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/actions"
)

// Settings CRUD (docs/superpowers/specs/2026-09-24-settings-crud-design.md):
// the Settings page adds, edits and deletes every kind it shows, through
// forms derived from the CRDs, with credentials written to Secrets the
// pages never read.

func usenetClient() *downloadv1.DownloadClient {
	return &downloadv1.DownloadClient{
		ObjectMeta: metav1.ObjectMeta{Name: "eweka", Namespace: "media"},
		Spec: downloadv1.DownloadClientSpec{
			Protocol: commonv1alpha1.ProtocolUsenet, Enabled: new(true), Priority: 2,
			Categories: map[string]string{"movie": "films"},
			Usenet: &downloadv1.UsenetSpec{Providers: []downloadv1.NNTPProvider{{
				Name: "main", Host: "news.eweka.nl", Port: 563, TLS: new(true), Connections: 8,
				SecretRef: corev1.LocalObjectReference{Name: "eweka-main-credentials"},
			}}},
		},
	}
}

func settingsServer(t *testing.T, objs ...client.Object) (*ui.Server, client.Client) {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(objs...).Build()
	return ui.NewServer(t.Context(), ui.Options{Actions: acts(t, c, "media"), Data: dataOf(t, c, "media"), Namespace: "media"}), c
}

func get(t *testing.T, srv *ui.Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	// A settings form is a dialog: its URL is fetched by modal.js through
	// htmx (a direct navigation is redirected to the host page, below).
	if strings.HasPrefix(path, "/settings/new/") || strings.HasPrefix(path, "/settings/edit/") {
		req.Header.Set("HX-Request", "true")
	}
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func post(t *testing.T, srv *ui.Server, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

// settingsPages is every Settings category's page, one after another: what
// the Settings page itself held until its categories had pages of their own
// (2026-11-28, the Liquid Glass redesign).
func settingsPages(t *testing.T, srv *ui.Server) string {
	t.Helper()
	var b strings.Builder
	for _, k := range []string{
		"rootfolders", "qualityprofiles", "indexers", "indexerproxies", "downloadclients",
		"metadataproviders", "subtitleproviders", "subtitleprofiles", "transcodeprofiles", "models",
	} {
		rec := get(t, srv, "/settings/"+k)
		require.Equal(t, http.StatusOK, rec.Code, k)
		b.WriteString(rec.Body.String())
	}
	return b.String()
}

func TestSettingsPageLinksAddEditAndDelete(t *testing.T) {
	qp := &catalogv1.QualityProfile{ObjectMeta: metav1.ObjectMeta{Name: "hd-1080p"}, Spec: catalogv1.QualityProfileSpec{
		MediaKind: catalogv1.ProfileMediaKindVideo, Tiers: []catalogv1.Tier{{Name: "hd", Qualities: []string{"WEBDL-1080p"}}}, Cutoff: "hd",
	}}
	srv, _ := settingsServer(t, usenetClient(), qp)
	body := settingsPages(t, srv)
	for _, k := range actions.ConfigKinds() {
		if k.Slug == "importlists" {
			// managed on the Import Lists page (TestImportListsPageHasAddEditAndDelete), not here
			require.NotContains(t, body, `href="/settings/new/importlists`, "import lists are the Import Lists page's")
			continue
		}
		if k.Group == "clustarr.io" && k.Slug != "models" {
			// managed on the Live TV pages, not here
			require.NotContains(t, body, `href="/settings/new/`+k.Slug, "Live TV's kinds are the Live TV pages'")
			continue
		}
		require.Contains(t, body, `href="/settings/new/`+k.Slug+`"`, "an Add link per kind")
	}
	require.Contains(t, body, `href="/settings/edit/downloadclients/media/eweka"`, "a namespaced kind's Edit link")
	require.Contains(t, body, `href="/settings/edit/qualityprofiles/-/hd-1080p"`, "a cluster-scoped kind's Edit link has no namespace")
	requireTag(t, body, `hx-post="/settings/delete/downloadclients/media/eweka"`, `data-action="delete"`, `hx-confirm=`, `data-confirm-action="Delete Download Client"`, `data-confirm-title="Delete “eweka”?"`)
	require.Contains(t, body, `data-slot="alert-dialog-content"`, "a delete asks first, through the layout's confirm")
	require.Contains(t, body, `hx-post="/settings/delete/qualityprofiles/-/hd-1080p"`)
}

func TestNewSettingsFormRendersTheOverlay(t *testing.T) {
	srv, _ := settingsServer(t)
	rec := get(t, srv, "/settings/new/downloadclients")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, "New Download Client", "the sheet's title is the action and the kind")
	form := tagWith(t, body, "data-settings-form")
	require.Contains(t, form, `action="/settings/new/downloadclients"`)
	require.Contains(t, form, `method="post"`)
	requireTag(t, body, `name="__name"`, "required")
	requireTag(t, body, `name="__namespace"`, `value="media"`)
	requireTag(t, body, `data-section="Client"`)
	requireTag(t, body, `data-section="Torrent"`, `data-show-when="protocol=torrent"`)
	requireTag(t, body, `data-section="Usenet"`, `data-show-when="protocol=usenet"`)
	// a choice is shadcn-templ's select component: its visually hidden
	// input posts the value, its trigger is what the label names and the
	// required check marks (settings.js), and its items are the options
	requireTag(t, body, `name="protocol"`, `aria-hidden="true"`, `tabindex="-1"`, "required")
	requireTag(t, body, `id="f-protocol-trigger"`, `data-slot="select-trigger"`, "aria-required")
	requireTag(t, body, `for="f-protocol-trigger"`)
	requireTag(t, body, `data-slot="select-item" data-templ-value="torrent"`, `role="option"`)
	require.NotContains(t, body, "<select", "no native select")
	requireTag(t, body, `name="torrent.listenPort"`, `type="number"`, `placeholder="42069"`, `min="1"`, `max="65535"`)
	require.Contains(t, body, "Listen port")
	requireTag(t, body, `data-rows="usenet.providers"`)
	require.Contains(t, body, "<template data-row-template")
	requireTag(t, body, `name="usenet.providers.__i__.host"`, "required")
	requireTag(t, body, `name="__secret.usenet.providers.__i__.secretRef.password"`, `type="password"`, `autocomplete="new-password"`)
	requireTag(t, body, `data-map="categories"`)
	require.Regexp(t, regexp.MustCompile(`<input[^>]*type="hidden"[^>]*name="enabled"[^>]*value="false"`), body, "a checkbox posts false when unchecked")
	requireTag(t, body, `type="checkbox"`, `name="enabled"`, `value="true"`, `aria-hidden="true"`)
	require.NotContains(t, body, `name="resources`, "workload plumbing is not on the form")
	requireTag(t, body, `data-form-dialog="lg"`, `data-config-dialog="downloadclients"`, `data-modal-guard`)
	requireTag(t, body, `type="submit"`, `form="config-form"`, `data-action="save"`)
	require.NotContains(t, body, `<html`, "the form is a dialog for the modal region, not a page")

	require.Equal(t, http.StatusNotFound, get(t, srv, "/settings/new/widgets").Code)
	rec = get(t, srv, "/settings/new/qualityprofiles")
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, rec.Body.String(), `name="__namespace"`, "a cluster-scoped kind takes no namespace")
}

func TestEditSettingsFormIsPrefilledAndNeverShowsASecret(t *testing.T) {
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "eweka-main-credentials", Namespace: "media"}, StringData: map[string]string{"password": "hunter2"}, Data: map[string][]byte{"password": []byte("hunter2")}}
	srv, _ := settingsServer(t, usenetClient(), secret)
	rec := get(t, srv, "/settings/edit/downloadclients/media/eweka")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := rec.Body.String()
	require.Contains(t, body, "Edit Download Client", "the sheet's title is the action and the kind")
	requireTag(t, body, `name="__name"`, `value="eweka"`, "readonly")
	requireTag(t, body, "data-settings-form", `action="/settings/edit/downloadclients/media/eweka"`)
	trigger := tagWith(t, body, `id="f-protocol-trigger"`)
	require.Regexp(t, regexp.MustCompile(`\sdisabled(\s|>)`), trigger, "protocol is immutable: the trigger cannot open")
	require.NotContains(t, trigger, "aria-required", "and is not required")
	input := requireTag(t, body, `name="protocol"`, `value="usenet"`, "readonly")
	require.NotRegexp(t, regexp.MustCompile(`\sdisabled(\s|>)`), input, "a read-only select still posts its value")
	require.Equal(t, 1, strings.Count(body, `name="protocol"`), "one input posts it: no hidden twin beside the component's")
	requireTag(t, body, `name="priority"`, `value="2"`)
	requireTag(t, body, `name="usenet.providers.0.host"`, `value="news.eweka.nl"`)
	requireTag(t, body, `name="usenet.providers.0.secretRef.name"`, `value="eweka-main-credentials"`)
	requireTag(t, body, `name="categories.__k.0"`, `value="movie"`)
	requireTag(t, body, `name="categories.__v.0"`, `value="films"`)
	pw := tagWith(t, body, `name="__secret.usenet.providers.0.secretRef.password"`)
	require.NotContains(t, pw, "value=")
	require.NotContains(t, body, "hunter2", "a Secret's contents never reach a page")
	// Delete is in the dialog's footer and asks through the layout's confirm.
	requireTag(t, body, `hx-post="/settings/delete/downloadclients/media/eweka"`, `data-action="delete"`, `hx-confirm="This cannot be undone."`, `data-confirm-action="Delete Download Client"`)

	require.Equal(t, http.StatusNotFound, get(t, srv, "/settings/edit/downloadclients/media/nope").Code)
}

func TestCreateSettingsObjectFromTheForm(t *testing.T) {
	srv, c := settingsServer(t)
	rec := post(t, srv, "/settings/new/downloadclients", url.Values{
		"__name": {"qbit"}, "__namespace": {"media"}, "protocol": {"torrent"}, "enabled": {"false", "true"}, "priority": {"3"},
		"torrent.listenPort": {"51413"}, "categories.__k.0": {"movie"}, "categories.__v.0": {"films"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	require.Equal(t, "/settings", rec.Header().Get("Location"))
	var dc downloadv1.DownloadClient
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "media", Name: "qbit"}, &dc))
	require.Equal(t, commonv1alpha1.ProtocolTorrent, dc.Spec.Protocol)
	require.Equal(t, int32(3), dc.Spec.Priority)
	require.True(t, *dc.Spec.Enabled)
	require.NotNil(t, dc.Spec.Torrent)
	require.Equal(t, int32(51413), dc.Spec.Torrent.ListenPort)
	require.Nil(t, dc.Spec.Usenet)
	require.Equal(t, map[string]string{"movie": "films"}, dc.Spec.Categories)
	require.Equal(t, actions.OriginUI, dc.Labels[actions.LabelOrigin])

	// A usenet client: the provider's credentials go to a Secret named after
	// the object and the server, and the provider's secretRef names it.
	rec = post(t, srv, "/settings/new/downloadclients", url.Values{
		"__name": {"eweka"}, "__namespace": {"media"}, "protocol": {"usenet"},
		"usenet.providers.0.name": {"main"}, "usenet.providers.0.host": {"news.eweka.nl"}, "usenet.providers.0.port": {"563"},
		"__secret.usenet.providers.0.secretRef.username": {"user"}, "__secret.usenet.providers.0.secretRef.password": {"pass"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "media", Name: "eweka"}, &dc))
	require.Len(t, dc.Spec.Usenet.Providers, 1)
	require.Equal(t, "eweka-main-credentials", dc.Spec.Usenet.Providers[0].SecretRef.Name)
	var s corev1.Secret
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "media", Name: "eweka-main-credentials"}, &s))
	require.Equal(t, map[string]string{"username": "user", "password": "pass"}, s.StringData)

	// A cluster-scoped kind, from a form with rows and lines.
	rec = post(t, srv, "/settings/new/qualityprofiles", url.Values{
		"__name": {"my-hd"}, "mediaKind": {"video"}, "cutoff": {"hd"}, "upgradeAllowed": {"false", "true"},
		"tiers.0.name": {"hd"}, "tiers.0.qualities": {"WEBDL-1080p\nBluray-1080p"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var qp catalogv1.QualityProfile
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: "my-hd"}, &qp))
	require.Equal(t, []catalogv1.Tier{{Name: "hd", Qualities: []string{"WEBDL-1080p", "Bluray-1080p"}}}, qp.Spec.Tiers)
	require.Equal(t, "hd", qp.Spec.Cutoff)
}

func TestUpdateSettingsObjectFromTheForm(t *testing.T) {
	srv, c := settingsServer(t, usenetClient())
	rec := post(t, srv, "/settings/edit/downloadclients/media/eweka", url.Values{
		"__name": {"eweka"}, "protocol": {"usenet"}, "priority": {"7"}, "enabled": {"false"},
		"usenet.providers.0.name": {"main"}, "usenet.providers.0.host": {"news.eweka.nl"}, "usenet.providers.0.port": {"563"},
		"usenet.providers.0.secretRef.name": {"eweka-main-credentials"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var dc downloadv1.DownloadClient
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "media", Name: "eweka"}, &dc))
	require.Equal(t, int32(7), dc.Spec.Priority)
	require.False(t, *dc.Spec.Enabled)
	require.Nil(t, dc.Spec.Categories, "a map the form no longer lists is cleared")
	require.Equal(t, commonv1alpha1.ProtocolUsenet, dc.Spec.Protocol)
	require.Equal(t, "eweka-main-credentials", dc.Spec.Usenet.Providers[0].SecretRef.Name, "an unchanged secretRef stays")
	var s corev1.Secret
	require.Error(t, c.Get(context.Background(), types.NamespacedName{Namespace: "media", Name: "eweka-main-credentials"}, &s), "blank credential inputs write no Secret")

	// Filling a credential on edit patches the Secret the object names.
	rec = post(t, srv, "/settings/edit/downloadclients/media/eweka", url.Values{
		"__name": {"eweka"}, "protocol": {"usenet"}, "priority": {"7"},
		"usenet.providers.0.name": {"main"}, "usenet.providers.0.host": {"news.eweka.nl"},
		"usenet.providers.0.secretRef.name":              {"eweka-main-credentials"},
		"__secret.usenet.providers.0.secretRef.password": {"new-pass"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "media", Name: "eweka-main-credentials"}, &s))
	require.Equal(t, map[string]string{"password": "new-pass"}, s.StringData)

	require.Equal(t, http.StatusNotFound, post(t, srv, "/settings/edit/downloadclients/media/nope", url.Values{"__name": {"nope"}, "protocol": {"usenet"}}).Code)
}

func TestSettingsFormErrorsRerenderWithTheMessage(t *testing.T) {
	srv, _ := settingsServer(t)
	rec := post(t, srv, "/settings/new/downloadclients", url.Values{"__name": {"qbit"}, "__namespace": {"media"}, "protocol": {"torrent"}, "priority": {"abc"}})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	body := rec.Body.String()
	requireTag(t, body, `data-action-error="invalid"`)
	require.Contains(t, body, "priority")
	requireTag(t, body, "data-settings-form", `action="/settings/new/downloadclients"`)
	requireTag(t, body, `name="__name"`, `value="qbit"`) // the form comes back with what was typed

	rec = post(t, srv, "/settings/new/downloadclients", url.Values{"__name": {"Bad Name"}, "__namespace": {"media"}, "protocol": {"torrent"}})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "RFC 1123", "the apiserver wording for a bad name")

	// An apiserver rejection (here: the object exists) is shown the same way.
	srv, _ = settingsServer(t, usenetClient())
	rec = post(t, srv, "/settings/new/downloadclients", url.Values{"__name": {"eweka"}, "__namespace": {"media"}, "protocol": {"usenet"}})
	require.Equal(t, http.StatusConflict, rec.Code)
	requireTag(t, rec.Body.String(), `data-action-error="conflict"`)

	noWriter := ui.NewServer(t.Context(), ui.Options{Namespace: "media"})
	rec = post(t, noWriter, "/settings/new/downloadclients", url.Values{"__name": {"x"}, "__namespace": {"media"}, "protocol": {"torrent"}})
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	requireTag(t, rec.Body.String(), `data-action-error="no-writer"`)
}

func TestDeleteSettingsObjectFromTheForm(t *testing.T) {
	srv, c := settingsServer(t, usenetClient())
	rec := post(t, srv, "/settings/delete/downloadclients/media/eweka", url.Values{"return": {"/settings"}})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	require.Equal(t, "/settings", rec.Header().Get("Location"))
	var u unstructured.Unstructured
	u.SetGroupVersionKind(downloadv1.GroupVersion.WithKind("DownloadClient"))
	require.Error(t, c.Get(context.Background(), types.NamespacedName{Namespace: "media", Name: "eweka"}, &u))
	require.Equal(t, http.StatusNotFound, post(t, srv, "/settings/delete/downloadclients/media/eweka", nil).Code, "deleting what is gone is a 404")
}

func TestIndexerFormOffersDefinitionsClientsAndProxies(t *testing.T) {
	def := &indexv1.IndexerDefinition{ObjectMeta: metav1.ObjectMeta{Name: "1337x"}, Spec: indexv1.IndexerDefinitionSpec{YAML: "id: 1337x\nname: 1337x"}, Status: indexv1.IndexerDefinitionStatus{ID: "1337x", Name: "1337x", Type: "public"}}
	proxy := &indexv1.IndexerProxy{ObjectMeta: metav1.ObjectMeta{Name: "flare", Namespace: "media"}}
	dc := &downloadv1.DownloadClient{ObjectMeta: metav1.ObjectMeta{Name: "qbit", Namespace: "media"}, Spec: downloadv1.DownloadClientSpec{Protocol: commonv1alpha1.ProtocolTorrent, Torrent: &downloadv1.TorrentSpec{}}}
	srv, _ := settingsServer(t, def, proxy, dc)
	rec := get(t, srv, "/settings/new/indexers")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	requireTag(t, body, `name="definition"`, `aria-hidden="true"`, `tabindex="-1"`)
	requireTag(t, body, `data-slot="select-item" data-templ-value="1337x"`, `role="option"`)
	requireTag(t, body, `data-slot="select-item" data-templ-value="1337x"`)
	require.Contains(t, body, ">1337x<", "definitions come from the cluster's IndexerDefinitions, by name (the Picker sheet says the privacy beside it)")
	requireTag(t, body, `data-slot="select-item" data-templ-value="qbit"`, `role="option"`)
	requireTag(t, body, `data-slot="select-item" data-templ-value="flare"`, `role="option"`)
	requireTag(t, body, `data-section="Generic Newznab/Torznab"`, `data-show-when="definition=&amp;__choice.source!=libgen"`)
	requireTag(t, body, `name="__secret.secretRef.apikey"`, `type="password"`)
}

// The Import Lists page's own forms (2026-09-24): an ImportList is created
// with the provider the choice names -- a stale input from a hidden
// provider section does not survive -- its credentials go to a Secret
// under the keys import reads, and the forms return to the page they
// came from, not to /settings.
func TestCreateAndEditAnImportListFromTheForm(t *testing.T) {
	srv, c := settingsServer(t)
	rec := post(t, srv, "/settings/new/importlists", url.Values{
		"__name": {"plex-watch"}, "__namespace": {"media"}, "__choice.provider": {"plex"}, "return": {"/import-lists"},
		"kinds": {"movie\nseries"}, "syncLevel": {"logOnly"},
		"trakt.listType":             {"watchlist"},
		"defaults.qualityProfileRef": {"hd"}, "defaults.rootFolderRef": {"movies"},
		"__secret.secretRef.token": {"plex-token"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	require.Equal(t, "/import-lists", rec.Header().Get("Location"), "the Import Lists page's forms return there")
	var il catalogv1.ImportList
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "media", Name: "plex-watch"}, &il))
	require.NotNil(t, il.Spec.Plex)
	require.Nil(t, il.Spec.Trakt, "only the chosen provider is set")
	require.Equal(t, []string{"movie", "series"}, il.Spec.Kinds)
	require.Equal(t, catalogv1.SyncLevelLogOnly, il.Spec.SyncLevel)
	require.Equal(t, "plex-watch-credentials", il.Spec.SecretRef.Name)
	var s corev1.Secret
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "media", Name: "plex-watch-credentials"}, &s))
	require.Equal(t, map[string]string{"token": "plex-token"}, s.StringData)

	rec = get(t, srv, "/settings/edit/importlists/media/plex-watch?return=/import-lists")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, `name="return" value="/import-lists"`, "the edit form goes back to the Import Lists page")
	require.Regexp(t, `name="__choice.provider"[^>]*value="plex"`, body, "the fixed provider rides a hidden input")
	require.NotContains(t, body, "plex-token")
	// Delete is the sheet's (2026-11-28: the card's face keeps only its
	// Enabled switch), and comes back to the Import Lists page too.
	del := requireTag(t, body, `hx-post="/settings/delete/importlists/media/plex-watch"`, `data-action="delete"`)
	require.Contains(t, del, `&#34;return&#34;:&#34;/import-lists&#34;`)

	// The card's Enabled switch patches spec.enabled, as the providers' does.
	rec = postHTMX(t, srv, "/import-lists/media/plex-watch/enabled", url.Values{"enabled": {"false"}})
	require.Equal(t, http.StatusOK, rec.Code)
	requireTag(t, rec.Body.String(), `data-action-status="ok"`)
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "media", Name: "plex-watch"}, &il))
	require.NotNil(t, il.Spec.Enabled)
	require.False(t, *il.Spec.Enabled)
	rec = postHTMX(t, srv, "/import-lists/media/plex-watch/enabled", url.Values{"enabled": {"maybe"}})
	requireTag(t, rec.Body.String(), `data-action-error="invalid"`)
	rec = post(t, srv, "/settings/edit/importlists/media/plex-watch", url.Values{
		"__choice.provider": {"plex"}, "return": {"/import-lists"}, "kinds": {"movie"}, "syncLevel": {"disabled"},
		"defaults.qualityProfileRef": {"hd"}, "defaults.rootFolderRef": {"movies"}, "secretRef.name": {"plex-watch-credentials"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	require.Equal(t, "/import-lists", rec.Header().Get("Location"))
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "media", Name: "plex-watch"}, &il))
	require.Equal(t, []string{"movie"}, il.Spec.Kinds)
	require.Equal(t, catalogv1.SyncLevelDisabled, il.Spec.SyncLevel)
	require.NotNil(t, il.Spec.Plex)
}

// A settings form's URL is a dialog's (owner, 2026-11-17: configuration is
// added and edited within a modal): a direct navigation is sent to the host
// page -- the form's return, else the Settings page -- with the dialog's
// address, which modal.js opens; a save from the dialog closes it, toasts
// and has the host page redraw; a rejected one re-renders the form alone,
// 200, since htmx swaps nothing else.
func TestSettingsFormIsADialog(t *testing.T) {
	srv, _ := settingsServer(t, usenetClient())

	for path, want := range map[string]string{
		"/settings/new/downloadclients":                                   "/settings#modal=/settings/new/downloadclients",
		"/settings/edit/downloadclients/media/eweka":                      "/settings#modal=/settings/edit/downloadclients/media/eweka",
		"/settings/edit/downloadclients/media/eweka?return=/import-lists": "/import-lists#modal=/settings/edit/downloadclients/media/eweka?return=/import-lists",
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusSeeOther, rec.Code, path)
		require.Equal(t, want, rec.Header().Get("Location"), path)
	}

	htmxPost := func(path string, form url.Values) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}

	rec := htmxPost("/settings/new/downloadclients", url.Values{"__name": {"Bad Name"}, "__namespace": {"media"}, "protocol": {"torrent"}})
	require.Equal(t, http.StatusOK, rec.Code, "a rejected save is swapped into the open dialog")
	body := rec.Body.String()
	requireTag(t, body, `id="config-form"`, "data-modal-form", `hx-post="/settings/new/downloadclients"`, `hx-target="#config-form"`)
	require.Contains(t, body, "data-form-error")
	require.NotContains(t, body, `data-form-dialog`, "the form alone: the dialog around it stays")
	require.Empty(t, rec.Header().Get("HX-Trigger"))

	rec = htmxPost("/settings/new/downloadclients", url.Values{"__name": {"qbit"}, "__namespace": {"media"}, "protocol": {"torrent"}})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "#action-status", rec.Header().Get("HX-Retarget"))
	require.JSONEq(t, `{"modal-close":true,"page-changed":true,"config-saved":true}`, rec.Header().Get("HX-Trigger"))
	require.Contains(t, rec.Body.String(), "Download client qbit created")
}

// The data service keeps the settings of one namespace: a route naming
// another reaches nothing -- an edit, a save and a delete are not found,
// and the object there is untouched -- a new one is refused one in another,
// and a cluster-scoped kind is named under none.
func TestSettingsFormsReachOnlyTheDataServicesNamespace(t *testing.T) {
	elsewhere := usenetClient()
	elsewhere.Namespace = "other"
	hd := &catalogv1.QualityProfile{ObjectMeta: metav1.ObjectMeta{Name: "hd"}, Spec: catalogv1.QualityProfileSpec{
		MediaKind: catalogv1.ProfileMediaKindVideo, Tiers: []catalogv1.Tier{{Name: "hd", Qualities: []string{"WEBDL-1080p"}}}, Cutoff: "hd",
	}}
	srv, c := settingsServer(t, usenetClient(), elsewhere, hd)

	require.Equal(t, http.StatusOK, get(t, srv, "/settings/edit/downloadclients/media/eweka").Code)
	require.Equal(t, http.StatusNotFound, get(t, srv, "/settings/edit/downloadclients/other/eweka").Code)
	require.Equal(t, http.StatusNotFound, post(t, srv, "/settings/edit/downloadclients/other/eweka", url.Values{"protocol": {"usenet"}, "priority": {"9"}}).Code)
	require.Equal(t, http.StatusNotFound, post(t, srv, "/settings/delete/downloadclients/other/eweka", nil).Code)
	var dc downloadv1.DownloadClient
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: "other", Name: "eweka"}, &dc))
	require.Equal(t, elsewhere.Spec, dc.Spec, "the other namespace's client is untouched")

	rec := post(t, srv, "/settings/new/downloadclients", url.Values{"__name": {"qbit"}, "__namespace": {"other"}, "protocol": {"torrent"}})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "namespace media")
	for _, ns := range []string{"media", "other"} {
		require.Error(t, c.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "qbit"}, &dc), "nothing is made in %s", ns)
	}

	require.Equal(t, http.StatusOK, get(t, srv, "/settings/edit/qualityprofiles/-/hd").Code)
	require.Equal(t, http.StatusNotFound, get(t, srv, "/settings/edit/qualityprofiles/media/hd").Code, "a cluster-scoped kind is in no namespace")
}

// A reference's choices carry what the kind's rules offer them by, in the
// settings' own words: an import list offers a video profile to the movie
// and series kinds and a music root folder to albums.
func TestReferenceChoicesCarryTheirClassesInTheSettingsWords(t *testing.T) {
	hd := &catalogv1.QualityProfile{ObjectMeta: metav1.ObjectMeta{Name: "hd"}, Spec: catalogv1.QualityProfileSpec{
		MediaKind: catalogv1.ProfileMediaKindVideo, Tiers: []catalogv1.Tier{{Name: "hd", Qualities: []string{"WEBDL-1080p"}}}, Cutoff: "hd",
	}}
	music := &catalogv1.RootFolder{ObjectMeta: metav1.ObjectMeta{Name: "music", Namespace: "media"}, Spec: catalogv1.RootFolderSpec{
		Path: "/data/media/music", Kind: catalogv1.RootFolderKindMusic,
	}}
	srv, _ := settingsServer(t, hd, music)
	rec := get(t, srv, "/settings/new/importlists")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	// The Defaults' choices follow the list's kinds.
	requireTag(t, from(t, body, `id="f-defaults-qualityProfileRef-trigger"`), `data-slot="select-item" data-templ-value="hd"`, `data-option-when="kinds=movie|series"`)
	requireTag(t, from(t, body, `id="f-defaults-rootFolderRef-trigger"`), `data-slot="select-item" data-templ-value="music"`, `data-option-when="kinds=album"`)
	// A library's choices are its own kind's: a video profile always, a
	// music root folder never.
	require.NotContains(t, requireTag(t, from(t, body, `id="f-libraries-movies-qualityProfileRef-trigger"`), `data-slot="select-item" data-templ-value="hd"`), "data-option-when")
	requireTag(t, from(t, body, `id="f-libraries-movies-rootFolderRef-trigger"`), `data-slot="select-item" data-templ-value="music"`, `data-option-when="__choice.provider!=`)
}

// A definition is offered by its own id and name, not its object's, and
// found by an id it replaces; its class is said as the settings say it.
func TestADefinitionIsFoundByItsIdsAndSaidByItsName(t *testing.T) {
	obj, def := bundled1337x(t)
	obj.Name = "mirror-object"
	obj.Status.Name = "1337x Mirror"
	obj.Status.Type = indexv1.DefinitionTypeSemiPrivate
	obj.Status.Replaces = []string{"leetx"}
	srv, _ := settingsServer(t, obj)

	body := get(t, srv, "/settings/new/indexers").Body.String()
	requireTag(t, body, `data-slot="select-item" data-templ-value="1337x"`, `role="option"`)
	require.NotContains(t, body, `data-templ-value="mirror-object"`, "offered by its id, not its object's name")
	require.Contains(t, body, "1337x Mirror")
	// its class is said beside its name, in the field's Picker sheet
	// (R1-settings-2: the name alone is the pop-up's value)
	require.Contains(t, get(t, srv, "/settings/choices/indexers/definition").Body.String(), "Semi-Private")

	rec := get(t, srv, "/settings/indexer-definition?definition=leetx")
	require.Equal(t, http.StatusOK, rec.Code)
	section := rec.Body.String()
	require.NotContains(t, section, "No definition leetx", "an id the definition replaces finds it")
	require.Contains(t, section, def.Name)
	require.Contains(t, section, "Semi-private torrent indexer")
}

// An edit keeps the settings its form does not draw: a hidden one is sent
// as it was stored, never cleared for being absent from the form.
func TestAnEditKeepsTheSettingsItsFormHides(t *testing.T) {
	tp := &transcodev1.TranscodeProfile{ObjectMeta: metav1.ObjectMeta{Name: "hevc"}, Spec: transcodev1.TranscodeProfileSpec{
		Priority: 50, TTLSecondsAfterFinished: 600,
		GPU: &transcodev1.GPUSpec{Count: 1, NodeSelector: map[string]string{"gpu": "intel"}},
	}}
	srv, c := settingsServer(t, tp)
	rec := post(t, srv, "/settings/edit/transcodeprofiles/-/hevc", url.Values{"priority": {"10"}, "gpu.count": {"1"}})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var got transcodev1.TranscodeProfile
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "hevc"}, &got))
	require.EqualValues(t, 10, got.Spec.Priority)
	require.EqualValues(t, 600, got.Spec.TTLSecondsAfterFinished, "a hidden setting is kept")
	require.Equal(t, map[string]string{"gpu": "intel"}, got.Spec.GPU.NodeSelector, "a hidden part of an object is kept")
}
