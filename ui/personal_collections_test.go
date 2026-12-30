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
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

// recommenderWorld is a Movies library holding the recommender's collections
// as the personal collections design makes them: a declaration for everyone
// (smart, one title), three people it is for (Ann has her collection and a
// row beside it, Bo waits, Cy is listed with too few titles), and an
// ordinary collection beside them. TV has a declaration with a {name}.
func recommenderWorld(declared string) []client.Object {
	of := func(name, lib, title string, spec func(*catalogv1.PlexCollectionSpec)) *catalogv1.PlexCollection {
		s := catalogv1.PlexCollectionSpec{Library: lib, Title: title, ItemType: catalogv1.PlexItemMovie}
		if lib == "Clustarr TV" {
			s.ItemType = catalogv1.PlexItemShow
		}
		spec(&s)
		return plexCollection(name, s)
	}
	decl := of("recommended-movies", "Clustarr Movies", declared, func(s *catalogv1.PlexCollectionSpec) {
		s.Recommended = &catalogv1.PlexRecommended{Everyone: true, Rows: 2, Smart: &catalogv1.PlexSmart{}}
		s.Sort = &catalogv1.PlexSort{Field: "random"}
	})
	decl.Status.Recommended = &catalogv1.PlexRecommendedStatus{People: []catalogv1.PlexRecommendedPerson{
		{Name: "Ann", Account: 1, State: catalogv1.PlexRecommendedListed, Evidence: 9, Picks: 12, Collection: "recommended-movies-ann"},
		{Name: "Bo", Account: 2, State: catalogv1.PlexRecommendedWaiting, Evidence: 1},
		{Name: "Cy", Account: 3, State: catalogv1.PlexRecommendedListed, Evidence: 5, Picks: 2, Collection: ""},
	}}
	ann := of("recommended-movies-ann", "Clustarr Movies", "Recommended Movies", func(s *catalogv1.PlexCollectionSpec) {
		s.Recommended = &catalogv1.PlexRecommended{Users: []string{"Ann"}, Smart: &catalogv1.PlexSmart{}}
	})
	ann.Status.ItemCount = 12
	ann.Status.Recommended = &catalogv1.PlexRecommendedStatus{Rows: []catalogv1.PlexRecommendedRow{
		{Kind: "next", Key: "next", Title: "Up next", Collection: "recommended-movies-ann-next", Titles: 8},
	}}
	next := of("recommended-movies-ann-next", "Clustarr Movies", "Up next", func(s *catalogv1.PlexCollectionSpec) {
		s.Members = &catalogv1.PlexMembers{Items: []catalogv1.PlexMember{{Kind: "Movie", Name: "up-2009"}}, Smart: &catalogv1.PlexSmart{}}
	})
	next.Status.ItemCount = 8
	tv := of("recommended-shows", "Clustarr TV", "Recommended Shows for {name}", func(s *catalogv1.PlexCollectionSpec) {
		s.Recommended = &catalogv1.PlexRecommended{Everyone: true}
	})
	return []client.Object{decl, ann, next, tv, plexCollection("up", refUP())}
}

// The Collections page folds a library's recommender collections into one
// entry, as the Hubs page folds them into one hub (owner, 2026-12-30:
// "Recommended collections should appear like they do in Hubs"): titled as
// the Hubs page titles it, with each person's collection and rows and who
// waits and why under it, and no card of its own for any of them.
func TestTheCollectionsPageFoldsTheRecommenderIntoOneEntryTitledAsTheHubs(t *testing.T) {
	srv, _ := hubsServer(t, append(recommenderWorld("Recommended Movies"), recommendedLayout(nil))...)

	body := get(t, srv, "/library/collections").Body.String()
	require.Equal(t, 2, strings.Count(body, `data-collection-recommended="`), "one entry a library")
	requireTag(t, body, `data-collection-recommended="Recommended Movies"`)
	requireTag(t, body, `data-collection-recommended="Recommended Shows"`)

	_, movies, _ := strings.Cut(body, `data-collection-recommended="Recommended Movies"`)
	movies, _, _ = strings.Cut(movies, "</section>")
	for _, want := range []string{
		"3 people", "1 waiting",
		"Waiting: 1 of 3 titles of evidence",
		"Listed, too few titles that suit them",
		"Listed: 12 titles",
		"For everyone",
		`href="/library/collections/clustarr-system/recommended-movies-ann/edit"`,
		`href="/library/collections/clustarr-system/recommended-movies-ann-next/edit"`,
		"Up next",
	} {
		assert.Contains(t, movies, want)
	}
	// None of them is a card of its own; an ordinary collection still is.
	for _, folded := range []string{"recommended-movies", "recommended-movies-ann", "recommended-movies-ann-next", "recommended-shows"} {
		assert.NotContains(t, body, `data-collection="clustarr-system/`+folded+`"`, folded)
	}
	assert.Contains(t, body, `data-collection="clustarr-system/up"`)

	// The Hubs page names the same hub the same way.
	hubs := get(t, srv, "/library/hubs").Body.String()
	assert.Contains(t, hubs, `data-rm-title="Recommended Movies"`)
}

