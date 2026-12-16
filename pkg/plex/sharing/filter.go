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

package sharing

import (
	"net/url"
	"slices"
	"strings"
)

// Filter is Plex's filter of one library type for a share, as a
// PlexContentFilter holds it (the JSON keys are the CRD's).
type Filter struct {
	AllowRatings   []string `json:"allowRatings,omitempty"`
	ExcludeRatings []string `json:"excludeRatings,omitempty"`
	AllowLabels    []string `json:"allowLabels,omitempty"`
	ExcludeLabels  []string `json:"excludeLabels,omitempty"`
}

// The keys of Plex's filter string, in the order Encode writes them.
const (
	keyAllowRatings   = "contentRating"
	keyExcludeRatings = "contentRating!"
	keyAllowLabels    = "label"
	keyExcludeLabels  = "label!"
)

// escapedComma is how plexapi's _filterDictToStr joins the values of a key.
const escapedComma = "%2C"

// Empty reports a filter that hides nothing.
func (f *Filter) Empty() bool {
	return f == nil || len(f.AllowRatings)+len(f.ExcludeRatings)+len(f.AllowLabels)+len(f.ExcludeLabels) == 0
}

// WithExcluded is f with labels also excluded (label!): the labels f
// already excludes first, in their order, then the new ones in theirs, at
// most limit in all (0 for no cap). f itself is not changed. The second
// result is the labels that were added.
func (f *Filter) WithExcluded(limit int, labels ...string) (Filter, []string) {
	out := slices.Clone(f.ExcludeLabels)
	var added []string
	for _, l := range labels {
		if l == "" || slices.Contains(out, l) || limit > 0 && len(out) >= limit {
			continue
		}
		out = append(out, l)
		added = append(added, l)
	}
	c := *f
	c.ExcludeLabels = out
	return c, added
}

// Encode is the filter as plexapi's _filterDictToStr writes it: each key as
// key=v1%2Cv2, joined by "|". The "%2C" is literal: Plex keeps the string
// so, and a request carries it URL-encoded once more.
func (f *Filter) Encode() string {
	if f == nil {
		return ""
	}
	var parts []string
	for _, k := range []struct {
		key  string
		vals []string
	}{
		{keyAllowRatings, f.AllowRatings},
		{keyExcludeRatings, f.ExcludeRatings},
		{keyAllowLabels, f.AllowLabels},
		{keyExcludeLabels, f.ExcludeLabels},
	} {
		if len(k.vals) > 0 {
			parts = append(parts, k.key+"="+strings.Join(k.vals, escapedComma))
		}
	}
	return strings.Join(parts, "|")
}

// ParseFilter reads a filter string as Plex holds it. It takes a literal
// comma or an escaped one between values, and ignores a key it does not
// know.
func ParseFilter(s string) Filter {
	var f Filter
	for part := range strings.SplitSeq(s, "|") {
		key, val, ok := strings.Cut(part, "=")
		if !ok || val == "" {
			continue
		}
		val = strings.NewReplacer("%2C", ",", "%2c", ",").Replace(val)
		var vals []string
		for v := range strings.SplitSeq(val, ",") {
			if un, err := url.PathUnescape(v); err == nil {
				v = un
			}
			if v != "" {
				vals = append(vals, v)
			}
		}
		switch key {
		case keyAllowRatings:
			f.AllowRatings = vals
		case keyExcludeRatings:
			f.ExcludeRatings = vals
		case keyAllowLabels:
			f.AllowLabels = vals
		case keyExcludeLabels:
			f.ExcludeLabels = vals
		}
	}
	return f
}

// Equal compares two filters, each list as a set: Plex does not keep the
// order a filter was sent in.
func (f *Filter) Equal(o *Filter) bool {
	var a, b Filter
	if f != nil {
		a = *f
	}
	if o != nil {
		b = *o
	}
	return sameSet(a.AllowRatings, b.AllowRatings) && sameSet(a.ExcludeRatings, b.ExcludeRatings) &&
		sameSet(a.AllowLabels, b.AllowLabels) && sameSet(a.ExcludeLabels, b.ExcludeLabels)
}

func sameSet(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

// Passes reports whether an item with this content rating is shown: with
// AllowRatings, only a rating it lists; never one ExcludeRatings lists.
func (f *Filter) Passes(rating string) bool {
	if f == nil {
		return true
	}
	if len(f.AllowRatings) > 0 && !slices.Contains(f.AllowRatings, rating) {
		return false
	}
	return !slices.Contains(f.ExcludeRatings, rating)
}
