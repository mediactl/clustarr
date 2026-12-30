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

package recommend

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
)

// MinEvidence is the fewest titles of a library, of a collection's item
// type, a person must have touched or want before a collection of it is
// made for them (the personal collections design, §4.1).
const MinEvidence = 3

// MinLiked is the fewest on-server titles of a library that one of a
// person's likes must match for the like alone to list them.
const MinLiked = MinRowPicks

// PersonProfile is a person's declared profile as the recommender reads it:
// catalogv1alpha1.PlexPersonProfile's fields. Never logged.
type PersonProfile struct {
	BirthYear int32    `json:"birthYear,omitempty"`
	Sex       string   `json:"sex,omitempty"`
	Region    string   `json:"region,omitempty"`
	Politics  string   `json:"politics,omitempty"`
	Likes     []string `json:"likes,omitempty"`
	Avoids    []string `json:"avoids,omitempty"`
	Notes     string   `json:"notes,omitempty"`
}

// Empty says p states nothing; a nil p is empty.
func (p *PersonProfile) Empty() bool {
	if p == nil {
		return true
	}
	return p.BirthYear == 0 && p.Sex == "" && p.Region == "" && p.Politics == "" &&
		len(p.Likes) == 0 && len(p.Avoids) == 0 && p.Notes == ""
}

// ProfileDigest is 16 hex characters of SHA-256 over p's JSON with Likes
// and Avoids sorted and trimmed; "" for an empty profile.
func ProfileDigest(p *PersonProfile) string {
	if p.Empty() {
		return ""
	}
	c := *p
	c.Likes = sortedTrimmed(p.Likes)
	c.Avoids = sortedTrimmed(p.Avoids)
	b, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:16]
}

func sortedTrimmed(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.TrimSpace(s)
	}
	slices.Sort(out)
	return out
}
