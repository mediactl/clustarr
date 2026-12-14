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

package views

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	common "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/components/chart"
)

// rawEnum is the designer's test for a word that is an enum, not a word
// (R5-activity-dashboard-6): a lower case run then a capital, or two
// capitalised words run together.
var rawEnum = regexp.MustCompile(`\b[a-z]+[A-Z]\w*|\b[A-Z][a-z]+[A-Z]\w*`)

// TestAnActivityEnumIsNeverShownRaw: an Activity popover's State and Reason
// are sentence-case words from the view's table, an enum the table does
// not know is split at its case changes, and the encoder class is the
// hardware's name (the designer's ruling R5-activity-dashboard-6,
// 2026-12-14). A marker source's result reads in words after its source.
func TestAnActivityEnumIsNeverShownRaw(t *testing.T) {
	for enum, want := range map[string]string{
		"VerifyFailed":     "Failed verification",
		"RetriesExhausted": "Out of retries",
		"InvalidSource":    "Unreadable source",
		"PlanSkip":         "Nothing to do",
		"GPUEncodeFailed":  "GPU encode failed",
		"NoCapableAgent":   "No capable agent",
		"all_downloading":  "All downloading",
		"Satisfied":        "Satisfied",
		"None found":       "None found",
		"":                 "",
	} {
		got := activityWord(enum)
		assert.Equal(t, want, got, enum)
		assert.NotRegexp(t, rawEnum, got, enum)
	}
	for _, enum := range []string{"InvalidSource", "SourceChanged", "VerifyFailed", "DeadlineExceeded", "Retriable", "GPUUnavailable", "GPUEncodeFailed", "Cancelled", "RetriesExhausted", "DeadLettered", "PlanSkip", "Transcoded", "ProfileGone", "JobLost", "Backoff", "UnsupportedContainer", "TargetLacksAnchor", "DonorLacksLanguage", "AlignmentRejected", "MuxFailed", "NotFound"} {
		assert.NotRegexp(t, rawEnum, activityWord(enum), enum)
	}
	assert.Equal(t, "Intel GPU", encoderName("intel"))
	assert.Equal(t, "NVIDIA GPU", encoderName("nvidia"))
	assert.Equal(t, "CPU", encoderName("cpu"))
	assert.Equal(t, "TheIntroDB: not found · analysis: error", resultWords("TheIntroDB: NotFound · analysis: Error"))
	assert.Equal(t, "intro 0:33-2:09 (analysis)", resultWords("intro 0:33-2:09 (analysis)"), "a detail of words is left as it is")
}

// TestACountChartTicksWholeNumbers: a count panel's y axis is ticked in
// whole numbers from 0, a step of 1 up to a top of 4, else 2, 5, 10, ...,
// its domain at least [0, 1] (the designer's ruling R5-activity-dashboard-7,
// 2026-12-14: Plex sessions read 0, 0.5, 1). A stacked panel's top is its
// series' sum; a panel that is no count keeps the renderer's ticks.
func TestACountChartTicksWholeNumbers(t *testing.T) {
	panel := func(stacked bool, rows ...[2]float64) ChartPanel {
		p := ChartPanel{Count: true, Stacked: stacked, Keys: []string{"a", "b"}}
		for _, r := range rows {
			p.Data = append(p.Data, chart.Datum{"t": "x", "a": r[0], "b": r[1]})
		}
		return p
	}
	for _, c := range []struct {
		name   string
		p      ChartPanel
		ticks  []float64
		domTop float64
	}{
		{"nothing", panel(false, [2]float64{0, 0}), []float64{0, 1}, 1},
		{"a half", panel(false, [2]float64{0.5, 0}), []float64{0, 1}, 1},
		{"three", panel(false, [2]float64{3, 1}), []float64{0, 1, 2, 3}, 3},
		{"four", panel(false, [2]float64{4, 0}), []float64{0, 1, 2, 3, 4}, 4},
		{"five", panel(false, [2]float64{5, 0}), []float64{0, 2, 4, 6}, 6},
		{"stacked", panel(true, [2]float64{3, 4}), []float64{0, 2, 4, 6, 8}, 8},
		{"a hundred and forty", panel(false, [2]float64{140, 2}), []float64{0, 50, 100, 150}, 150},
	} {
		ticks, dom := countAxis(c.p)
		assert.Equal(t, c.ticks, ticks, c.name)
		require.Len(t, dom, 2, c.name)
		assert.Equal(t, []any{0.0, c.domTop}, dom, c.name)
	}
	ax := yAxis(ChartPanel{Keys: []string{"a"}, Data: []chart.Datum{{"a": 0.5}}})
	assert.Nil(t, ax.Ticks, "a panel that is no count")
	assert.Nil(t, ax.Domain)
}

