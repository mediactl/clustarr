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
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	indexv1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/ui/views"
)

// A settings choice of more than views.PickerOver options is a pop-up row
// opening a Picker sheet (style guide §4.5.4 Picker; R1-settings-2,
// 2026-12-08). On talos the Indexer's Definition held about 750 options:
// a menu rendered into the form at every open, with no search, which froze
// the sheet for over a second as it opened.

// manyDefinitions are n IndexerDefinitions, def-00 to def-<n-1>, as the
// bundle loader would have applied them; every third private.
func manyDefinitions(n int) []client.Object {
	out := make([]client.Object, 0, n)
	for i := range n {
		id := fmt.Sprintf("def-%02d", i)
		typ := indexv1.DefinitionTypePublic
		if i%3 == 2 {
			typ = indexv1.DefinitionTypePrivate
		}
		out = append(out, &indexv1.IndexerDefinition{
			ObjectMeta: metav1.ObjectMeta{Name: id},
			Spec:       indexv1.IndexerDefinitionSpec{YAML: fmt.Sprintf("id: %s\nname: Definition %02d", id, i)},
			Status: indexv1.IndexerDefinitionStatus{
				ID: id, Name: fmt.Sprintf("Definition %02d", i), Type: typ, Language: "en-US", Protocol: commonv1alpha1.ProtocolTorrent,
			},
		})
	}
	return out
}

func parse(t *testing.T, body string) *goquery.Document {
	t.Helper()
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(body))
	require.NoError(t, err)
	return doc
}

func TestALongChoiceIsAPopUpRowNotAMenu(t *testing.T) {
	srv, _ := settingsServer(t, manyDefinitions(views.PickerOver+1)...)
	rec := get(t, srv, "/settings/new/indexers")
	require.Equal(t, http.StatusOK, rec.Code)
	doc := parse(t, rec.Body.String())
	form := doc.Find("form#config-form")
	require.Equal(t, 1, form.Length())

	// no menu of every definition in the form
	require.Zero(t, doc.Find(`[data-slot="select-item"][data-templ-value^="def-"]`).Length(), "the definitions are not a select's items")

	// the pop-up row: its label, "None", the field's choices route
	row := form.Find(`button[data-picker-field="definition"]`)
	require.Equal(t, 1, row.Length())
	require.Equal(t, "/settings/choices/indexers/definition", attr(row, "hx-get"))
	require.Equal(t, "#settings-picker", attr(row, "hx-target"))
	require.Equal(t, "innerHTML", attr(row, "hx-swap"))
	require.Equal(t, "Cardigann definition", attr(row, "data-sheet-title"), "the field's label")
	// One unset presentation (R3-settings-14): the Definition is optional,
	// so unset it reads None, its picker's first row, as a value reads.
	require.Equal(t, "None", strings.TrimSpace(row.Find("[data-picker-value]").Text()))
	_, empty := row.Find("[data-picker-value]").Attr("data-empty")
	require.False(t, empty, "an optional unset choice reads None, not Choose… in --label-3")

	// the value posts from the hidden input beside it, which the
	// Definition section watches and which sits outside what it swaps
	input := row.Next()
	require.True(t, input.Is(`input[type="hidden"][name="definition"][data-picker-input]`))
	require.Zero(t, input.Closest("[data-dynamic]").Length())
	dyn := form.Find(`[data-dynamic="definition"]`)
	require.Equal(t, "change from:[name='definition']", attr(dyn, "hx-trigger"))
	require.Equal(t, 1, form.Find(`[name="definition"]`).Length(), "one field posts the definition")

	// the picker's region is the sheet's, after the form; the form is
	// checked by settings.js, never the browser's bubble
	require.Equal(t, 1, doc.Find(`[data-modal-body] > #settings-picker`).Length())
	_, novalidate := form.Attr("novalidate")
	require.True(t, novalidate)
}

