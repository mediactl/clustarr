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

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui"
)

// A library card's hover actions (2026-10-06, after Sonarr's poster
// buttons): Refresh & Scan, Search, Monitor or Unmonitor, and Delete,
// shown while the pointer is over a card or focus is in it, hidden while
// the page is selecting. Each posts the item page's own action through
// htmx and reads its outcome into the page's #action-status. Since
// 2026-11-10 one bar serves every card: ui/static/library.js moves it into
// the card under the pointer and names that card's route.

func TestTheCardsShareOneActionBar(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false), bulkMovie("heat", false))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()

	require.Equal(t, 2, strings.Count(body, `data-ref="media/`), "bulkLibrary's two movies")
	require.Equal(t, 1, strings.Count(body, `data-card-actions-home`), "one bar for the page")
	require.Equal(t, 5, strings.Count(body, `data-card-action="`), "refresh, search, monitor, unmonitor and delete, once, whatever the cards")
	at := strings.Index(body, `data-ref="media/arrival"`)
	require.GreaterOrEqual(t, at, 0)
	card := body[at:]
	card = card[:strings.Index(card[1:], `data-ref=`)+1]
	require.NotContains(t, card, `data-card-action=`, "a card carries no buttons of its own")
	require.Contains(t, card, `data-card-poster`, "the poster the bar is moved into")

	homeAt := strings.Index(body, `data-card-actions-home`)
	home := body[strings.LastIndex(body[:homeAt], "<"):]
	requireTag(t, home, `data-card-actions-home`, `hidden`)
	// A group-has utility restyled the whole page at every insertion: the
	// bar shows, and its buttons take the pointer, at a keyboard's focus by
	// input.css ([data-card-actions]).
	bar := requireTag(t, home, `data-card-actions class=`, "opacity-0", "group-hover/card:opacity-100", "pointer-events-none", "group-data-selecting/library:hidden")
	require.NotContains(t, bar, "group-has-")
	for _, attrs := range [][]string{
		{`data-card-action="refresh"`, `hx-vals="{&#34;scan&#34;:&#34;true&#34;}"`, `aria-label="Refresh &amp; Scan"`},
		{`data-card-action="search"`, `aria-label="Search"`},
		// The card's data-monitored picks which toggle shows.
		{`data-card-action="monitor"`, `hx-vals="{&#34;monitored&#34;:&#34;false&#34;}"`, `aria-label="Unmonitor"`, `group-data-[monitored=false]/card:hidden`},
		{`data-card-action="monitor"`, `hx-vals="{&#34;monitored&#34;:&#34;true&#34;}"`, `aria-label="Monitor"`, `group-data-[monitored=true]/card:hidden`},
	} {
		// The anchor is the one attribute only this button carries.
		// Out of the Tab order (R5-carried-content-B1-copies): a card is one
		// Tab stop; the keyboard has the same actions in its context menu.
		action := requireTag(t, home, attrs[len(attrs)-1], append([]string{`data-slot="button"`, `type="button"`, `hx-post="/library/card-action"`, `hx-target="#action-status"`, `hx-swap="innerHTML"`, `tabindex="-1"`}, attrs...)...)
		require.NotContains(t, action, "group-has-")
		require.NotContains(t, action, "/card:pointer-events-", "input.css gives a card action the pointer")
	}
	// Delete asks first in the page's delete dialog, for the card alone.
	requireTag(t, home, `data-card-action="delete"`, `data-card-delete`, `data-templ-controls="library-bulk-delete"`, `aria-label="Delete"`, `tabindex="-1"`)

	requireTag(t, body, `id="action-status"`, `aria-live="polite"`)
	// The alert's question names the selection's count or the card
	// (library.js), its words the tab's: "Delete 3 Movies?".
	requireTag(t, body, `data-delete-subject`, `data-singular="Movie"`, `data-plural="Movies"`)

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/library.js", nil))
	for _, hook := range []string{
		"data-card-delete", "data-delete-subject", "data-delete-verb", "data-card-link", "action-status",
		"data-card-actions-home", "data-card-poster", "htmx:configRequest", `"/library/" + it + "/"`,
		// Shift+F10 or the ContextMenu key on a card opens its menu, the
		// first item focused.
		`e.key === "ContextMenu" || (e.key === "F10" && e.shiftKey)`, `key: "ArrowDown"`,
		// A column change keeps the reader's card (R5-grids-video-1).
		"function readerPlace()", "holdPlace(p, changed);",
	} {
		require.Contains(t, rec.Body.String(), hook)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/app.css", nil))
	for _, class := range []string{`.group-data-\[monitored\=true\]\/card\:hidden`, `.group-data-\[monitored\=false\]\/card\:hidden`} {
		require.Contains(t, rec.Body.String(), class, "ui/static/app.css lacks %s; run `make css`", class)
	}
}

