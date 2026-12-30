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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

func hubsServer(t *testing.T, objs ...client.Object) (*ui.Server, client.Client) {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(objs...).
		WithStatusSubresource(&catalogv1.PlexCollection{}, &catalogv1.PlexHubLayout{}).Build()
	return ui.NewServer(t.Context(), ui.Options{Actions: acts(t, c, pcolNS), Data: dataOf(t, c, pcolNS), Namespace: pcolNS}), c
}

func moviesHubs() []catalogv1.PlexHubStatus {
	return []catalogv1.PlexHubStatus{
		{Identifier: "movie.recentlyreleased", Title: "Recently Released Movies", Kind: catalogv1.PlexHubBuiltin, LibraryRecommended: true, Home: true},
		{Identifier: "movie.genre", Title: "Top Movies in (Genre)", Kind: catalogv1.PlexHubBuiltin, LibraryRecommended: true},
		{Identifier: "custom.collection.1.77", Title: "UP", Kind: catalogv1.PlexHubCollection, Collection: "up", RatingKey: "77", LibraryRecommended: true},
		{Identifier: "custom.collection.1.78", Title: "A24", Kind: catalogv1.PlexHubCollection, RatingKey: "78", FriendsHome: true},
	}
}

func moviesLayout(spec []catalogv1.PlexHubEntry) *catalogv1.PlexHubLayout {
	return &catalogv1.PlexHubLayout{
		ObjectMeta: metav1.ObjectMeta{Namespace: pcolNS, Name: "clustarr-movies", Generation: 1},
		Spec:       catalogv1.PlexHubLayoutSpec{Library: "Clustarr Movies", Hubs: spec},
		Status: catalogv1.PlexHubLayoutStatus{ObservedGeneration: 1, Hubs: moviesHubs(), Conditions: []metav1.Condition{{
			Type: catalogv1.PlexHubLayoutConditionReady, Status: metav1.ConditionTrue, Reason: "Synced", LastTransitionTime: metav1.Now(),
		}}},
	}
}

func getHubLayout(t *testing.T, c client.Client, name string) catalogv1.PlexHubLayout {
	t.Helper()
	var l catalogv1.PlexHubLayout
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: name}, &l))
	return l
}

func hubKeys(hubs []catalogv1.PlexHubEntry) []string {
	out := make([]string, 0, len(hubs))
	for _, h := range hubs {
		out = append(out, actions.HubRef{
			Identifier: h.Identifier, Collection: h.Collection, CollectionTitle: h.CollectionTitle, Recommended: h.Recommended,
		}.Key())
	}
	return out
}

func TestHubsPageListsEachLibrarysHubsInOrder(t *testing.T) {
	layout := moviesLayout([]catalogv1.PlexHubEntry{{CollectionTitle: "A24", Home: true}})
	ghibli := plexCollection("ghibli", refGhibli())
	srv, _ := hubsServer(t, layout, plexCollection("up", refUP()), ghibli, plexCollection("netflix", refNetflix()))

	rec := get(t, srv, "/library/hubs")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()

	movies := body[strings.Index(body, `data-hub-library="Clustarr Movies"`):strings.Index(body, `data-hub-library="Clustarr TV"`)]
	order := []string{`data-hub="title:A24"`, `data-hub="id:movie.recentlyreleased"`, `data-hub="id:movie.genre"`, `data-hub="col:up"`}
	at := -1
	for _, want := range order {
		i := strings.Index(movies, want)
		require.Greater(t, i, at, "%s out of order", want)
		at = i
	}
	for _, want := range []string{
		"Recently Released Movies", "Top Movies in (Genre)", "Library Recommended", "Friends&#39; Home",
		"Reset Customization", "Add Collection", "Studio Ghibli Essentials", `hx-post="/library/hubs/clustarr-system/clustarr-movies/edit"`,
	} {
		assert.Contains(t, movies, want)
	}
	assert.Equal(t, 1, strings.Count(movies, `data-hub-listed="true"`), "A24 alone is listed")
	assert.NotContains(t, movies, `data-hub-not-ready`)

	// A library the Collections page knows and no layout holds.
	tv := body[strings.Index(body, `data-hub-library="Clustarr TV"`):]
	assert.Contains(t, tv, `data-hub-unmanaged`)
	assert.Contains(t, tv, `action="/library/hubs/clustarr-system/clustarr-tv/edit"`)
	assert.NotContains(t, tv, "Reset Customization")

	// The Library sub-menu names the page.
	assert.Contains(t, body, `href="/library/hubs"`)
}

