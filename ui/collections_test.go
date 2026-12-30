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
	"html"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	xhtml "golang.org/x/net/html"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

const pcolNS = "clustarr-system"

func collectionsServer(t *testing.T, funcs *interceptor.Funcs, objs ...client.Object) (*ui.Server, client.Client) {
	t.Helper()
	return collectionsServerWith(t, funcs, nil, objs...)
}

// collectionsServerWith is collectionsServer with the Options tweaked.
func collectionsServerWith(t *testing.T, funcs *interceptor.Funcs, tweak func(*ui.Options), objs ...client.Object) (*ui.Server, client.Client) {
	t.Helper()
	b := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(objs...).
		WithStatusSubresource(&catalogv1.PlexCollection{})
	if funcs != nil {
		b = b.WithInterceptorFuncs(*funcs)
	}
	c := b.Build()
	opts := ui.Options{Actions: acts(t, c, pcolNS), Data: dataOf(t, c, pcolNS), Namespace: pcolNS}
	if tweak != nil {
		tweak(&opts)
	}
	srv := ui.NewServer(t.Context(), opts)
	return srv, c
}

func plexCollection(name string, spec catalogv1.PlexCollectionSpec) *catalogv1.PlexCollection {
	// Generation 1, as the apiserver sets it on create.
	return &catalogv1.PlexCollection{ObjectMeta: metav1.ObjectMeta{Namespace: pcolNS, Name: name, Generation: 1}, Spec: spec}
}

func refAnimeDubbed() catalogv1.PlexCollectionSpec {
	return catalogv1.PlexCollectionSpec{
		Library: "Clustarr TV", Title: "Anime Dubbed", ItemType: catalogv1.PlexItemShow,
		Filter: &catalogv1.PlexFilter{Match: catalogv1.PlexMatchAll, Rules: []catalogv1.PlexFilterRule{
			{Field: "episode.audioLanguage", Operator: catalogv1.PlexOpIs, Value: "en"},
			{Field: "show.genre", Operator: catalogv1.PlexOpIs, Value: "Anime"},
		}},
		Sort: &catalogv1.PlexSort{Field: "titleSort"},
	}
}

func refNetflix() catalogv1.PlexCollectionSpec {
	return catalogv1.PlexCollectionSpec{
		Library: "Clustarr TV", Title: "Netflix", ItemType: catalogv1.PlexItemShow,
		Filter: &catalogv1.PlexFilter{Match: catalogv1.PlexMatchAll, Rules: []catalogv1.PlexFilterRule{
			{Field: "show.network", Operator: catalogv1.PlexOpIs, Value: "Netflix"},
		}},
	}
}

func refUP() catalogv1.PlexCollectionSpec {
	return catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "UP", ItemType: catalogv1.PlexItemMovie,
		Filter: &catalogv1.PlexFilter{Match: catalogv1.PlexMatchAny, Rules: []catalogv1.PlexFilterRule{
			{Field: "title", Operator: catalogv1.PlexOpIs, Value: "Seven Up!"},
			{Match: catalogv1.PlexMatchAll, Rules: []catalogv1.PlexCondition{
				{Field: "genre", Operator: catalogv1.PlexOpIs, Value: "Documentary"},
				{Field: "title", Operator: catalogv1.PlexOpContains, Value: "Up"},
			}},
		}},
	}
}

// editorValues reads the editor form (#collection-editor) out of a page as
// a browser would submit it: named inputs, checked checkboxes and
// textareas, in document order.
func editorValues(t *testing.T, body string) url.Values {
	t.Helper()
	return formValues(t, body, "collection-editor")
}

// formValues is what the browser posts from the form with id in body: its
// named inputs, ticked boxes and textareas.
func formValues(t *testing.T, body, id string) url.Values {
	t.Helper()
	doc, err := xhtml.Parse(strings.NewReader(body))
	require.NoError(t, err)
	attr := func(n *xhtml.Node, k string) (string, bool) {
		for _, a := range n.Attr {
			if a.Key == k {
				return a.Val, true
			}
		}
		return "", false
	}
	var form *xhtml.Node
	var find func(*xhtml.Node)
	find = func(n *xhtml.Node) {
		if form != nil {
			return
		}
		if n.Type == xhtml.ElementNode && n.Data == "form" {
			if got, _ := attr(n, "id"); got == id {
				form = n
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			find(c)
		}
	}
	find(doc)
	require.NotNil(t, form, "no #%s form in the page", id)
	out := url.Values{}
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode {
			name, named := attr(n, "name")
			_, disabled := attr(n, "disabled")
			switch {
			case !named || disabled:
			case n.Data == "input":
				typ, _ := attr(n, "type")
				_, checked := attr(n, "checked")
				if (typ == "checkbox" || typ == "radio") && !checked {
					break
				}
				v, _ := attr(n, "value")
				if (typ == "checkbox" || typ == "radio") && v == "" {
					v = "on"
				}
				out.Add(name, v)
			case n.Data == "textarea":
				var b strings.Builder
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					b.WriteString(c.Data)
				}
				out.Add(name, b.String())
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(form)
	return out
}

func postHTMXTo(t *testing.T, srv *ui.Server, path string, form url.Values) *http.Response {
	t.Helper()
	rec := postHTMX(t, srv, path, form)
	return rec.Result()
}

func bodyOf(t *testing.T, r *http.Response) string {
	t.Helper()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := r.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return b.String()
}

func TestCollectionsPageListsByLibrary(t *testing.T) {
	synced := func(reason string, items int32) catalogv1.PlexCollectionStatus {
		return catalogv1.PlexCollectionStatus{ItemCount: items, Conditions: []metav1.Condition{{
			Type: catalogv1.PlexCollectionConditionSynced, Status: metav1.ConditionTrue, Reason: reason, Message: reason,
			LastTransitionTime: metav1.Now(),
		}}}
	}
	anime, netflix, up := plexCollection("anime-dubbed", refAnimeDubbed()), plexCollection("netflix", refNetflix()), plexCollection("up", refUP())
	anime.Status, netflix.Status, up.Status = synced("Adopted", 259), synced("Synced", 23), synced("Adopted", 8)
	srv, _ := collectionsServer(t, nil, anime, netflix, up)

	rec := get(t, srv, "/library/collections")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	for _, want := range []string{
		"Clustarr Movies", "Clustarr TV", "Anime Dubbed", "Netflix", "UP", "259", "23", "Adopted",
		"Audio Language is en and Genre is Anime",
		html.EscapeString(`Title is "Seven Up!" or (Genre is Documentary and Title contains "Up")`),
	} {
		assert.Contains(t, body, want)
	}
	assert.Less(t, strings.Index(body, "Clustarr Movies"), strings.Index(body, "Clustarr TV"), "libraries in order")
	assert.Contains(t, body, `href="/library/collections/clustarr-system/up/edit"`)
}

func TestParseCollectionFormRoundTripsTheReferences(t *testing.T) {
	for name, spec := range map[string]catalogv1.PlexCollectionSpec{
		"anime-dubbed": refAnimeDubbed(), "netflix": refNetflix(), "up": refUP(),
	} {
		t.Run(name, func(t *testing.T) {
			srv, c := collectionsServer(t, nil, plexCollection(name, spec))
			rec := get(t, srv, "/library/collections/"+pcolNS+"/"+name+"/edit")
			require.Equal(t, http.StatusOK, rec.Code)
			values := editorValues(t, rec.Body.String())

			rec = post(t, srv, "/library/collections/"+pcolNS+"/"+name, values)
			require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
			var got catalogv1.PlexCollection
			require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: name}, &got))
			assert.Equal(t, spec, got.Spec)
		})
	}
}