// A declaration whose title has no {name} is the title itself, on the Hubs
// page and so on the Collections page; one with a {name} is the part before
// it.
func TestTheRecommendedEntrysTitleIsTheDeclarationsWhenItHasNoName(t *testing.T) {
	srv, _ := hubsServer(t, append(recommenderWorld("Picked for you"), recommendedLayout(nil))...)

	body := get(t, srv, "/library/collections").Body.String()
	requireTag(t, body, `data-collection-recommended="Picked for you"`)
	assert.Contains(t, get(t, srv, "/library/hubs").Body.String(), `data-rm-title="Picked for you"`)
	requireTag(t, body, `data-collection-recommended="Recommended Shows"`)
}

// A row or a person's collection the keeper has not yet named in a state
// is not lost: it is listed under Other, behind the same entry.
func TestARecommenderCollectionNoStateNamesStaysInItsEntry(t *testing.T) {
	stray := plexCollection("recommended-for-b", catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "Recommended for B", ItemType: catalogv1.PlexItemMovie,
		Members: &catalogv1.PlexMembers{Items: []catalogv1.PlexMember{{Kind: "Movie", Name: "up-2009"}}},
		Labels:  []string{"Clustarr-rec-7"},
	})
	srv, _ := hubsServer(t, stray, plexCollection("up", refUP()))

	body := get(t, srv, "/library/collections").Body.String()
	requireTag(t, body, `data-collection-recommended="Recommended Clustarr Movies"`)
	assert.Contains(t, body, "data-recommended-others")
	assert.Contains(t, body, `href="/library/collections/clustarr-system/recommended-for-b/edit"`)
	assert.NotContains(t, body, `data-collection="clustarr-system/recommended-for-b"`)
}

// A library with no recommender collection draws no entry.
func TestALibraryWithoutRecommenderCollectionsHasNoEntry(t *testing.T) {
	srv, _ := hubsServer(t, plexCollection("up", refUP()))
	assert.NotContains(t, get(t, srv, "/library/collections").Body.String(), "data-collection-recommended")
}

// The editor shows a normal collection's topics and smart switch, a
// recommended declaration's smart, unwatched and sort and no topics; a
// declaration whose title has a {name} offers to drop it once smart, the
// answer to the offer is the form with the title cut, and a refusal is
// shown as the apiserver gave it.
func TestTheEditorOffersTopicsSmartAndDroppingTheName(t *testing.T) {
	smartNamed := plexCollection("rec", catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "Recommended Movies for {name}", ItemType: catalogv1.PlexItemMovie,
		Recommended: &catalogv1.PlexRecommended{Everyone: true, Smart: &catalogv1.PlexSmart{Unwatched: true}},
		Sort:        &catalogv1.PlexSort{Field: "random"},
	})
	srv, _ := collectionsServer(t, nil, smartNamed, plexCollection("ghibli", refGhibli()), plexCollection("up", refUP()))
	edit := func(name string) string {
		return get(t, srv, "/library/collections/"+pcolNS+"/"+name+"/edit").Body.String()
	}

	for _, name := range []string{"ghibli", "up"} {
		page := edit(name)
		assert.Contains(t, page, `name="topics"`, name)
	}
	assert.Contains(t, edit("ghibli"), `name="members.smart"`, "a normal collection's smart switch is shown")
	assert.NotContains(t, edit("up"), `name="members.smart"`, "a smart filter has no smart members")

	rec := edit("rec")
	assert.NotContains(t, rec, `name="topics"`, "a recommended collection carries no topics")
	for _, want := range []string{`name="recommended.smart"`, `name="recommended.smart.unwatched"`, `name="sort.field"`, `name="sort.descending"`, "data-smart-drop-name"} {
		assert.Contains(t, rec, want)
	}
	assert.NotContains(t, rec, `name="settings.order"`, "a smart collection is ordered by its sort")
	// Random is the first of the sort's keys.
	_, sel, _ := strings.Cut(rec, `id="collection-sort"`)
	assert.Less(t, strings.Index(sel, "Randomly"), strings.Index(sel, "Title"))

	values := editorValues(t, rec)
	r := postHTMX(t, srv, "/library/collections/editor?op=drop-name", values)
	require.Equal(t, http.StatusOK, r.Code)
	dropped := editorValues(t, r.Body.String())
	assert.Equal(t, "Recommended Movies", dropped.Get("title"))
	assert.Equal(t, "1", dropped.Get("recommended.smart"))

	// A redraw still knows the declaration is for everyone (the form carries
	// it, and no save writes it): no box of users to name, and the name is
	// still offered for dropping.
	assert.Contains(t, rec, "data-recommended-everyone")
	assert.NotContains(t, rec, `name="recommended.users"`)
	again := postHTMX(t, srv, "/library/collections/editor?op=refresh", values).Body.String()
	assert.Contains(t, again, "data-recommended-everyone")
	assert.NotContains(t, again, `name="recommended.users"`)
	assert.Contains(t, again, "data-smart-drop-name")

	// Smart off: the answer holds no smart section's fields.
	values.Del("recommended.smart")
	off := postHTMX(t, srv, "/library/collections/editor?op=refresh", values).Body.String()
	assert.NotContains(t, off, `name="sort.field"`)
	assert.NotContains(t, off, "data-smart-drop-name")
}