// TestALibraryChildLightsTheLibraryTab: Collections, Hubs, Import Lists,
// Unmatched and Users are one list, which the tab bar's lit item, the
// section page and the root's back circle all read (R5-collections-users-2,
// 2026-12-14: Import Lists and Unmatched lit no tab, while their Back read
// "Back to Library"). The sidebar still lights each child's own row.
func TestALibraryChildLightsTheLibraryTab(t *testing.T) {
	for _, c := range []struct {
		name               string
		chrome             Chrome
		section, root, own bool
		current            string
	}{
		{"Collections", Chrome{Title: "Collections", Tab: CollectionsTab}, true, true, false, "/library/collections"},
		{"Hubs", Chrome{Title: "Hubs", Tab: HubsTab}, true, true, false, "/library/hubs"},
		{"Import Lists", Chrome{Title: "Import Lists"}, false, true, false, "/import-lists"},
		{"Unmatched", Chrome{Title: "Unmatched"}, false, true, false, "/unmatched"},
		{"Users", Chrome{Title: "Users", Nav: UsersPath, Crumbs: usersCrumbs("Users")}, false, false, true, UsersPath},
		{"a user", Chrome{Title: "Ann", Nav: UsersPath, Crumbs: usersCrumbs("Ann")}, false, false, true, UsersPath},
	} {
		assert.Equal(t, "/library", c.chrome.tabSection(), c.name)
		assert.Equal(t, c.section, c.chrome.sectionPage(), c.name+": section page")
		assert.Equal(t, c.root, c.chrome.libraryChild(), c.name+": the root's back circle")
		_, own := c.chrome.back()
		assert.Equal(t, c.own, own, c.name+": a back of its own")
		assert.Equal(t, c.current, c.chrome.current(), c.name+": the sidebar's row")
	}
	assert.Equal(t, "/activity", Chrome{Title: "Downloads", Activity: "/activity/downloads"}.tabSection())
	assert.Equal(t, "/dashboard", Chrome{Title: "Dashboard"}.tabSection())
	assert.Equal(t, "/library", Chrome{Title: "Library", Tab: "movies"}.tabSection())
}

// TestAFailedDownloadReadsInWords: every DownloadFailureReason but none has
// a line, and a Failed row shows it for an empty message or the engine's
// echo of the reason, never the enum (R6-activity-dashboard-1).
func TestAFailedDownloadReadsInWords(t *testing.T) {
	for _, r := range []common.DownloadFailureReason{
		common.DownloadFailureMissingArticles, common.DownloadFailureDiskFull, common.DownloadFailureEncrypted,
		common.DownloadFailureStalled, common.DownloadFailureWriteError, common.DownloadFailureTimeout,
		common.DownloadFailureImportRejected, common.DownloadFailureImportExpired, common.DownloadFailureManual,
		common.DownloadFailurePayloadMismatch, common.DownloadFailurePayloadUnavailable, common.DownloadFailureReleaseRefused,
	} {
		w := failureWords(string(r))
		assert.NotEmpty(t, w, r)
		assert.NotRegexp(t, rawEnum, w, r)
		assert.Equal(t, w, downloadFailureDetail(&pb.Download{FailureReason: string(r), Message: "the engine reported " + string(r)}))
		assert.Equal(t, w, downloadFailureDetail(&pb.Download{FailureReason: string(r)}))
	}
	assert.Empty(t, failureWords(string(common.DownloadFailureNone)))
	assert.Equal(t, "No reason given", downloadFailureDetail(&pb.Download{}))
	assert.Equal(t, "No reason given", downloadFailureDetail(&pb.Download{FailureReason: "none"}))
	assert.Equal(t, "the indexer said no", downloadFailureDetail(&pb.Download{FailureReason: "stalled", Message: "the indexer said no"}))
	// An archive its decoder refused is a writeError that wrote nothing
	// wrong: the entry carries the engine's words, and they are shown.
	refused := "the archive could not be unpacked: usenet: open rar Rel.part01.rar: rardecode: bad volume number"
	assert.Equal(t, refused, downloadFailureDetail(&pb.Download{FailureReason: "writeError", Message: refused}))
}

// TestAMessageLineHasNoHTMLOrEnums: a popover's Message is cut at an HTML
// body and its enum tokens are words (R6-carried-activity-dashboard-6).
func TestAMessageLineHasNoHTMLOrEnums(t *testing.T) {
	assert.Equal(t, "opensubtitlescom: service unavailable: http 503",
		cleanMessage("opensubtitlescom: ServiceUnavailable: http 503: <!DOCTYPE html><html><body>x</body></html>"))
	assert.Equal(t, "http 503", cleanMessage("http 503: <HTML><head>"))
	assert.Equal(t, "plain text", cleanMessage("plain text"))
	assert.Equal(t, "", cleanMessage(""))
}
