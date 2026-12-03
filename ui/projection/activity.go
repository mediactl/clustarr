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

package projection

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// The words a file's subtitles and markers are said in, as the manager
// writes them.
const (
	subsWanted    = "Wanted"
	subsSearching = "Searching"
	subsSatisfied = "Satisfied"
	subsBlocked   = "Blocked"

	subPending     = "pending"
	subSearching   = "searching"
	subDownloaded  = "downloaded"
	subUpgradable  = "upgradable"
	subUnavailable = "unavailable"
	subFailed      = "failed"

	markersError = "Error"
)

// SubtitleSummary is every MediaFile's status.subtitles by state, the
// Activity page's Subtitles tabs (owner, 2026-11-10).
type SubtitleSummary struct {
	Searching FileList // a fetch outstanding; the longest-waiting first
	Wanted    FileList // a language missing, its next search ahead; the soonest first
	Failed    FileList // Blocked, or a language whose fetch failed; the newest first
	Satisfied FileList // every wanted language present; the newest download first
}

// MarkerSummary is every movie's and episode's file by its skip segments,
// the Activity page's Markers tabs (owner, 2026-11-10).
type MarkerSummary struct {
	Pending  FileList // probed, nothing has looked yet; the oldest file first
	Found    FileList // segments found; the newest first
	NotFound FileList // TheIntroDB and the analysis found none; the newest first
	Error    FileList // TheIntroDB could not be asked, or the analysis failed; the newest first
}

// FileList is one state's rows and how many files are in it.
type FileList struct {
	Rows  []FileRow
	Total int
}

// FileRow is one MediaFile's subtitles or markers.
type FileRow struct {
	File    Ref
	Name    string // the file's base name
	ItemURL string // the library page of the item it backs
	// State is the row's badge: the subtitles' phase, or the markers'
	// result.
	State string
	// Detail is the row's one line: the languages, or the segments.
	Detail string
	// Message is a failure's text, "" for none.
	Message string
	// Since dates the row: when its state began, or (Wanted) when its next
	// search is due.
	Since time.Time
}

// buildSubtitles sorts the files of namespace ns by where their subtitles
// stand: a fetch outstanding, a language waiting for its next search, a
// plan blocked or a fetch failed, every language present.
func buildSubtitles(ns string, files []*pb.MediaFile) SubtitleSummary {
	var searching, wanted, failed, satisfied []FileRow
	for _, mf := range files {
		st := mf.GetSubtitles()
		if st == nil {
			continue
		}
		row := fileRow(ns, mf)
		row.State = st.GetPhase()
		row.Detail = subtitleDetail(st)
		if st.GetReason() != "" || st.GetMessage() != "" {
			row.Message = strings.TrimSpace(st.GetReason() + ": " + st.GetMessage())
			row.Message = strings.TrimPrefix(row.Message, ": ")
		}
		failedItem := false
		for _, it := range st.GetItems() {
			if it.GetState() == subFailed {
				failedItem = true
				if row.Message == "" && it.GetLastError() != "" {
					row.Message = it.GetLangKey() + ": " + it.GetLastError()
				}
			}
		}
		switch phase := st.GetPhase(); {
		case phase == subsSearching:
			row.Since = earliest(st.GetItems(), func(it *pb.SubtitleItem) *timestamppb.Timestamp {
				if it.GetState() != subSearching {
					return nil
				}
				return it.GetDispatchedAt()
			})
			searching = append(searching, row)
		case phase == subsBlocked || (failedItem && phase == subsWanted):
			row.Since = latest(st.GetItems(), (*pb.SubtitleItem).GetLastAttemptAt)
			if row.Since.IsZero() {
				row.Since = momentOf(mf.GetCreatedAt()).UTC()
			}
			if phase == subsWanted {
				row.State = "Failed"
			}
			failed = append(failed, row)
		case phase == subsWanted:
			row.Since = earliest(st.GetItems(), (*pb.SubtitleItem).GetNextSearchAt)
			wanted = append(wanted, row)
		case phase == subsSatisfied:
			row.Since = latest(st.GetItems(), (*pb.SubtitleItem).GetDownloadedAt)
			satisfied = append(satisfied, row)
		}
	}
	return SubtitleSummary{
		Searching: fileList(searching, oldestFirst, DashboardRows),
		Wanted:    fileList(wanted, oldestFirst, DashboardRows),
		Failed:    fileList(failed, newestFirst, DashboardRows),
		Satisfied: fileList(satisfied, newestFirst, DashboardRows),
	}
}

// subtitleDetail is a subtitles block's line in words (2026-11-28, the
// designer's round 5): each language missing and why ("English · pending",
// "French · not yet available"), else the ones present with their
// providers ("English from opensubtitles"). The profile's name is left out:
// it is the language again more often than not.
func subtitleDetail(st *pb.FileSubtitles) string {
	var missing, present []string
	for _, it := range st.GetItems() {
		lang := subtitleLanguage(it.GetLangKey())
		switch it.GetState() {
		case subDownloaded, subUpgradable:
			if it.GetProvider() != "" {
				lang += " from " + it.GetProvider()
			}
			present = append(present, lang)
		default:
			missing = append(missing, lang+" · "+subtitleStateWords(it.GetState()))
		}
	}
	if len(missing) > 0 {
		return strings.Join(missing, ", ")
	}
	return strings.Join(present, ", ")
}

