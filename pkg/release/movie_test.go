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

package release_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/release"
)

func TestParseMovieTitleYearAndQuality(t *testing.T) {
	tests := []struct {
		name  string
		title string
		want  release.ParsedRelease // Title, Year, Quality.Name, Group only checked
	}{
		{
			"remux with edition", "Dune.Part.Two.2024.EXTENDED.2160p.UHD.BluRay.REMUX.HDR.HEVC.TrueHD.7.1.Atmos-FraMeSToR",
			release.ParsedRelease{Title: "Dune Part Two", Year: 2024, Group: "FraMeSToR"},
		},
		{
			"webdl streaming service", "Oppenheimer.2023.1080p.AMZN.WEB-DL.DDP5.1.H.264-FLUX",
			release.ParsedRelease{Title: "Oppenheimer", Year: 2023, Group: "FLUX"},
		},
		{
			"yify style", "The.Matrix.1999.1080p.BluRay.x264.YIFY",
			release.ParsedRelease{Title: "The Matrix", Year: 1999, Group: "YIFY"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := release.ParseKind(tt.title, commonv1.MediaKindMovie)
			require.NoError(t, err)
			assert.Equal(t, tt.want.Title, p.Title)
			assert.Equal(t, tt.want.Year, p.Year)
			assert.Equal(t, tt.want.Group, p.Group)
			assert.Equal(t, commonv1.ReleaseTypeSingle, p.ReleaseType)
		})
	}
}

func TestParseMovieTitlesIncludesAlternateTitles(t *testing.T) {
	tests := []struct {
		name   string
		title  string
		titles []string
	}{
		{
			"AKA alternate title", "Le.Samourai.AKA.The.Samurai.1967.1080p.BluRay.x264-GROUP",
			[]string{"Le Samourai", "The Samurai"},
		},
		{
			"plain title has no alternates", "The.Matrix.1999.1080p.BluRay.x264-GROUP",
			[]string{"The Matrix"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := release.ParseKind(tt.title, commonv1.MediaKindMovie)
			require.NoError(t, err)
			assert.Equal(t, tt.titles[0], p.Title, "Titles[0] must equal Title")
			assert.Equal(t, tt.titles, p.Titles)
		})
	}
}

// A movie's edition is read after its title, never from it: "Uncut Gems"
// was frozen as the Uncut edition, which Plex then showed (talos,
// 2026-10-27). An edition after the title, in a Plex {edition-} tag or a
// scene name, is still read.
func TestATitleWordIsNoEdition(t *testing.T) {
	for name, want := range map[string]string{
		"Uncut Gems (2019) {tmdb-473033} - [WEBRip-1080p Proper][EAC3 Atmos 5.1][h265]-EXHUME.mkv":                         "",
		"Uncut.Gems.2019.1080p.WEBRip.x265-EXHUME":                                                                         "",
		"The NeverEnding Story (1984) {tmdb-34584} - {edition-Extended Remastered} [Bluray-1080p][AAC 5.1][x265]-BONE.mkv": "Extended",
		"Uncut.Gems.2019.UNCUT.1080p.BluRay.x264-GROUP":                                                                    "Uncut",
		"Blade.Runner.1982.Directors.Cut.1080p.BluRay.x264-GROUP":                                                          "Director's Cut",
	} {
		p, err := release.ParseKind(name, commonv1.MediaKindMovie)
		require.NoError(t, err, name)
		assert.Equal(t, want, p.Edition, name)
	}
}

// A fansub group names its films as it names its episodes, with the group
// in brackets in front: "[Kulot] Dead Leaves (2004)" was read as the title
// "[Kulot] Dead Leaves", which no Movie is called, so the release index
// matched it to nothing (2026-12-01). The group comes off the title; a
// bracket that is the whole title stays.
func TestParseMovieTakesAFansubGroupOffTheTitle(t *testing.T) {
	tests := []struct {
		title, wantTitle, wantGroup, wantEdition string
		wantYear                                 int
	}{
		{"[Kulot] Dead Leaves (2004) [BD 1080p HEVC FLAC] [Dual-Audio]", "Dead Leaves", "Kulot", "", 2004},
		{"[Kulot] Dead Leaves (2004)", "Dead Leaves", "Kulot", "", 2004},
		{"[Kulot].Dead.Leaves.2004.BD.1080p.HEVC.FLAC", "Dead Leaves", "Kulot", "", 2004},
		{"Dead Leaves (2004) [Kulot]", "Dead Leaves", "Kulot", "", 2004},
		{"[Kulot] Uncut Gems (2019) [BD 1080p]", "Uncut Gems", "Kulot", "", 2019},
		{"[Kulot] Blade Runner (1982) Directors Cut [BD 1080p]", "Blade Runner", "Kulot", "Director's Cut", 1982},
		// The group read off this one is a question for parseGroup, not
		// asserted here.
		{"[REC] (2007) 1080p BluRay x264-GRP", "[REC]", "", "", 2007},
	}
	for _, tt := range tests {
		t.Run(tt.title, func(t *testing.T) {
			p, err := release.ParseKind(tt.title, commonv1.MediaKindMovie)
			require.NoError(t, err)
			assert.Equal(t, tt.wantTitle, p.Title)
			assert.Equal(t, tt.wantYear, p.Year)
			if tt.wantGroup != "" {
				assert.Equal(t, tt.wantGroup, p.Group)
			}
			assert.Equal(t, tt.wantEdition, p.Edition)
		})
	}
}
