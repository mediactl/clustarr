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
	"os"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

// Settings forms and pickers, round 3 (the designer's ruling R3-overlay-B4,
// 2026-12-08). What a script does (the picker's one close path, a new
// row's focus, built-in rows kept out of a selection) is proved in a
// browser; these guard the markup and the script text it rests on.

func profile(name string, builtIn bool) *catalogv1.QualityProfile {
	return &catalogv1.QualityProfile{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: catalogv1.QualityProfileSpec{
		MediaKind: catalogv1.ProfileMediaKindVideo, BuiltIn: builtIn, Cutoff: "hd",
		Tiers: []catalogv1.Tier{{Name: "hd", Qualities: []string{"WEBDL-1080p"}}},
	}}
}

// TestSettingsBuiltInProfileSheetIsReadOnly (R3-settings-5): a built-in's
// sheet is SheetDetails, every field disabled by a fieldset, no Delete
// row; a custom profile's keeps Save and Delete.
func TestSettingsBuiltInProfileSheetIsReadOnly(t *testing.T) {
	srv, _ := settingsServer(t, profile("hd", true), profile("mine", false))

	doc := parse(t, get(t, srv, "/settings/edit/qualityprofiles/-/hd").Body.String())
	sheet := doc.Find("#modal-dialog")
	require.Equal(t, "details", attr(sheet, "data-sheet"), "Done, no Save")
	require.Zero(t, sheet.Find(`[data-sheet-bar] [type="submit"]`).Length())
	require.Equal(t, 1, sheet.Find(`[data-sheet-bar] [data-sheet-done]`).Length())
	require.Zero(t, sheet.Find("[data-modal-danger]").Length(), "no Delete row")
	_, guarded := sheet.Attr("data-modal-guard")
	require.False(t, guarded)
	form := sheet.Find("form#config-form")
	require.Positive(t, form.Find("fieldset[disabled][data-read-only]").Length())
	form.Find("input, textarea, select, button").Each(func(_ int, el *goquery.Selection) {
		if el.Is(`input[type="hidden"]`) || el.Is("[data-disclosure-row]") {
			return
		}
		require.Equal(t, 1, el.Closest("fieldset[disabled]").Length(), "a control outside the disabled fieldset: %s", goquery.NodeName(el))
	})
	require.Equal(t, 0, form.Find("[data-disclosure-row]").Closest("fieldset").Length(), "a section still opens and closes")
	require.True(t, strings.HasPrefix(strings.TrimSpace(form.Find("[data-section-footer]").First().Text()), "Built-in profiles cannot be edited."))
	require.Equal(t, "hd", strings.TrimSpace(sheet.Find("[data-sheet-bar] [data-slot=\"dialog-title\"]").Text()), "titled by the record's own name")
	require.Contains(t, sheet.Text(), "Built-in Quality Profile")
	require.NotContains(t, form.Text(), "Built-in profiles cannot be edited. Custom")
	form.Find(`[role="switch"]`).Each(func(_ int, el *goquery.Selection) {
		_, off := el.Attr("data-disabled")
		require.True(t, off, "a read-only record's switch is disabled")
	})

	doc = parse(t, get(t, srv, "/settings/edit/qualityprofiles/-/mine").Body.String())
	sheet = doc.Find("#modal-dialog")
	require.Equal(t, "edit", attr(sheet, "data-sheet"))
	require.Equal(t, 1, sheet.Find(`[data-sheet-bar] [type="submit"]`).Length())
	require.Equal(t, 1, sheet.Find("[data-modal-danger]").Length())
	require.Zero(t, sheet.Find("fieldset[disabled]").Length())
	require.NotContains(t, sheet.Text(), "Built-in profiles cannot be edited.")

	// an add form has no Delete, so no empty danger row either
	doc = parse(t, get(t, srv, "/settings/new/qualityprofiles").Body.String())
	require.Zero(t, doc.Find("[data-modal-danger]").Length())
}

