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

// Package mfindex names the MediaFile indexes the remediation loop registers
// (loop spec §3.16). It imports nothing of app/remediation, so a domain
// package the loop calls can read an index by name without an import cycle.
package mfindex

import (
	"context"
	"fmt"
	"slices"

	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// UID indexes a MediaFile by metadata.uid: the task sweep, a records waker's
// ref with no name, and segmentplan.Sweeper.
const UID = "remediation.mediafile.uid"

// DownloadRef indexes a MediaFile by spec.importedFrom.downloadRef: the
// grab entry id that imported it (ADR-0019 §6.9). The downloads stage counts
// an entry's MediaFiles through it, which a Series' pack spreads over many
// Episodes' files.
const DownloadRef = "remediation.mediafile.downloadref"

// Subtitles indexes a MediaFile as "true" while its status carries a
// subtitles block (loop spec §3.16): S14's embedded-provider fan-out reads
// the files of a namespace through it.
const Subtitles = "remediation.mediafile.subtitles"

// MediaKind indexes a MediaFile by spec.mediaRef.kind ("movie", "episode",
// ...): the profile fan-outs (S12, S13) wake every video file through it
// as metadata, without decoding the files (pkg/k8s/k8s.Metadata;
// 2026-11-03, after three such fan-outs decoded every MediaFile at the
// manager's start).
const MediaKind = "remediation.mediafile.kind"

// ProbeHash indexes a MediaFile by status.probeHash and every
// status.formerProbeHashes entry: the object-store maintenance loop asks
// through it whether a stored fingerprint is still some file's
// (fingerprintmeta.ReapStore), as keys, without decoding a file.
const ProbeHash = "remediation.mediafile.probehash"

// Path is a MediaFile's spec.path: the duplicate_path invariant reads it
// from the library's index rows (the ADR-0025 batch, C4; A1-11) -- one file
// on disk, one MediaFile.
const Path = "remediation.mediafile.path"

// PathValues is Path's extractor.
func PathValues(o client.Object) []string {
	mf, ok := o.(*catalogv1alpha1.MediaFile)
	if !ok || mf.Spec.Path == "" {
		return nil
	}
	return []string{mf.Spec.Path}
}

// Register registers the loop's MediaFile indexes on idx: UID, Item,
// DownloadRef, Subtitles, MediaKind and ProbeHash. A
// second registration on one cache is an "indexer conflict", so only
// remediation.RegisterIndexes calls it in a process, and tests that run a
// reader without the loop.
func Register(ctx context.Context, idx client.FieldIndexer) error {
	if err := idx.IndexField(ctx, &catalogv1alpha1.MediaFile{}, UID, func(o client.Object) []string {
		if uid := o.GetUID(); uid != "" {
			return []string{string(uid)}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("mfindex: register %s: %w", UID, err)
	}
	if err := idx.IndexField(ctx, Index.Object, Index.Name, Index.Extract); err != nil {
		return fmt.Errorf("mfindex: register %s: %w", Item, err)
	}
	if err := idx.IndexField(ctx, &catalogv1alpha1.MediaFile{}, DownloadRef, func(o client.Object) []string {
		mf, ok := o.(*catalogv1alpha1.MediaFile)
		if !ok || mf.Spec.ImportedFrom == nil || mf.Spec.ImportedFrom.DownloadRef == "" {
			return nil
		}
		return []string{mf.Spec.ImportedFrom.DownloadRef}
	}); err != nil {
		return fmt.Errorf("mfindex: register %s: %w", DownloadRef, err)
	}
	if err := idx.IndexField(ctx, &catalogv1alpha1.MediaFile{}, Subtitles, func(o client.Object) []string {
		mf, ok := o.(*catalogv1alpha1.MediaFile)
		if !ok || mf.Status.Subtitles == nil {
			return nil
		}
		return []string{"true"}
	}); err != nil {
		return fmt.Errorf("mfindex: register %s: %w", Subtitles, err)
	}
	if err := idx.IndexField(ctx, &catalogv1alpha1.MediaFile{}, MediaKind, MediaKindValues); err != nil {
		return fmt.Errorf("mfindex: register %s: %w", MediaKind, err)
	}
	if err := idx.IndexField(ctx, &catalogv1alpha1.MediaFile{}, ProbeHash, ProbeHashValues); err != nil {
		return fmt.Errorf("mfindex: register %s: %w", ProbeHash, err)
	}
	if err := idx.IndexField(ctx, &catalogv1alpha1.MediaFile{}, Path, PathValues); err != nil {
		return fmt.Errorf("mfindex: register %s: %w", Path, err)
	}
	return nil
}

// ProbeHashValues is ProbeHash's extractor: the probe hash the file has and
// the ones it had.
func ProbeHashValues(o client.Object) []string {
	mf, ok := o.(*catalogv1alpha1.MediaFile)
	if !ok {
		return nil
	}
	var out []string
	if mf.Status.ProbeHash != "" {
		out = append(out, mf.Status.ProbeHash)
	}
	for _, h := range mf.Status.FormerProbeHashes {
		if h != "" && !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out
}

// MediaKindValues is MediaKind's extractor: the file's spec.mediaRef.kind.
func MediaKindValues(o client.Object) []string {
	mf, ok := o.(*catalogv1alpha1.MediaFile)
	if !ok || mf.Spec.MediaRef.Kind == "" {
		return nil
	}
	return []string{string(mf.Spec.MediaRef.Kind)}
}

// SubtitleProfile indexes a MediaFile by the SubtitleProfile its subtitles
// block was planned with, and by profile and phase (loop spec §3.16): the
// slim SubtitleProfile reconciler counts the files each profile planned
// through it.
const SubtitleProfile = "remediation.mediafile.subtitleProfile"

// SubtitleProfileValues is SubtitleProfile's extractor: "<profile>" and
// "<profile>/<phase>" for a file whose subtitles block names a profile.
func SubtitleProfileValues(o client.Object) []string {
	mf, ok := o.(*catalogv1alpha1.MediaFile)
	if !ok || mf.Status.Subtitles == nil || mf.Status.Subtitles.Profile == "" {
		return nil
	}
	s := mf.Status.Subtitles
	return []string{s.Profile, s.Profile + "/" + string(s.Phase)}
}

// RegisterSubtitleProfile registers SubtitleProfile on idx. The slim
// SubtitleProfile reconciler, the index's one reader, calls it, so
// app/caption/manager starts without the loop.
func RegisterSubtitleProfile(ctx context.Context, idx client.FieldIndexer) error {
	if err := idx.IndexField(ctx, &catalogv1alpha1.MediaFile{}, SubtitleProfile, SubtitleProfileValues); err != nil {
		return fmt.Errorf("mfindex: register %s: %w", SubtitleProfile, err)
	}
	return nil
}

// TranscodeProfile indexes a MediaFile by the TranscodeProfile its
// transcode block names, and by "<profile>/<phase>" (loop spec §3.16): the
// slim TranscodeProfile reconciler's counts.
const TranscodeProfile = "remediation.mediafile.transcodeProfile"

// TranscodeProfileValues is TranscodeProfile's extractor.
func TranscodeProfileValues(o client.Object) []string {
	mf, ok := o.(*catalogv1alpha1.MediaFile)
	if !ok || mf.Status.Transcode == nil || mf.Status.Transcode.Profile == "" {
		return nil
	}
	t := mf.Status.Transcode
	return []string{t.Profile, t.Profile + "/" + string(t.Phase)}
}

// RegisterTranscodeProfile registers TranscodeProfile on idx. The slim
// TranscodeProfile reconciler's registration, the index's one reader, calls
// it, so app/transcode/manager starts without the loop (as
// RegisterSubtitleProfile does for caption).
func RegisterTranscodeProfile(ctx context.Context, idx client.FieldIndexer) error {
	if err := idx.IndexField(ctx, &catalogv1alpha1.MediaFile{}, TranscodeProfile, TranscodeProfileValues); err != nil {
		return fmt.Errorf("mfindex: register %s: %w", TranscodeProfile, err)
	}
	return nil
}

// TranscodeOpen indexes, under "true", a movie or episode file that a
// transcode has not settled (the ADR-0025 batch, E5): admission's start
// rebuild reads these keys from the library's index table and decodes
// these files alone for its backlog, never the settled library. Settled is
// a recorded transcode that succeeded and tagged the file (talos,
// 2026-12-02: 18,027 of 19,224 video files); a file its exclude annotation
// takes out of transcoding is not open. What the index cannot judge -- a
// winning profile, a profile's exceptions to "transcoded" -- the scan's
// eligibility test judges on the decoded file, and a file a profile change
// reopens is woken by that change's pass.
const TranscodeOpen = "remediation.mediafile.transcodeOpen"

// TranscodeOpenValues is TranscodeOpen's extractor.
func TranscodeOpenValues(o client.Object) []string {
	mf, ok := o.(*catalogv1alpha1.MediaFile)
	if !ok {
		return nil
	}
	switch mf.Spec.MediaRef.Kind {
	case commonv1.MediaKindMovie, commonv1.MediaKindEpisode:
	default:
		return nil
	}
	if mf.Annotations[catalogv1alpha1.AnnotationTranscodeExclude] == "true" {
		return nil
	}
	t, mi := mf.Status.Transcode, mf.Status.MediaInfo
	if t != nil && t.Phase == catalogv1alpha1.TranscodePhaseSucceeded && mi != nil && mi.TranscodeProfile != "" {
		return nil
	}
	return []string{"true"}
}

// RegisterTranscodeOpen registers TranscodeOpen on idx: admission's
// registration, the index's one reader.
func RegisterTranscodeOpen(ctx context.Context, idx client.FieldIndexer) error {
	if err := idx.IndexField(ctx, &catalogv1alpha1.MediaFile{}, TranscodeOpen, TranscodeOpenValues); err != nil {
		return fmt.Errorf("mfindex: register %s: %w", TranscodeOpen, err)
	}
	return nil
}