func TestEditorOps(t *testing.T) {
	srv, _ := collectionsServer(t, nil, plexCollection("up", refUP()))
	values := editorValues(t, get(t, srv, "/library/collections/"+pcolNS+"/up/edit").Body.String())

	op := func(op, at string) (int, url.Values) {
		r := postHTMXTo(t, srv, "/library/collections/editor?op="+op+"&at="+url.QueryEscape(at), values)
		body := bodyOf(t, r)
		if r.StatusCode != http.StatusOK {
			return r.StatusCode, nil
		}
		return r.StatusCode, editorValues(t, body)
	}

	code, v := op("add-rule", "")
	require.Equal(t, http.StatusOK, code)
	assert.NotEmpty(t, v.Get("rule.2.field"), "a new top-level condition")
	assert.NotEmpty(t, v.Get("rule.2.operator"))

	code, v = op("add-group", "")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "all", v.Get("rule.2.match"))
	assert.NotEmpty(t, v.Get("rule.2.0.field"))

	code, v = op("add-rule", "1")
	require.Equal(t, http.StatusOK, code)
	assert.NotEmpty(t, v.Get("rule.1.2.field"), "a new condition in the group")

	code, v = op("remove", "1.0")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "Up", v.Get("rule.1.0.value"), "the group's second condition moves up")
	assert.Empty(t, v.Get("rule.1.1.field"))

	code, _ = op("remove", "9")
	assert.Equal(t, http.StatusBadRequest, code)
}

func newSmartForm(rules map[string]string) url.Values {
	v := url.Values{
		"library": {"Clustarr Movies"}, "title": {"Docs"}, "itemType": {"movie"}, "kind": {"smart"}, "match": {"all"},
	}
	for k, val := range rules {
		v.Set(k, val)
	}
	return v
}

func TestCreateCollection(t *testing.T) {
	srv, c := collectionsServer(t, nil)
	rec := post(t, srv, "/library/collections", newSmartForm(map[string]string{
		"rule.0.field": "genre", "rule.0.operator": "is", "rule.0.value": "Documentary",
	}))
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, "/library/collections", rec.Header().Get("Location"))

	var got catalogv1.PlexCollection
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "docs"}, &got))
	assert.Equal(t, "Docs", got.Spec.Title)
	require.NotNil(t, got.Spec.Filter)
	assert.Equal(t, []catalogv1.PlexFilterRule{{Field: "genre", Operator: catalogv1.PlexOpIs, Value: "Documentary"}}, got.Spec.Filter.Rules)
}

func TestCreateRejectsAnInvalidSpecWithoutWriting(t *testing.T) {
	srv, c := collectionsServer(t, nil)
	rec := post(t, srv, "/library/collections", newSmartForm(map[string]string{
		"rule.0.field": "genre", "rule.0.operator": "contains", "rule.0.value": "Doc",
	}))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "filter.rules[0]")
	assert.Contains(t, rec.Body.String(), `id="collection-editor"`, "the editor comes back with the error")

	var list catalogv1.PlexCollectionList
	require.NoError(t, c.List(t.Context(), &list))
	assert.Empty(t, list.Items)
}

func TestDeleteCollection(t *testing.T) {
	srv, c := collectionsServer(t, nil, plexCollection("up", refUP()))
	rec := postHTMX(t, srv, "/library/collections/"+pcolNS+"/up/delete", url.Values{})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "collections-changed", rec.Header().Get("HX-Trigger"))
	err := c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "up"}, &catalogv1.PlexCollection{})
	assert.Error(t, err)
}

// TestTheEditorDeletesAndGoesBackToTheList: a touch screen's rows have no
// "…" (2026-11-28, the designer's round 5), so the editor carries Delete,
// which goes back to the list once done.
func TestTheEditorDeletesAndGoesBackToTheList(t *testing.T) {
	srv, c := collectionsServer(t, nil, plexCollection("up", refUP()))
	body := get(t, srv, "/library/collections/"+pcolNS+"/up/edit").Body.String()
	del := requireTag(t, body, `data-editor-delete`, `hx-post="/library/collections/`+pcolNS+`/up/delete"`, `hx-confirm=`)
	assert.Contains(t, del, `&#34;return&#34;:&#34;/library/collections&#34;`)
	assert.NotContains(t, get(t, srv, "/library/collections/new").Body.String(), "data-editor-delete", "a new collection has nothing to delete")

	rec := postHTMX(t, srv, "/library/collections/"+pcolNS+"/up/delete", url.Values{"return": {"/library/collections"}})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "/library/collections", rec.Header().Get("HX-Redirect"))
	assert.Error(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "up"}, &catalogv1.PlexCollection{}))
}

