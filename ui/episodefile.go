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
	"fmt"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/views"
)

// The season table's file columns (owner, 2026-11-04: "Each item should
// also include Languages, Score, Video and Audio Codec, Transcode status,
// Subtitle status, Marker status"). Every cell reads the episode's
// MediaFile alone -- its frozen spec, its probe and the remediation loop's
// three per-file blocks -- as the modal's Files table does, so the two
// never disagree; the Episode's own status carries the quality the status
// cell shows and nothing else of the file.

// The words the service says a file's video range, a subtitle language's
// state and a file's subtitles phase in.
const (
	hdrPQ10          = "pq10"
	hdrHDR10         = "hdr10"
	hdrHDR10Plus     = "hdr10plus"
	hdrHLG10         = "hlg10"
	hdrDV            = "dolbyVision"
	hdrDVHDR10       = "dolbyVisionHdr10"
	hdrDVSDR         = "dolbyVisionSdr"
	hdrDVHLG         = "dolbyVisionHlg"
	hdrDVHDR10Plus   = "dolbyVisionHdr10Plus"
	subDownloaded    = "downloaded"
	subUpgradable    = "upgradable"
	subsNotWanted    = "NotWanted"
	subsWanted       = "Wanted"
	subsSearching    = "Searching"
	subsSatisfied    = "Satisfied"
	subsBlocked      = "Blocked"
	artScreenshot    = "screenshot"
	imageSetNone     = "none"
	idIMDb           = "imdb"
	orderOfficial    = "official"
	wordTranscoded   = "Transcoded"
	transcodedFinal  = "final: no automatic grab replaces it"
	transcodedSource = "upgradeable: read as the release it was imported from"
)

// episodeFile is the file behind ep, which the service answers with the
// episode when asked to: nil when the episode has none.
func episodeFile(ep *pb.Episode) *pb.MediaFile {
	if !ep.GetState().GetHasFile() || len(ep.GetFiles()) == 0 {
		return nil
	}
	return ep.GetFiles()[0]
}

// episodeFileCells is the season table's view of f: nil for no file.
func episodeFileCells(f *pb.MediaFile) *views.EpisodeFile {
	if f == nil {
		return nil
	}
	return &views.EpisodeFile{
		Languages:  fileLanguagesOf(f),
		Score:      f.GetFormatScore(),
		VideoCodec: videoCell(f),
		AudioCodec: audioCell(f.GetMediaInfo()),
		Transcode:  transcodeCell(f),
		Subtitles:  subtitlesCell(f.GetSubtitles()),
		Markers:    markersCell(f.GetMarkers()),
	}
}

// videoCell is the probe's video: the codec by its common name, its bit
// depth past 8 and its HDR format ("HEVC 10-bit HDR10"), with the
// profile, resolution, frame rate, bitrate and container as the tooltip.
// A codec no GPU here decodes (the file's undecodable_video) is warned: its
// transcode is skipped and a release of any quality replaces it. Nothing
// before the probe.
func videoCell(f *pb.MediaFile) views.Cell {
	mi := f.GetMediaInfo()
	if mi.GetVideoCodec() == "" {
		return views.Cell{}
	}
	label := codecName(mi.GetVideoCodec())
	if mi.GetVideoBitDepth() > 8 {
		label += fmt.Sprintf(" %d-bit", mi.GetVideoBitDepth())
	}
	if h := hdrShort(mi.GetHdr()); h != "" {
		label += " " + h
	}
	var facts []string
	if mi.GetVideoProfile() != "" {
		facts = append(facts, mi.GetVideoProfile())
	}
	if mi.GetWidth() > 0 && mi.GetHeight() > 0 {
		facts = append(facts, fmt.Sprintf("%dx%d", mi.GetWidth(), mi.GetHeight()))
	}
	if mi.GetFpsMilli() > 0 {
		facts = append(facts, fpsLabel(mi.GetFpsMilli())+" fps")
	}
	if mi.GetVideoBitrateKbps() > 0 {
		facts = append(facts, fmt.Sprintf("%d kbps", mi.GetVideoBitrateKbps()))
	}
	if h := hdrLong(mi.GetHdr()); h != "" {
		facts = append(facts, h)
	}
	if mi.GetContainer() != "" {
		facts = append(facts, mi.GetContainer())
	}
	c := views.Cell{Label: label, Title: strings.Join(facts, ", ")}
	if u := f.GetUndecodableVideo(); u != "" {
		c.Tone = "warn"
		c.Title = joinFacts("; ", "no GPU here decodes "+u+", so a release of any quality the profile takes replaces it", c.Title)
	}
	return c
}

