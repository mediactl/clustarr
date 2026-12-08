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

package decision_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	common "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/decision"
)

// The non-video kinds through the whole of Evaluate -- the parser, the
// quality the title names, the built-in profile's tiers and the identity
// rule -- as a search for each would judge real release names (2026-12-03
// audit: no test ran the three together for a non-video kind, and an
// untagged comic, an "[MP3 V0]" album and an FB2 for an audiobook each
// passed every suite while the search refused or approved them wrongly).
func TestNonVideoReleasesThroughEvaluateWithTheBuiltinProfiles(t *testing.T) {
	type rel struct {
		title    string
		approved bool
		reason   string // the code of a rejection expected, when not approved
	}
	tests := []struct {
		name    string
		profile string
		target  decision.Target
		rels    []rel
	}{
		{
			name: "album", profile: "music-standard",
			target: decision.Target{Kind: common.MediaKindAlbum, Available: true, Identity: decision.Identity{
				Titles: []string{"Animals"}, Creators: []string{"Pink Floyd"}, Year: 1977,
			}},
			rels: []rel{
				{"Pink Floyd - Animals (1977) [FLAC]", true, ""},
				{"Pink Floyd - Animals (1977) [MP3 320]", true, ""},
				{"Pink Floyd - Animals (1977) [MP3 V0]", true, ""},
				{"Pink Floyd - Animals (1977) [V0]", true, ""},
				{"Pink Floyd - Animals (1977) [MP3 V0 VBR]", true, ""},
				{"Pink Floyd - Wish You Were Here (1975) [FLAC]", false, decision.ReasonWrongItem.Code},
				{"Pink Floyd - Animals (1977) [MP2]", false, decision.ReasonQualityNotWanted.Code},
			},
		},
		{
			name: "book", profile: "ebook",
			target: decision.Target{Kind: common.MediaKindBook, Available: true, Identity: decision.Identity{
				Titles: []string{"Project Hail Mary"}, Creators: []string{"Andy Weir"}, Year: 2021,
			}},
			rels: []rel{
				{"Andy Weir - Project Hail Mary (2021) [EPUB]", true, ""},
				{"Andy Weir - Project Hail Mary (2021) (retail) (azw3)", true, ""},
				{"Andy Weir - Project Hail Mary (2021) [PDF]", true, ""}, // the built-in ebook profile keeps PDF as its lowest tier
				{"Andy Weir - Project Hail Mary (2021) [M4B]", false, decision.ReasonQualityNotWanted.Code},
				{"Andy Weir - The Martian (2011) [EPUB]", false, decision.ReasonWrongItem.Code},
			},
		},
		{
			name: "audiobook", profile: "audiobook",
			target: decision.Target{Kind: common.MediaKindAudiobook, Available: true, Identity: decision.Identity{
				Titles: []string{"Project Hail Mary"}, Creators: []string{"Andy Weir"}, Year: 2021,
			}},
			rels: []rel{
				{"Andy Weir - Project Hail Mary (Unabridged) [M4B 64kbps]", true, ""},
				{"Andy Weir - Project Hail Mary (2021) [MP3]", true, ""},
				{"Andy Weir - Project Hail Mary (2021) Retail", true, ""}, // Readarr's Spoken profile holds Unknown Audio
				{"Andy Weir - Project Hail Mary (2021) [EPUB]", false, decision.ReasonQualityNotWanted.Code},
				{"Andy Weir - Project Hail Mary (2021) [FB2]", false, decision.ReasonQualityNotWanted.Code},
			},
		},
		{
			name: "issue", profile: "comic",
			target: decision.Target{Kind: common.MediaKindIssue, Available: true, Identity: decision.Identity{
				Titles: []string{"Saga"}, Year: 2012, Issue: "1",
			}},
			rels: []rel{
				{"Saga 001 (2012) (Digital) (Zone-Empire).cbz", true, ""},
				{"Saga 001 (2012) (Digital) (Zone-Empire)", true, ""}, // usenet names no format
				{"Saga #1 (2012) (Digital)", true, ""},
				{"Saga 01 (of 54) (2012) (Digital)", true, ""},
				{"Saga 002 (2012) (Digital)", false, decision.ReasonWrongItem.Code},
				{"Saga 001 (1998) (Digital)", false, decision.ReasonWrongItem.Code},
			},
		},
		{
			// A manga's identity carries its alternate titles
			// (search.IssueIdentity), and a release under any is its.
			name: "manga issue under its romanized title", profile: "comic",
			target: decision.Target{Kind: common.MediaKindIssue, Available: true, Identity: decision.Identity{
				Titles: []string{"Attack on Titan", "Shingeki no Kyojin"}, Year: 2012, Issue: "1",
			}},
			rels: []rel{
				{"Shingeki no Kyojin 001 (2012) (Digital)", true, ""},
				{"Attack on Titan 001 (2012) (Digital)", true, ""},
				{"Shingeki no Bahamut 001 (2012) (Digital)", false, decision.ReasonWrongItem.Code},
			},
		},
	}
	o := decision.Options{UserInvoked: true, ProtocolsEnabled: map[string]bool{"usenet": true, "torrent": true}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, cat := builtin(t, tt.profile)
			var infos []common.ReleaseInfo
			for _, r := range tt.rels {
				infos = append(infos, common.ReleaseInfo{
					GUID: "idx:" + r.title, IndexerRef: "idx", Protocol: common.ProtocolUsenet, Title: r.title, SizeBytes: 300 << 20,
				})
			}
			ds := decision.Evaluate(context.Background(), tt.target, p, cat, infos, o)
			require.Len(t, ds, len(tt.rels))
			for i, r := range tt.rels {
				d := ds[i]
				if r.approved {
					assert.True(t, d.Approved, "%s: %+v", r.title, d.Rejections)
					continue
				}
				require.False(t, d.Approved, r.title)
				var codes []string
				for _, rj := range d.Rejections {
					codes = append(codes, rj.Reason)
				}
				assert.True(t, hasReason(codes, r.reason), "%s: want %s among %v", r.title, r.reason, codes)
			}
		})
	}
}

func hasReason(codes []string, code string) bool {
	for _, c := range codes {
		if strings.HasPrefix(c, code) {
			return true
		}
	}
	return false
}