func TestValueSuggestions(t *testing.T) {
	// Asked of the data service: the values the library's tabs carry.
	srv, _ := collectionsServerWith(t, nil, withArtBase,
		libSeries(pcolNS, "a", "A", 0, func(s *catalogv1.Series) {
			s.Status.Metadata.Genres, s.Status.Metadata.SubGenres = []string{"Drama", "Anime"}, []string{"Dark Comedy"}
			s.Status.Metadata.Networks, s.Status.Metadata.Keywords = []string{"Netflix", "HBO"}, []string{"time travel"}
		}),
		libSeries(pcolNS, "b", "B", 0, func(s *catalogv1.Series) { s.Status.Metadata.Genres = []string{"Anime"} }),
		libMovie(pcolNS, "m", "M", 0, func(m *catalogv1.Movie) {
			m.Status.Metadata.Genres, m.Status.Metadata.Studios, m.Status.Metadata.Keywords = []string{"Documentary"}, []string{"Pixar", "A24"}, []string{"heist"}
		}),
	)

	// One list per request, asked by a value box's first focus
	// (R4-collections-users-2): one datalist, nothing else.
	list := func(itemType, field string) string {
		rec := get(t, srv, "/library/collections/suggest?itemType="+itemType+"&field="+url.QueryEscape(field))
		require.Equal(t, http.StatusOK, rec.Code, field)
		body := rec.Body.String()
		require.Equal(t, 1, strings.Count(body, "<datalist"), "one list: %s", body)
		return body
	}
	assertOptions(t, list("show", "show.genre"), "suggest-show-genre", "Anime", "Dark Comedy", "Drama")
	assertOptions(t, list("show", "show.network"), "suggest-show-network", "HBO", "Netflix")
	assertOptions(t, list("show", "show.label"), "suggest-show-label", "time travel")
	assertOptions(t, list("movie", "studio"), "suggest-studio", "A24", "Pixar")
	assertOptions(t, list("movie", "genre"), "suggest-genre", "Documentary")
	assertOptions(t, list("movie", "label"), "suggest-label", "heist")
	require.Contains(t, list("movie", "audioLanguage"), `<option value="en">`)

	assert.Equal(t, http.StatusNotFound, get(t, srv, "/library/collections/suggest?itemType=movie&field=title").Code, "a field with no list")
	assert.Equal(t, http.StatusNotFound, get(t, srv, "/library/collections/suggest?itemType=movie&field=show.genre").Code, "another type's field")
	assert.Equal(t, http.StatusNotFound, get(t, srv, "/library/collections/suggest?field=genre").Code, "no item type")
}

// The editor's page ships its value lists' wrapper empty, and a value box
// of a field with a list names that list and asks for it once, at its
// first focus, never again while the list is there (R4-collections-users-2:
// 599 KB and 9,258 options at load).
func TestTheEditorAsksForAValueListWhenABoxFirstTakesTheFocus(t *testing.T) {
	srv, _ := collectionsServerWith(t, nil, withArtBase,
		libMovie(pcolNS, "m", "M", 0, func(m *catalogv1.Movie) { m.Status.Metadata.Genres = []string{"Documentary"} }),
		plexCollection("up", refUP()))
	page := get(t, srv, "/library/collections/"+pcolNS+"/up/edit").Body.String()
	start := strings.Index(page, `<div id="collection-suggest-lists"`)
	require.GreaterOrEqual(t, start, 0)
	wrapper := page[start : start+strings.Index(page[start:], "</div>")]
	assert.NotContains(t, wrapper, "<option")
	assert.NotContains(t, page, "<datalist")

	require.Equal(t, "/library/collections/suggest?field=genre&itemType=movie", views.SuggestionPath(pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE, "genre"))
	box := requireTag(t, page, `list="suggest-genre"`,
		`hx-get="/library/collections/suggest?field=genre&amp;itemType=movie"`,
		`hx-target="#collection-suggest-lists"`, `hx-swap="beforeend"`, `hx-params="none"`)
	assert.Contains(t, box, `hx-trigger="focus[!document.getElementById(&#39;suggest-genre&#39;)] once"`)
	title := tagWith(t, page, `name="rule.0.value"`)
	assert.NotContains(t, title, `hx-get`, "a title box has no list to ask for")
	assert.NotContains(t, title, `list=`)
}

// assertOptions finds a datalist by id and checks its options, in order.
func assertOptions(t *testing.T, body, id string, want ...string) {
	t.Helper()
	start := strings.Index(body, `<datalist id="`+id+`"`)
	require.GreaterOrEqual(t, start, 0, "no datalist %s", id)
	end := strings.Index(body[start:], "</datalist>")
	require.Greater(t, end, 0)
	list := body[start : start+end]
	var got []string
	for _, part := range strings.Split(list, `<option value="`)[1:] {
		got = append(got, html.UnescapeString(part[:strings.Index(part, `"`)]))
	}
	assert.Equal(t, want, got, id)
}

func refGhibli() catalogv1.PlexCollectionSpec {
	return catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "Studio Ghibli Essentials", ItemType: catalogv1.PlexItemMovie,
		Members: &catalogv1.PlexMembers{Items: []catalogv1.PlexMember{
			{Kind: "Movie", Name: "spirited-away-2001"},
			{Kind: "Movie", Name: "my-neighbor-totoro-1988"},
		}},
		Summary:    ptr.To("Every Ghibli film worth a rewatch."),
		SortTitle:  ptr.To("Ghibli 00"),
		Poster:     &catalogv1.PlexImage{URL: "https://image.tmdb.org/t/p/original/poster.jpg"},
		Background: &catalogv1.PlexImage{URL: "https://image.tmdb.org/t/p/original/bg.jpg"},
		Settings:   &catalogv1.PlexCollectionSettings{Mode: catalogv1.PlexModeHideItems, Order: catalogv1.PlexOrderReleaseDate},
		Visibility: &catalogv1.PlexVisibility{LibraryRecommended: true, Home: true},
	}
}

