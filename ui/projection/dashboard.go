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
	"context"
	"path"
	"sort"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// DashboardRows caps each list the dashboard and the Activity pages show,
// which they page through (owner, 2026-11-04: "All tables should have the
// same max rows ... a pagination footer to browse more"); the totals count
// all. 500 since the Activity pages (2026-11-10), which list each state in
// full pages rather than the dashboard's four rows.
const DashboardRows = 500

// Dashboard is the dashboard's and the Activity pages' view of one
// projection round: the grab entries' downloads and the MediaFiles'
// transcodes, subtitles and markers, counted by state, with the first
// DashboardRows of each list.
type Dashboard struct {
	Transcodes TranscodeSummary
	Downloads  DownloadSummary
	Subtitles  SubtitleSummary
	Markers    MarkerSummary
}

// TranscodeSummary is every MediaFile's status.transcode by state.
type TranscodeSummary struct {
	Running   TranscodeList // Running, Swapping; the longest-running first
	Pending   TranscodeList // Pending, Planned, Queued; the longest-waiting first
	Failed    TranscodeList // the newest first
	Skipped   TranscodeList // the newest first
	Succeeded int
}

// TranscodeList is one state's rows and how many files are in it.
type TranscodeList struct {
	Rows  []TranscodeRow
	Total int
}

// TranscodeRow is one MediaFile's transcode.
type TranscodeRow struct {
	File    Ref
	Name    string // the file's base name
	ItemURL string // the library page of the item it backs
	Phase   string // the phase's word: "Running", "Queued", ...
	Profile string
	Class   string
	Plan    string // TranscodePlan.Describe, or empty
	Reason  string
	Message string
	Since   time.Time
	Percent int32 // a running transcode's progress, else -1

	uid string // for the progress read
}

// DownloadSummary is every grab entry by phase.
type DownloadSummary struct {
	Active  DownloadList // Downloading; the oldest grab first
	Pending DownloadList // Pending, Assigned, Queued, Paused; the oldest first
	Failed  DownloadList // Failed, Blocklisted; the newest first
	// Completed are the entries past their transfer: Completed (waiting to
	// import), Seeding, Imported and Removing; the newest first.
	Completed DownloadList
	Imported  int
}

// DownloadList is one state's rows and how many entries are in it.
type DownloadList struct {
	Rows  []DownloadRow
	Total int
}