// TestSettingsSectionHeaderIsOneDisclosure (R3-settings-10): a section's
// header is one button, the chevron a drawing inside it.
func TestSettingsSectionHeaderIsOneDisclosure(t *testing.T) {
	srv, _ := settingsServer(t)
	body := get(t, srv, "/settings/new/rootfolders").Body.String()
	require.NotContains(t, body, "Show or hide")
	doc := parse(t, body)
	sections := doc.Find(`form#config-form > [data-slot="card"]:not([data-section="Object"])`)
	require.Positive(t, sections.Length())
	sections.Each(func(_ int, s *goquery.Selection) {
		header := s.Find(`[data-slot="card-header"]`)
		require.Equal(t, 1, header.Find("button").Length(), "%s: one button in the header", attr(s, "data-section"))
		b := header.Find("button")
		require.Equal(t, "collapsible-trigger", attr(b, "data-slot"))
		_, ok := b.Attr("aria-expanded")
		require.True(t, ok)
		require.Equal(t, "true", attr(b.Find("[data-section-chevron]"), "aria-hidden"))
	})
}

// TestSettingsNameCarriesTheRequiredMark (R3-settings-6): Name on every
// kind's add form carries the marker every required field carries.
func TestSettingsNameCarriesTheRequiredMark(t *testing.T) {
	srv, _ := settingsServer(t)
	for _, k := range actions.ConfigKinds() {
		doc := parse(t, get(t, srv, "/settings/new/"+k.Slug).Body.String())
		require.Equal(t, 1, doc.Find(`label[for="__name"] > [data-required-mark][aria-hidden="true"]`).Length(), k.Slug)
		require.Zero(t, doc.Find("#config-form span.text-destructive:not([data-required-mark])").Length(), "%s: one marker element", k.Slug)
	}
}

// TestSettingsUnsetChoiceReadsNoneOrChoose (R3-settings-14): no "—"; an
// optional pop-up reads None, a required one Choose….
func TestSettingsUnsetChoiceReadsNoneOrChoose(t *testing.T) {
	srv, _ := settingsServer(t, append(manyDefinitions(views.PickerOver+1), usenetClient())...)
	body := get(t, srv, "/settings/new/indexers").Body.String()
	require.NotContains(t, body, "—")
	doc := parse(t, body)
	// an unset pop-up's value is its placeholder (the vendored select)
	unset := func(s *goquery.Selection) string {
		v := s.Find(`[data-slot="select-value"][data-placeholder]`)
		require.Equal(t, 1, v.Length())
		return attr(v, "data-templ-placeholder")
	}
	value := func(id string) string { return unset(doc.Find("#" + id)) }
	require.Equal(t, "None", value("f-downloadClientRef-trigger"))
	require.Equal(t, "None", strings.TrimSpace(doc.Find("#f-definition-trigger [data-picker-value]").Text()))

	body = get(t, srv, "/settings/new/downloadclients").Body.String()
	doc = parse(t, body)
	required := doc.Find(`[data-slot="select-trigger"]`).FilterFunction(func(_ int, s *goquery.Selection) bool {
		_, unsetNow := s.Attr("data-placeholder")
		return unsetNow && s.Parent().Find("label [data-required-mark]").Length() > 0
	})
	require.Positive(t, required.Length())
	required.Each(func(_ int, s *goquery.Selection) {
		require.Equal(t, "Choose…", unset(s))
	})
}

// TestSettingsBulkSheetForADeleteOnlyKind (R3-settings-4): Delete alone,
// the footer under it says where settings change.
func TestSettingsBulkSheetForADeleteOnlyKind(t *testing.T) {
	srv, _ := settingsServer(t, profile("a", false), profile("b", false))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/settings/bulk/qualityprofiles/edit?item=-/a&item=-/b", nil)
	req.Header.Set("HX-Request", "true")
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.NotContains(t, body, "deleted together")
	doc := parse(t, body)
	footer := doc.Find("[data-modal-danger] [data-bulk-footer][data-sheet-note]")
	require.Equal(t, "To change settings, edit one Quality Profile at a time.", strings.TrimSpace(footer.Text()))
	require.Equal(t, 1, footer.PrevAll().Filter("button").Length(), "under the Delete row")
}