func withArtBase(o *ui.Options) {
	o.Plex = &ui.PlexOptions{ExternalURL: "https://clustarr.k8s.appkins.io"}
}

func TestParseCollectionFormNormalAndPresentation(t *testing.T) {
	srv, c := collectionsServerWith(t, nil, withArtBase, plexCollection("ghibli", refGhibli()))
	edit := "/library/collections/" + pcolNS + "/ghibli/edit"
	save := "/library/collections/" + pcolNS + "/ghibli"
	current := func() catalogv1.PlexCollectionSpec {
		var got catalogv1.PlexCollection
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "ghibli"}, &got))
		return got.Spec
	}

	values := editorValues(t, get(t, srv, edit).Body.String())
	rec := post(t, srv, save, values)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, refGhibli(), current(), "the normal collection and its presentation round-trip")

	// "Keep Plex's" leaves the settings out; visibility unmanaged leaves it out.
	values = editorValues(t, get(t, srv, edit).Body.String())
	values.Set("settings.mode", "")
	values.Set("settings.order", "")
	values.Del("visibility.managed")
	require.Equal(t, http.StatusSeeOther, post(t, srv, save, values).Code)
	got := current()
	assert.Nil(t, got.Settings)
	assert.Nil(t, got.Visibility)

	// Managed, with Home alone ticked.
	values = editorValues(t, get(t, srv, edit).Body.String())
	values.Set("visibility.managed", "1")
	values.Del("visibility.libraryRecommended")
	values.Del("visibility.friendsHome")
	values.Set("visibility.home", "1")
	require.Equal(t, http.StatusSeeOther, post(t, srv, save, values).Code)
	assert.Equal(t, &catalogv1.PlexVisibility{Home: true}, current().Visibility)
}

func TestMemberSearchListsOnlyTheCollectionsType(t *testing.T) {
	srv, _ := collectionsServerWith(t, nil, withArtBase,
		libMovie(pcolNS, "my-neighbor-totoro-1988", "My Neighbor Totoro", 1988, nil),
		libSeries(pcolNS, "totoro-tales", "Totoro Tales", 0, nil),
	)
	body := get(t, srv, "/library/collections/members?itemType=movie&q=tot").Body.String()
	assert.Contains(t, body, "My Neighbor Totoro")
	assert.Contains(t, body, "op=add-member&amp;at=Movie%2Fmy-neighbor-totoro-1988")
	assert.NotContains(t, body, "Totoro Tales")

	shows := get(t, srv, "/library/collections/members?itemType=show&q=tot").Body.String()
	assert.Contains(t, shows, "Totoro Tales")
	assert.NotContains(t, shows, "My Neighbor Totoro")
}

func TestEditorMemberOps(t *testing.T) {
	srv, _ := collectionsServerWith(t, nil, withArtBase, plexCollection("ghibli", refGhibli()))
	values := editorValues(t, get(t, srv, "/library/collections/"+pcolNS+"/ghibli/edit").Body.String())
	op := func(v url.Values, op, at string) (int, url.Values) {
		r := postHTMXTo(t, srv, "/library/collections/editor?op="+op+"&at="+url.QueryEscape(at), v)
		body := bodyOf(t, r)
		if r.StatusCode != http.StatusOK {
			return r.StatusCode, nil
		}
		return r.StatusCode, editorValues(t, body)
	}

	code, v := op(values, "add-member", "Movie/kikis-delivery-service-1989")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "kikis-delivery-service-1989", v.Get("member.2.name"))
	assert.Equal(t, "Movie", v.Get("member.2.kind"))

	code, v = op(v, "add-member", "Movie/kikis-delivery-service-1989")
	require.Equal(t, http.StatusOK, code)
	assert.Empty(t, v.Get("member.3.name"), "a member is added once")

	code, v = op(v, "remove-member", "0")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "my-neighbor-totoro-1988", v.Get("member.0.name"))
	assert.Empty(t, v.Get("member.2.name"))
}

func TestImagePreviewOnlyForAllowedHosts(t *testing.T) {
	proxied := refGhibli()
	other := refGhibli()
	other.Poster = &catalogv1.PlexImage{URL: "https://images.example.com/poster.jpg"}
	other.Background = nil
	srv, _ := collectionsServerWith(t, nil, withArtBase, plexCollection("proxied", proxied), plexCollection("other", other))

	body := get(t, srv, "/library/collections/"+pcolNS+"/proxied/edit").Body.String()
	assert.Contains(t, body, "/art/search?src="+url.QueryEscape("https://image.tmdb.org/t/p/original/poster.jpg"))

	body = get(t, srv, "/library/collections/"+pcolNS+"/other/edit").Body.String()
	assert.NotContains(t, body, "/art/search?src=")
	assert.Equal(t, "https://images.example.com/poster.jpg", editorValues(t, body).Get("poster.url"), "the URL is kept")
}

func TestCreateRefusesAnImageURLTheRuleRefuses(t *testing.T) {
	srv, c := collectionsServerWith(t, nil, withArtBase)
	form := newSmartForm(map[string]string{"rule.0.field": "genre", "rule.0.operator": "is", "rule.0.value": "Documentary"})
	form.Set("poster.url", "https://10.0.0.5/x.jpg")
	rec := post(t, srv, "/library/collections", form)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "not a public address")

	var list catalogv1.PlexCollectionList
	require.NoError(t, c.List(t.Context(), &list))
	assert.Empty(t, list.Items)
}

