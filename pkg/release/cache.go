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

package release

import (
	lru "github.com/hashicorp/golang-lru/v2"
)

// The parse cache (owner, 2026-12-02): a remediation pass re-read the same
// release titles every time -- the grab stage's decision re-parses each
// item's candidates, the naming planner each file's release name -- and on
// talos that was 45% of the manager's CPU during a start's passes, each read
// a run of regexp2 patterns under a 50 ms timeout. Parse keeps the last
// parseCacheSize answers by title and options. An answer is the caller's
// own: the cache holds a copy and hands out a copy, so a caller that changes
// what it was given changes nothing another reads. A timeout is not kept:
// it says nothing of the title.
const parseCacheSize = 32768

// How a Parse was answered (clustarr_release_parses_total{result}): from
// the cache; read; read after a read that timed out; or timed out on every
// try.
const (
	parseCached  = "cached"
	parseParsed  = "parsed"
	parseRetried = "parsed_after_timeout"
	parseTimeout = "timeout"
)

type parseKey struct {
	title string
	o     Options
}

// parseAnswer is a kept answer: packed, or whole (a clone) when it holds a
// pointer or a map; neither when the answer has no release (an error).
type parseAnswer struct {
	packed string
	whole  *ParsedRelease
	has    bool
	err    error
}

func keep(p *ParsedRelease, err error) parseAnswer {
	switch {
	case p == nil:
		return parseAnswer{err: err}
	case packable(p):
		return parseAnswer{packed: pack(p), has: true, err: err}
	default:
		return parseAnswer{whole: p.clone(), has: true, err: err}
	}
}

// release is the caller's own copy of the kept answer.
func (a parseAnswer) release() *ParsedRelease {
	switch {
	case !a.has:
		return nil
	case a.whole != nil:
		return a.whole.clone()
	default:
		return unpack(a.packed)
	}
}

var parseCache = mustParseCache()

func mustParseCache() *lru.Cache[parseKey, parseAnswer] {
	c, err := lru.New[parseKey, parseAnswer](parseCacheSize)
	if err != nil {
		panic(err) // only for a size below one
	}
	return c
}

// clone is a deep copy of p: every slice, pointer and map its own.
func (p *ParsedRelease) clone() *ParsedRelease {
	if p == nil {
		return nil
	}
	c := *p
	c.Titles = cloneSlice(p.Titles)
	c.Languages = cloneSlice(p.Languages)
	c.Seasons = cloneSlice(p.Seasons)
	c.Episodes = cloneSlice(p.Episodes)
	c.ListedEpisodes = cloneSlice(p.ListedEpisodes)
	c.Absolute = cloneSlice(p.Absolute)
	if p.AirDate != nil {
		t := *p.AirDate
		c.AirDate = &t
	}
	if p.Music != nil {
		m := *p.Music
		c.Music = &m
	}
	if p.Book != nil {
		b := *p.Book
		c.Book = &b
	}
	if p.Comic != nil {
		cm := *p.Comic
		c.Comic = &cm
	}
	c.Hints.Codec = cloneSlice(p.Hints.Codec)
	c.Hints.HDR = cloneSlice(p.Hints.HDR)
	c.Hints.Audio = cloneSlice(p.Hints.Audio)
	c.Hints.Streaming = cloneSlice(p.Hints.Streaming)
	if p.IDs != nil {
		c.IDs = make(map[string]string, len(p.IDs))
		for k, v := range p.IDs {
			c.IDs[k] = v
		}
	}
	return &c
}

// cloneSlice is s's own copy, nil for nil.
func cloneSlice[T any](s []T) []T {
	if s == nil {
		return nil
	}
	return append(make([]T, 0, len(s)), s...)
}
