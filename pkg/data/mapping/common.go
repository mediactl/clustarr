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

// Package mapping maps the data service's typed messages (ADR-0028, the
// design's §3A; proto/clustarr/v1, pkg/data/pb) to the custom resources and
// library rows that hold them, and back. A message is the thing, not its
// manifest: a mapper flattens what a person set, what a provider said and
// what a controller wrote into one message, and turns a change of the
// settable fields into the patch of the spec leaves they are.
//
// Status is mapped one way: out. A mapper never writes one.
package mapping

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/decision"
)

// timeOf is a time on the wire, nil for none.
func timeOf(t *metav1.Time) *timestamppb.Timestamp {
	if t == nil || t.IsZero() {
		return nil
	}
	return timestamppb.New(t.Time)
}

func timeValue(t metav1.Time) *timestamppb.Timestamp { return timeOf(&t) }

// Quality maps a quality; one with no name is none.
func Quality(q commonv1.Quality) *pb.Quality {
	if q.Name == "" {
		return nil
	}
	return &pb.Quality{Name: q.Name, Source: string(q.Source), Resolution: q.Resolution, Modifier: string(q.Modifier)}
}

// Images maps a provider's images.
func Images(in []catalogv1.Image) []*pb.Image {
	out := make([]*pb.Image, 0, len(in))
	for _, i := range in {
		out = append(out, &pb.Image{Type: string(i.Type), Url: i.URL, Language: i.Language})
	}
	return out
}

// transcodePhases, importPhases and downloadPhases pair each phase a controller writes
// with its enum; TestEveryPhaseHasItsEnum holds them complete.
var transcodePhases = map[catalogv1.TranscodePhase]pb.TranscodePhase{
	catalogv1.TranscodePhasePending:   pb.TranscodePhase_TRANSCODE_PHASE_PENDING,
	catalogv1.TranscodePhasePlanned:   pb.TranscodePhase_TRANSCODE_PHASE_PLANNED,
	catalogv1.TranscodePhaseQueued:    pb.TranscodePhase_TRANSCODE_PHASE_QUEUED,
	catalogv1.TranscodePhaseRunning:   pb.TranscodePhase_TRANSCODE_PHASE_RUNNING,
	catalogv1.TranscodePhaseSwapping:  pb.TranscodePhase_TRANSCODE_PHASE_SWAPPING,
	catalogv1.TranscodePhaseSucceeded: pb.TranscodePhase_TRANSCODE_PHASE_SUCCEEDED,
	catalogv1.TranscodePhaseFailed:    pb.TranscodePhase_TRANSCODE_PHASE_FAILED,
	catalogv1.TranscodePhaseSkipped:   pb.TranscodePhase_TRANSCODE_PHASE_SKIPPED,
}

var importPhases = map[catalogv1.ImportPhase]pb.ImportPhase{
	catalogv1.ImportPhasePending:   pb.ImportPhase_IMPORT_PHASE_PENDING,
	catalogv1.ImportPhaseInspected: pb.ImportPhase_IMPORT_PHASE_INSPECTED,
	catalogv1.ImportPhaseApproved:  pb.ImportPhase_IMPORT_PHASE_APPROVED,
	catalogv1.ImportPhaseImported:  pb.ImportPhase_IMPORT_PHASE_IMPORTED,
	catalogv1.ImportPhaseBlocked:   pb.ImportPhase_IMPORT_PHASE_BLOCKED,
	catalogv1.ImportPhaseHeld:      pb.ImportPhase_IMPORT_PHASE_HELD,
	catalogv1.ImportPhaseExpired:   pb.ImportPhase_IMPORT_PHASE_EXPIRED,
}

var downloadPhases = map[commonv1.DownloadPhase]pb.DownloadPhase{
	commonv1.DownloadPhasePending:     pb.DownloadPhase_DOWNLOAD_PHASE_PENDING,
	commonv1.DownloadPhaseAssigned:    pb.DownloadPhase_DOWNLOAD_PHASE_ASSIGNED,
	commonv1.DownloadPhaseQueued:      pb.DownloadPhase_DOWNLOAD_PHASE_QUEUED,
	commonv1.DownloadPhaseDownloading: pb.DownloadPhase_DOWNLOAD_PHASE_DOWNLOADING,
	commonv1.DownloadPhasePaused:      pb.DownloadPhase_DOWNLOAD_PHASE_PAUSED,
	commonv1.DownloadPhaseCompleted:   pb.DownloadPhase_DOWNLOAD_PHASE_COMPLETED,
	commonv1.DownloadPhaseSeeding:     pb.DownloadPhase_DOWNLOAD_PHASE_SEEDING,
	commonv1.DownloadPhaseImported:    pb.DownloadPhase_DOWNLOAD_PHASE_IMPORTED,
	commonv1.DownloadPhaseFailed:      pb.DownloadPhase_DOWNLOAD_PHASE_FAILED,
	commonv1.DownloadPhaseBlocklisted: pb.DownloadPhase_DOWNLOAD_PHASE_BLOCKLISTED,
	commonv1.DownloadPhaseRemoving:    pb.DownloadPhase_DOWNLOAD_PHASE_REMOVING,
}