func TestUpdateRefusesASpecEditedSinceTheEditorOpened(t *testing.T) {
	srv, c := collectionsServerWith(t, nil, withArtBase, plexCollection("ghibli", refGhibli()))
	values := editorValues(t, get(t, srv, "/library/collections/"+pcolNS+"/ghibli/edit").Body.String())
	assert.Equal(t, "1", values.Get("generation"))

	// Someone else's edit moves the generation (the fake client does not).
	var pc catalogv1.PlexCollection
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "ghibli"}, &pc))
	pc.Spec.Title = "Ghibli (theirs)"
	pc.Generation = 2
	require.NoError(t, c.Update(t.Context(), &pc))

	values.Set("title", "Ghibli (mine)")
	rec := post(t, srv, "/library/collections/"+pcolNS+"/ghibli", values)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "edited since this editor opened it")
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "ghibli"}, &pc))
	assert.Equal(t, "Ghibli (theirs)", pc.Spec.Title)
}

func TestTheSortIsAChoiceOfTheItemTypesKeys(t *testing.T) {
	srv, c := collectionsServerWith(t, nil, withArtBase)
	show := get(t, srv, "/library/collections/new?itemType=show").Body.String()
	assert.Contains(t, show, "Last Episode Date Added")
	assert.Contains(t, show, "Plex&#39;s own")

	form := newSmartForm(map[string]string{"rule.0.field": "genre", "rule.0.operator": "is", "rule.0.value": "Documentary"})
	form.Set("sort.field", "keep")
	form.Set("sort.descending", "1")
	rec := post(t, srv, "/library/collections", form)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "sort.descending")

	form.Set("sort.field", "unviewedLeafCount")
	rec = post(t, srv, "/library/collections", form)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "sort.field")

	var list catalogv1.PlexCollectionList
	require.NoError(t, c.List(t.Context(), &list))
	assert.Empty(t, list.Items)
}

func TestTheListShowsThePoster(t *testing.T) {
	srv, _ := collectionsServerWith(t, nil, withArtBase, plexCollection("ghibli", refGhibli()), plexCollection("up", refUP()))
	body := get(t, srv, "/library/collections").Body.String()
	assert.Contains(t, body, "/art/search?src="+url.QueryEscape("https://image.tmdb.org/t/p/original/poster.jpg"))
}

func TestCreateNamesATitleWithoutLatinLetters(t *testing.T) {
	srv, c := collectionsServerWith(t, nil, withArtBase)
	form := newSmartForm(map[string]string{"rule.0.field": "genre", "rule.0.operator": "is", "rule.0.value": "Documentary"})
	form.Set("title", "ポケモン")
	rec := post(t, srv, "/library/collections", form)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var list catalogv1.PlexCollectionList
	require.NoError(t, c.List(t.Context(), &list))
	require.Len(t, list.Items, 1)
	assert.Equal(t, actions.PlexCollectionName("ポケモン"), list.Items[0].Name)
	assert.Equal(t, "ポケモン", list.Items[0].Spec.Title)
}

// fullSpecs are a smart, a normal and a TMDB collection that between them
// set every field of the spec.
func fullSpecs() []catalogv1.PlexCollectionSpec {
	smart := refUP()
	smart.Sort = &catalogv1.PlexSort{Field: "addedAt", Descending: true}
	smart.Limit = ptr.To[int32](25)
	smart.Summary = ptr.To("Every Up film.")
	smart.SortTitle = ptr.To("Up 00")
	smart.Poster = &catalogv1.PlexImage{URL: "https://image.tmdb.org/t/p/original/up.jpg"}
	smart.Background = &catalogv1.PlexImage{URL: "https://image.tmdb.org/t/p/original/up-bg.jpg"}
	smart.Settings = &catalogv1.PlexCollectionSettings{Mode: catalogv1.PlexModeShowCollectionAndItems}
	smart.Visibility = &catalogv1.PlexVisibility{FriendsHome: true}
	smart.Labels = []string{"kids"}
	smart.Topics = []string{"documentaries", "Up series"}
	return []catalogv1.PlexCollectionSpec{smart, refGhibli(), refUpCollection(), refRecommended(), refRecommendedRows(), refGhibliSmart(), refRecommendedSmart()}
}

// refGhibliSmart is a normal collection kept in Plex as a smart collection
// of its members: its smart, unwatched and sort, and a topic, all the form's.
func refGhibliSmart() catalogv1.PlexCollectionSpec {
	c := refGhibli()
	c.Title = "Ghibli smart"
	c.Settings = &catalogv1.PlexCollectionSettings{Mode: catalogv1.PlexModeHideItems}
	c.Members.Smart = &catalogv1.PlexSmart{Unwatched: true}
	c.Sort = &catalogv1.PlexSort{Field: "random"}
	c.Topics = []string{"animation"}
	return c
}

// refRecommendedSmart is a declaration for everyone whose collections are
// smart, under one title: its smart, unwatched and sort are the form's, its
// rows and everyone are not.
func refRecommendedSmart() catalogv1.PlexCollectionSpec {
	return catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "Recommended Movies", ItemType: catalogv1.PlexItemMovie,
		Recommended: &catalogv1.PlexRecommended{Everyone: true, Limit: 20, Rows: 3, Smart: &catalogv1.PlexSmart{Unwatched: true}},
		Sort:        &catalogv1.PlexSort{Field: "random", Descending: true},
	}
}

// refRecommended is a recommended collection's, with the members the
// manager wrote.
func refRecommended() catalogv1.PlexCollectionSpec {
	return catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "Family night", ItemType: catalogv1.PlexItemMovie,
		Recommended: &catalogv1.PlexRecommended{
			Users: []string{"ann", "bo"}, Prompt: "lighter things for a weeknight", Limit: 12,
			URL: "http://llm.example:8080", Model: "qwen",
		},
		Members: &catalogv1.PlexMembers{Items: []catalogv1.PlexMember{{Kind: "Movie", Name: "spirited-away-2001"}}},
	}
}

