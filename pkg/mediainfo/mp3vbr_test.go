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

package mediainfo_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/mediainfo"
)

// The fixtures are real encodes of a two-second tone: the lame CLI's -V 0
// and -V 2 (LAME 4.0, which records 100 - 10*V - q as the Xing header's
// quality, as every LAME since 3.x does), and ffmpeg's libmp3lame at -q:a 0,
// whose muxer writes its own Xing header with the quality field present
// but 0. audio_mp3_cbr320.mp3 is CBR with an Info header.
func TestReadMP3RateTellsAVBREncodeAndItsLevel(t *testing.T) {
	tests := []struct {
		file string
		want mediainfo.MP3Rate
	}{
		{"audio_mp3_lame_v0.mp3", mediainfo.MP3Rate{VBR: true, Level: 0}},
		{"audio_mp3_lame_v2.mp3", mediainfo.MP3Rate{VBR: true, Level: 2}},
		{"audio_mp3_ffmpeg_vbr.mp3", mediainfo.MP3Rate{VBR: true, Level: -1}},
		{"audio_mp3_cbr320.mp3", mediainfo.MP3Rate{}},
		{"audio_mp3_tagged.mp3", mediainfo.MP3Rate{}},
		{"audio_flac_24bit.flac", mediainfo.MP3Rate{}}, // not an MP3: not VBR
	}
	for _, tt := range tests {
		b, err := os.ReadFile("../../test/data/mediainfo/" + tt.file)
		require.NoError(t, err)
		got, err := mediainfo.ReadMP3Rate(bytes.NewReader(b), int64(len(b)))
		require.NoError(t, err, tt.file)
		assert.Equal(t, tt.want, got, tt.file)
	}
}

// A frame header with no Xing header behind it is CBR, and so is junk that
// only looks like a sync: neither reads past the buffer.
func TestReadMP3RateOnShortAndOddInput(t *testing.T) {
	for _, b := range [][]byte{
		nil,
		[]byte("ID3"),
		{0xff, 0xfb, 0x90, 0x64}, // a header and nothing after it
		append([]byte{0xff, 0xfb, 0x90, 0x64}, make([]byte, 32)...),
		append(append([]byte{0xff, 0xfb, 0x90, 0x64}, make([]byte, 32)...), []byte("Xi")...),
	} {
		got, err := mediainfo.ReadMP3Rate(bytes.NewReader(b), int64(len(b)))
		require.NoError(t, err)
		assert.Equal(t, mediainfo.MP3Rate{}, got, "%x", b)
	}
	// A Xing header without the quality field is VBR at no known level.
	b := append([]byte{0xff, 0xfb, 0x90, 0x64}, make([]byte, 32)...)
	b = append(b, []byte("Xing\x00\x00\x00\x03")...)
	b = append(b, make([]byte, 8)...)
	got, err := mediainfo.ReadMP3Rate(bytes.NewReader(b), int64(len(b)))
	require.NoError(t, err)
	assert.Equal(t, mediainfo.MP3Rate{VBR: true, Level: -1}, got)
}
