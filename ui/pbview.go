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

package ui

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
	"github.com/mediactl/clustarr/ui/projection"
	"github.com/mediactl/clustarr/ui/views"
)

// What every page drawn from the data service's messages shares (ADR-0028):
// an item's artwork, a file's row, a time. A page that still reads a custom
// resource has its own of these beside its other code; they go with it.

// The types of image an item has artwork of, as the service names them.
const (
	artPoster = "poster"
	artFanart = "fanart"
	artLogo   = "logo"
)

// The words the service says a file's markers and a marker's source in.
const (
	markersNotFound = "NotFound"
	markersError    = "Error"
	sourceChapters  = "chapters"
	sourceAnalysis  = "analysis"
)

// listPage is how many items a page reads of the service at a time: the
// most it answers in one.
const listPage = 500

// deleteMode is the removal asked of an item, as a card says it: "" for
// none, "files" for one that takes its files, else "records".
func deleteMode(requested, files bool) string {
	switch {
	case !requested:
		return ""
	case files:
		return "files"
	}
	return "records"
}

// The phases of a season's or a volume's search the pages draw a badge
// for, as the manager writes them.
const (
	seasonSearchQueued    = "Queued"
	seasonSearchSearching = "Searching"
	seasonSearchAnswered  = "Answered"
)

// at is a time of a message, and false for none.
func at(ts *timestamppb.Timestamp) (time.Time, bool) {
	if ts == nil {
		return time.Time{}, false
	}
	return ts.AsTime().UTC(), true
}

// art is the URL and the page-transition key of an item's image of one
// type: where the ui serves it, under the item's kind and uid. Both are ""
// for an item with no such image.
func art(kind mediakind.Kind, uid string, artwork []*pb.Artwork, imageType string) (url, key string) {
	i := slices.IndexFunc(artwork, func(a *pb.Artwork) bool { return a.GetType() == imageType })
	if i < 0 || uid == "" {
		return "", ""
	}
	return projection.ArtPath(string(kind), uid, imageType, artwork[i].GetDigest()), projection.ArtKeyOf(string(kind), uid, imageType)
}

// artAt is [art] at width: the image's stored rendition in the object
// store when the message names one (ADR-0029 as amended 2026-12-02: the
// narrowest at least that wide, the stored image itself at
// projection.ArtWidthFull), else its /art URL.
func artAt(kind mediakind.Kind, uid string, artwork []*pb.Artwork, imageType string, width int) (url, key string) {
	i := slices.IndexFunc(artwork, func(a *pb.Artwork) bool { return a.GetType() == imageType })
	if i < 0 || uid == "" {
		return "", ""
	}
	a := artwork[i]
	return projection.ArtSrc(string(kind), uid, imageType, a.GetDigest(), a.GetRenditions(), events.ArtworkVariantOriginal, width),
		projection.ArtKeyOf(string(kind), uid, imageType)
}

// fileRowOf is a file as the Files table draws it, its path relative to
// folder, and the files kept beside it.
func fileRowOf(folder string, f *pb.MediaFile) (views.FileRow, []views.ExtraRow) {
	rel := func(p string) string {
		if folder != "" {
			if r, ok := strings.CutPrefix(p, folder+"/"); ok {
				return r
			}
		}
		return filepath.Base(p)
	}
	row := views.FileRow{
		Name: f.GetId(), Kind: mediakind.Kind(lower(f.GetMedia().GetKind())), Path: f.GetPath(), RelativePath: rel(f.GetPath()),
		SizeBytes: f.GetSizeBytes(), Languages: fileLanguagesOf(f), Quality: f.GetQuality().GetName(), ReleaseGroup: f.GetReleaseGroup(),
		Formats: f.GetMatchedFormats(), Score: f.GetFormatScore(), Format: fileFormatOf(f),
	}
	if mi := f.GetMediaInfo(); mi != nil {
		row.VideoCodec, row.Pages = mi.GetVideoCodec(), mi.GetPageCount()
		if len(mi.GetAudio()) > 0 {
			a := mi.GetAudio()[0]
			row.Audio = audioLabelOf(a.GetCodec(), a.GetChannelLayout(), a.GetChannels())
			row.AudioCodec = strings.ToUpper(a.GetCodec())
			row.BitrateKbps, row.SampleRateHz, row.BitDepth = a.GetBitrateKbps(), a.GetSampleRateHz(), a.GetBitDepth()
		}
	}
	row.Markers = markersLabelOf(f.GetMarkers())
	if t := f.GetTranscode(); t != nil {
		row.Transcode = word(t.GetPhase())
		if t.GetReason() != "" {
			row.Transcode += " " + t.GetReason()
		}
	}
	var extras []views.ExtraRow
	for _, sc := range f.GetSidecars() {
		// A sidecar is one plain file name beside its media file.
		name := sc.GetName()
		if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
			continue
		}
		e := views.ExtraRow{Path: rel(filepath.Join(filepath.Dir(f.GetPath()), name)), Kind: "Subtitle", Language: sc.GetLanguage()}
		if sc.GetForced() {
			e.Language += " (forced)"
		}
		if sc.GetHi() {
			e.Language += " (HI)"
		}
		extras = append(extras, e)
	}
	return row, extras
}

// fileLanguagesOf are a file's languages by name: its audio tracks' when
// the probe names them all, else what its release said.
func fileLanguagesOf(f *pb.MediaFile) []string {
	var out []string
	for _, code := range f.GetAudioLanguages() {
		if name, ok := catalogue.LanguageName(code); ok && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return f.GetLanguages()
	}
	return out
}

// fileFormatOf is a file's format: its quality's name, else its
// extension.
func fileFormatOf(f *pb.MediaFile) string {
	if name := f.GetQuality().GetName(); name != "" {
		return name
	}
	return strings.ToUpper(strings.TrimPrefix(filepath.Ext(f.GetPath()), "."))
}

// markersLabelOf is a file's marked segments in a line, or why it has
// none.
func markersLabelOf(m *pb.FileMarkers) string {
	if m == nil {
		return ""
	}
	if len(m.GetSegments()) > 0 {
		parts := make([]string, 0, len(m.GetSegments()))
		for _, s := range m.GetSegments() {
			source := "TheIntroDB"
			switch s.GetSource() {
			case sourceChapters:
				source = "chapters"
			case sourceAnalysis:
				source = "detected"
			}
			parts = append(parts, s.GetKind()+" "+clock(s.GetStartMs())+"–"+clock(s.GetEndMs())+" ("+source+")")
		}
		return strings.Join(parts, ", ")
	}
	switch {
	case m.GetResult() == markersError:
		return "TheIntroDB unavailable"
	case m.GetResult() == markersNotFound || m.GetAnalysisResult() == markersNotFound:
		return "none found"
	}
	return ""
}