// refRecommendedRows is a recommended collection of one person with more
// than one row, a label and a content rating: all are the manager's or the
// file's, not the form's, and an edit must leave them.
func refRecommendedRows() catalogv1.PlexCollectionSpec {
	rating := "PG-13"
	return catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "Ann's picks", ItemType: catalogv1.PlexItemMovie,
		Recommended:   &catalogv1.PlexRecommended{Users: []string{"ann"}, Limit: 20, Rows: 3},
		Labels:        []string{"rec-ann"},
		ContentRating: &rating,
	}
}

// refUpCollection is a TMDB collection's, with the title left to TMDB.
func refUpCollection() catalogv1.PlexCollectionSpec {
	return catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", ItemType: catalogv1.PlexItemMovie,
		TMDBCollection: &catalogv1.PlexTMDBCollection{ID: 95051},
		Settings:       &catalogv1.PlexCollectionSettings{Mode: catalogv1.PlexModeHideItems, Order: catalogv1.PlexOrderReleaseDate},
	}
}

func TestCreateATMDBCollection(t *testing.T) {
	srv, c := collectionsServer(t, nil)
	form := url.Values{
		"library": {"Clustarr Movies"}, "itemType": {"movie"}, "kind": {"tmdb"},
		"tmdb.id": {"https://www.themoviedb.org/collection/95051-the-up-collection"}, "settings.mode": {"hideItems"},
		// What the editor still posts of the other kinds is not read.
		"match": {"all"}, "rule.0.field": {"genre"}, "rule.0.operator": {"is"}, "rule.0.value": {"Documentary"},
	}
	rec := post(t, srv, "/library/collections", form)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())

	var got catalogv1.PlexCollection
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "tmdb-collection-95051"}, &got),
		"without a title the resource is named for the collection's id")
	assert.Equal(t, &catalogv1.PlexTMDBCollection{ID: 95051}, got.Spec.TMDBCollection)
	assert.Nil(t, got.Spec.Filter)
	assert.Nil(t, got.Spec.Members)
	assert.Empty(t, got.Spec.Title, "the title is left to TMDB")
	assert.Equal(t, catalogv1.PlexModeHideItems, got.Spec.Settings.Mode)

	list := get(t, srv, "/library/collections").Body.String()
	assert.Contains(t, list, "TMDB collection 95051", "listed by its id while it has no title of its own")

	// A title names the resource as for any collection, and a bare number is an id too.
	form.Set("title", "The Up Collection")
	form.Set("tmdb.id", "95051")
	rec = post(t, srv, "/library/collections", form)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "the-up-collection"}, &got))
	assert.Equal(t, int64(95051), got.Spec.TMDBCollection.ID)
}

func TestCreateARecommendedCollectionSendsNoMembers(t *testing.T) {
	srv, c := collectionsServer(t, nil)
	form := url.Values{
		"library": {"Clustarr Movies"}, "itemType": {"movie"}, "kind": {"recommended"}, "title": {"Family night"},
		"recommended.users": {"ann\n bo \n"}, "recommended.prompt": {"lighter things"}, "recommended.limit": {"12"},
		// What the editor of another kind posted is not read.
		"member.0.kind": {"Movie"}, "member.0.name": {"spirited-away-2001"},
	}
	rec := post(t, srv, "/library/collections", form)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var got catalogv1.PlexCollection
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "family-night"}, &got))
	assert.Equal(t, &catalogv1.PlexRecommended{Users: []string{"ann", "bo"}, Prompt: "lighter things", Limit: 12}, got.Spec.Recommended)
	assert.Nil(t, got.Spec.Members, "the manager writes them")
	assert.Nil(t, got.Spec.Filter)

	for name, f := range map[string]url.Values{
		"a limit of 0": {"library": {"Clustarr Movies"}, "itemType": {"movie"}, "kind": {"recommended"}, "title": {"X"}, "recommended.limit": {"0"}},
		"seasons":      {"library": {"Clustarr TV"}, "itemType": {"season"}, "kind": {"recommended"}, "title": {"X"}},
		"a long limit": {"library": {"Clustarr Movies"}, "itemType": {"movie"}, "kind": {"recommended"}, "title": {"X"}, "recommended.limit": {"101"}},
	} {
		rec := post(t, srv, "/library/collections", f)
		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
		assert.Contains(t, rec.Body.String(), "recommended", name)
	}
}

func TestATMDBCollectionNeedsAnIDAndHoldsMovies(t *testing.T) {
	srv, c := collectionsServer(t, nil)
	for name, form := range map[string]url.Values{
		"no id":         {"library": {"Clustarr Movies"}, "itemType": {"movie"}, "kind": {"tmdb"}},
		"not a number":  {"library": {"Clustarr Movies"}, "itemType": {"movie"}, "kind": {"tmdb"}, "tmdb.id": {"the-up-collection"}},
		"a TV library":  {"library": {"Clustarr TV"}, "itemType": {"show"}, "kind": {"tmdb"}, "tmdb.id": {"95051"}},
		"a movie's URL": {"library": {"Clustarr Movies"}, "itemType": {"movie"}, "kind": {"tmdb"}, "tmdb.id": {"https://www.themoviedb.org/movie/51863-seven-up"}},
	} {
		rec := post(t, srv, "/library/collections", form)
		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
		assert.Contains(t, rec.Body.String(), "tmdbCollection", name)
	}
	var list catalogv1.PlexCollectionList
	require.NoError(t, c.List(t.Context(), &list))
	assert.Empty(t, list.Items, "nothing was written")
}

// Every field of PlexCollectionSpec is set by one of fullSpecs, so a field
// added to the spec fails here until the editor carries it: the editor
// replaces the whole spec, and a field it does not read would be erased.
func TestFullSpecsSetEverySpecField(t *testing.T) {
	ty := reflect.TypeOf(catalogv1.PlexCollectionSpec{})
	for i := range ty.NumField() {
		set := false
		for _, s := range fullSpecs() {
			if !reflect.ValueOf(s).Field(i).IsZero() {
				set = true
			}
		}
		assert.True(t, set, "PlexCollectionSpec.%s: no fullSpecs sets it, so the editor's round trip does not cover it", ty.Field(i).Name)
	}
}