// buildDashboard summarises a round's files and grab rows in namespace ns:
// the transcodes by phase (a running one's percent read through progress),
// the grabs by phase, the subtitles and the markers.
func buildDashboard(ctx context.Context, ns string, files []*pb.MediaFile, rows []DownloadRow, progress TranscodeProgressFunc) Dashboard {
	var running, pending, failed, skipped []TranscodeRow
	succeeded := 0
	for _, mf := range files {
		ts := mf.GetTranscode()
		if ts == nil {
			continue
		}
		switch ts.GetPhase() {
		case pb.TranscodePhase_TRANSCODE_PHASE_RUNNING, pb.TranscodePhase_TRANSCODE_PHASE_SWAPPING:
			running = append(running, transcodeRow(ns, mf, ts.GetStartedAt(), ts.GetPlannedAt()))
		case pb.TranscodePhase_TRANSCODE_PHASE_PENDING, pb.TranscodePhase_TRANSCODE_PHASE_PLANNED, pb.TranscodePhase_TRANSCODE_PHASE_QUEUED:
			pending = append(pending, transcodeRow(ns, mf, ts.GetPlannedAt()))
		case pb.TranscodePhase_TRANSCODE_PHASE_FAILED:
			failed = append(failed, transcodeRow(ns, mf, ts.GetFinishedAt(), ts.GetPlannedAt()))
		case pb.TranscodePhase_TRANSCODE_PHASE_SKIPPED:
			skipped = append(skipped, transcodeRow(ns, mf, ts.GetFinishedAt(), ts.GetPlannedAt()))
		case pb.TranscodePhase_TRANSCODE_PHASE_SUCCEEDED:
			succeeded++
		}
	}
	d := Dashboard{Transcodes: TranscodeSummary{
		Running:   transcodeList(running, oldestFirst, DashboardRows),
		Pending:   transcodeList(pending, oldestFirst, DashboardRows),
		Failed:    transcodeList(failed, newestFirst, DashboardRows),
		Skipped:   transcodeList(skipped, newestFirst, DashboardRows),
		Succeeded: succeeded,
	}}
	if progress != nil {
		for i := range d.Transcodes.Running.Rows {
			r := &d.Transcodes.Running.Rows[i]
			pctx, cancel := context.WithTimeout(ctx, progressTimeout)
			if pct, ok, err := progress(pctx, r.uid); err == nil && ok {
				r.Percent = pct
			}
			cancel()
		}
	}
	var active, waiting, broken, done []DownloadRow
	for _, row := range rows {
		switch row.Entry.GetPhase() {
		case pb.DownloadPhase_DOWNLOAD_PHASE_DOWNLOADING:
			active = append(active, row)
		case pb.DownloadPhase_DOWNLOAD_PHASE_PENDING, pb.DownloadPhase_DOWNLOAD_PHASE_ASSIGNED,
			pb.DownloadPhase_DOWNLOAD_PHASE_QUEUED, pb.DownloadPhase_DOWNLOAD_PHASE_PAUSED:
			waiting = append(waiting, row)
		case pb.DownloadPhase_DOWNLOAD_PHASE_FAILED, pb.DownloadPhase_DOWNLOAD_PHASE_BLOCKLISTED:
			broken = append(broken, row)
		case pb.DownloadPhase_DOWNLOAD_PHASE_IMPORTED:
			d.Downloads.Imported++
			done = append(done, row)
		case pb.DownloadPhase_DOWNLOAD_PHASE_COMPLETED, pb.DownloadPhase_DOWNLOAD_PHASE_SEEDING, pb.DownloadPhase_DOWNLOAD_PHASE_REMOVING:
			done = append(done, row)
		}
	}
	d.Downloads.Active = downloadList(active, oldestFirst, DashboardRows)
	d.Downloads.Pending = downloadList(waiting, oldestFirst, DashboardRows)
	d.Downloads.Failed = downloadList(broken, newestFirst, DashboardRows)
	d.Downloads.Completed = downloadList(done, newestFirst, DashboardRows)
	d.Subtitles = buildSubtitles(ns, files)
	d.Markers = buildMarkers(ns, files)
	return d
}

// progressTimeout bounds one transcode-progress read.
const progressTimeout = 2 * time.Second

const (
	oldestFirst = false
	newestFirst = true
)

// transcodeRow is one file's transcode as a row: since the first of at
// that is set.
func transcodeRow(ns string, mf *pb.MediaFile, at ...*timestamppb.Timestamp) TranscodeRow {
	ts := mf.GetTranscode()
	r := TranscodeRow{
		File:    Ref{Namespace: ns, Name: mf.GetId()},
		Name:    path.Base(mf.GetPath()),
		ItemURL: itemURL(ns, mf),
		Phase:   Word(ts.GetPhase()),
		Profile: ts.GetProfile(),
		Class:   ts.GetClass(),
		Plan:    ts.GetPlan(),
		Reason:  ts.GetReason(),
		Message: ts.GetMessage(),
		Percent: -1,
		uid:     mf.GetUid(),
	}
	for _, t := range at {
		if t != nil && !t.AsTime().IsZero() {
			r.Since = t.AsTime().UTC()
			break
		}
	}
	return r
}

// itemURL is the library page of the item a file backs.
func itemURL(ns string, mf *pb.MediaFile) string {
	return "/library/" + ns + "/" + string(kindOf(mf.GetMedia().GetKind())) + "/" + mf.GetMedia().GetName()
}

// transcodeList sorts rows by Since and keeps the first keep.
func transcodeList(rows []TranscodeRow, newest bool, keep int) TranscodeList {
	sort.SliceStable(rows, func(i, j int) bool {
		if newest {
			return rows[i].Since.After(rows[j].Since)
		}
		return rows[i].Since.Before(rows[j].Since)
	})
	return TranscodeList{Rows: rows[:min(len(rows), keep)], Total: len(rows)}
}

// downloadList sorts rows by when each was grabbed and keeps the first
// keep.
func downloadList(rows []DownloadRow, newest bool, keep int) DownloadList {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i].Entry.GetGrabbedAt().AsTime(), rows[j].Entry.GetGrabbedAt().AsTime()
		if newest {
			return a.After(b)
		}
		return a.Before(b)
	})
	return DownloadList{Rows: rows[:min(len(rows), keep)], Total: len(rows)}
}
