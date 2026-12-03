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

// Package activity is the dashboard's and the Activity pages' rules: which
// list a file's transcode, subtitles and markers, and an item's grab,
// belong to, the row each is shown as, and the order of each list. The data
// service applies them where the files and items are (the stateless ui
// design, 2026-12-03, phase 2); they were ui/projection's.
package activity

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// The words of a file's subtitles and markers, as the caption and markers
// controllers write them.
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

// SubtitlePhases are the subtitle phases a list holds a file in: what a
// query of the files' subtitles picks.
var SubtitlePhases = []string{subsSearching, subsWanted, subsBlocked, subsSatisfied}

// NewestFirst reports whether list is ordered the newest first: what has
// ended. What runs or waits is the longest-waiting first.
func NewestFirst(list pb.ActivityList) bool {
	switch list {
	case pb.ActivityList_ACTIVITY_LIST_TRANSCODES_FAILED, pb.ActivityList_ACTIVITY_LIST_TRANSCODES_SKIPPED,
		pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_FAILED, pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_COMPLETED,
		pb.ActivityList_ACTIVITY_LIST_SUBTITLES_FAILED, pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SATISFIED,
		pb.ActivityList_ACTIVITY_LIST_MARKERS_FOUND, pb.ActivityList_ACTIVITY_LIST_MARKERS_NOT_FOUND,
		pb.ActivityList_ACTIVITY_LIST_MARKERS_ERROR:
		return true
	}
	return false
}

// Transcode is a file's transcode as a row and the list it is in; false
// for a file with no transcode, or one that succeeded (counted, not
// listed).
func Transcode(mf *pb.MediaFile) (*pb.TranscodeActivity, pb.ActivityList, bool) {
	ts := mf.GetTranscode()
	if ts == nil {
		return nil, 0, false
	}
	var list pb.ActivityList
	var at []*timestamppb.Timestamp
	switch ts.GetPhase() {
	case pb.TranscodePhase_TRANSCODE_PHASE_RUNNING, pb.TranscodePhase_TRANSCODE_PHASE_SWAPPING:
		list, at = pb.ActivityList_ACTIVITY_LIST_TRANSCODES_RUNNING, []*timestamppb.Timestamp{ts.GetStartedAt(), ts.GetPlannedAt()}
	case pb.TranscodePhase_TRANSCODE_PHASE_PENDING, pb.TranscodePhase_TRANSCODE_PHASE_PLANNED, pb.TranscodePhase_TRANSCODE_PHASE_QUEUED:
		list, at = pb.ActivityList_ACTIVITY_LIST_TRANSCODES_PENDING, []*timestamppb.Timestamp{ts.GetPlannedAt()}
	case pb.TranscodePhase_TRANSCODE_PHASE_FAILED:
		list, at = pb.ActivityList_ACTIVITY_LIST_TRANSCODES_FAILED, []*timestamppb.Timestamp{ts.GetFinishedAt(), ts.GetPlannedAt()}
	case pb.TranscodePhase_TRANSCODE_PHASE_SKIPPED:
		list, at = pb.ActivityList_ACTIVITY_LIST_TRANSCODES_SKIPPED, []*timestamppb.Timestamp{ts.GetFinishedAt(), ts.GetPlannedAt()}
	default:
		return nil, 0, false
	}
	row := &pb.TranscodeActivity{
		File: mf.GetId(), FileUid: mf.GetUid(), Name: path.Base(mf.GetPath()),
		ItemKind: mf.GetMedia().GetKind(), Item: mf.GetMedia().GetName(),
		Phase: cards.Word(ts.GetPhase()), Profile: ts.GetProfile(), Class: ts.GetClass(), Plan: ts.GetPlan(),
		Reason: ts.GetReason(), Message: ts.GetMessage(),
	}
	for _, t := range at {
		if t != nil && !t.AsTime().IsZero() {
			row.Since = t
			break
		}
	}
	return row, list, true
}