func TestTheEditorRoundTripsEverySpecField(t *testing.T) {
	for _, spec := range fullSpecs() {
		t.Run(spec.Title, func(t *testing.T) {
			srv, c := collectionsServerWith(t, nil, withArtBase, plexCollection("full", spec))
			values := editorValues(t, get(t, srv, "/library/collections/"+pcolNS+"/full/edit").Body.String())
			rec := post(t, srv, "/library/collections/"+pcolNS+"/full", values)
			require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
			var got catalogv1.PlexCollection
			require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "full"}, &got))
			assert.Equal(t, spec, got.Spec)
		})
	}
}

// An answer to an editor op holds no value list (the page's own, outside
// #collection-editor: 558 KB of options for three conditions), and marks
// the control the focus goes to with autofocus, which htmx focuses on swap
// (2026-12-08): the new row's field after an add, the group's Add a
// condition button after a remove, the control that asked after a redraw.
func TestAnEditorAnswerHoldsNoValueListAndFocusesWhereTheOpWas(t *testing.T) {
	srv, _ := collectionsServerWith(t, nil, withArtBase,
		libMovie(pcolNS, "m", "M", 0, func(m *catalogv1.Movie) { m.Status.Metadata.Genres = []string{"Documentary"} }))
	page := get(t, srv, "/library/collections/new?itemType=movie").Body.String()
	require.NotContains(t, page, `<datalist`, "a box asks for its list (R4-collections-users-2)")
	require.Contains(t, page, `id="collection-suggest-lists"`, "every list stands in one wrapper")
	form := editorValues(t, page)

	answer := func(op, at string, v url.Values) string {
		return bodyOf(t, postHTMXTo(t, srv, "/library/collections/editor?op="+op+"&at="+url.QueryEscape(at), v))
	}
	focused := func(body string) string {
		return strings.Join(regexp.MustCompile(`<[^>]*autofocus[^>]*>`).FindAllString(body, -1), "\n")
	}

	added := answer("add-rule", "", form)
	assert.NotContains(t, added, "<datalist")
	assert.NotContains(t, added, "<option")
	assert.Contains(t, focused(added), `data-templ-controls="filter-rule.1.field"`, "the new row's first field control")
	assert.Equal(t, 1, strings.Count(added, "autofocus"))

	group := answer("add-group", "", editorValues(t, added))
	assert.Contains(t, focused(group), `data-templ-controls="filter-rule.2.0.field"`)
	inGroup := answer("add-rule", "2", editorValues(t, group))
	assert.Contains(t, focused(inGroup), `data-templ-controls="filter-rule.2.1.field"`)

	removed := answer("remove", "0", editorValues(t, inGroup))
	assert.Contains(t, focused(removed), `data-editor-op="add-rule"`, "a top-level condition's removal focuses the filter's Add a condition")
	assert.NotContains(t, focused(removed), `/library/collections/editor?op=add-rule&amp;at=1`)
	removedNested := answer("remove", "1.1", editorValues(t, removed))
	assert.Contains(t, focused(removedNested), `at=1"`, "a group's own Add a condition button")

	refreshed := editorValues(t, added)
	refreshed.Set("focus", "rule.0.field")
	assert.Contains(t, focused(answer("refresh", "", refreshed)), `data-templ-controls="filter-rule.0.field"`)

	// A change of item type empties the page's lists out of band, and
	// carries none of the new type's.
	refreshed.Set("focus", "itemType")
	refreshed.Set("itemType", "show")
	typed := answer("refresh", "", refreshed)
	assert.Contains(t, typed, `hx-swap-oob="true"`)
	assert.NotContains(t, typed, `<datalist`)
	assert.Contains(t, focused(typed), `data-templ-controls="collection-itemType"`)
}

// A change of item type empties the page's value lists in one wrapper, out of band
// (R3-carried-review-05e-2, R4-collections-users-2): the old type's lists go, so a box of the new
// type asks for its own; the lists swapped one by one had a key the old type's page lacked with no
// target (htmx:oobErrorNoTarget).
func TestATypeChangeEmptiesTheValueListsInOneWrapper(t *testing.T) {
	srv, _ := collectionsServerWith(t, nil, withArtBase,
		libMovie(pcolNS, "m", "M", 0, func(m *catalogv1.Movie) { m.Status.Metadata.Genres = []string{"Documentary"} }),
		libSeries(pcolNS, "a", "A", 0, func(s *catalogv1.Series) { s.Status.Metadata.Genres = []string{"Drama"} }))
	page := get(t, srv, "/library/collections/new?itemType=movie").Body.String()
	require.Contains(t, page, `id="collection-suggest-lists"`)

	form := editorValues(t, page)
	form.Set("focus", "itemType")
	form.Set("itemType", "show")
	typed := bodyOf(t, postHTMXTo(t, srv, "/library/collections/editor?op=refresh", form))

	start := strings.Index(typed, `<div id="collection-suggest-lists"`)
	require.GreaterOrEqual(t, start, 0, "the answer carries the wrapper")
	wrapper := typed[start:]
	require.Contains(t, wrapper[:strings.Index(wrapper, ">")], `hx-swap-oob="true"`)
	require.True(t, strings.HasPrefix(wrapper[strings.Index(wrapper, ">")+1:], "</div>"), "the wrapper is empty")
	require.Equal(t, 1, strings.Count(typed, `hx-swap-oob`))
	require.NotContains(t, typed, `<datalist`)
	require.NotContains(t, typed, `list="suggest-genre"`, "no box names the old type's list")
}

