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

// Package topics compares what people declare they like or avoid with
// titles and collections (the personal collections design, §4.3, §4.5).
package topics

import (
	"strings"
	"unicode"
)

// LabelPrefix starts every topic label; Plex keeps a label's first letter
// a capital, so it is written with one.
const LabelPrefix = "Clustarr-topic-"

// Slug is a topic's comparable form: strings.ToLower, then only the runes
// for which unicode.IsLetter or unicode.IsDigit is true.
func Slug(topic string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(topic) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Label is the Plex label a collection of topic carries: LabelPrefix +
// Slug(topic); "" when the slug is empty.
func Label(topic string) string {
	s := Slug(topic)
	if s == "" {
		return ""
	}
	return LabelPrefix + s
}

// IsLabel says label is one Label made: LabelPrefix without regard to case,
// and something after it.
func IsLabel(label string) bool {
	n := len(LabelPrefix)
	return len(label) > n && strings.EqualFold(label[:n], LabelPrefix)
}

// table maps a topic's slug to the slugs of the TMDB genres and keywords
// that mean it.
var table = map[string][]string{
	"scifi":       {"sciencefiction", "scififantasy"},
	"lgbtq":       {"lgbt", "gay", "lesbian", "queer", "transgender", "bisexual", "gaytheme"},
	"lgbt":        {"lgbt", "gay", "lesbian", "queer", "transgender", "bisexual", "gaytheme"},
	"queer":       {"lgbt", "gay", "lesbian", "queer", "transgender", "bisexual", "gaytheme"},
	"superheroes": {"superhero", "basedoncomic"},
	"superhero":   {"superhero", "basedoncomic"},
	"christmas":   {"christmas", "holiday"},
	"holiday":     {"christmas", "holiday"},
	"holidays":    {"christmas", "holiday"},
	"cartoons":    {"animation"},
	"cartoon":     {"animation"},
	"kids":        {"family", "kids"},
	"standup":     {"standupcomedy"},
	"fantasy":     {"scififantasy"},
	"romcom":      {"romance", "romanticcomedy"},
	"docs":        {"documentary"},
	"scarymovies": {"horror"},
	"spacetravel": {"space", "spaceopera"},
	"apocalyptic": {"postapocalyptic", "dystopia"},
	"dystopian":   {"dystopia"},
	"heist":       {"heist", "robbery"},
	"martialarts": {"martialarts", "kungfu"},
	"worldwar2":   {"worldwarii", "wwii"},
	"ww2":         {"worldwarii", "wwii"},
	"anime":       {"anime", "animation"},
	"musicals":    {"musical", "music"},
	"sports":      {"sport", "sports"},
	"zombies":     {"zombie"},
	"vampires":    {"vampire"},
	"aliens":      {"alien", "aliens"},
	"timetravel":  {"timetravel"},
	"spy":         {"spy", "espionage"},
	"spies":       {"spy", "espionage"},
	"courtroom":   {"courtroom", "lawyer"},
}

// Match says topic matches a title of genres and keywords, when:
// (a) its slug is the slug of a genre or a keyword; or
// (b) its slug less one trailing "s" is ("westerns" -> "western"); or
// (c) it has two or more words and every one is a word of one keyword; or
// (d) the built-in table maps its slug to a genre or keyword slug the
// title holds. An empty slug matches nothing.
func Match(topic string, genres, keywords []string) bool {
	slug := Slug(topic)
	if slug == "" {
		return false
	}
	held := make(map[string]bool, len(genres)+len(keywords))
	for _, g := range genres {
		held[Slug(g)] = true
	}
	for _, k := range keywords {
		held[Slug(k)] = true
	}
	delete(held, "")
	if held[slug] {
		return true
	}
	// A slug of three runes or fewer is not cut: "bus" is not "bu".
	if r := []rune(slug); len(r) > 3 && r[len(r)-1] == 's' && held[string(r[:len(r)-1])] {
		return true
	}
	if words := fields(topic); len(words) >= 2 {
		for _, k := range keywords {
			if hasAll(fields(k), words) {
				return true
			}
		}
	}
	for _, s := range table[slug] {
		if held[s] {
			return true
		}
	}
	return false
}

// Matching are the topics of list that match the title, in list's order.
func Matching(list, genres, keywords []string) []string {
	var out []string
	for _, t := range list {
		if Match(t, genres, keywords) {
			out = append(out, t)
		}
	}
	return out
}

// fields are the lower-cased runs of letters and digits of s.
func fields(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

func hasAll(have, want []string) bool {
	set := make(map[string]bool, len(have))
	for _, w := range have {
		set[w] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}