// Subtitles is a file's subtitles as a row and the list it is in; false for
// a file whose subtitles are in none.
func Subtitles(mf *pb.MediaFile) (*pb.FileActivity, pb.ActivityList, bool) {
	st := mf.GetSubtitles()
	if st == nil {
		return nil, 0, false
	}
	row := fileRow(mf)
	row.State = st.GetPhase()
	row.Detail = subtitleDetail(st)
	if st.GetReason() != "" || st.GetMessage() != "" {
		row.Message = strings.TrimPrefix(strings.TrimSpace(st.GetReason()+": "+st.GetMessage()), ": ")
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
	var list pb.ActivityList
	switch phase := st.GetPhase(); {
	case phase == subsSearching:
		list = pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SEARCHING
		row.Since = earliest(st.GetItems(), func(it *pb.SubtitleItem) *timestamppb.Timestamp {
			if it.GetState() != subSearching {
				return nil
			}
			return it.GetDispatchedAt()
		})
	case phase == subsBlocked || (failedItem && phase == subsWanted):
		list = pb.ActivityList_ACTIVITY_LIST_SUBTITLES_FAILED
		row.Since = latest(st.GetItems(), (*pb.SubtitleItem).GetLastAttemptAt)
		if row.Since == nil {
			row.Since = mf.GetCreatedAt()
		}
		if phase == subsWanted {
			row.State = "Failed"
		}
	case phase == subsWanted:
		list = pb.ActivityList_ACTIVITY_LIST_SUBTITLES_WANTED
		row.Since = earliest(st.GetItems(), (*pb.SubtitleItem).GetNextSearchAt)
	case phase == subsSatisfied:
		list = pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SATISFIED
		row.Since = latest(st.GetItems(), (*pb.SubtitleItem).GetDownloadedAt)
	default:
		return nil, 0, false
	}
	return row, list, true
}

// Markers is a video file's markers as a row and the list it is in; false
// for a file of another kind, or one not yet probed.
func Markers(mf *pb.MediaFile) (*pb.FileActivity, pb.ActivityList, bool) {
	if k := mf.GetMedia().GetKind(); k != pb.MediaKind_MEDIA_KIND_MOVIE && k != pb.MediaKind_MEDIA_KIND_EPISODE {
		return nil, 0, false
	}
	if mf.GetProbeHash() == "" {
		return nil, 0, false
	}
	row := fileRow(mf)
	m := mf.GetMarkers()
	if m == nil {
		row.State, row.Detail, row.Since = "Pending", "not looked at yet", mf.GetCreatedAt()
		return row, pb.ActivityList_ACTIVITY_LIST_MARKERS_PENDING, true
	}
	row.Since = m.GetFetchedAt()
	if a := m.GetAnalyzedAt(); a != nil && (row.Since == nil || a.AsTime().After(row.Since.AsTime())) {
		row.Since = a
	}
	switch {
	case len(m.GetSegments()) > 0:
		row.State, row.Detail = "Found", segmentsDetail(m.GetSegments())
		return row, pb.ActivityList_ACTIVITY_LIST_MARKERS_FOUND, true
	case m.GetResult() == markersError || (m.GetResult() == "" && m.GetAnalysisResult() == markersError):
		row.State, row.Detail = "Error", markersSources(m)
		row.Message = m.GetMessage()
		if row.Message == "" {
			row.Message = m.GetAnalysisMessage()
		}
		return row, pb.ActivityList_ACTIVITY_LIST_MARKERS_ERROR, true
	default:
		row.State, row.Detail = "None found", markersSources(m)
		return row, pb.ActivityList_ACTIVITY_LIST_MARKERS_NOT_FOUND, true
	}
}

// Download is the list a grab in phase is in; false for none. imported
// says it is counted as imported too.
func Download(phase pb.DownloadPhase) (list pb.ActivityList, imported, ok bool) {
	switch phase {
	case pb.DownloadPhase_DOWNLOAD_PHASE_DOWNLOADING:
		return pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_ACTIVE, false, true
	case pb.DownloadPhase_DOWNLOAD_PHASE_PENDING, pb.DownloadPhase_DOWNLOAD_PHASE_ASSIGNED,
		pb.DownloadPhase_DOWNLOAD_PHASE_QUEUED, pb.DownloadPhase_DOWNLOAD_PHASE_PAUSED:
		return pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_PENDING, false, true
	case pb.DownloadPhase_DOWNLOAD_PHASE_FAILED, pb.DownloadPhase_DOWNLOAD_PHASE_BLOCKLISTED:
		return pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_FAILED, false, true
	case pb.DownloadPhase_DOWNLOAD_PHASE_IMPORTED:
		return pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_COMPLETED, true, true
	case pb.DownloadPhase_DOWNLOAD_PHASE_COMPLETED, pb.DownloadPhase_DOWNLOAD_PHASE_SEEDING, pb.DownloadPhase_DOWNLOAD_PHASE_REMOVING:
		return pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_COMPLETED, false, true
	}
	return 0, false, false
}

// Order sorts rows of list by when each began, by since: the newest first
// for what has ended, the longest-waiting first otherwise; stable, so rows
// of one moment keep the order they came in.
func Order[R any](list pb.ActivityList, rows []R, since func(R) *timestamppb.Timestamp) {
	newest := NewestFirst(list)
	slices.SortStableFunc(rows, func(a, b R) int {
		x, y := moment(since(a)), moment(since(b))
		if newest {
			x, y = y, x
		}
		return x.Compare(y)
	})
}

func moment(t *timestamppb.Timestamp) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.AsTime()
}

// fileRow is mf's row without its state.
func fileRow(mf *pb.MediaFile) *pb.FileActivity {
	return &pb.FileActivity{File: mf.GetId(), Name: path.Base(mf.GetPath()), ItemKind: mf.GetMedia().GetKind(), Item: mf.GetMedia().GetName()}
}

// subtitleDetail is the languages a file's subtitles are about: the
// missing ones and why, else the present ones and from where.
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

// subtitleLanguage is a subtitle key ("en", "en:forced", "en:hi") in words.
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

// subtitleStateWords is a missing language's state in words.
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

// segmentsDetail is the segments found, each its kind, span and source.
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

// earliest is the earliest of the items' times at, nil for none.
func earliest(items []*pb.SubtitleItem, at func(*pb.SubtitleItem) *timestamppb.Timestamp) *timestamppb.Timestamp {
	var out *timestamppb.Timestamp
	for _, it := range items {
		if t := at(it); t != nil && !t.AsTime().IsZero() && (out == nil || t.AsTime().Before(out.AsTime())) {
			out = t
		}
	}
	return out
}

// latest is the latest of the items' times at, nil for none.
func latest(items []*pb.SubtitleItem, at func(*pb.SubtitleItem) *timestamppb.Timestamp) *timestamppb.Timestamp {
	var out *timestamppb.Timestamp
	for _, it := range items {
		if t := at(it); t != nil && !t.AsTime().IsZero() && (out == nil || t.AsTime().After(out.AsTime())) {
			out = t
		}
	}
	return out
}
