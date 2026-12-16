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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/events"
)

// Histories is every person's history in kv (clustarr-recommend-history).
// A record that cannot be read is skipped: the next pass writes it again.
func Histories(ctx context.Context, kv events.KV) ([]History, error) {
	keys, err := kv.Keys(ctx)
	if err != nil {
		return nil, fmt.Errorf("recommend: the histories: %w", err)
	}
	slices.Sort(keys)
	var out []History
	for _, k := range keys {
		e, err := kv.Get(ctx, k)
		if errors.Is(err, events.ErrKeyNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("recommend: the history of %s: %w", k, err)
		}
		var h History
		if json.Unmarshal(e.Value, &h) != nil || h.Account == 0 {
			continue
		}
		out = append(out, h)
	}
	return out, nil
}

// Of is the histories of users, plex.tv usernames matched without regard
// to case; naming nobody is the server owner's.
func Of(hs []History, users []string) []History {
	want := map[string]bool{}
	for _, u := range users {
		if u = strings.ToLower(strings.TrimSpace(u)); u != "" {
			want[u] = true
		}
	}
	var out []History
	for _, h := range hs {
		if (len(want) == 0 && h.Owner) || want[strings.ToLower(h.Username)] {
			out = append(out, h)
		}
	}
	return out
}

// Merge is several people's recent titles, newest first (Recent), and
// their candidates, a title two of them share once with its scores added,
// less anything one of them recently watched, best first.
func Merge(hs []History) ([]Watched, []Candidate) {
	var watched []Watched
	for _, h := range hs {
		watched = append(watched, h.Recent...)
	}
	recent := Recent(watched)
	seen := map[string]bool{}
	for _, w := range watched {
		seen[Key(w.Kind, w.TmdbID)] = true
	}
	byKey := map[string]int{}
	var cands []Candidate
	for _, h := range hs {
		for _, c := range h.Candidates {
			if seen[c.Key()] {
				continue
			}
			i, ok := byKey[c.Key()]
			if !ok {
				byKey[c.Key()] = len(cands)
				c.Because = slices.Clone(c.Because)
				cands = append(cands, c)
				continue
			}
			m := &cands[i]
			m.Score += c.Score
			m.InLibrary = m.InLibrary || c.InLibrary
			if m.Poster == "" {
				m.Poster = c.Poster
			}
			for _, b := range c.Because {
				if len(m.Because) < MaxBecause && !slices.Contains(m.Because, b) {
					m.Because = append(m.Because, b)
				}
			}
		}
	}
	slices.SortStableFunc(cands, func(x, y Candidate) int {
		if x.Score != y.Score {
			if x.Score > y.Score {
				return -1
			}
			return 1
		}
		return strings.Compare(x.Key(), y.Key())
	})
	return recent, cands
}

// AskOf is the question for up to limit titles of kind, in or out of the
// library, from recent and cands (Merge's): the candidates of that shelf,
// at most MaxCandidates. Freeform asks carry no candidates.
func AskOf(kind Kind, inLibrary, freeform bool, prompt string, recent []Watched, cands []Candidate, limit int) Ask {
	a := Ask{Kind: kind, InLibrary: inLibrary, Prompt: strings.TrimSpace(prompt), Recent: recent, Limit: limit}
	if !freeform {
		a.Candidates = Shelf{Kind: kind, InLibrary: inLibrary}.Of(cands)
		if len(a.Candidates) > MaxCandidates {
			a.Candidates = a.Candidates[:MaxCandidates]
		}
	}
	return a
}
