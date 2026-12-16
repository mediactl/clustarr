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

// escapedComma joins the values of a key, as plexapi's _filterDictToStr
// and Plex's own clients write it.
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

// Encode is the filter as Plex's own clients write it: each key as
// key=v1%2Cv2, joined by "|", each value form-encoded ("UK: Uc" is
// "UK%3A+Uc", "0+" is "0%2B": the restriction profile of a member of the
// owner's Plex Home, read on talos, 2026-12-16). The "%2C" is literal: Plex
// keeps the string so, and a request carries it URL-encoded once more.
func (f *Filter) Encode() string { return f.EncodeOver("") }

// EncodeOver is the filter as a share that holds raw is sent it: raw
// itself when raw says the same already, and otherwise Encode's string
// with every key whose values are raw's written as raw writes them. What
// an update does not change goes back to plex.tv byte for byte: a share's
// content ratings are whatever Plex wrote for it, in Plex's encoding, and
// an update that adds a label is no reason to write them another way.
func (f *Filter) EncodeOver(raw string) string {
	var want Filter
	if f != nil {
		want = *f
	}
	have := ParseFilter(raw)
	if raw != "" && have.Equal(&want) {
		return raw
	}
	held := rawParts(raw)
	var parts []string
	for _, k := range []struct {
		key        string
		vals, have []string
	}{
		{keyAllowRatings, want.AllowRatings, have.AllowRatings},
		{keyExcludeRatings, want.ExcludeRatings, have.ExcludeRatings},
		{keyAllowLabels, want.AllowLabels, have.AllowLabels},
		{keyExcludeLabels, want.ExcludeLabels, have.ExcludeLabels},
	} {
		switch part, ok := held[k.key]; {
		case len(k.vals) == 0:
		case ok && sameSet(k.vals, k.have):
			parts = append(parts, part)
		default:
			vals := make([]string, len(k.vals))
			for i, v := range k.vals {
				vals[i] = url.QueryEscape(v)
			}
			parts = append(parts, k.key+"="+strings.Join(vals, escapedComma))
		}
	}
	return strings.Join(parts, "|")
}

// rawParts are the parts of a filter string as it is written, by key: the
// last of a key, as ParseFilter reads it.
func rawParts(raw string) map[string]string {
	out := map[string]string{}
	for part := range strings.SplitSeq(raw, "|") {
		if key, val, ok := strings.Cut(part, "="); ok && val != "" {
			out[key] = part
		}
	}
	return out
}

// ParseFilter reads a filter string as Plex holds it. It takes a literal
// comma or an escaped one between values, reads each value form-encoded
// (a "+" is a space, "%2B" a plus), and ignores a key it does not know.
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
			if un, err := url.QueryUnescape(v); err == nil {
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