// subtitleLanguage is a subtitle LangKey ("en", "pt-BR:hi", "ja:forced")
// as its language's English name, forced and HI said after it.
func subtitleLanguage(key string) string {
	code, mark, _ := strings.Cut(key, ":")
	name := code
	if tag, err := language.Parse(code); err == nil {
		if n := display.English.Languages().Name(tag); n != "" {
			name = n
		}
	}
	switch mark {
	case "forced":
		name += " (forced)"
	case "hi":
		name += " (SDH)"
	}
	return name
}

// subtitleStateWords is why a language is missing, in words.
func subtitleStateWords(s string) string {
	switch s {
	case subUnavailable:
		return "not yet available"
	case subFailed:
		return "failed"
	case subSearching:
		return "searching"
	case subPending, "":
		return "pending"
	}
	return strings.ToLower(s)
}

// buildMarkers sorts the probed video files of namespace ns by where their
// markers stand: not looked at yet, segments found, none found, an error.
func buildMarkers(ns string, files []*pb.MediaFile) MarkerSummary {
	var pending, found, notFound, failed []FileRow
	for _, mf := range files {
		if k := kindOf(mf.GetMedia().GetKind()); k != mediakind.Movie && k != mediakind.Episode {
			continue
		}
		if mf.GetProbeHash() == "" {
			continue
		}
		row := fileRow(ns, mf)
		m := mf.GetMarkers()
		if m == nil {
			row.State, row.Detail = "Pending", "not looked at yet"
			row.Since = momentOf(mf.GetCreatedAt()).UTC()
			pending = append(pending, row)
			continue
		}
		row.Since = momentOf(m.GetFetchedAt()).UTC()
		if a := momentOf(m.GetAnalyzedAt()); a.After(row.Since) {
			row.Since = a.UTC()
		}
		switch {
		case len(m.GetSegments()) > 0:
			row.State, row.Detail = "Found", segmentsDetail(m.GetSegments())
			found = append(found, row)
		case m.GetResult() == markersError || (m.GetResult() == "" && m.GetAnalysisResult() == markersError):
			row.State, row.Detail = "Error", markersSources(m)
			row.Message = m.GetMessage()
			if row.Message == "" {
				row.Message = m.GetAnalysisMessage()
			}
			failed = append(failed, row)
		default:
			row.State, row.Detail = "None found", markersSources(m)
			notFound = append(notFound, row)
		}
	}
	return MarkerSummary{
		Pending:  fileList(pending, oldestFirst, DashboardRows),
		Found:    fileList(found, newestFirst, DashboardRows),
		NotFound: fileList(notFound, newestFirst, DashboardRows),
		Error:    fileList(failed, newestFirst, DashboardRows),
	}
}

// segmentsDetail names a file's segments with their times and sources:
// "intro 0:42-2:12 (theintrodb) · credits 41:10-42:30 (chapters)".
func segmentsDetail(segs []*pb.MarkerSegment) string {
	parts := make([]string, 0, len(segs))
	for _, s := range segs {
		src := s.GetSource()
		if src == "" {
			src = "theintrodb"
		}
		parts = append(parts, fmt.Sprintf("%s %s-%s (%s)", s.GetKind(), clock(s.GetStartMs()), clock(s.GetEndMs()), src))
	}
	return strings.Join(parts, " · ")
}

// markersSources says who looked: TheIntroDB's result and the analysis'.
func markersSources(m *pb.FileMarkers) string {
	var parts []string
	if m.GetResult() != "" {
		parts = append(parts, "TheIntroDB: "+m.GetResult())
	}
	if a := m.GetAnalysisResult(); a != "" {
		parts = append(parts, "analysis: "+a)
	}
	return strings.Join(parts, " · ")
}

// clock is a millisecond offset as m:ss, or h:mm:ss past an hour.
func clock(ms int64) string {
	s := ms / 1000
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// fileRow is mf's row without its state.
func fileRow(ns string, mf *pb.MediaFile) FileRow {
	return FileRow{File: Ref{Namespace: ns, Name: mf.GetId()}, Name: path.Base(mf.GetPath()), ItemURL: itemURL(ns, mf)}
}

// earliest is the earliest of the items' times at, zero for none.
func earliest(items []*pb.SubtitleItem, at func(*pb.SubtitleItem) *timestamppb.Timestamp) time.Time {
	var out time.Time
	for _, it := range items {
		if t := momentOf(at(it)); !t.IsZero() && (out.IsZero() || t.Before(out)) {
			out = t.UTC()
		}
	}
	return out
}

// latest is the latest of the items' times at, zero for none.
func latest(items []*pb.SubtitleItem, at func(*pb.SubtitleItem) *timestamppb.Timestamp) time.Time {
	var out time.Time
	for _, it := range items {
		if t := momentOf(at(it)); t.After(out) {
			out = t.UTC()
		}
	}
	return out
}

// fileList sorts rows by Since and keeps the first keep.
func fileList(rows []FileRow, newest bool, keep int) FileList {
	sort.SliceStable(rows, func(i, j int) bool {
		if newest {
			return rows[i].Since.After(rows[j].Since)
		}
		return rows[i].Since.Before(rows[j].Since)
	})
	return FileList{Rows: rows[:min(len(rows), keep)], Total: len(rows)}
}
