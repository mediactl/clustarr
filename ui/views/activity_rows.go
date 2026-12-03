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
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/projection"
)

// The dashboard's and the Activity pages' rows (the stateless ui design,
// 2026-12-03, phase 2): each is one message of the data service's
// ActivityService mapped to what a row shows, one at a time. The service
// orders, pages and counts; nothing here sorts, filters or counts a list.

// ActivitySummary is the dashboard's and the Activity pages' view of the
// data service's lists: each state's total, and the rows of the page asked
// for.
type ActivitySummary struct {
	Transcodes TranscodeSummary
	Downloads  DownloadSummary
	Subtitles  SubtitleSummary
	Markers    MarkerSummary
}

// TranscodeSummary is every MediaFile's status.transcode by state.
type TranscodeSummary struct {
	Running   TranscodeList
	Pending   TranscodeList
	Failed    TranscodeList
	Skipped   TranscodeList
	Succeeded int
}

// TranscodeList is one state's rows and how many files are in it.
type TranscodeList struct {
	Rows  []TranscodeRow
	Total int
}

// TranscodeRow is one MediaFile's transcode.
type TranscodeRow struct {
	File    projection.Ref
	FileUID string // for the progress read
	Name    string // the file's base name
	ItemURL string // the library page of the item it backs
	Phase   string // the phase's word: "Running", "Queued", ...
	Profile string
	Class   string
	Plan    string
	Reason  string
	Message string
	Since   time.Time
	Percent int32 // a running transcode's progress, else -1
}

// DownloadSummary is every grab entry by phase.
type DownloadSummary struct {
	Active    DownloadList
	Pending   DownloadList
	Failed    DownloadList
	Completed DownloadList
	Imported  int
}

// DownloadList is one state's rows and how many entries are in it.
type DownloadList struct {
	Rows  []DownloadRow
	Total int
}

// DownloadRow is one grab entry on the Activity pages (ADR-0019 §6.12): the
// item that holds it, its kind, the entry as the data service carries it,
// and the children it covers by name (a series' episodes, a comic's
// issues).
type DownloadRow struct {
	Owner     schema.ItemRef
	OwnerKind mediakind.Kind
	Entry     *pb.Download
	Covered   []string
}

// SubtitleSummary is every MediaFile's status.subtitles by state.
type SubtitleSummary struct {
	Searching ActivityFileList
	Wanted    ActivityFileList
	Failed    ActivityFileList
	Satisfied ActivityFileList
}

// MarkerSummary is every movie's and episode's file by its skip segments.
type MarkerSummary struct {
	Pending  ActivityFileList
	Found    ActivityFileList
	NotFound ActivityFileList
	Error    ActivityFileList
}

// ActivityFileList is one state's rows and how many files are in it.
type ActivityFileList struct {
	Rows  []ActivityFileRow
	Total int
}

// ActivityFileRow is one MediaFile's subtitles or markers.
type ActivityFileRow struct {
	File    projection.Ref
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

// activityItemURL is the library page of the item a file backs.
func activityItemURL(ns string, kind pb.MediaKind, name string) string {
	return "/library/" + ns + "/" + string(projection.KindOf(kind)) + "/" + name
}

func momentOf(t *timestamppb.Timestamp) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.AsTime().UTC()
}

// TranscodeRowOf is a transcode message as a row; its percent is unknown
// (-1) until the page reads it.
func TranscodeRowOf(ns string, m *pb.TranscodeActivity) TranscodeRow {
	return TranscodeRow{
		File:    projection.Ref{Namespace: ns, Name: m.GetFile()},
		FileUID: m.GetFileUid(),
		Name:    m.GetName(),
		ItemURL: activityItemURL(ns, m.GetItemKind(), m.GetItem()),
		Phase:   m.GetPhase(),
		Profile: m.GetProfile(),
		Class:   m.GetClass(),
		Plan:    m.GetPlan(),
		Reason:  m.GetReason(),
		Message: m.GetMessage(),
		Since:   momentOf(m.GetSince()),
		Percent: -1,
	}
}

// ActivityFileRowOf is a file message as a row.
func ActivityFileRowOf(ns string, m *pb.FileActivity) ActivityFileRow {
	return ActivityFileRow{
		File:    projection.Ref{Namespace: ns, Name: m.GetFile()},
		Name:    m.GetName(),
		ItemURL: activityItemURL(ns, m.GetItemKind(), m.GetItem()),
		State:   m.GetState(),
		Detail:  m.GetDetail(),
		Message: m.GetMessage(),
		Since:   momentOf(m.GetSince()),
	}
}

// DownloadRowOf is a download message as a row.
func DownloadRowOf(ns string, m *pb.DownloadActivity) DownloadRow {
	kind := projection.KindOf(m.GetOwnerKind())
	return DownloadRow{
		Owner:     schema.ItemRef{Kind: objectKind(kind), Ref: schema.Ref{Namespace: ns, Name: m.GetOwner(), UID: m.GetOwnerUid()}},
		OwnerKind: kind,
		Entry:     m.GetDownload(),
		Covered:   m.GetCovered(),
	}
}

// objectKind is a media kind as its object kind ("audiobook" -> "Audiobook").
func objectKind(k mediakind.Kind) string {
	s := string(k)
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// TranscodeListOf is a page of transcodes as a list.
func TranscodeListOf(ns string, p *pb.ActivityPage) TranscodeList {
	out := TranscodeList{Total: int(p.GetTotal())}
	for _, m := range p.GetTranscodes() {
		out.Rows = append(out.Rows, TranscodeRowOf(ns, m))
	}
	return out
}

// DownloadListOf is a page of downloads as a list.
func DownloadListOf(ns string, p *pb.ActivityPage) DownloadList {
	out := DownloadList{Total: int(p.GetTotal())}
	for _, m := range p.GetDownloads() {
		out.Rows = append(out.Rows, DownloadRowOf(ns, m))
	}
	return out
}

// ActivityFileListOf is a page of files as a list.
func ActivityFileListOf(ns string, p *pb.ActivityPage) ActivityFileList {
	out := ActivityFileList{Total: int(p.GetTotal())}
	for _, m := range p.GetFiles() {
		out.Rows = append(out.Rows, ActivityFileRowOf(ns, m))
	}
	return out
}
