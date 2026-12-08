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
	"context"
	"fmt"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/ui"
)

// The dashboard's and the Activity pages' tests hold typed objects -- the
// MediaFiles and the owners of grabs, their status written as the
// controllers write it -- and serve them through the real data service
// (the stateless ui design, 2026-12-03, phase 2): the lists, their order and
// their totals are what the service makes of them.

// actAt is a moment of the tests' day, minute minutes past noon.
func actAt(minute int) *metav1.Time {
	t := metav1.NewTime(time.Date(2026, 12, 1, 12, minute, 0, 0, time.UTC))
	return &t
}

// actFile is a MediaFile of the item (a movie or an episode) kind and name,
// its status set by set.
func actFile(ns, name string, kind commonv1.MediaKind, item string, set func(*catalogv1.MediaFile)) *catalogv1.MediaFile {
	mf := &catalogv1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID(name + "-uid")},
		Spec: catalogv1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: kind, Name: item}, Path: "/data/media/" + name + ".mkv", SizeBytes: 1 << 30,
			Quality: commonv1.Quality{Name: "Bluray-1080p", Source: commonv1.SourceBluray, Resolution: 1080},
		},
	}
	if set != nil {
		set(mf)
	}
	return mf
}

// actTranscode is an episode's file whose transcode stands in phase since
// minute min (planned at minute 0), with message.
func actTranscode(ns, name string, phase catalogv1.TranscodePhase, min int, message string) *catalogv1.MediaFile {
	return actFile(ns, name, commonv1.MediaKindEpisode, name, func(mf *catalogv1.MediaFile) {
		st := &catalogv1.TranscodeState{Phase: phase, Profile: "hevc", Message: message, PlannedAt: actAt(0)}
		switch phase {
		case catalogv1.TranscodePhaseRunning, catalogv1.TranscodePhaseSwapping:
			st.StartedAt = actAt(min)
		case catalogv1.TranscodePhaseFailed, catalogv1.TranscodePhaseSkipped, catalogv1.TranscodePhaseSucceeded:
			st.FinishedAt = actAt(min)
		default:
			st.PlannedAt = actAt(min)
		}
		mf.Status.Transcode = st
	})
}

// actGrab is a grab entry id in phase, grabbed at minute min.
// actMagnet is the grabs' source.
var actMagnet = "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"

func actGrab(id string, phase commonv1.DownloadPhase, min int) catalogv1.DownloadEntry {
	return catalogv1.DownloadEntry{
		ID: id, UID: "uid-" + id, Phase: phase, GrabbedAt: *actAt(min),
		Release: catalogv1.DownloadRelease{Title: "Monster.S01E" + id, Protocol: commonv1.ProtocolTorrent},
		// What every grab carries (itemtest.Entry's shape): the store
		// validates a Series' status as the CRD did (Series is a row,
		// ADR-0030), so an entry short of these is refused.
		Source:             commonv1.DownloadSource{MagnetURL: &actMagnet},
		Client:             "torrent",
		GrabbedBy:          commonv1.GrabSourceSearch,
		RemoveOnImport:     true,
		RemoveDataOnDelete: true,
		Dispatch:           catalogv1.Dispatch{Seq: 1, DispatchedAt: *actAt(min)},
	}
}

// actSeries is a Series named name in namespace ns holding the grabs.
func actSeries(ns, name string, grabs ...catalogv1.DownloadEntry) *catalogv1.Series {
	s := libSeries(ns, name, name, 2004, nil)
	s.Status.Downloads = grabs
	return s
}

// dashboardObjects are what the dashboard tests show, in namespace ns: one
// transcode running (tenma), thirty pending (nina the longest waiting), one
// failed (johan) and two skipped (grimmer), and a series holding a running,
// a queued and a failed grab.
func dashboardObjects(ns string) []client.Object {
	objs := []client.Object{
		actTranscode(ns, "tenma", catalogv1.TranscodePhaseRunning, 5, "why tenma"),
		actTranscode(ns, "nina", catalogv1.TranscodePhasePlanned, 1, "why nina"),
		actTranscode(ns, "johan", catalogv1.TranscodePhaseFailed, 7, "why johan"),
		actTranscode(ns, "grimmer", catalogv1.TranscodePhaseSkipped, 8, "why grimmer"),
		actTranscode(ns, "anna", catalogv1.TranscodePhaseSkipped, 9, "why anna"),
		actSeries(ns, "monster",
			actGrab("02", commonv1.DownloadPhaseDownloading, 2),
			actGrab("03", commonv1.DownloadPhaseQueued, 3),
			actGrab("04", commonv1.DownloadPhaseFailed, 4)),
	}
	for i := range 29 {
		objs = append(objs, actTranscode(ns, fmt.Sprintf("wait%02d", i), catalogv1.TranscodePhaseQueued, 10+i%40, ""))
	}
	return objs
}

// activityOpts are ui options whose data service serves objs in namespace
// ns, and the transcode progress of every running file as pct.
func activityOpts(t *testing.T, ns string, pct int32, objs ...client.Object) ui.Options {
	t.Helper()
	opts := storeOpts(t, ns, objs...)
	opts.TranscodeProgress = func(context.Context, string) (int32, bool, error) { return pct, true, nil }
	return opts
}