// A new collection's Library is a select of the Plex libraries of what it holds, required; an
// existing collection's is a row of text with no input to focus (R3-collections-users-2, -9).
func TestCollectionLibraryIsASelectNewAndTextWhenItExists(t *testing.T) {
	srv, _ := collectionsServerWith(t, nil, withArtBase, plexCollection("ghibli", refGhibli()))
	fresh := get(t, srv, "/library/collections/new?itemType=movie").Body.String()
	require.Contains(t, fresh, `name="library"`)
	require.NotContains(t, fresh, `<input id="collection-library"`, "no free-text box")
	require.Contains(t, fresh, `Choose…`)

	edit := get(t, srv, "/library/collections/"+pcolNS+"/ghibli/edit").Body.String()
	require.NotContains(t, edit, `id="collection-library"`)
	require.Contains(t, edit, `data-readonly-row`)
	require.Regexp(t, `<input type="hidden" name="library" value="Clustarr Movies"`, edit)
	require.NotRegexp(t, `<input[^>]*\breadonly\b[^>]*name="library"`, edit, "no read-only input is left")
	require.NotRegexp(t, `<input[^>]*name="library"[^>]*\breadonly\b`, edit)
}

// An existing collection's Holds and Kind are rows of text like its Library, no pop-up and no
// chevron, and the save posts them unchanged through hidden inputs (R4-collections-users-4).
func TestAnExistingCollectionsFixedFieldsAreRowsAndPostUnchanged(t *testing.T) {
	srv, c := collectionsServerWith(t, nil, withArtBase, plexCollection("up", refUP()))
	edit := get(t, srv, "/library/collections/"+pcolNS+"/up/edit").Body.String()
	for _, row := range []string{"Library", "Holds", "Kind"} {
		assert.Regexp(t, `data-readonly-row[^>]*>\s*<span>`+row+`</span>`, edit, row)
	}
	assert.Contains(t, edit, `<span class="min-w-0 break-words text-right text-label-2">Movies</span>`)
	assert.Contains(t, edit, `<span class="min-w-0 break-words text-right text-label-2">Smart (a filter)</span>`)
	for _, id := range []string{"collection-itemType", "collection-kind", "collection-library"} {
		assert.NotContains(t, edit, `data-templ-controls="`+id+`"`, "no pop-up for %s", id)
	}
	requireTag(t, edit, `name="itemType"`, `type="hidden"`, `value="movie"`)
	requireTag(t, edit, `name="kind"`, `type="hidden"`, `value="smart"`)

	values := editorValues(t, edit)
	assert.Equal(t, []string{"movie"}, values["itemType"])
	assert.Equal(t, []string{"smart"}, values["kind"])
	rec := post(t, srv, "/library/collections/"+pcolNS+"/up", values)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var got catalogv1.PlexCollection
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "up"}, &got))
	assert.Equal(t, refUP(), got.Spec)
}

// A member search with no hit says so, and the empty list's line steps aside while the field has a
// query (R3-collections-users-4).
func TestMemberSearchWithNoHitSaysNoMatches(t *testing.T) {
	srv, _ := collectionsServerWith(t, nil, withArtBase)
	none := get(t, srv, "/library/collections/members?itemType=movie&q=alien").Body.String()
	require.Contains(t, none, `No Matches for “alien”`)
	require.Empty(t, strings.TrimSpace(get(t, srv, "/library/collections/members?itemType=movie&q=").Body.String()), "an empty query answers nothing")
	form := editorValues(t, get(t, srv, "/library/collections/new?itemType=movie").Body.String())
	form.Set("kind", "normal")
	page := bodyOf(t, postHTMXTo(t, srv, "/library/collections/editor?op=refresh", form))
	requireTag(t, page, `data-members-empty`, `[#collection-member-hits:not(:empty)~&]:hidden`)
}

// The member search searches as every search field does (R5-collections-users-3):
// a request per settled query of the box's q alone (not the editor's inherited
// focus), one in flight, the answer's place aria-busy with the Spinner standing
// in it while one is on its way, and an emptied field asking nothing. Holds
// decides the route, in the editor the refresh draws.
func TestMemberSearchIsWiredAsASearchField(t *testing.T) {
	srv, _ := collectionsServerWith(t, nil, withArtBase)
	form := editorValues(t, get(t, srv, "/library/collections/new?itemType=movie").Body.String())
	form.Set("kind", "normal")
	page := bodyOf(t, postHTMXTo(t, srv, "/library/collections/editor?op=refresh", form))
	box := requireTag(t, page, `id="collection-member-search"`,
		`hx-get="/library/collections/members?itemType=movie"`,
		`hx-trigger="input delay:300ms, search"`,
		`hx-target="#collection-member-hits"`,
		`hx-swap="innerHTML"`,
		`hx-params="q"`,
		`hx-sync="this:replace"`,
		`form="collection-member-search-none"`,
	)
	assert.Contains(t, box, `hx-on::config-request="if (!this.value.trim()) { event.preventDefault();`, "an emptied field asks nothing")
	assert.Contains(t, box, `hx-on::before-request="event.detail.target.setAttribute(&#39;aria-busy&#39;, &#39;true&#39;)"`)
	assert.Contains(t, box, `hx-on::after-request="event.detail.target.removeAttribute(&#39;aria-busy&#39;)"`)
	assert.NotContains(t, box, "changed", "a filtered-out empty value would leave htmx's last value behind, and the same query typed again would ask nothing")
	pending := requireTag(t, page, `data-member-pending`, `order-first`, `[#collection-member-hits[aria-busy=true]~&]:flex`)
	assert.Contains(t, pending, "hidden")
	assert.Contains(t, page[strings.Index(page, `data-member-pending`):], `data-slot="spinner"`, "the vendored Spinner")
	assert.Less(t, strings.Index(page, `id="collection-member-hits"`), strings.Index(page, `data-member-pending`), "the pending line follows the answer in the source, for the sibling rule")
	requireTag(t, page, `data-members-empty`, `[#collection-member-hits[aria-busy=true]~&]:hidden`)

	form.Set("itemType", "show")
	shows := bodyOf(t, postHTMXTo(t, srv, "/library/collections/editor?op=refresh", form))
	requireTag(t, shows, `id="collection-member-search"`, `hx-get="/library/collections/members?itemType=show"`)
}