// MediaFile maps a file: where it is, what it is, what a probe read from
// it and where its transcode stands.
func MediaFile(mf *catalogv1.MediaFile) *pb.MediaFile {
	if mf == nil {
		return nil
	}
	out := &pb.MediaFile{
		Id: mf.Name, Path: mf.Spec.Path, SizeBytes: mf.Spec.SizeBytes, ModifiedAt: timeValue(mf.Spec.ModTime),
		Quality: Quality(mf.Spec.Quality), Revision: mf.Spec.Revision.Version, ReleaseGroup: mf.Spec.ReleaseGroup,
		Edition: mf.Spec.Edition, Languages: mf.Spec.Languages, FormatScore: mf.Spec.FormatScore,
		MatchedFormats: mf.Spec.MatchedFormats, ProbedAt: timeOf(mf.Status.ProbedAt), Version: mf.ResourceVersion,
		PartIndex: mf.Spec.PartIndex, Uid: string(mf.UID), CreatedAt: timeValue(mf.CreationTimestamp),
		ProbeHash: mf.Status.ProbeHash,
	}
	if mf.Spec.ImportedFrom != nil {
		out.Download = mf.Spec.ImportedFrom.DownloadRef
	}
	if mi := mf.Status.MediaInfo; mi != nil {
		info := &pb.MediaInfo{
			Container: mi.Container, VideoCodec: mi.VideoCodec, VideoProfile: mi.VideoProfile, VideoBitDepth: mi.VideoBitDepth,
			Width: mi.Width, Height: mi.Height, Hdr: string(mi.Hdr), RuntimeMillis: mi.RuntimeMillis,
			VideoBitrateKbps: mi.VideoBitrateKbps, FpsMilli: mi.FpsMilli, Chapters: mi.Chapters, PageCount: mi.PageCount,
			TranscodeProfile: mi.TranscodeProfile, VideoEncoder: mi.VideoEncoder, TranscodedElsewhere: mi.TranscodedElsewhere(),
		}
		for _, a := range mi.Audio {
			info.Audio = append(info.Audio, &pb.AudioStream{
				Index: a.Index, Codec: a.Codec, Profile: a.Profile, Language: a.Language, Title: a.Title, Channels: a.Channels,
				ChannelLayout: a.ChannelLayout, BitrateKbps: a.BitrateKbps, Default: a.Default, Commentary: a.Commentary,
				SampleRateHz: a.SampleRateHz, BitDepth: a.BitDepth,
			})
		}
		for _, s := range mi.Subtitles {
			info.Subtitles = append(info.Subtitles, &pb.SubtitleStream{
				Index: s.Index, Codec: s.Codec, Language: s.Language, Title: s.Title, Forced: s.Forced,
				HearingImpaired: s.HearingImpaired, Bitmap: s.Bitmap,
			})
		}
		out.MediaInfo = info
	}
	if t := mf.Status.Transcode; t != nil {
		out.Transcode = &pb.Transcode{
			Phase: transcodePhases[t.Phase], Reason: t.Reason, Message: t.Message, Profile: t.Profile, Attempts: t.Attempts,
			StartedAt: timeOf(t.StartedAt), FinishedAt: timeOf(t.FinishedAt), Compliant: t.Compliant,
			Suspended: t.Suspended, Priority: t.Priority, Hardware: string(t.Hardware), Blocked: t.Blocked,
			NextAttemptAt: timeOf(t.NextAttemptAt), Plan: t.Plan.Describe(), Pool: t.Pool, ProfileTag: t.ProfileTag,
			PlannedAt: timeOf(t.PlannedAt), Class: string(t.Class),
		}
		// A block with no phase that names the profile it was made by is
		// one written before phases were: it reads as Succeeded (the
		// remediation loop's spec, §2.5).
		if t.Phase == "" && t.ProfileTag != "" {
			out.Transcode.Phase = pb.TranscodePhase_TRANSCODE_PHASE_SUCCEEDED
		}
	}
	if sub := mf.Status.Subtitles; sub != nil {
		out.Subtitles = &pb.FileSubtitles{
			Phase: string(sub.Phase), Reason: sub.Reason, Message: sub.Message, Profile: sub.Profile, Wanted: sub.Wanted,
			CutoffMet: sub.CutoffMet,
		}
		for i := range sub.Items {
			it := &sub.Items[i]
			out.Subtitles.Items = append(out.Subtitles.Items, &pb.SubtitleItem{
				LangKey: it.LangKey, State: string(it.State), Provider: it.Provider, Score: it.Score, ScoreOutOf: it.ScoreOutOf,
				LastError: it.LastError, NextSearchAt: timeOf(it.NextSearchAt), DownloadedAt: timeOf(it.DownloadedAt),
				LastAttemptAt: timeOf(it.Attempts.Latest),
			})
			if it.Dispatch != nil {
				out.Subtitles.Items[len(out.Subtitles.Items)-1].DispatchedAt = timeValue(it.Dispatch.DispatchedAt)
			}
		}
	}
	for _, sc := range mf.Status.Sidecars {
		out.Sidecars = append(out.Sidecars, &pb.Sidecar{Name: sc.Name, Language: sc.Language, Forced: sc.Forced, Hi: sc.HI})
	}
	out.Media = &pb.MediaRef{}
	toMessage(reflect.ValueOf(mf.Spec.MediaRef), out.Media.ProtoReflect(), nil)
	out.AudioLanguages = decision.AudioLanguages(mf.Status.MediaInfo)
	out.UndecodableVideo, out.Transcoded, out.Upgradeable = mf.UndecodableVideo(), mf.Transcoded(), mf.Upgradeable()
	if m := mf.Status.Markers; m != nil {
		out.Markers = &pb.FileMarkers{Result: string(m.Result), Message: m.Message, FetchedAt: timeValue(m.FetchedAt)}
		if m.Analysis != nil {
			out.Markers.AnalysisResult = string(m.Analysis.Result)
			out.Markers.AnalyzedAt, out.Markers.AnalysisMessage = timeValue(m.Analysis.AnalyzedAt), m.Analysis.Message
		}
		for _, sg := range m.Segments {
			out.Markers.Segments = append(out.Markers.Segments, &pb.MarkerSegment{
				Kind: string(sg.Kind), StartMs: sg.StartMs, EndMs: sg.EndMs, Source: string(sg.Source),
			})
		}
	}
	return out
}

