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

package views

import (
	"net/url"
	"strconv"
	"strings"
	"time"
)

// RecommendedPath is a person's recommendations (the recommendations
// design, 2026-12-16).
const RecommendedPath = "/recommended"

// Recommended is the page's facts.
type Recommended struct {
	// Admin pages sit in the app's shell and may add a title; a reader's
	// stand alone, as the account page does.
	Admin bool
	// Built is false until the person's first build.
	Built   bool
	BuiltAt time.Time
	// Model ranked them; empty when they are in score order.
	Model  string
	Movies []RecommendedTitle
	Series []RecommendedTitle
	// InLibrary are the titles the library holds that the person has not
	// watched, movies first: their "Recommended for" collections.
	InLibrary []RecommendedTitle
	Error     string
}

// RecommendedTitle is one card.
type RecommendedTitle struct {
	Key     string
	Kind    string
	Title   string
	Year    int32
	Reason  string
	Because []string
	// Poster is the provider's poster through /art/search, or "".
	Poster string
}

// label is the title with its year.
func (t RecommendedTitle) label() string {
	if t.Year > 0 {
		return t.Title + " (" + strconv.Itoa(int(t.Year)) + ")"
	}
	return t.Title
}

// addHref is the library's Add page, searching for the title.
func (t RecommendedTitle) addHref() string {
	tab := "movies"
	if t.Kind == "series" {
		tab = "tv"
	}
	q := t.Title
	if t.Year > 0 {
		q += " " + strconv.Itoa(int(t.Year))
	}
	return "/library/" + tab + "/add?" + url.Values{"q": {q}}.Encode()
}

// because is the sentence under a card: what the person watched that
// recommends it.
func (t RecommendedTitle) because() string {
	if len(t.Because) == 0 {
		return ""
	}
	return "Because you watched " + joinAnd(t.Because)
}

func joinAnd(s []string) string {
	switch len(s) {
	case 1:
		return s[0]
	case 2:
		return s[0] + " and " + s[1]
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

// footnote says when and how the list was made.
func (r Recommended) footnote() string {
	s := "Built " + r.BuiltAt.Local().Format("Jan 2, 15:04")
	if r.Model != "" {
		return s + ", ranked by " + r.Model + "."
	}
	return s + ", in order of how much of what you watched recommends each."
}
