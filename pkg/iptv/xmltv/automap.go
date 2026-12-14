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

package xmltv

import (
	"slices"
	"strings"
	"unicode"

	"github.com/mediactl/clustarr/pkg/release"
)

// Index answers AutoMap for many channels at once: built once per set of
// guides, each lookup is a map read rather than a scan of every channel.
type Index struct {
	byID   map[string]Mapping // the first guide (in name order) holding the id
	byNorm map[string]Mapping // the first channel whose display name normalises to the key
	// byLoose is LooseMap's: every channel's id stem and display names
	// squashed (Squash), a key two channels share held as ambiguous.
	byLoose map[string]looseEntry
}

// looseEntry is one LooseMap key's channel, or ambiguous when more than one
// channel has it.
type looseEntry struct {
	m         Mapping
	ambiguous bool
}

// minLooseKey is the shortest squashed name LooseMap answers: two letters
// name too many channels to say which one is meant.
const minLooseKey = 3

// NewIndex indexes guides for AutoMap's rules: an id match first, then a
// display name equal under release.TitleNorm, guides taken in name order.
func NewIndex(guides map[string]Guide) *Index {
	names := make([]string, 0, len(guides))
	for n := range guides {
		names = append(names, n)
	}
	slices.Sort(names)
	ix := &Index{byID: map[string]Mapping{}, byNorm: map[string]Mapping{}, byLoose: map[string]looseEntry{}}
	for _, gn := range names {
		for _, c := range guides[gn].Channels {
			m := Mapping{Guide: gn, ChannelID: c.ID}
			if _, ok := ix.byID[c.ID]; !ok {
				ix.byID[c.ID] = m
			}
			for _, dn := range c.DisplayNames {
				n := release.TitleNorm(dn)
				if _, ok := ix.byNorm[n]; !ok && n != "" {
					ix.byNorm[n] = m
				}
				ix.addLoose(Squash(dn), m)
			}
			ix.addLoose(Squash(idStem(c.ID)), m)
		}
	}
	return ix
}

func (ix *Index) addLoose(k string, m Mapping) {
	if len(k) < minLooseKey {
		return
	}
	e, ok := ix.byLoose[k]
	switch {
	case !ok:
		ix.byLoose[k] = looseEntry{m: m}
	case e.m.ChannelID != m.ChannelID:
		ix.byLoose[k] = looseEntry{ambiguous: true}
	}
}

// LooseMap finds the one guide channel whose id stem or a display name
// equals name with case, spaces and punctuation dropped (Squash): the
// lineup's cleaned name "FILMRISE ACTION" is iptv-epg.org's
// FilmRiseAction.us, an id named "<channel>.<country or source>" as most
// XMLTV guides name theirs (owner, 2026-12-13: argon-tv's playlist carries no
// tvg-id since its reorganisation). A name two channels share (Survivor.pluto
// and Survivor.paramount+) finds none: which one a provider restreams cannot
// be told from the name.
func (ix *Index) LooseMap(name string) (Mapping, bool) {
	e, ok := ix.byLoose[Squash(name)]
	if !ok || e.ambiguous {
		return Mapping{}, false
	}
	return e.m, true
}

// Squash is s lower-cased with everything but letters and digits dropped,
// "&" read as "and": "Crime & Justice" and "CRIME AND JUSTICE" are both
// "crimeandjustice".
func Squash(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ReplaceAll(s, "&", "and") {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// idStem is a guide channel id without its last dot's suffix:
// "FilmRiseAction.us" is "FilmRiseAction", an id with no dot itself.
func idStem(id string) string {
	if i := strings.LastIndexByte(id, '.'); i > 0 {
		return id[:i]
	}
	return id
}

// AutoMap is the package AutoMap over the indexed guides.
func (ix *Index) AutoMap(tvgID, name string) (Mapping, bool) {
	if tvgID != "" {
		if m, ok := ix.byID[tvgID]; ok {
			return m, true
		}
	}
	if n := release.TitleNorm(name); n != "" {
		if m, ok := ix.byNorm[n]; ok {
			return m, true
		}
	}
	return Mapping{}, false
}

// AutoMap finds a guide channel for a playlist entry: first a channel whose
// id is the entry's tvg-id, then one with a display name equal to the
// entry's name under release.TitleNorm. Guides are searched in name order,
// so the answer is stable.
func AutoMap(tvgID, name string, guides map[string]Guide) (Mapping, bool) {
	return NewIndex(guides).AutoMap(tvgID, name)
}