func TestHubsPageSaysWhyALayoutIsNotReady(t *testing.T) {
	layout := moviesLayout(nil)
	layout.Status.Conditions[0].Status = metav1.ConditionFalse
	layout.Status.Conditions[0].Message = `no Plex library is titled "Clustarr Movies"`
	layout.Annotations = map[string]string{catalogv1.AnnotationPlexHubsReset: "2026-11-16T20:00:00Z"}
	srv, _ := hubsServer(t, layout)
	body := get(t, srv, "/library/hubs").Body.String()
	assert.Contains(t, body, `data-hub-not-ready`)
	assert.Contains(t, body, "no Plex library is titled")
	assert.Contains(t, body, `data-hub-reset="pending"`)
	assert.Contains(t, body, `hx-get="/library/hubs/clustarr-system/clustarr-movies/section"`, "it asks again while the reset is pending")

	rec := get(t, srv, "/library/hubs/clustarr-system/clustarr-movies/section")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `data-hub-library="Clustarr Movies"`)
	assert.Equal(t, http.StatusNotFound, get(t, srv, "/library/hubs/clustarr-system/nope/section").Code)
}

func TestAHubSwitchWritesTheLayoutAndRedrawsTheRows(t *testing.T) {
	srv, c := hubsServer(t, moviesLayout(nil), plexCollection("up", refUP()))
	rec := postHTMX(t, srv, "/library/hubs/clustarr-system/clustarr-movies/edit", url.Values{
		"library": {"Clustarr Movies"}, "op": {"flag"}, "hub": {"id:movie.genre"}, "flag": {"home"}, "on": {"true"},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := rec.Body.String()
	assert.Contains(t, body, `data-action-status="ok"`)
	assert.Contains(t, body, `id="hub-rows-clustarr-system-clustarr-movies"`)
	assert.Contains(t, body, `hx-swap-oob="outerHTML"`)
	assert.Equal(t, 2, strings.Count(body, `data-hub-listed="true"`), "the answer shows the layout as written, not the cache")

	got := getHubLayout(t, c, "clustarr-movies")
	assert.Equal(t, []catalogv1.PlexHubEntry{
		{Identifier: "movie.recentlyreleased", LibraryRecommended: true, Home: true},
		{Identifier: "movie.genre", LibraryRecommended: true, Home: true},
	}, got.Spec.Hubs)
	assert.Equal(t, moviesHubs(), got.Status.Hubs, "status is never written")
}

// TestAHubsSheetCarriesItsSwitches: a phone's row opens its hub's sheet
// (2026-11-28, the Liquid Glass redesign), whose switches are answered with
// the sheet's switches as written, out of band, so a second press posts
// the right value.
func TestAHubsSheetCarriesItsSwitches(t *testing.T) {
	srv, _ := hubsServer(t, moviesLayout(nil), plexCollection("up", refUP()))
	path := "/library/hubs/clustarr-system/clustarr-movies/hub?hub=" + url.QueryEscape("id:movie.genre")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusSeeOther, rec.Code, "a navigation goes to the page, which opens the sheet")
	assert.Equal(t, "/library/hubs#modal="+path, rec.Header().Get("Location"))

	// A boosted link's request would follow the 303 and lose the fragment
	// that opens the sheet: htmx is told to navigate there instead.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Boosted", "true")
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "/library/hubs#modal="+path, rec.Header().Get("HX-Redirect"))
	assert.Empty(t, rec.Header().Get("Location"))

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("HX-Request", "true")
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	requireTag(t, body, `data-hub-sheet="id:movie.genre"`)
	sw := requireTag(t, body, `data-hub-flag="home"`, `hx-post="/library/hubs/clustarr-system/clustarr-movies/edit"`)
	assert.Contains(t, sw, `&#34;sheet&#34;:&#34;1&#34;`)

	rec = postHTMX(t, srv, "/library/hubs/clustarr-system/clustarr-movies/edit", url.Values{
		"library": {"Clustarr Movies"}, "op": {"flag"}, "hub": {"id:movie.genre"}, "flag": {"home"}, "on": {"true"}, "sheet": {"1"},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	sheet := requireTag(t, rec.Body.String(), `id="`+views.HubSheetFlagsID("clustarr-system", "clustarr-movies", "id:movie.genre")+`"`, `hx-swap-oob="outerHTML"`)
	assert.NotContains(t, sheet, ":", "the id is a plain selector")
	home := requireTag(t, rec.Body.String()[strings.Index(rec.Body.String(), `data-hub-sheet-flags`):], `data-hub-flag="home"`)
	assert.Contains(t, home, `&#34;on&#34;:&#34;false&#34;`, "Home is on as written, so the next press turns it off")

	req = httptest.NewRequest(http.MethodGet, "/library/hubs/clustarr-system/clustarr-movies/hub?hub=id:movie.nope", nil)
	req.Header.Set("HX-Request", "true")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestHubMoveAndRemove(t *testing.T) {
	srv, c := hubsServer(t, moviesLayout(nil))
	path := "/library/hubs/clustarr-system/clustarr-movies/edit"
	rec := postHTMX(t, srv, path, url.Values{"library": {"Clustarr Movies"}, "op": {"move"}, "hub": {"col:up"}, "to": {"0"}})
	require.Contains(t, rec.Body.String(), `data-action-status="ok"`)
	assert.Equal(t, []string{"col:up", "id:movie.recentlyreleased", "id:movie.genre"}, hubKeys(getHubLayout(t, c, "clustarr-movies").Spec.Hubs))

	rec = postHTMX(t, srv, path, url.Values{"library": {"Clustarr Movies"}, "op": {"remove"}, "hub": {"id:movie.genre"}})
	require.Contains(t, rec.Body.String(), `data-action-status="ok"`)
	assert.Equal(t, []string{"col:up", "id:movie.recentlyreleased"}, hubKeys(getHubLayout(t, c, "clustarr-movies").Spec.Hubs))

	for name, bad := range map[string]url.Values{
		"no op":        {"hub": {"col:up"}},
		"no hub":       {"op": {"move"}, "to": {"1"}},
		"no position":  {"op": {"move"}, "hub": {"col:up"}},
		"no on":        {"op": {"flag"}, "hub": {"col:up"}, "flag": {"home"}},
		"unknown hub":  {"op": {"remove"}, "hub": {"id:movie.nope"}},
		"unknown flag": {"op": {"flag"}, "hub": {"col:up"}, "flag": {"everywhere"}, "on": {"true"}},
	} {
		rec = postHTMX(t, srv, path, bad)
		assert.Contains(t, rec.Body.String(), `data-action-error="invalid"`, name)
	}
	assert.Equal(t, []string{"col:up", "id:movie.recentlyreleased"}, hubKeys(getHubLayout(t, c, "clustarr-movies").Spec.Hubs), "a refused edit writes nothing")
}

func TestAddingACollectionHubAndManagingALibraryAreFormPosts(t *testing.T) {
	srv, c := hubsServer(t, moviesLayout(nil), plexCollection("ghibli", refGhibli()), plexCollection("netflix", refNetflix()))
	rec := post(t, srv, "/library/hubs/clustarr-system/clustarr-movies/edit", url.Values{
		"library": {"Clustarr Movies"}, "op": {"add"}, "collection": {"ghibli"}, "return": {"/library/hubs"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, "/library/hubs", rec.Header().Get("Location"))
	hubs := getHubLayout(t, c, "clustarr-movies").Spec.Hubs
	require.Len(t, hubs, 5)
	assert.Equal(t, catalogv1.PlexHubEntry{Collection: "ghibli", LibraryRecommended: true}, hubs[4])

	// "Manage hubs" on a library no layout holds creates the empty layout.
	rec = post(t, srv, "/library/hubs/clustarr-system/clustarr-tv/edit", url.Values{
		"library": {"Clustarr TV"}, "op": {"ensure"}, "return": {"/library/hubs"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	tv := getHubLayout(t, c, "clustarr-tv")
	assert.Equal(t, catalogv1.PlexHubLayoutSpec{Library: "Clustarr TV"}, tv.Spec)

	body := get(t, srv, "/library/hubs").Body.String()
	assert.Contains(t, body, `data-hub-waiting`, "the new layout waits for cluster-plex's report")
}

func TestHubResetSetsTheAnnotationAndClearsTheHubs(t *testing.T) {
	srv, c := hubsServer(t, moviesLayout([]catalogv1.PlexHubEntry{{Identifier: "movie.genre"}}))
	asked := time.Now().UTC().Truncate(time.Second)
	rec := post(t, srv, "/library/hubs/clustarr-system/clustarr-movies/reset", url.Values{"library": {"Clustarr Movies"}, "return": {"/library/hubs"}})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	got := getHubLayout(t, c, "clustarr-movies")
	// The request is stamped by the manager, when it was asked.
	at, err := time.Parse(time.RFC3339, got.Annotations[catalogv1.AnnotationPlexHubsReset])
	require.NoError(t, err)
	assert.WithinDuration(t, asked, at, time.Minute)
	assert.Empty(t, got.Spec.Hubs)

	// The page says the reset waits on cluster-plex until it is handled.
	body := get(t, srv, "/library/hubs").Body.String()
	assert.Contains(t, body, `data-hub-reset="pending"`)
	got.Status.ResetHandled = got.Annotations[catalogv1.AnnotationPlexHubsReset]
	require.NoError(t, c.Status().Update(t.Context(), &got))
	assert.NotContains(t, get(t, srv, "/library/hubs").Body.String(), `data-hub-reset="pending"`)
}

func TestCollectionsListCarriesEachCollectionsHubSwitches(t *testing.T) {
	// UP is a hub Plex reports on Library Recommended; Netflix's library
	// has no layout, so its own spec.visibility shows.
	netflix := refNetflix()
	netflix.Visibility = &catalogv1.PlexVisibility{Home: true}
	srv, c := hubsServer(t, moviesLayout(nil), plexCollection("up", refUP()), plexCollection("netflix", netflix))

	body := get(t, srv, "/library/collections").Body.String()
	up := body[strings.Index(body, `id="collection-hub-clustarr-system-up"`):]
	up = up[:strings.Index(up, `</div>`)]
	assert.Contains(t, up, `hx-post="/library/hubs/clustarr-system/clustarr-movies/edit"`)
	assert.Equal(t, 1, strings.Count(up, `aria-checked="true"`), "Library Recommended, from Plex's report")
	nf := body[strings.Index(body, `id="collection-hub-clustarr-system-netflix"`):]
	nf = nf[:strings.Index(nf, `</div>`)]
	assert.Contains(t, nf, `hx-post="/library/hubs/clustarr-system/clustarr-tv/edit"`, "the layout its first write creates")
	assert.Equal(t, 1, strings.Count(nf, `aria-checked="true"`), "Home, from its spec.visibility")

	// A switch writes the library's layout and is answered with the
	// collection's switches as written.
	rec := postHTMX(t, srv, "/library/hubs/clustarr-system/clustarr-tv/edit", url.Values{
		"library": {"Clustarr TV"}, "op": {"flag"}, "hub": {"col:netflix"}, "flag": {"friendsHome"}, "on": {"true"}, "view": {"collection"},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	answer := rec.Body.String()
	assert.Contains(t, answer, `data-action-status="ok"`)
	assert.Contains(t, answer, `id="collection-hub-clustarr-system-netflix"`)
	assert.Contains(t, answer, `hx-swap-oob="outerHTML"`)
	assert.NotContains(t, answer, `data-hub-rows`)
	assert.Equal(t, []catalogv1.PlexHubEntry{{Collection: "netflix", FriendsHome: true}}, getHubLayout(t, c, "clustarr-tv").Spec.Hubs)

	rec = postHTMX(t, srv, "/library/hubs/clustarr-system/clustarr-movies/edit", url.Values{
		"library": {"Clustarr Movies"}, "op": {"flag"}, "hub": {"col:up"}, "flag": {"home"}, "on": {"true"}, "view": {"collection"},
	})
	require.Contains(t, rec.Body.String(), `data-action-status="ok"`)
	assert.Equal(t, []catalogv1.PlexHubEntry{
		{Identifier: "movie.recentlyreleased", LibraryRecommended: true, Home: true},
		{Identifier: "movie.genre", LibraryRecommended: true},
		{Collection: "up", LibraryRecommended: true, Home: true},
	}, getHubLayout(t, c, "clustarr-movies").Spec.Hubs, "the hubs ahead of it keep their place and flags")
}

func TestTheCollectionEditorSaysTheHubSwitchesTakePrecedence(t *testing.T) {
	srv, _ := hubsServer(t, plexCollection("up", refUP()))
	body := get(t, srv, "/library/collections/clustarr-system/up/edit").Body.String()
	assert.Contains(t, body, `data-editor-visibility-note`)
}

// Select, then one Edit on Collections (style guide §4.5.3): no "…" on a
// row; Edit 2 Collections sets a visibility flag on each through its
// library's layout, as the row's switch does, and leaves the others as
// they are; Delete 2 Collections deletes them.
func TestCollectionsEditsItsSelectedRowsTogether(t *testing.T) {
	netflix := refNetflix()
	srv, c := hubsServer(t, moviesLayout(nil), plexCollection("up", refUP()), plexCollection("netflix", netflix))

	body := get(t, srv, "/library/collections").Body.String()
	assert.NotContains(t, body, `aria-label="More for `, "no … on a row")
	requireTag(t, body, `data-select-scope`, `data-select-bulk="/library/collections/bulk/edit"`)
	// One selected collection's Edit is its editor, a page, not a sheet:
	// the region once took the whole page into a sheet.
	requireTag(t, body, `data-ref="clustarr-system/up"`, `data-select-mark`, `data-edit-page`)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/library/collections/bulk/edit?item=clustarr-system/up&item=clustarr-system/netflix", nil)
	req.Header.Set("HX-Request", "true")
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "Edit 2 Collections")
	requireTag(t, rec.Body.String(), `data-bulk-toggle="home"`)

	rec = postHTMX(t, srv, "/library/collections/bulk", url.Values{
		"op": {"edit"}, "item": {"clustarr-system/up", "clustarr-system/netflix"},
		"home": {"true"}, "libraryRecommended": {""}, "friendsHome": {""},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Header().Get("HX-Trigger"), "collections-changed")
	assert.Equal(t, []catalogv1.PlexHubEntry{{Collection: "netflix", Home: true}}, getHubLayout(t, c, "clustarr-tv").Spec.Hubs)
	assert.Contains(t, getHubLayout(t, c, "clustarr-movies").Spec.Hubs, catalogv1.PlexHubEntry{Collection: "up", LibraryRecommended: true, Home: true},
		"UP keeps Plex's Library Recommended and gains Home")

	rec = postHTMX(t, srv, "/library/collections/bulk", url.Values{"op": {"delete"}, "item": {"clustarr-system/up", "clustarr-system/netflix"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var left catalogv1.PlexCollectionList
	require.NoError(t, c.List(t.Context(), &left))
	for _, pc := range left.Items {
		assert.NotNil(t, pc.DeletionTimestamp, "%s is being deleted", pc.Name)
	}
}

// A library's section asks for itself again until cluster-plex reports
// it: a layout with no state polls; one cluster-plex has written -- a
// section key, a hub or a condition -- does not. A collection of another
// library is never offered as one of this library's hubs, and one out of
// step says why on the Collections page.
func TestAHubSectionPollsUntilReportedAndOffersItsOwnLibrarysCollections(t *testing.T) {
	quiet := moviesLayout(nil)
	quiet.Status = catalogv1.PlexHubLayoutStatus{}
	other := plexCollection("netflix", refNetflix())
	ghibli := plexCollection("ghibli", refGhibli())
	srv, c := hubsServer(t, quiet, other, ghibli)
	section := func() string {
		return get(t, srv, "/library/hubs/clustarr-system/clustarr-movies/section").Body.String()
	}
	body := section()
	assert.Contains(t, body, `hx-get="/library/hubs/clustarr-system/clustarr-movies/section"`, "nothing reported yet")
	assert.Contains(t, body, `"ghibli"`, "the library's own collection is offered")
	assert.NotContains(t, body, `"netflix"`, "another library's is not")

	l := getHubLayout(t, c, "clustarr-movies")
	l.Status.SectionKey = "1"
	require.NoError(t, c.Status().Update(t.Context(), &l))
	assert.NotContains(t, section(), `hx-get="/library/hubs/clustarr-system/clustarr-movies/section"`, "reported")

	other.Status.Conditions = []metav1.Condition{{Type: "Synced", Status: metav1.ConditionFalse, Reason: "LibraryMissing", Message: "no such library", LastTransitionTime: metav1.Now()}}
	require.NoError(t, c.Status().Update(t.Context(), other))
	list := get(t, srv, "/library/collections").Body.String()
	assert.Contains(t, list, `data-synced="LibraryMissing" title="LibraryMissing: no such library"`)
}

// The collections and layouts are the namespace's this ui serves: one of
// the same name in another is not found.
func TestAnotherNamespacesCollectionOrLayoutIsNotFound(t *testing.T) {
	srv, _ := hubsServer(t, moviesLayout(nil), plexCollection("up", refUP()))
	assert.Equal(t, http.StatusOK, get(t, srv, "/library/collections/clustarr-system/up/edit").Code)
	assert.Equal(t, http.StatusNotFound, get(t, srv, "/library/collections/other/up/edit").Code)
	assert.Equal(t, http.StatusOK, get(t, srv, "/library/hubs/clustarr-system/clustarr-movies/section").Code)
	assert.Equal(t, http.StatusNotFound, get(t, srv, "/library/hubs/other/clustarr-movies/section").Code)
}

// TestAnInertLayoutOffersItsDelete: a layout cluster-plex says changes
// nothing in Plex -- here in conflict with an older layout of its library
// -- carries a Delete button in its alert, through the layout's confirm;
// a layout Plex holds carries none and its delete is refused; the delete
// takes the section off the page. Falsify by offering the button whatever
// the reason.
func TestAnInertLayoutOffersItsDelete(t *testing.T) {
	live := moviesLayout(nil)
	live.Name, live.Spec.Library = "movies", "Movies"
	stale := moviesLayout(nil)
	stale.Status.Conditions[0].Status = metav1.ConditionFalse
	stale.Status.Conditions[0].Reason = actions.HubLayoutConflict
	stale.Status.Conditions[0].Message = `the older PlexHubLayout "movies" lays out the library "Clustarr Movies"; this one changes nothing in Plex`
	// Not ready too, but for an entry an edit mends: its alert offers no
	// Delete.
	mendable := moviesLayout(nil)
	mendable.Name, mendable.Spec.Library = "tv-shows", "TV Shows"
	mendable.Status.Conditions[0].Status = metav1.ConditionFalse
	mendable.Status.Conditions[0].Reason = "CollectionNotReady"
	mendable.Status.Conditions[0].Message = `the PlexCollection "netflix" holds no Plex collection yet`
	srv, c := hubsServer(t, live, stale, mendable)

	body := get(t, srv, "/library/hubs").Body.String()
	assert.Equal(t, 2, strings.Count(body, "data-hub-not-ready"), "two alerts")
	assert.Equal(t, 1, strings.Count(body, "data-hub-delete"), "one Delete, the inert layout's")
	assert.Contains(t, body, `hx-post="/library/hubs/clustarr-system/clustarr-movies/delete"`)
	assert.Contains(t, body, `data-confirm-title="Delete the layout for Clustarr Movies?"`)

	rec := postHTMX(t, srv, "/library/hubs/clustarr-system/movies/delete", url.Values{})
	assert.Contains(t, rec.Body.String(), "only a layout that changes nothing there is deleted")
	getHubLayout(t, c, "movies")

	rec = postHTMX(t, srv, "/library/hubs/clustarr-system/clustarr-movies/delete", url.Values{})
	require.Contains(t, rec.Body.String(), `data-action-status="ok"`)
	err := c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "clustarr-movies"}, &catalogv1.PlexHubLayout{})
	assert.True(t, apierrors.IsNotFound(err), "%v", err)
	assert.NotContains(t, get(t, srv, "/library/hubs").Body.String(), `data-hub-library="Clustarr Movies"`)
}

// TestACollectionUnderAFormerTitleIsItsLibrarys: with the chart's former
// titles, a collection still naming "Clustarr Movies" is Movies': the Hubs
// page shows no section for the old title to make a layout from, and the
// collection's switches on the Collections page write Movies' layout.
// Falsify by keying collections by the title they name.
func TestACollectionUnderAFormerTitleIsItsLibrarys(t *testing.T) {
	live := moviesLayout(nil)
	live.Name, live.Spec.Library = "movies", "Movies"
	c := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(live, plexCollection("up", refUP())).
		WithStatusSubresource(&catalogv1.PlexCollection{}, &catalogv1.PlexHubLayout{}).Build()
	srv := ui.NewServer(t.Context(), ui.Options{
		Actions: acts(t, c, pcolNS).WithFormerLibraries(map[string]string{"Clustarr Movies": "Movies"}),
		Data:    dataOf(t, c, pcolNS), Namespace: pcolNS,
	})
	require.Equal(t, "Clustarr Movies", refUP().Library, "the collection names the former title")

	body := get(t, srv, "/library/hubs").Body.String()
	assert.NotContains(t, body, `data-hub-library="Clustarr Movies"`)
	assert.Contains(t, body, `data-hub-library="Movies"`)

	coll := get(t, srv, "/library/collections").Body.String()
	at := strings.Index(coll, `id="collection-hub-clustarr-system-up"`)
	require.GreaterOrEqual(t, at, 0, "the collection's switches are on the page")
	up, _, _ := strings.Cut(coll[at:], `</div>`)
	assert.Contains(t, up, `hx-post="/library/hubs/clustarr-system/movies/edit"`)
	assert.Contains(t, up, `&#34;library&#34;:&#34;Movies&#34;`, "the switch posts the library's title now")
	assert.NotContains(t, up, "Clustarr Movies")
	assert.NotContains(t, coll, "clustarr-movies")
}

// recommendedMovies are the recommender's collections of Clustarr Movies:
// the declaration for everyone, one person's own made from it, that
// person's row, and one declared by hand.
func recommendedMovies() []client.Object {
	of := func(name, title string, r *catalogv1.PlexRecommended) *catalogv1.PlexCollection {
		spec := catalogv1.PlexCollectionSpec{Library: "Clustarr Movies", Title: title, ItemType: catalogv1.PlexItemMovie, Recommended: r}
		if r == nil {
			spec.Members = &catalogv1.PlexMembers{}
		}
		return plexCollection(name, spec)
	}
	return []client.Object{
		of("recommended-movies", "Recommended Movies for {name}", &catalogv1.PlexRecommended{Everyone: true, Limit: 20, Rows: 3}),
		of("recommended-movies-1", "Recommended Movies for A", &catalogv1.PlexRecommended{Users: []string{"a"}, Limit: 20, Rows: 3}),
		of("recommended-movies-1-next", "Up next (A)", nil),
		of("recommended-for-b", "Recommended for B", &catalogv1.PlexRecommended{Users: []string{"b"}, Limit: 20}),
	}
}

// recommendedLayout is the Movies layout with the recommender's hubs as
// cluster-plex reports them: marked, each shown where its collection says.
func recommendedLayout(spec []catalogv1.PlexHubEntry) *catalogv1.PlexHubLayout {
	l := moviesLayout(spec)
	rec := func(rk, name, title string, lib, home, friends bool) catalogv1.PlexHubStatus {
		return catalogv1.PlexHubStatus{
			Identifier: "custom.collection.1." + rk, Title: title, Kind: catalogv1.PlexHubCollection,
			Collection: name, RatingKey: rk, Recommended: true,
			LibraryRecommended: lib, Home: home, FriendsHome: friends,
		}
	}
	l.Status.Hubs = append(l.Status.Hubs,
		rec("90", "recommended-movies-1", "Recommended Movies for A", true, true, false),
		rec("91", "recommended-movies-1-next", "Up next (A)", true, true, false),
		rec("92", "recommended-for-b", "Recommended for B", false, false, true),
	)
	return l
}

func TestTheHubsPageShowsTheRecommendedCollectionsAsOneHub(t *testing.T) {
	srv, _ := hubsServer(t, append(recommendedMovies(), recommendedLayout(nil), plexCollection("up", refUP()), plexCollection("ghibli", refGhibli()))...)

	body := get(t, srv, "/library/hubs").Body.String()
	require.Equal(t, 1, strings.Count(body, `data-hub="group:recommended"`), "one row, whatever their number")
	row := body[strings.Index(body, `data-hub="group:recommended"`):]
	row = row[:strings.Index(row, "</tr>")]
	assert.Contains(t, row, `data-rm-title="Recommended Movies"`, "named for the library by its declaration, without the person")
	assert.Contains(t, row, "Recommendations · 3 rows")
	assert.Contains(t, row, `data-hub-group-where`)
	assert.NotContains(t, row, `data-hub-flag`, "it has a place and no switch")
	assert.Contains(t, row, `data-hub-handle`, "and is moved as any row is")
	for _, gone := range []string{`data-hub="col:recommended-movies-1"`, `data-hub="col:recommended-movies-1-next"`, `data-hub="col:recommended-for-b"`} {
		assert.NotContains(t, body, gone)
	}
	// The picker offers none of them, nor the declaration, as a hub of its own.
	assert.Contains(t, body, "Studio Ghibli Essentials")
	for _, title := range []string{"Recommended Movies for A", "Recommended for B", "Recommended Movies for {name}", "Up next (A)"} {
		assert.NotContains(t, body, title)
	}

	// Its sheet says what it stands for, and where each shows.
	req := httptest.NewRequest(http.MethodGet, "/library/hubs/clustarr-system/clustarr-movies/hub?hub="+url.QueryEscape("group:recommended"), nil)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	sheet := rec.Body.String()
	requireTag(t, sheet, `data-hub-sheet="group:recommended"`)
	assert.Contains(t, sheet, `data-hub-group-sheet`)
	assert.NotContains(t, sheet, `data-hub-flag`)
	for _, want := range []string{"Recommended Movies for A", "Up next (A)", "Recommended for B", "Recommended · Home", "Friends"} {
		assert.Contains(t, sheet, want)
	}
}

func TestMovingTheRecommendedHubWritesOneEntry(t *testing.T) {
	srv, c := hubsServer(t, append(recommendedMovies(), recommendedLayout(nil))...)
	path := "/library/hubs/clustarr-system/clustarr-movies/edit"
	rec := postHTMX(t, srv, path, url.Values{"library": {"Clustarr Movies"}, "op": {"move"}, "hub": {"group:recommended"}, "to": {"1"}})
	require.Contains(t, rec.Body.String(), `data-action-status="ok"`, rec.Body.String())
	hubs := getHubLayout(t, c, "clustarr-movies").Spec.Hubs
	assert.Equal(t, []string{"id:movie.recentlyreleased", "group:recommended", "id:movie.genre", "col:up", "title:A24"}, hubKeys(hubs))
	assert.Equal(t, catalogv1.PlexHubEntry{Recommended: true}, hubs[1])
	assert.Equal(t, 1, strings.Count(rec.Body.String(), `data-hub="group:recommended"`), "the rows are drawn again with it in its place")

	rec = postHTMX(t, srv, path, url.Values{"library": {"Clustarr Movies"}, "op": {"flag"}, "hub": {"group:recommended"}, "flag": {"home"}, "on": {"true"}})
	assert.Contains(t, rec.Body.String(), `data-action-error="invalid"`, "it has no switch")
	assert.Equal(t, hubs, getHubLayout(t, c, "clustarr-movies").Spec.Hubs)
}

func TestTheRecommendedHubIsOfferedWhileNoRowIsIt(t *testing.T) {
	// Plex reports none of them yet: the picker offers the hub, once.
	byHand := plexCollection("recommended-tv-b", catalogv1.PlexCollectionSpec{
		Library: "Clustarr TV", Title: "Recommended for B", ItemType: catalogv1.PlexItemShow,
		Recommended: &catalogv1.PlexRecommended{Users: []string{"b"}},
	})
	tv := &catalogv1.PlexHubLayout{
		ObjectMeta: metav1.ObjectMeta{Namespace: pcolNS, Name: "clustarr-tv", Generation: 1},
		Spec:       catalogv1.PlexHubLayoutSpec{Library: "Clustarr TV"},
		Status: catalogv1.PlexHubLayoutStatus{ObservedGeneration: 1, Hubs: []catalogv1.PlexHubStatus{
			{Identifier: "tv.recentlyadded", Title: "Recently Added TV", Kind: catalogv1.PlexHubBuiltin, LibraryRecommended: true},
		}},
	}
	srv, c := hubsServer(t, append(recommendedMovies(), moviesLayout(nil), tv, byHand)...)
	body := get(t, srv, "/library/hubs").Body.String()
	assert.NotContains(t, body, `data-hub="group:recommended"`)
	cut := strings.Index(body, `data-hub-library="Clustarr TV"`)
	inMovies, inTV := body[strings.Index(body, `data-hub-library="Clustarr Movies"`):cut], body[cut:]
	assert.Contains(t, inMovies, "group:recommended", "the Movies picker offers it")
	assert.Contains(t, inMovies, "Recommended Movies")
	assert.NotContains(t, inMovies, "Recommended Movies for", "and none of its collections")
	assert.Contains(t, inTV, "group:recommended")
	assert.Contains(t, inTV, "Recommended Clustarr TV", "a library with no declaration for everyone names it by its title")

	rec := post(t, srv, "/library/hubs/clustarr-system/clustarr-movies/edit", url.Values{
		"library": {"Clustarr Movies"}, "op": {"add"}, "collection": {"group:recommended"}, "return": {"/library/hubs"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	hubs := getHubLayout(t, c, "clustarr-movies").Spec.Hubs
	require.Len(t, hubs, 5)
	assert.Equal(t, catalogv1.PlexHubEntry{Recommended: true}, hubs[4])

	body = get(t, srv, "/library/hubs").Body.String()
	assert.Equal(t, 1, strings.Count(body, `data-hub="group:recommended"`), "listed, it is a row")
	movies := body[strings.Index(body, `data-hub-library="Clustarr Movies"`):strings.Index(body, `data-hub-library="Clustarr TV"`)]
	assert.Contains(t, movies, "Recommendations · None in Plex yet")
}