// TestSettingsMapRowStacksWithoutAFixedKeyWidth (R3-carried-overlay-B2-copies).
func TestSettingsMapRowStacksWithoutAFixedKeyWidth(t *testing.T) {
	srv, _ := settingsServer(t, usenetClient())
	doc := parse(t, get(t, srv, "/settings/edit/downloadclients/media/eweka").Body.String())
	rows := doc.Find("[data-map] [data-map-row]")
	require.Positive(t, rows.Length())
	rows.Each(func(_ int, r *goquery.Selection) {
		require.Equal(t, 1, r.Find("input[data-map-key]").Length())
		require.Equal(t, 1, r.Find("input[data-map-value]").Length())
		require.NotContains(t, attr(r.Find("input[data-map-key]"), "class"), "w-1/3")
	})
	css := readStatic(t, "assets/css/modal.css")
	require.Contains(t, css, `grid-template-areas: "key remove" "value value";`)
	require.Contains(t, css, `grid-template-columns: minmax(0, 2fr) minmax(0, 3fr) auto;`)
}

// TestSettingsDefinitionPickerHoldsItsFrame (R3-settings-3, the carried
// close-path regressions): the sheet is marked for its fixed frame, carries
// its empty state, and settings.js closes it by one path.
func TestSettingsDefinitionPickerHoldsItsFrame(t *testing.T) {
	srv, _ := settingsServer(t, manyDefinitions(views.PickerOver+1)...)
	doc := parse(t, get(t, srv, "/settings/choices/indexers/definition").Body.String())
	sheet := doc.Find(`[data-settings-picker="definition"]`)
	_, search := sheet.Attr("data-sheet-search")
	require.True(t, search)
	empty := sheet.Find(`[data-slot="empty"][data-picker-empty]`)
	require.Equal(t, 1, empty.Length(), "the vendored Empty")
	_, hidden := empty.Attr("hidden")
	require.True(t, hidden)
	require.Equal(t, "Check the spelling or try a new search.", strings.TrimSpace(empty.Find(`[data-slot="empty-description"]`).Text()))

	css := readStatic(t, "assets/css/modal.css")
	require.Contains(t, css, `[data-slot="dialog-content"]:is([data-sheet="picker"][data-sheet-search], [data-episode-modal], [data-album-modal], [data-book-modal], [data-audiobook-modal], [data-issue-modal]) { height: calc(100dvh - var(--sheet-top)); }`)
	require.Contains(t, css, `height: min(40rem, calc(100dvh - 4rem));`)
	js := readStatic(t, "assets/js/settings.js")
	for _, want := range []string{"data-picker-closing", "function pickerDone(", "'dialog-open-change'", "box.replaceChildren()", "trigger.focus(", "No Results for", "function focusRow("} {
		require.Contains(t, js, want)
	}
	ls := readStatic(t, "assets/js/listselect.js")
	require.Contains(t, ls, `row.getAttribute("data-built-in") === "true"`)
}

// attr is a selection's attribute, "" when it has none.
func attr(s *goquery.Selection, name string) string {
	v, _ := s.Attr(name)
	return v
}

