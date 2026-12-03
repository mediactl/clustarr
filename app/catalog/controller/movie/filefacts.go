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

package movie

import (
	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// fileFacts are what the library page reads of a Movie's file
// (status.fileSizeBytes, fileVideoCodec, fileHdr, fileAudioLanguages): the
// stateless ui design (2026-12-03) makes the page a query of the items, so
// the facts a card sorts and filters by are the Movie's own.
type fileFacts struct {
	size           int64
	videoCodec     string
	hdr            commonv1.HdrFormat
	audioLanguages []string
}

// maxAudioLanguages is status.fileAudioLanguages' MaxItems.
const maxAudioLanguages = 32

// fileFactsOf are mf's facts: its size, the probe's video codec and HDR format
// (none before a probe), and audio, the file's audio languages as the
// controllers read them (rollup.ProbedAudioLanguages).
func fileFactsOf(mf *catalogv1alpha1.MediaFile, audio []string) fileFacts {
	if mf == nil {
		return fileFacts{}
	}
	if len(audio) > maxAudioLanguages {
		audio = audio[:maxAudioLanguages]
	}
	f := fileFacts{size: mf.Spec.SizeBytes, audioLanguages: audio}
	if mi := mf.Status.MediaInfo; mi != nil {
		f.videoCodec, f.hdr = mi.VideoCodec, mi.Hdr
	}
	return f
}

// withFileFacts declares f on ac, each fact only when known: one this apply
// leaves out is released, which clears it.
func withFileFacts(ac *catalogac.MovieStatusApplyConfiguration, f fileFacts) *catalogac.MovieStatusApplyConfiguration {
	if f.size > 0 {
		ac = ac.WithFileSizeBytes(f.size)
	}
	if f.videoCodec != "" {
		ac = ac.WithFileVideoCodec(f.videoCodec)
	}
	if f.hdr != "" {
		ac = ac.WithFileHdr(f.hdr)
	}
	if len(f.audioLanguages) > 0 {
		ac = ac.WithFileAudioLanguages(f.audioLanguages...)
	}
	return ac
}
