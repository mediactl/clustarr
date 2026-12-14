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
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/ui"
)

// tvNow is the Live TV pages' clock in these tests.
var tvNow = time.Date(2026, 10, 27, 19, 10, 0, 0, time.UTC)

const tvAddr = "clustarr-livetv.media.svc.cluster.local:80"

// tvProvider is argon-tv as a reconciled provider: two blocks with their
// URIs, an account expiring in three days, a guide from a guideURL.
func tvProvider() *clustarrv1.IPTVProvider {
	exp := metav1.NewTime(tvNow.Add(72 * time.Hour))
	fetched := metav1.NewTime(tvNow.Add(-time.Hour))
	p := &clustarrv1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "argon-tv"}}
	p.Spec.Server = "https://panel.example:8080"
	p.Spec.CredentialsRef = corev1.LocalObjectReference{Name: "argon-tv-credentials"}
	p.Spec.GuideURL = "https://epg.example/{username}/guide.xml?key={password}"
	p.Status = clustarrv1.IPTVProviderStatus{
		Address:    tvAddr,
		Conditions: []metav1.Condition{{Type: clustarrv1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Ready", Message: "serving 257 channels", LastTransitionTime: fetched}},
		Account:    &clustarrv1.AccountStatus{Status: "Active", ExpiresAt: &exp, MaxConnections: 4},
		Playlist:   &clustarrv1.PlaylistStatus{Entries: 28527, Groups: 410, Candidates: 3120, FetchedAt: &fetched},
		Guide:      &clustarrv1.GuideStatus{Channels: 13025, Programmes: 1100000, FetchedAt: &fetched},
		Lineup:     &clustarrv1.LineupStatus{Active: 257, First: "1001", Last: "1344"},
		Tuners:     &clustarrv1.TunerStatus{Total: 4, InUse: 1},
		Blocks: []clustarrv1.BlockStatus{
			{Start: "1001", First: "1001", Last: "1199", Channels: 200, DeviceID: "AAAA0001", Path: "/hdhr/AAAA0001", URI: "http://" + tvAddr + "/hdhr/AAAA0001", Owner: "plex-a", LineupHash: "0123456789abcdef", GuideHash: "fedcba9876543210"},
			{Start: "1200", First: "1200", Last: "1344", Channels: 57, DeviceID: "AAAA0002", Path: "/hdhr/AAAA0002", URI: "http://" + tvAddr + "/hdhr/AAAA0002"},
		},
	}
	return p
}

// tvServer is a ui over a fake cluster holding objs, writing through it,
// its Live TV clock at tvNow.
func tvServer(t *testing.T, objs ...client.Object) (*ui.Server, client.Client) {
	t.Helper()
	return tvServerWith(t, liveTVObjects(t), objs...)
}

// tvServerWith is tvServer reading store.
func tvServerWith(t *testing.T, store tvStore, objs ...client.Object) (*ui.Server, client.Client) {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(objs...).Build()
	srv := ui.NewServer(t.Context(), ui.Options{Actions: acts(t, c, "media"), Data: datatest.Serve(t, c, datatest.Options{Namespace: "media", Origin: "ui", Guides: store.reader}), Namespace: "media", LiveTV: store.objects})
	ui.SetNowForTest(srv, func() time.Time { return tvNow })
	return srv, c
}

// postHTMX posts form to path as an htmx action aimed at #action-status.
func postHTMX(t *testing.T, srv *ui.Server, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "action-status")
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestSourcesPageListsEachProviderItsGuideAndItsBlocks(t *testing.T) {
	srv, _ := tvServer(t, tvProvider())
	rec := get(t, srv, "/livetv/sources")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	row := tagWith(t, body, `data-provider="media/argon-tv"`)
	require.NotEmpty(t, row)
	for _, want := range []string{"argon-tv", "Xtream", "28,527", "3,120", "257", "1 / 4 tuners"} {
		assert.Contains(t, body, want)
	}
	requireTag(t, body, `data-expires-soon`)
	assert.Contains(t, body, "https://epg.example/{username}/guide.xml?key={password}", "the guide's source as written")
	assert.NotContains(t, body, "serving 257 channels", "a Ready provider's message is the normal state, unsaid (round 5)")
	for _, uri := range []string{"http://" + tvAddr + "/hdhr/AAAA0001", "http://" + tvAddr + "/hdhr/AAAA0002"} {
		requireTag(t, body, `data-copy="`+uri+`"`)
	}
	assert.Contains(t, body, "plex-a", "the block's Plex owner")
	assert.Contains(t, body, "01234567", "the lineup hash's first 8")
	requireTag(t, body, `href="/settings/new/iptvproviders?return=/livetv/sources"`)
	requireTag(t, body, `href="/settings/edit/iptvproviders/media/argon-tv?return=/livetv/sources"`)
	requireTag(t, body, `hx-post="/livetv/providers/media/argon-tv/refresh"`)
	// The provider's switch has the provider's id, never the component's
	// random one (R3-content-B2): the row renders the same twice.
	requireTag(t, body, `id="provider-enabled-media-argon-tv"`)
	provider := func(b string) string {
		return upTo(t, from(t, b, `data-provider="media/argon-tv"`), `/livetv/providers/media/argon-tv/refresh`)
	}
	first := provider(body)
	require.Contains(t, first, `/livetv/providers/media/argon-tv/enabled`, "the switch is in the span compared")
	assert.Equal(t, first, provider(get(t, srv, "/livetv/sources").Body.String()), "the provider's row, rendered twice")
}

func TestSourcesPageNeverShowsTheAccount(t *testing.T) {
	p := tvProvider()
	p.Spec.GuideURL = ""
	srv, _ := tvServer(t, p)
	body := get(t, srv, "/livetv/sources").Body.String()
	assert.Contains(t, body, "https://panel.example:8080/xmltv.php")
	assert.NotContains(t, body, "username=")
	assert.NotContains(t, body, "password=")
}

func TestAPlexGuideProviderShowsItsLineup(t *testing.T) {
	p := tvProvider()
	p.Spec.PlexGuide = &clustarrv1.PlexGuide{Lineup: "657c8183afd0f02cd353633f"}
	p.Status.PlexGuide = &clustarrv1.PlexGuideStatus{LineupID: "657c8183afd0f02cd353633f", Title: "DIRECTV Mobile (1009 channels)", Stations: 1000, Paired: 167, NotInLineup: 87}
	srv, _ := tvServer(t, p)
	body := get(t, srv, "/livetv/sources").Body.String()
	row := tagWith(t, body, `data-plex-guide="media/argon-tv"`)
	require.NotEmpty(t, row)
	assert.Contains(t, body, "DIRECTV Mobile (1009 channels)")
	assert.Contains(t, body, "167 paired")
	assert.Contains(t, body, "Preview", "enabled is false: the channels stay on the XMLTV guide")
}

// TestTheSourcesPageShowsTheGuideSourcesAndCategories is the custom-guides
// design's §5.7: the Plex grid source's state -- lineups, stations paired,
// grids fetched, the last fetch, a rate-limit hold and its error -- beside
// the guides, and the lineup's categories under the blocks.
func TestTheSourcesPageShowsTheGuideSourcesAndCategories(t *testing.T) {
	p := tvProvider()
	p.Spec.GuideSources = &clustarrv1.GuideSources{Plex: &clustarrv1.PlexGuideSource{
		CredentialsRef: corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "plex-token"}, Key: "token"},
		Lineups:        []string{"657c8183afd0f02cd353633f", "657cb97c00fec317e3e246e1"},
	}}
	fetched, hold := metav1.NewTime(tvNow.Add(-2*time.Hour)), metav1.NewTime(tvNow.Add(10*time.Minute))
	p.Status.GuideSources = &clustarrv1.GuideSourcesStatus{Plex: &clustarrv1.PlexSourceStatus{
		Lineups: 2, Stations: 212, Grids: 198, FetchedAt: &fetched, HoldUntil: &hold, Error: "429 Too Many Requests",
	}}
	p.Status.Categories = []clustarrv1.CategoryStatus{
		{Name: "News", Base: 1000, Channels: 42, DeviceID: "BBBB0001"},
		{Name: "Sports", Base: 2000, Channels: 451, Reason: clustarrv1.ReasonTooMany},
	}
	srv, _ := tvServer(t, p)
	body := get(t, srv, "/livetv/sources").Body.String()

	row := upTo(t, from(t, body, `data-guide-sources="media/argon-tv"`), "</section>")
	for _, want := range []string{"2 lineups", "212 stations", "198 grids", "429 Too Many Requests", "Held", " until ", hold.UTC().Format(time.RFC3339)} {
		assert.Contains(t, row, want)
	}
	assert.Contains(t, row, fetched.UTC().Format(time.RFC3339), "the last fetch")
	assert.NotContains(t, row, "plex-token", "never the credentials")

	cats := from(t, body, `data-categories="media/argon-tv"`)
	news := tagWith(t, cats, `data-category="News"`)
	require.NotEmpty(t, news)
	for _, want := range []string{"News", "1000", "42", "BBBB0001", "Sports", "2000", "451"} {
		assert.Contains(t, cats, want)
	}
	assert.Contains(t, from(t, cats, `data-category="Sports"`), "Too many", "a category over a DVR's limit")

	// A provider with neither shows neither.
	srv2, _ := tvServer(t, tvProvider())
	plain := get(t, srv2, "/livetv/sources").Body.String()
	assert.NotContains(t, plain, "data-guide-sources")
	assert.NotContains(t, plain, "data-categories")
}

