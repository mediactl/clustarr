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

package plexfilter

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// Describe is the Collections page's one-line reading of a collection: its
// filter in Plex Web's words ("Genre is Anime and Audio Language is en"),
// groups in parentheses and strings quoted, a normal collection's size, or
// the TMDB collection it follows.
func Describe(c *pb.PlexCollection) string {
	if t := c.GetTmdbCollection(); t != nil {
		return fmt.Sprintf("TMDB collection %d: the library's movies in it", t.GetId())
	}
	if c.GetMembers() != nil {
		if n := len(c.GetMembers().GetItems()); n != 1 {
			return fmt.Sprintf("%d items", n)
		}
		return "1 item"
	}
	f := c.GetFilter()
	if f == nil {
		return ""
	}
	parts := make([]string, 0, len(f.GetRules()))
	for _, r := range f.GetRules() {
		if r.GetField() == "" && (r.GetMatch() != pb.PlexMatch_PLEX_MATCH_UNSPECIFIED || len(r.GetRules()) > 0) {
			inner := make([]string, 0, len(r.GetRules()))
			for _, cond := range r.GetRules() {
				inner = append(inner, describeCondition(c.GetItemType(), cond.GetField(), cond.GetOperator(), cond.GetValue()))
			}
			parts = append(parts, "("+strings.Join(inner, joiner(r.GetMatch()))+")")
			continue
		}
		parts = append(parts, describeCondition(c.GetItemType(), r.GetField(), r.GetOperator(), r.GetValue()))
	}
	return strings.Join(parts, joiner(f.GetMatch()))
}

func joiner(m pb.PlexMatch) string {
	if m == pb.PlexMatch_PLEX_MATCH_ANY {
		return " or "
	}
	return " and "
}

func describeCondition(t pb.PlexItemType, field string, op pb.PlexOperator, value string) string {
	title, ft := field, FieldType("")
	if f, ok := Lookup(t, field); ok {
		title, ft = f.Title, f.Type
	}
	s := title + " " + OperatorLabel(op)
	switch {
	case op == pb.PlexOperator_PLEX_OPERATOR_IS_TRUE || op == pb.PlexOperator_PLEX_OPERATOR_IS_FALSE:
		return s
	case ft == TypeString:
		return s + " " + strconv.Quote(value)
	default:
		return s + " " + value
	}
}