// Downloads maps an item's grabs.
func Downloads(in []catalogv1.DownloadEntry) []*pb.Download {
	out := make([]*pb.Download, 0, len(in))
	for i := range in {
		d := &in[i]
		out = append(out, &pb.Download{
			Id: d.ID, Title: d.Release.Title, Indexer: d.Release.IndexerName, Protocol: string(d.Release.Protocol),
			SizeBytes: d.Release.SizeBytes, Quality: Quality(d.Release.Quality), ReleaseGroup: d.Release.ReleaseGroup,
			Client: d.Client, Phase: downloadPhases[d.Phase], Stage: string(d.Stage), FailureReason: string(d.FailureReason),
			Message: d.Message, GrabbedBy: string(d.GrabbedBy), Manual: d.Manual, GrabbedAt: timeValue(d.GrabbedAt),
			StartedAt: timeOf(d.StartedAt), CompletedAt: timeOf(d.CompletedAt), OutputPath: d.OutputPath,
			Uid: d.UID, Issues: d.Issues, Import: downloadImport(d.Import),
		})
		for _, e := range d.Episodes {
			out[len(out)-1].Episodes = append(out[len(out)-1].Episodes, &pb.EpisodeNumber{Season: e.Season, Number: e.Number})
		}
	}
	return out
}

// downloadImport maps a grab's import; nil for none asked.
func downloadImport(imp *catalogv1.DownloadImportSummary) *pb.DownloadImport {
	if imp == nil {
		return nil
	}
	return &pb.DownloadImport{
		Phase: importPhases[imp.Phase], Class: string(imp.Class), Message: imp.Message, Attempts: imp.Attempts,
		NextAttemptAt: timeOf(imp.NextAttemptAt), HeldSince: timeOf(imp.HeldSince), ImportedAt: timeOf(imp.ImportedAt),
		Files: imp.Files, Target: imp.Target, Override: imp.Override,
	}
}

// field is one setting an update's mask may name: the spec leaf it is, and
// its value in a merge patch (nil clears an optional one).
type field[P any] func(p P) (leaf string, value any, err error)

// specPatch is the merge patch an update of the fields mask names makes of
// a noun: each named field's spec leaf, and the version the update was
// read at when it carries one. A field no person sets is refused.
func specPatch[P any](noun string, p P, mask []string, fields map[string]field[P], version string) ([]byte, error) {
	if len(mask) == 0 {
		return nil, apierrors.NewBadRequest("an update names the fields it changes in its mask")
	}
	spec := map[string]any{}
	for _, path := range mask {
		f, ok := fields[path]
		if !ok {
			names := make([]string, 0, len(fields))
			for name := range fields {
				names = append(names, name)
			}
			sort.Strings(names)
			return nil, apierrors.NewBadRequest(fmt.Sprintf("%q is not a setting of a %s an update changes (%s)", path, noun, strings.Join(names, ", ")))
		}
		leaf, value, err := f(p)
		if err != nil {
			return nil, err
		}
		spec[leaf] = value
	}
	return versioned(map[string]any{"spec": spec}, version)
}

// versioned is a merge patch that applies only to the version it names,
// when it names one.
func versioned(patch map[string]any, version string) ([]byte, error) {
	if version != "" {
		patch["metadata"] = map[string]any{"resourceVersion": version}
	}
	return json.Marshal(patch)
}

// MonitoredPatch is the merge patch that sets whether a thing is monitored.
func MonitoredPatch(monitored bool, version string) ([]byte, error) {
	return versioned(map[string]any{"spec": map[string]any{"monitored": monitored}}, version)
}

// unixSeconds is t as the annotation of a request carries it.
func unixSeconds(t time.Time) int64 { return t.Unix() }