func TestSourcesTablesRefreshThemselves(t *testing.T) {
	srv, _ := tvServer(t, tvProvider())
	body := get(t, srv, "/livetv/sources").Body.String()
	requireTag(t, body, `id="livetv-sources"`, `hx-get="/livetv/sources/tables"`, `hx-trigger="every 10s [!document.hidden], shell:visible from:body"`, `hx-swap="morph:outerHTML"`)
	rec := get(t, srv, "/livetv/sources/tables")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, strings.HasPrefix(strings.TrimSpace(rec.Body.String()), "<div"), "the fragment alone")
	assert.NotContains(t, rec.Body.String(), "<html")
	requireTag(t, rec.Body.String(), `id="livetv-sources"`)
}

func TestRefreshNowWritesTheAnnotation(t *testing.T) {
	srv, c := tvServer(t, tvProvider())
	rec := postHTMX(t, srv, "/livetv/providers/media/argon-tv/refresh", url.Values{})
	require.Equal(t, http.StatusOK, rec.Code)
	requireTag(t, rec.Body.String(), `data-action-status="ok"`)
	var got clustarrv1.IPTVProvider
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: "media", Name: "argon-tv"}, &got))
	assert.Regexp(t, regexp.MustCompile(`^[0-9]+$`), got.Annotations[clustarrv1.AnnotationLiveTVRefresh])
}

