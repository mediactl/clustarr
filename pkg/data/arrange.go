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

package data

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	utiljson "k8s.io/apimachinery/pkg/util/json"
)

// arrange does to a list read whole (a custom resource's, from the
// manager's cache) what the database does to a library kind's: the search,
// the order, and the page. It answers the page and the token for what
// follows it. An object is decoded only when the query reads a path of it.
func arrange(objs []Object, q Query) ([]Object, string, error) {
	offset, err := offsetOf(q.Continue)
	if err != nil {
		return nil, "", err
	}
	if q.Limit < 0 {
		return nil, "", apierrors.NewBadRequest("data: the limit is out of range")
	}
	if q.Search != "" && len(q.SearchPaths) == 0 {
		return nil, "", apierrors.NewBadRequest("data: a search names the paths it reads")
	}
	paths := append(pathsOf(q.OrderBy), q.SearchPaths...)
	for _, m := range q.Where {
		if len(m.Values) == 0 && !m.OrAbsent {
			return nil, "", apierrors.NewBadRequest(fmt.Sprintf("data: a match of %s names no value", m.Path))
		}
		paths = append(paths, m.Path)
	}
	for _, p := range paths {
		if p == "" || strings.Contains(p, "..") {
			return nil, "", apierrors.NewBadRequest(fmt.Sprintf("data: %q is not a path", p))
		}
	}
	type keyed struct {
		obj  Object
		keys []*string // the value at each order path; nil when absent
	}
	needle := strings.ToLower(q.Search)
	var kept []keyed
	for _, obj := range objs {
		k := keyed{obj: obj}
		if q.Search != "" || len(q.OrderBy) > 0 || len(q.Where) > 0 {
			var content map[string]any
			if err := utiljson.Unmarshal(obj.JSON, &content); err != nil {
				return nil, "", fmt.Errorf("data: decode %s %s/%s: %w", obj.GVK.Kind, obj.Namespace, obj.Name, err)
			}
			if q.Search != "" {
				found := false
				for _, p := range q.SearchPaths {
					if v := textAt(content, p); v != nil && strings.Contains(strings.ToLower(*v), needle) {
						found = true
						break
					}
				}
				if !found {
					continue
				}
			}
			if !matchesAll(content, q.Where) {
				continue
			}
			for _, o := range q.OrderBy {
				k.keys = append(k.keys, textAt(content, o.Path))
			}
		}
		kept = append(kept, k)
	}
	ordered := len(q.OrderBy) > 0 || q.Limit > 0 || offset > 0
	if ordered {
		sort.SliceStable(kept, func(i, j int) bool {
			a, b := kept[i], kept[j]
			for n, o := range q.OrderBy {
				if c := compare(a.keys[n], b.keys[n], o.Numeric); c != 0 {
					// An absent value is last whichever way the order runs.
					if a.keys[n] == nil || b.keys[n] == nil || !o.Descending {
						return c < 0
					}
					return c > 0
				}
			}
			if a.obj.Namespace != b.obj.Namespace {
				return a.obj.Namespace < b.obj.Namespace
			}
			return a.obj.Name < b.obj.Name
		})
	}
	if offset > int64(len(kept)) {
		offset = int64(len(kept))
	}
	kept = kept[offset:]
	more := ""
	if q.Limit > 0 && int64(len(kept)) > q.Limit {
		kept = kept[:q.Limit]
		more = "o" + strconv.FormatInt(offset+q.Limit, 10)
	}
	out := make([]Object, len(kept))
	for i := range kept {
		out[i] = kept[i].obj
	}
	return out, more, nil
}

// matchesAll says an object holds every match: its value at the path is
// one of the match's, or it holds nothing there and the match allows that.
func matchesAll(content map[string]any, where []Match) bool {
	for _, m := range where {
		v := textAt(content, m.Path)
		if v == nil {
			if !m.OrAbsent {
				return false
			}
			continue
		}
		if !slices.Contains(m.Values, *v) {
			return false
		}
	}
	return true
}

func pathsOf(order []Order) []string {
	out := make([]string, len(order))
	for i, o := range order {
		out[i] = o.Path
	}
	return out
}

// offsetOf reads a continue token, as pkg/library's lists write one: the
// number of objects before the page.
func offsetOf(token string) (int64, error) {
	if token == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(token, "o"), 10, 64)
	if err != nil || n < 0 || !strings.HasPrefix(token, "o") {
		return 0, apierrors.NewBadRequest("data: the continue token is not one this list answered")
	}
	return n, nil
}

// textAt is the value at a dotted path of an object as text, as the
// database reads one: a string as it is, a number or a boolean as written,
// anything else as its JSON; nil when the path holds nothing.
func textAt(content map[string]any, path string) *string {
	var v any = content
	for _, seg := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[seg]
	}
	var s string
	switch t := v.(type) {
	case nil:
		return nil
	case string:
		s = t
	case bool, int64, float64:
		s = fmt.Sprint(t)
	default:
		b, err := json.Marshal(t)
		if err != nil {
			return nil
		}
		s = string(b)
	}
	return &s
}

// compare orders two values, an absent one after any present: below zero
// when a comes first.
func compare(a, b *string, numeric bool) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	if numeric {
		x, errX := strconv.ParseFloat(*a, 64)
		y, errY := strconv.ParseFloat(*b, 64)
		switch {
		case errX != nil && errY != nil:
			return 0
		case errX != nil:
			return 1
		case errY != nil:
			return -1
		case x < y:
			return -1
		case x > y:
			return 1
		}
		return 0
	}
	return strings.Compare(*a, *b)
}
