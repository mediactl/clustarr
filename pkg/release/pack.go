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

package release

import (
	"encoding/binary"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// A cached answer is kept packed (owner, 2026-12-08): a ParsedRelease is 520
// bytes of headers before a byte of its content, and 32768 of them, cloned,
// were 30 MB of the manager's heap on talos. packed is one string, its
// strings and numbers laid end to end, and unpack builds the caller's own
// ParsedRelease from it, every slice a new one and nil kept apart from
// empty, so the answer is the same as the clone's. An answer with a pointer
// or a map in it (an air date, music, book or comic details, ids) is rare
// and stays a clone: packable says which.
//
// TestPackRoundTripsEveryField fills each field in turn, so a field added
// to ParsedRelease that pack does not carry fails there.

// packable is whether p holds nothing that pack leaves out.
func packable(p *ParsedRelease) bool {
	return p.AirDate == nil && p.Music == nil && p.Book == nil && p.Comic == nil && p.IDs == nil
}

// flag bits of the bools.
const (
	flagLanguageUnknown = 1 << iota
	flagDualAudio
	flagNamesOriginal
	flagFullSeason
	flagPartial
	flagMultiSeason
	flagSpecial
	flagFromFolder
	flagRepack
)

type packer struct{ b []byte }

func (w *packer) str(s string) {
	w.b = binary.AppendUvarint(w.b, uint64(len(s)))
	w.b = append(w.b, s...)
}

func (w *packer) num(n int64) { w.b = binary.AppendVarint(w.b, n) }

// strs writes a []string with nil kept apart from empty (length + 1, 0 for nil).
func (w *packer) strs(s []string) {
	if s == nil {
		w.b = binary.AppendUvarint(w.b, 0)
		return
	}
	w.b = binary.AppendUvarint(w.b, uint64(len(s))+1)
	for _, e := range s {
		w.str(e)
	}
}

func (w *packer) ints(s []int) {
	if s == nil {
		w.b = binary.AppendUvarint(w.b, 0)
		return
	}
	w.b = binary.AppendUvarint(w.b, uint64(len(s))+1)
	for _, e := range s {
		w.num(int64(e))
	}
}

// pack is p as one string; p must be packable.
func pack(p *ParsedRelease) string {
	w := packer{b: make([]byte, 0, 160)}
	var f int64
	for i, on := range []bool{p.LanguageUnknown, p.DualAudio, p.NamesOriginal, p.FullSeason, p.Partial, p.MultiSeason, p.Special, p.FromFolder, p.Revision.Repack} {
		if on {
			f |= 1 << i
		}
	}
	w.num(f)
	w.str(p.Title)
	w.strs(p.Titles)
	w.num(int64(p.Year))
	w.str(p.Quality.Name)
	w.str(string(p.Quality.Source))
	w.num(int64(p.Quality.Resolution))
	w.str(string(p.Quality.Modifier))
	w.num(int64(p.Revision.Version))
	w.num(int64(p.Revision.Real))
	w.strs(p.Languages)
	w.str(p.Group)
	w.str(p.Hash)
	w.str(p.Edition)
	w.ints(p.Seasons)
	w.ints(p.Episodes)
	w.ints(p.ListedEpisodes)
	w.str(p.EpisodeTitle)
	w.ints(p.Absolute)
	w.num(int64(p.TitleSeason))
	w.str(string(p.ReleaseType))
	w.strs(p.Hints.Codec)
	w.strs(p.Hints.HDR)
	w.strs(p.Hints.Audio)
	w.str(p.Hints.Channels)
	w.strs(p.Hints.Streaming)
	w.str(p.Hints.Container)
	return string(w.b)
}

type unpacker struct{ s string }

func (r *unpacker) uvarint() uint64 {
	var x uint64
	var shift uint
	for i := 0; i < len(r.s); i++ {
		c := r.s[i]
		if c < 0x80 {
			r.s = r.s[i+1:]
			return x | uint64(c)<<shift
		}
		x |= uint64(c&0x7f) << shift
		shift += 7
	}
	panic("release: truncated packed answer")
}

func (r *unpacker) num() int64 {
	u := r.uvarint()
	x := int64(u >> 1)
	if u&1 != 0 {
		x = ^x
	}
	return x
}

// str reads a string without copying: it is a piece of the packed one.
func (r *unpacker) str() string {
	n := int(r.uvarint())
	s := r.s[:n]
	r.s = r.s[n:]
	return s
}

func (r *unpacker) strs() []string {
	n := int(r.uvarint())
	if n == 0 {
		return nil
	}
	out := make([]string, n-1)
	for i := range out {
		out[i] = r.str()
	}
	return out
}

func (r *unpacker) ints() []int {
	n := int(r.uvarint())
	if n == 0 {
		return nil
	}
	out := make([]int, n-1)
	for i := range out {
		out[i] = int(r.num())
	}
	return out
}

// unpack is the ParsedRelease s packs, every slice its own.
func unpack(s string) *ParsedRelease {
	r := unpacker{s: s}
	var p ParsedRelease
	f := r.num()
	p.LanguageUnknown = f&flagLanguageUnknown != 0
	p.DualAudio = f&flagDualAudio != 0
	p.NamesOriginal = f&flagNamesOriginal != 0
	p.FullSeason = f&flagFullSeason != 0
	p.Partial = f&flagPartial != 0
	p.MultiSeason = f&flagMultiSeason != 0
	p.Special = f&flagSpecial != 0
	p.FromFolder = f&flagFromFolder != 0
	p.Revision.Repack = f&flagRepack != 0
	p.Title = r.str()
	p.Titles = r.strs()
	p.Year = int(r.num())
	p.Quality.Name = r.str()
	p.Quality.Source = commonv1.Source(r.str())
	p.Quality.Resolution = int32(r.num())
	p.Quality.Modifier = commonv1.Modifier(r.str())
	p.Revision.Version = int32(r.num())
	p.Revision.Real = int32(r.num())
	p.Languages = r.strs()
	p.Group = r.str()
	p.Hash = r.str()
	p.Edition = r.str()
	p.Seasons = r.ints()
	p.Episodes = r.ints()
	p.ListedEpisodes = r.ints()
	p.EpisodeTitle = r.str()
	p.Absolute = r.ints()
	p.TitleSeason = int(r.num())
	p.ReleaseType = commonv1.ReleaseType(r.str())
	p.Hints.Codec = r.strs()
	p.Hints.HDR = r.strs()
	p.Hints.Audio = r.strs()
	p.Hints.Channels = r.str()
	p.Hints.Streaming = r.strs()
	p.Hints.Container = r.str()
	return &p
}