func TestTheEnabledSwitchPatchesSpecEnabled(t *testing.T) {
	srv, c := tvServer(t, tvProvider())
	rec := postHTMX(t, srv, "/livetv/providers/media/argon-tv/enabled", url.Values{"enabled": {"false"}})
	require.Equal(t, http.StatusOK, rec.Code)
	requireTag(t, rec.Body.String(), `data-action-status="ok"`)
	var got clustarrv1.IPTVProvider
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: "media", Name: "argon-tv"}, &got))
	require.NotNil(t, got.Spec.Enabled)
	assert.False(t, *got.Spec.Enabled)
	rec = postHTMX(t, srv, "/livetv/providers/media/argon-tv/enabled", url.Values{"enabled": {"maybe"}})
	requireTag(t, rec.Body.String(), `data-action-error="invalid"`)
}

func TestLiveTVPagesArePreloadable(t *testing.T) {
	srv, _ := tvServer(t, tvProvider())
	rec := get(t, srv, "/livetv/sources")
	assert.Equal(t, "private, max-age=10", rec.Header().Get("Cache-Control"))
	assert.Contains(t, rec.Header().Values("Vary"), "HX-Request")
	rec = get(t, srv, "/livetv")
	assert.Equal(t, http.StatusFound, rec.Code)
	assert.Equal(t, "/livetv/channels", rec.Header().Get("Location"))
}

func TestTheLiveTVSubMenuSwapsThePageBody(t *testing.T) {
	srv, _ := tvServer(t, tvProvider())
	body := get(t, srv, "/livetv/sources").Body.String()
	start := strings.Index(body, `data-slot="sidebar"`)
	inset := strings.Index(body, `data-slot="sidebar-inset"`)
	require.True(t, start > 0 && inset > start)
	sidebarHTML := body[start:inset]
	requireTag(t, sidebarHTML, `id="app-nav"`)
	assert.Regexp(t, regexp.MustCompile(`data-slot="sidebar-group-label"[^>]*>\s*Live TV\s*<`), sidebarHTML, "Live TV is a section of the sidebar")
	activeAttr := regexp.MustCompile(`\sdata-active(\s|>)`)
	for _, e := range []struct{ href, label string }{
		{"/livetv/channels", "Channels"}, {"/livetv/sources", "Sources"}, {"/livetv/guide", "Guide"},
	} {
		// A boosted link (boost.js), as every row is.
		entry := requireTag(t, sidebarHTML, `href="`+e.href+`"`, `data-slot="sidebar-menu-button"`, `data-nav-link`)
		assert.NotContains(t, entry, `hx-get=`)
		// A Live TV page takes seconds to render and weighs megabytes: its
		// row is not fetched on hover.
		assert.NotContains(t, entry, `preload=`)
		if e.href == "/livetv/sources" {
			assert.Regexp(t, activeAttr, entry, "the current Live TV page is marked")
		} else {
			assert.NotRegexp(t, activeAttr, entry)
		}
		assert.Contains(t, sidebarHTML, e.label)
	}
	assert.NotRegexp(t, activeAttr, tagWith(t, sidebarHTML, `href="/library/movies"`), "not the library's")
	assert.Regexp(t, activeAttr, tagWith(t, body[strings.Index(body, `id="app-tabbar"`):], `href="/livetv"`), "the tab bar lights Live TV")
	title := tagWith(t, body, `data-inline-title`)
	assert.NotEmpty(t, title)
	assert.Contains(t, body[strings.Index(body, `data-inline-title`):], ">Sources<", "the toolbar names the page")
}
