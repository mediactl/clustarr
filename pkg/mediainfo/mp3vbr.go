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

package mediainfo

import (
	"bytes"
	"errors"
	"io"
)

// MP3Rate is what an MP3's first frame says of its bitrate: a VBR stream
// carries a Xing (LAME and most encoders) or VBRI (Fraunhofer) header
// there, a CBR one an Info header or nothing. ffprobe reports neither, only
// an average rate, so an MP3 encoded at LAME's V0 -- the commonest lossy
// album -- could not be told from a CBR file at an odd rate and froze as
// "Unknown" (2026-12-03: 1,183 album files on talos). Lidarr reads the
// same header through TagLib.
type MP3Rate struct {
	// VBR is whether the first frame declares the stream VBR.
	VBR bool
	// Level is a VBR stream's LAME -V level, 0 (best) to 9, read from the
	// Xing header's quality indicator (LAME writes 100 - 10*V - q there),
	// or -1 when its header records none. 0 when the stream is not VBR.
	Level int
}

// mp3RateWindow bounds what ReadMP3Rate reads past an ID3v2 tag to find
// the first frame: encoders pad between the tag and the audio, and junk
// before the first sync is common in files cut from a stream.
const mp3RateWindow = 64 << 10

// ReadMP3Rate reads the VBR header of the MP3 in r, a file of size bytes.
// A stream whose first frame carries no Xing or VBRI header is CBR (an Info
// header, or none, as old encoders wrote). An error is a read that failed,
// never a file that is not an MP3: such a file is simply not VBR.
func ReadMP3Rate(r io.ReaderAt, size int64) (MP3Rate, error) {
	var out MP3Rate
	start, err := id3v2End(r, size)
	if err != nil {
		return out, err
	}
	n := min(int64(mp3RateWindow), size-start)
	if n <= 4 {
		return out, nil
	}
	buf := make([]byte, n)
	if _, err := r.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
		return out, err
	}
	for i := 0; i+4 <= len(buf); i++ {
		side, ok := layer3SideInfo(buf[i:])
		if !ok {
			continue
		}
		at := i + 4 + side
		switch {
		case hasTag(buf, at, "Xing"):
			out.VBR = true
			out.Level = xingLevel(buf, at)
		case hasTag(buf, i+4+32, "VBRI"):
			out.VBR, out.Level = true, -1
		}
		return out, nil
	}
	return out, nil
}

// id3v2End is the offset of the first byte after an ID3v2 tag at the start
// of the file, 0 when there is none.
func id3v2End(r io.ReaderAt, size int64) (int64, error) {
	if size < 10 {
		return 0, nil
	}
	h := make([]byte, 10)
	if _, err := r.ReadAt(h, 0); err != nil {
		return 0, err
	}
	if !bytes.Equal(h[:3], []byte("ID3")) {
		return 0, nil
	}
	// The size is syncsafe: seven bits a byte.
	n := int64(h[6]&0x7f)<<21 | int64(h[7]&0x7f)<<14 | int64(h[8]&0x7f)<<7 | int64(h[9]&0x7f)
	end := 10 + n
	if h[5]&0x10 != 0 { // a footer follows the tag
		end += 10
	}
	return min(end, size), nil
}

// layer3SideInfo reports whether b starts with a valid MPEG audio Layer III
// frame header, and the length of the side information that follows it,
// after which a Xing header sits.
func layer3SideInfo(b []byte) (int, bool) {
	if b[0] != 0xff || b[1]&0xe0 != 0xe0 {
		return 0, false
	}
	version := (b[1] >> 3) & 0x3 // 3 MPEG-1, 2 MPEG-2, 0 MPEG-2.5, 1 reserved
	layer := (b[1] >> 1) & 0x3   // 1 is Layer III
	bitrate := b[2] >> 4
	rate := (b[2] >> 2) & 0x3
	if version == 1 || layer != 1 || bitrate == 0 || bitrate == 0xf || rate == 3 {
		return 0, false
	}
	mono := b[3]>>6 == 3
	switch {
	case version == 3 && mono:
		return 17, true
	case version == 3:
		return 32, true
	case mono:
		return 9, true
	default:
		return 17, true
	}
}

func hasTag(b []byte, at int, tag string) bool {
	return at >= 0 && at+len(tag) <= len(b) && string(b[at:at+len(tag)]) == tag
}

// xingLevel reads LAME's -V level from the Xing header at at: its flags
// say which optional fields follow (frames, bytes, a 100-byte TOC, the
// quality indicator), and LAME writes 100 - 10*V - q as the quality, so V
// is what the tens make of it. -1 when the header records no quality.
func xingLevel(b []byte, at int) int {
	p := at + 8 // "Xing" and the four flag bytes
	if p > len(b) {
		return -1
	}
	flags := uint32(b[at+4])<<24 | uint32(b[at+5])<<16 | uint32(b[at+6])<<8 | uint32(b[at+7])
	if flags&0x1 != 0 {
		p += 4
	}
	if flags&0x2 != 0 {
		p += 4
	}
	if flags&0x4 != 0 {
		p += 100
	}
	if flags&0x8 == 0 || p+4 > len(b) {
		return -1
	}
	q := int(uint32(b[p])<<24 | uint32(b[p+1])<<16 | uint32(b[p+2])<<8 | uint32(b[p+3]))
	if q <= 0 || q > 100 {
		return -1
	}
	return min((100-q)/10, 9)
}