// codecName is a video codec as people write it: ffprobe's "h264" reads
// H.264, "hevc" HEVC, "mpeg4" MPEG-4; one with no common name is
// upper-cased.
func codecName(codec string) string {
	switch strings.ToLower(codec) {
	case "h264", "avc":
		return "H.264"
	case "hevc", "h265":
		return "HEVC"
	case "av1":
		return "AV1"
	case "vp9":
		return "VP9"
	case "vp8":
		return "VP8"
	case "mpeg4":
		return "MPEG-4"
	case "msmpeg4v1", "msmpeg4v2", "msmpeg4v3":
		return "MS-MPEG-4"
	case "mpeg2video":
		return "MPEG-2"
	case "mpeg1video":
		return "MPEG-1"
	case "vc1":
		return "VC-1"
	}
	return strings.ToUpper(codec)
}

// hdrShort is the HDR format for the cell: "HDR10", "HDR10+", "HLG",
// "PQ10", "DV" and its base layer ("DV/HDR10"); "" for SDR.
func hdrShort(h string) string {
	switch h {
	case hdrHDR10:
		return "HDR10"
	case hdrHDR10Plus:
		return "HDR10+"
	case hdrHLG10:
		return "HLG"
	case hdrPQ10:
		return "PQ10"
	case hdrDV:
		return "DV"
	case hdrDVHDR10:
		return "DV/HDR10"
	case hdrDVSDR:
		return "DV/SDR"
	case hdrDVHLG:
		return "DV/HLG"
	case hdrDVHDR10Plus:
		return "DV/HDR10+"
	}
	return ""
}

// hdrLong spells the HDR format out for the tooltip; "" for SDR.
func hdrLong(h string) string {
	switch h {
	case hdrDV:
		return "Dolby Vision"
	case hdrDVHDR10:
		return "Dolby Vision over HDR10"
	case hdrDVSDR:
		return "Dolby Vision over SDR"
	case hdrDVHLG:
		return "Dolby Vision over HLG"
	case hdrDVHDR10Plus:
		return "Dolby Vision over HDR10+"
	}
	return hdrShort(h)
}

// fpsLabel writes a frame rate in thousandths as people do: 23976 reads
// 23.976, 25000 reads 25.
func fpsLabel(milli int32) string {
	s := fmt.Sprintf("%d.%03d", milli/1000, milli%1000)
	return strings.TrimRight(strings.TrimRight(s, "0"), ".")
}

// audioCell is the first audio track as Radarr labels it ("EAC3 - 5.1")
// and how many more the file carries; the tooltip lists every track with
// its language and title, one a line. Nothing before the probe.
func audioCell(mi *pb.MediaInfo) views.Cell {
	tracks := mi.GetAudio()
	if len(tracks) == 0 {
		return views.Cell{}
	}
	labelOf := func(a *pb.AudioStream) string {
		return audioLabelOf(a.GetCodec(), a.GetChannelLayout(), a.GetChannels())
	}
	label := labelOf(tracks[0])
	if n := len(tracks) - 1; n > 0 {
		label += fmt.Sprintf(" +%d", n)
	}
	lines := make([]string, 0, len(tracks))
	for _, a := range tracks {
		line := labelOf(a)
		if a.GetLanguage() != "" {
			line = a.GetLanguage() + ": " + line
		}
		if a.GetTitle() != "" {
			line += " (" + a.GetTitle() + ")"
		}
		lines = append(lines, line)
	}
	return views.Cell{Label: label, Title: strings.Join(lines, "\n")}
}