func TestTheMonitorToggleReadsTheItemsState(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", true), bulkMovie("heat", false))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	requireTag(t, rec.Body.String(), `data-ref="media/arrival"`, `data-monitored="true"`, `group/card`)
	requireTag(t, rec.Body.String(), `data-ref="media/heat"`, `data-monitored="false"`, `group/card`)
}

func cardPost(t *testing.T, h http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "action-status")
	h.ServeHTTP(rec, req)
	return rec
}

// A card's action is answered in place: 200 with the outcome for
// #action-status, never a redirect that would fetch the whole page, and a
// failure is said there too, since htmx swaps no error status.
func TestACardActionIsAnsweredIntoTheStatusRegion(t *testing.T) {
	h, writer := bulkServer(t, bulkMovie("arrival", false))
	rec := cardPost(t, h, "/library/media/movie/arrival/monitor", url.Values{"monitored": {"true"}})
	require.Equal(t, http.StatusOK, rec.Code)
	requireTag(t, rec.Body.String(), `data-action-status="ok"`)
	require.Contains(t, rec.Body.String(), "Monitored")
	var got catalogv1.Movie
	require.NoError(t, writer.Get(t.Context(), types.NamespacedName{Namespace: "media", Name: "arrival"}, &got))
	require.True(t, *got.Spec.Monitored)

	rec = cardPost(t, h, "/library/media/movie/arrival/search", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	requireTag(t, rec.Body.String(), `data-action-status="ok"`)

	rec = cardPost(t, h, "/library/media/movie/brazil/monitor", url.Values{"monitored": {"true"}})
	require.Equal(t, http.StatusOK, rec.Code, "htmx swaps only a 2xx")
	requireTag(t, rec.Body.String(), `data-action-error="not-found"`)

	// Without a writer the card says so too.
	noWriter := ui.NewServer(t.Context(), ui.Options{}).Handler()
	rec = cardPost(t, noWriter, "/library/media/movie/arrival/refresh", url.Values{"scan": {"true"}})
	require.Equal(t, http.StatusOK, rec.Code)
	requireTag(t, rec.Body.String(), `data-action-error="no-writer"`)

	// The item page's own forms still redirect.
	plain := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/library/media/movie/arrival/search", strings.NewReader(url.Values{"return": {"/library/movies"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(plain, req)
	require.Equal(t, http.StatusSeeOther, plain.Code)
}

// A Book's monitor toggle on its author's page swaps its row; from a card
// on the Books tab it answers the status region like any card.
func TestACardsMonitorToggleNeverAnswersWithARow(t *testing.T) {
	book := &catalogv1.Book{
		ObjectMeta: metav1.ObjectMeta{Name: "dune", Namespace: "media"},
		Spec:       catalogv1.BookSpec{Monitored: boolPtr(false)},
	}
	writer := fake.NewClientBuilder().WithScheme(libraryTestScheme(t)).WithObjects(book).Build()
	h := ui.NewServer(t.Context(), ui.Options{
		Actions: acts(t, writer, "media"), Data: dataOf(t, writer, "media"),
	}).Handler()
	rec := cardPost(t, h, "/library/media/book/dune/monitor", url.Values{"monitored": {"true"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	requireTag(t, rec.Body.String(), `data-action-status="ok"`)
	require.NotRegexp(t, regexp.MustCompile(`data-child=`), rec.Body.String())
}