// A collection whose Smart switch was just turned on starts shuffled, and a
// recommended one showing only the unwatched; a later redraw, or a sort
// already chosen, is left as the form has it.
func TestTurningSmartOnStartsShuffledAndUnwatched(t *testing.T) {
	srv, _ := collectionsServer(t, nil, plexCollection("rec", catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "Recommended Movies for {name}", ItemType: catalogv1.PlexItemMovie,
		Recommended: &catalogv1.PlexRecommended{Everyone: true},
	}), plexCollection("ghibli", refGhibli()))
	redraw := func(values url.Values) url.Values {
		r := postHTMX(t, srv, "/library/collections/editor?op=refresh", values)
		require.Equal(t, http.StatusOK, r.Code)
		return editorValues(t, r.Body.String())
	}

	values := editorValues(t, get(t, srv, "/library/collections/"+pcolNS+"/rec/edit").Body.String())
	values.Set("recommended.smart", "1")
	values.Set("focus", "recommended.smart")
	on := redraw(values)
	assert.Equal(t, "random", on.Get("sort.field"))
	assert.NotEmpty(t, on.Get("recommended.smart.unwatched"))

	// Unwatched turned off and another control changed: left as it stands.
	on.Del("recommended.smart.unwatched")
	on.Set("focus", "title")
	later := redraw(on)
	assert.Empty(t, later.Get("recommended.smart.unwatched"))
	assert.Equal(t, "random", later.Get("sort.field"))

	values = editorValues(t, get(t, srv, "/library/collections/"+pcolNS+"/ghibli/edit").Body.String())
	values.Set("members.smart", "1")
	values.Set("focus", "members.smart")
	assert.Equal(t, "random", redraw(values).Get("sort.field"))
}

// Saved through the page, the smart switch, unwatched, the sort and the
// topics reach the resource; a refusal by the CRD's rule is shown as it says.
func TestSavingTheEditorWritesSmartUnwatchedSortAndTopics(t *testing.T) {
	srv, c := collectionsServer(t, nil, plexCollection("rec", catalogv1.PlexCollectionSpec{
		Library: "Clustarr Movies", Title: "Recommended Movies", ItemType: catalogv1.PlexItemMovie,
		Recommended: &catalogv1.PlexRecommended{Everyone: true, Rows: 2, Smart: &catalogv1.PlexSmart{}},
	}), plexCollection("ghibli", refGhibli()))

	values := editorValues(t, get(t, srv, "/library/collections/"+pcolNS+"/rec/edit").Body.String())
	values.Set("recommended.smart.unwatched", "1")
	values.Set("sort.field", "audienceRating")
	values.Set("sort.descending", "1")
	require.Equal(t, http.StatusSeeOther, post(t, srv, "/library/collections/"+pcolNS+"/rec", values).Code)
	var got catalogv1.PlexCollection
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "rec"}, &got))
	assert.Equal(t, &catalogv1.PlexSmart{Unwatched: true}, got.Spec.Recommended.Smart)
	assert.Equal(t, &catalogv1.PlexSort{Field: "audienceRating", Descending: true}, got.Spec.Sort)
	assert.True(t, got.Spec.Recommended.Everyone)
	assert.EqualValues(t, 2, got.Spec.Recommended.Rows)

	values = editorValues(t, get(t, srv, "/library/collections/"+pcolNS+"/ghibli/edit").Body.String())
	values.Set("topics", "animation\nfamily, animation\n  ")
	values.Set("members.smart", "1")
	values.Set("sort.field", "random")
	require.Equal(t, http.StatusSeeOther, post(t, srv, "/library/collections/"+pcolNS+"/ghibli", values).Code)
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: pcolNS, Name: "ghibli"}, &got))
	assert.Equal(t, []string{"animation", "family"}, got.Spec.Topics)
	assert.NotNil(t, got.Spec.Members.Smart)
	assert.Equal(t, "random", got.Spec.Sort.Field)
	if got.Spec.Settings != nil {
		assert.Empty(t, got.Spec.Settings.Order, "a smart collection is ordered by its sort, not an order")
	}
}