func TestTheChoicesRouteAnswersAPickerSheet(t *testing.T) {
	srv, _ := settingsServer(t, manyDefinitions(views.PickerOver+1)...)
	rec := get(t, srv, "/settings/choices/indexers/definition?current=def-05")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.NotContains(t, body, "<html", "the sheet alone, for #settings-picker")
	doc := parse(t, body)

	sheet := doc.Find(`[data-settings-picker="definition"]`)
	require.Equal(t, 1, sheet.Length())
	require.True(t, sheet.Is(`[data-sheet="picker"][data-form-dialog="sm"]`), "a Picker sheet, FormDialogSm")
	require.Equal(t, "Cardigann Definition", strings.TrimSpace(doc.Find(`[data-slot="dialog-title"]`).Text()), "the field's label, title case")
	require.Equal(t, 1, doc.Find(`#settings-picker-sheet, [id="settings-picker-sheet"]`).Length())

	search := sheet.Find(`input[data-choices-filter="settings-picker-list"]`)
	require.Equal(t, 1, search.Length())
	ph, _ := search.Attr("placeholder")
	require.Equal(t, "Search Definitions", ph)
	_, auto := search.Attr("autofocus")
	require.True(t, auto)

	rows := sheet.Find(`#settings-picker-list[data-sheet-group][data-picker-list] > [data-picker-row]`)
	require.Equal(t, views.PickerOver+2, rows.Length(), "one row per choice the form builds, the optional field's None first")
	require.Equal(t, "None", strings.TrimSpace(rows.First().Find("[data-choice-name]").Text()))
	none, _ := rows.First().Attr("data-choice")
	require.Empty(t, none)
	cur := rows.Filter(`[data-choice="def-05"]`)
	pressed, _ := cur.Attr("aria-pressed")
	require.Equal(t, "true", pressed)
	require.Equal(t, 1, cur.Find("svg").Length(), "the current choice has the check")
	require.Equal(t, 1, sheet.Find("[data-picker-row] svg").Length(), "and only it")
	require.Equal(t, "Definition 05", strings.TrimSpace(cur.Find("[data-choice-name]").Text()))
	hint, _ := cur.Attr("data-hint")
	require.Equal(t, "en-US · Private", hint, "the hint beside the name (the row's ::after)")
	hint, _ = rows.Filter(`[data-choice="def-00"]`).Attr("data-hint")
	require.Equal(t, "en-US · Public", hint)
	text, _ := cur.Attr("data-choice-text")
	require.Equal(t, "definition 05 en-us · private", text, "the search reads one lower-cased attribute")

	// a field that is not a choice, or a kind that is not one, is not found
	require.Equal(t, http.StatusNotFound, get(t, srv, "/settings/choices/indexers/baseURL").Code)
	require.Equal(t, http.StatusNotFound, get(t, srv, "/settings/choices/nope/definition").Code)
}

func TestAnIndexersPopUpRowReadsItsDefinitionsName(t *testing.T) {
	objs := append(manyDefinitions(views.PickerOver+1), &indexv1.Indexer{
		ObjectMeta: metav1.ObjectMeta{Name: "leet", Namespace: "media"},
		Spec:       indexv1.IndexerSpec{Definition: new("def-07")},
	})
	srv, _ := settingsServer(t, objs...)
	rec := get(t, srv, "/settings/edit/indexers/media/leet")
	require.Equal(t, http.StatusOK, rec.Code)
	row := parse(t, rec.Body.String()).Find(`[data-picker-field="definition"]`)
	require.Equal(t, 1, row.Length())
	require.Equal(t, "Definition 07", strings.TrimSpace(row.Find("[data-picker-value]").Text()))
	v, _ := row.Next().Attr("value")
	require.Equal(t, "def-07", v)
}

func TestAShortChoiceStaysAPopUp(t *testing.T) {
	srv, _ := settingsServer(t, manyDefinitions(views.PickerOver)...)
	doc := parse(t, get(t, srv, "/settings/new/indexers").Body.String())
	require.Zero(t, doc.Find(`[data-picker-field]`).Length())
	require.Equal(t, views.PickerOver, doc.Find(`[data-slot="select-item"][data-templ-value^="def-"]`).Length())
}
