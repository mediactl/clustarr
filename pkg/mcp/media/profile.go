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

package media

import (
	"context"
	"fmt"
	"strings"

	"github.com/mediactl/clustarr/pkg/recommend"
)

// NoProfile is what the profile resource reads when the person declared
// nothing.
const NoProfile = "No profile was declared."

// What the profile paragraph holds, at most, however long the record: the
// model's context is about 32k tokens, shared by every request of a turn.
// Admission already holds the lists to 32 and the notes to 1000
// characters; these are the same bounds, kept here too.
const (
	// MaxProfileTopics is how many likes, and how many avoids, are told.
	MaxProfileTopics = 32
	// MaxProfileTopic is a topic's longest, in characters.
	MaxProfileTopic = 40
	// MaxProfileWord is the longest of sex, region and politics.
	MaxProfileWord = 80
	// MaxProfileNotes is the longest of the notes.
	MaxProfileNotes = 1000
)

// profileText is the person's profile as one paragraph: what they declared,
// in the order birth year, sex, region, politics, likes, avoids, notes;
// what they left out is left out. Nothing here is logged or returned in an
// error: the text goes only to the model.
func (s *Server) profileText(context.Context) (string, error) {
	return ProfileParagraph(s.p.Signals.Profile), nil
}

// ProfileParagraph is the paragraph for p, or NoProfile for none.
func ProfileParagraph(p *recommend.PersonProfile) string {
	if p.Empty() {
		return NoProfile
	}
	var parts []string
	if p.BirthYear > 0 {
		parts = append(parts, fmt.Sprintf("They were born in %d.", p.BirthYear))
	}
	if v := tidy(p.Sex, MaxProfileWord); v != "" {
		parts = append(parts, "Sex: "+v+".")
	}
	if v := tidy(p.Region, MaxProfileWord); v != "" {
		parts = append(parts, "Region: "+v+".")
	}
	if v := tidy(p.Politics, MaxProfileWord); v != "" {
		parts = append(parts, "Politics: "+v+".")
	}
	if v := topics(p.Likes); v != "" {
		parts = append(parts, "They like: "+v+".")
	}
	if v := topics(p.Avoids); v != "" {
		parts = append(parts, "They avoid: "+v+" (none of it is shown to you).")
	}
	if v := tidy(p.Notes, MaxProfileNotes); v != "" {
		parts = append(parts, "Notes about them: "+v)
	}
	if len(parts) == 0 {
		return NoProfile
	}
	return strings.Join(parts, " ")
}

// topics is the list as "a; b; c", each trimmed and held to its bound, at
// most MaxProfileTopics of them.
func topics(in []string) string {
	var out []string
	for _, t := range in {
		if t = tidy(t, MaxProfileTopic); t != "" {
			out = append(out, t)
		}
		if len(out) == MaxProfileTopics {
			break
		}
	}
	return strings.Join(out, "; ")
}

// tidy is s on one line, trimmed, and at most limit characters.
func tidy(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > limit {
		s = strings.TrimSpace(string(r[:limit]))
	}
	return s
}