func readStatic(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

// TestSettingsFieldsAskForTheKeyboardOfTheirData (R5-settings-3): an
// identifier, path, address, schedule, duration, map key or value is not
// capitalised, corrected or underlined; a full address is a url input and an
// integer takes the numeric keypad; a name a person reads keeps the platform's
// defaults.
func TestSettingsFieldsAskForTheKeyboardOfTheirData(t *testing.T) {
	srv, _ := settingsServer(t)
	technical := func(t *testing.T, doc *goquery.Selection, name string) *goquery.Selection {
		t.Helper()
		in := doc.Find(`[name="` + name + `"]`)
		require.Equal(t, 1, in.Length(), name)
		require.Equal(t, "none", attr(in, "autocapitalize"), name)
		require.Equal(t, "off", attr(in, "autocorrect"), name)
		require.Equal(t, "false", attr(in, "spellcheck"), name)
		return in
	}
	for slug, names := range map[string][]string{
		"rootfolders":       {"__name", "path", "scanSchedule", "recycleBin.path"},
		"indexers":          {"__name", "baseURL", "requestDelay", "timeout", "rssInterval"},
		"metadataproviders": {"__name", "baseURL", "rateLimit.requestsPerSecond", "cacheTTL.search", "cacheTTL.released"},
		"downloadclients":   {"__name", "torrent.publishDir", "torrent.stallTimeout"},
	} {
		doc := parse(t, get(t, srv, "/settings/new/"+slug).Body.String()).Selection
		for _, n := range names {
			technical(t, doc, n)
		}
	}
	doc := parse(t, get(t, srv, "/settings/new/indexers").Body.String()).Selection
	require.Equal(t, "url", attr(technical(t, doc, "baseURL"), "type"), "a full address is a url input")
	require.Equal(t, "Use a full address, like https://example.com.", attr(doc.Find(`[name="baseURL"]`), "data-invalid-message"))
	require.Equal(t, "numeric", attr(doc.Find(`[name="priority"]`), "inputmode"))
	doc = parse(t, get(t, srv, "/settings/new/downloadclients").Body.String()).Selection
	require.Equal(t, "numeric", attr(doc.Find(`[name="torrent.listenPort"]`), "inputmode"))
	doc.Find(`[data-map="categories"] input[data-map-key], [data-map="categories"] input[data-map-value]`).Each(func(_ int, in *goquery.Selection) {
		require.Equal(t, "none", attr(in, "autocapitalize"))
		require.Equal(t, "off", attr(in, "autocorrect"))
		require.Equal(t, "false", attr(in, "spellcheck"))
	})
	doc = parse(t, get(t, srv, "/settings/new/iptvchannels").Body.String()).Selection
	for _, n := range []string{"name", "group"} {
		in := doc.Find(`[name="` + n + `"]`)
		require.Equal(t, 1, in.Length(), n)
		for _, a := range []string{"autocapitalize", "autocorrect", "spellcheck"} {
			_, has := in.Attr(a)
			require.False(t, has, "%s keeps the platform's %s", n, a)
		}
	}
}

// TestSettingsRulesTheFormStatesAreCheckedBeforeSubmit (R5-settings-7): the
// name, a root folder's path, a cron expression and a duration carry the
// pattern and the words settings.js shows for a refusal; a value the rule
// takes is the pattern's, anchored by the browser.
func TestSettingsRulesTheFormStatesAreCheckedBeforeSubmit(t *testing.T) {
	srv, _ := settingsServer(t)
	doc := parse(t, get(t, srv, "/settings/new/rootfolders").Body.String()).Selection
	for name, want := range map[string][2]string{
		"__name":       {`[a-z0-9]([a-z0-9\-]{0,61}[a-z0-9])?`, "Use lowercase letters, numbers and hyphens, starting and ending with a letter or number."},
		"path":         {`/data/media/.+`, "Choose a folder under /data/media/."},
		"scanSchedule": {`(@(yearly|annually|monthly|weekly|daily|midnight|hourly)|@every \S+|\S+( \S+){4})`, "Use a cron expression of five fields, like 0 3 * * *."},
	} {
		in := doc.Find(`[name="` + name + `"]`)
		require.Equal(t, want[0], attr(in, "pattern"), name)
		require.Equal(t, want[1], attr(in, "data-invalid-message"), name)
	}
	_, has := doc.Find(`[name="minFreeBytes"]`).Attr("pattern")
	require.False(t, has, "a number is checked by its min")
	doc = parse(t, get(t, srv, "/settings/new/indexers").Body.String()).Selection
	require.Equal(t, "Use a duration like 15m, 1h or 1h30m.", attr(doc.Find(`[name="requestDelay"]`), "data-invalid-message"))
	require.Contains(t, attr(doc.Find(`[name="requestDelay"]`), "pattern"), `(ns|us|µs|μs|ms|s|m|h)`)
	js := readStatic(t, "assets/js/settings.js")
	require.Contains(t, js, "el.validity.valid", "pattern and type mismatches reach the one invalid style")
	require.Contains(t, js, "data-invalid-message")
}

// TestSettingsHelpAndFootersStandUnderTheirPlatter (R5-settings-4,
// R5-collections-users-4): a group's header is its title alone; its Help
// and Footer are Footnote sentences after the platter, never inside it.
func TestSettingsHelpAndFootersStandUnderTheirPlatter(t *testing.T) {
	srv, _ := settingsServer(t)
	for _, slug := range []string{"rootfolders", "indexers", "metadataproviders", "downloadclients", "importlists", "subtitleproviders", "subtitleprofiles", "transcodeprofiles", "iptvproviders"} {
		doc := parse(t, get(t, srv, "/settings/new/"+slug).Body.String()).Selection
		require.Zero(t, doc.Find(`[data-slot="card-content"] [data-section-footer]`).Length(), slug)
		require.Zero(t, doc.Find(`[data-slot="card-description"]`).Length(), slug)
		doc.Find("[data-section-footer]").Each(func(_ int, p *goquery.Selection) {
			require.True(t, p.Prev().Is(`[data-slot="card-content"], [data-section-footer]`), "%s: a footer follows its platter", slug)
		})
	}
	doc := parse(t, get(t, srv, "/settings/new/indexers").Body.String()).Selection
	require.Zero(t, doc.Find(`[data-section="Indexer"] [data-section-footer]`).Length(), "the definition's sentence is its row's help")
	require.Contains(t, doc.Find(`[data-section="Indexer"]`).Text(), "pick a bundled Cardigann definition")
	css := readStatic(t, "assets/css/modal.css")
	require.Contains(t, css, `[data-settings-form] [data-section-footer] {`)
	require.Contains(t, css, `margin: var(--group-header-gap) 0 0; padding-inline: var(--platter-pad);`)
}

// TestSettingsMapRowsAreRowsWithNamedColumns (R5-settings-5): a pair is one
// row of the platter, hairline between pairs, its fields named by the map's
// columns ("Kind" and "Folder" for a client's category folders).
func TestSettingsMapRowsAreRowsWithNamedColumns(t *testing.T) {
	srv, _ := settingsServer(t, usenetClient())
	doc := parse(t, get(t, srv, "/settings/new/downloadclients").Body.String()).Selection
	box := doc.Find(`[data-map="categories"]`)
	require.Equal(t, "Category folders", strings.TrimSpace(box.Find(`[data-rows-head] [data-slot="field-label"]`).First().Text()))
	for _, row := range []*goquery.Selection{box.Find("template [data-map-row]"), box.Find("[data-rows-list] [data-map-row]")} {
		row.Each(func(_ int, r *goquery.Selection) {
			k, v := r.Find("input[data-map-key]"), r.Find("input[data-map-value]")
			require.Equal(t, "Kind", attr(k, "aria-label"))
			require.Equal(t, "Kind", attr(k, "placeholder"))
			require.Equal(t, "Folder", attr(v, "aria-label"))
			require.Equal(t, "Folder", attr(v, "placeholder"))
		})
	}
	doc = parse(t, get(t, srv, "/settings/new/subtitleproviders").Body.String()).Selection
	row := doc.Find(`[data-map="options"] template [data-map-row]`)
	require.Equal(t, "Key", attr(row.Find("input[data-map-key]"), "aria-label"))
	require.Equal(t, "Value", attr(row.Find("input[data-map-value]"), "placeholder"))
	css := readStatic(t, "assets/css/modal.css")
	require.Contains(t, css, `[data-settings-form] [data-map-row] + [data-map-row] { box-shadow: inset 0 var(--hairline) 0 var(--separator); }`)
	require.Contains(t, css, `padding-block: 0.5rem;`)
	js := readStatic(t, "assets/js/settings.js")
	require.Less(t, strings.Index(js, "row.scrollIntoView({ block: 'nearest'"), strings.Index(js, "if (first) first.focus({ preventScroll: true });"), "the row is brought into view, then its key takes the focus")
}

// TestSettingsEditSheetNamesItsRecord (R5-settings-6): an Edit sheet's
// subtitle is the record's own name, an Add sheet's its kind's help, a
// built-in record's what it is.
func TestSettingsEditSheetNamesItsRecord(t *testing.T) {
	srv, _ := settingsServer(t, usenetClient(), profile("hd", true))
	doc := parse(t, get(t, srv, "/settings/edit/downloadclients/media/eweka").Body.String()).Selection
	require.Equal(t, "eweka", strings.TrimSpace(doc.Find(`[data-slot="dialog-description"]`).Text()))
	require.Contains(t, doc.Find(`[data-sheet-bar] [data-slot="dialog-title"]`).Text(), "Edit Download Client")
	doc = parse(t, get(t, srv, "/settings/edit/qualityprofiles/-/hd").Body.String()).Selection
	require.Equal(t, "Built-in Quality Profile", strings.TrimSpace(doc.Find(`[data-slot="dialog-description"]`).Text()))
	doc = parse(t, get(t, srv, "/settings/new/downloadclients").Body.String()).Selection
	require.Contains(t, doc.Find(`[data-slot="dialog-description"]`).Text(), "An embedded torrent")
}

// TestThePhonesSheetMeetsTheScreensEdges holds the phone's bottom sheet, and
// the pending frame that stands for it, to the frame of 2026-12-30 (style
// guide §4.5.4, Frame; the owner: "the highlighted border is unnecessary
// since it's at the edge of the screen"): on the screen's left, right and
// bottom edges, opaque, with no rim, its own fill drawn below its foot. How
// it looks and that a drag shows no page under it are proved in a browser.
func TestThePhonesSheetMeetsTheScreensEdges(t *testing.T) {
	css := readStatic(t, "assets/css/input.css")
	block := func(anchor string) string {
		t.Helper()
		rule := from(t, css, anchor)
		end := strings.Index(rule, "\n  }")
		require.Positive(t, end)
		return rule[:end]
	}
	sheet := block("@media (width < 40rem) {\n  [data-slot=\"dialog-content\"] {\n    top: auto;")
	pending := block("  [data-sheet-pending-frame] {\n    inset: auto 0 0 0;")
	for _, want := range []string{"left: 0;", "right: 0;", "bottom: 0;", "max-height: calc(100dvh - var(--sheet-top));"} {
		require.Contains(t, sheet, want)
	}
	for name, rule := range map[string]string{"the sheet": sheet, "the pending frame": pending} {
		for _, want := range []string{
			"border-radius: var(--radius-3xl) " + "var(--radius-3xl) 0 0;",
			"background: var(--platter-solid);",
			"backdrop-filter: none;",
			"box-shadow: var(--sheet-fill);",
		} {
			require.Contains(t, rule, want, name)
		}
		for _, gone := range []string{"glass", "0.5rem", "shadow-4"} {
			require.NotContains(t, rule, gone, name)
		}
	}
	require.Contains(t, sheet, "--platter: var(--platter-solid-2);", "a group inside it is one step up")
	require.NotContains(t, css, "--sheet-foot-r", "the foot is square: the token is retired")
	require.Contains(t, css, "16rem 0 var(--platter-solid);", "the fill reaches below the furthest a drag lifts the sheet")
	require.Contains(t, readStatic(t, "assets/css/modal.css"), "[data-form-dialog] > :is([data-slot=\"dialog-header\"], [data-slot=\"dialog-footer\"]) { background: var(--platter-solid); }", "a form sheet's bars are the sheet's fill")
}