// transcodeCell is the file's transcode: its phase while the loop holds
// one -- Succeeded reads Transcoded, as the item's phase does; Failed and
// Skipped keep their names -- else Transcoded for a file already tagged or
// another tool's (the file's transcoded), and nothing for a file no
// transcode has reached (outside its profile's window, or selected by
// none). The tooltip is the reason and message, the plan's description,
// the profile and the pool.
func transcodeCell(f *pb.MediaFile) views.Cell {
	t := f.GetTranscode()
	if t == nil {
		if !f.GetTranscoded() {
			return views.Cell{}
		}
		c := views.Cell{Label: wordTranscoded, Tone: "done", Title: transcodedFinal}
		if f.GetUpgradeable() {
			c.Title = transcodedSource
		}
		if mi := f.GetMediaInfo(); mi.GetTranscodeProfile() != "" {
			c.Title = joinFacts("; ", "tagged "+mi.GetTranscodeProfile(), c.Title)
		} else if mi.GetTranscodedElsewhere() {
			c.Title = joinFacts("; ", "transcoded by another tool ("+mi.GetVideoEncoder()+")", c.Title)
		}
		return c
	}
	c := views.Cell{Label: word(t.GetPhase())}
	switch t.GetPhase() {
	case pb.TranscodePhase_TRANSCODE_PHASE_SUCCEEDED:
		c.Label, c.Tone = wordTranscoded, "done"
	case pb.TranscodePhase_TRANSCODE_PHASE_FAILED:
		c.Tone = "fail"
	case pb.TranscodePhase_TRANSCODE_PHASE_SKIPPED:
		c.Tone = ""
	case pb.TranscodePhase_TRANSCODE_PHASE_UNSPECIFIED:
		return views.Cell{}
	default:
		c.Tone = "busy"
	}
	var facts []string
	if t.GetReason() != "" {
		facts = append(facts, t.GetReason())
	}
	if t.GetMessage() != "" {
		facts = append(facts, clampRunes(t.GetMessage(), 200))
	}
	if t.GetPlan() != "" {
		facts = append(facts, t.GetPlan())
	}
	if t.GetProfile() != "" {
		facts = append(facts, "profile "+t.GetProfile())
	}
	if t.GetPool() != "" {
		facts = append(facts, "pool "+t.GetPool())
	}
	if t.GetSuspended() {
		facts = append(facts, "suspended")
	}
	c.Title = strings.Join(facts, "; ")
	return c
}

// subtitlesCell is the file's subtitles: their phase, Wanted and Searching
// naming the languages still missing ("Wanted fr"), and nothing for a
// file the subtitles planner wants nothing for (no block). The tooltip
// is each language's state, provider and score, and the block's reason.
func subtitlesCell(st *pb.FileSubtitles) views.Cell {
	if st == nil {
		return views.Cell{}
	}
	var missing, lines []string
	for _, it := range st.GetItems() {
		line := it.GetLangKey() + ": " + it.GetState()
		if it.GetProvider() != "" {
			line += " (" + it.GetProvider() + ")"
		}
		if it.GetScoreOutOf() > 0 {
			line += fmt.Sprintf(" %d/%d", it.GetScore(), it.GetScoreOutOf())
		}
		if it.GetLastError() != "" {
			line += ": " + clampRunes(it.GetLastError(), 120)
		}
		lines = append(lines, line)
		switch it.GetState() {
		case subDownloaded, subUpgradable:
		default:
			missing = append(missing, it.GetLangKey())
		}
	}
	c := views.Cell{Label: st.GetPhase()}
	switch st.GetPhase() {
	case subsSatisfied:
		c.Tone = "done"
	case subsSearching:
		c.Tone = "busy"
	case subsWanted:
		c.Tone = "warn"
	case subsBlocked:
		c.Tone = "fail"
	case subsNotWanted:
		c.Label = "Not wanted"
	case "":
		return views.Cell{}
	}
	if len(missing) > 0 && (st.GetPhase() == subsWanted || st.GetPhase() == subsSearching) {
		c.Label += " " + strings.Join(missing, ", ")
	}
	head := joinFacts(": ", st.GetReason(), clampRunes(st.GetMessage(), 200))
	c.Title = joinFacts("\n", head, strings.Join(lines, "\n"))
	return c
}

// markersCell names the file's skip segments by kind ("intro · credits"),
// with their times and sources as the tooltip (markersLabelOf); "None
// found" once TheIntroDB or clustarr's own analysis looked and found none,
// "Error" when TheIntroDB could not be asked, and nothing before either
// has looked.
func markersCell(m *pb.FileMarkers) views.Cell {
	if m == nil {
		return views.Cell{}
	}
	if len(m.GetSegments()) > 0 {
		var kinds []string
		for _, s := range m.GetSegments() {
			if !slices.Contains(kinds, s.GetKind()) {
				kinds = append(kinds, s.GetKind())
			}
		}
		return views.Cell{Label: strings.Join(kinds, " · "), Title: markersLabelOf(m), Tone: "done"}
	}
	switch {
	case m.GetResult() == markersError:
		title := clampRunes(m.GetMessage(), 200)
		if title == "" {
			title = "TheIntroDB unavailable"
		}
		return views.Cell{Label: "Error", Title: title, Tone: "fail"}
	case m.GetResult() == markersNotFound || m.GetAnalysisResult() == markersNotFound:
		return views.Cell{Label: "None found", Title: "neither TheIntroDB nor the analysis found a segment"}
	}
	return views.Cell{}
}

// joinFacts joins the non-empty parts with sep.
func joinFacts(sep string, parts ...string) string {
	kept := parts[:0:0]
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, sep)
}

// clampRunes cuts s to n runes, on a rune boundary, with an ellipsis.
func clampRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
