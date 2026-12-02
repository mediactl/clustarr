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
	"context"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// What a page reads of the manager's data service (ADR-0028,
// Options.Data): the typed messages of clustarr.v1, in place of a custom
// resource from a cache of the cluster. The pages move here one at a time.

// enum is a value of one of the service's enums.
type enum interface {
	Descriptor() protoreflect.EnumDescriptor
	Number() protoreflect.EnumNumber
}

// word is an enum's value as the pages and the library's objects name it:
// its name without its type's prefix, in camel case
// (SEARCH_PHASE_COMPLETED is "Completed", EPISODE_PHASE_CUTOFF_UNMET
// "CutoffUnmet"), and "" for the unspecified value and for a number that
// is no value.
func word(e enum) string {
	values := e.Descriptor().Values()
	v := values.ByNumber(e.Number())
	if v == nil || v.Number() == 0 {
		return ""
	}
	prefix := strings.TrimSuffix(string(values.ByNumber(0).Name()), "UNSPECIFIED")
	var b strings.Builder
	for part := range strings.SplitSeq(strings.TrimPrefix(string(v.Name()), prefix), "_") {
		if part != "" {
			b.WriteString(part[:1] + strings.ToLower(part[1:]))
		}
	}
	return b.String()
}

// lower is an enum's value as a route and a lower-case setting name it
// ("movie", "usenet").
func lower(e enum) string { return strings.ToLower(word(e)) }

// getSearch reads a search from the data service. found is false for a
// search that is gone (its time ran out) and for no data service; away
// says the service did not answer, which is not the search being gone.
func (s *Server) getSearch(ctx context.Context, name string) (search *pb.Search, found, away bool) {
	if s.opts.Data == nil {
		return nil, false, false
	}
	search, err := s.opts.Data.Searches.GetSearch(ctx, &pb.GetSearchRequest{Id: name})
	switch status.Code(err) {
	case codes.OK:
		return search, true, false
	case codes.NotFound:
		return nil, false, false
	}
	logging.FromContext(ctx).Error("read a search for its panel", "search", name, "err", err)
	return nil, false, true
}
