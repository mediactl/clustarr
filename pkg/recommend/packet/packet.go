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

// Package packet is the one thing the language model is given about a
// person's list, and what becomes of its reply (ADR-0034; the recommendation
// engine design, section 8). Build makes the packet from the head of the
// list, Parse reads the reply under Schema, and Apply moves the titles: the
// engine moves them, not the model, so no reply moves a title past MaxMove
// places or names one the packet lacks. The answer is kept by title id beside
// the list (Answer). The package asks no model and reads no clock.
//
// A packet names nobody: no account, no username, no id of any provider and no
// time.
package packet

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content/card"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

// Version is the packet's layout.
const Version = "recommend.packet/v1"

// The task's limits.
const (
	// Head is how many of the list's titles the packet holds and an answer
	// is applied to.
	Head        = 25
	Choose      = 20
	MaxMove     = 8
	MaxDrop     = 5
	ReasonChars = 140
)

// The budget (section 8): a packet over Budget bytes is cut until it fits,
// never under MinCandidates titles.
const (
	Budget        = 8000
	MinCandidates = 15
)

// The longest each of a packet's strings is, in bytes, however long the
// record; and how much of a declared profile it holds.
const (
	maxTitle  = 80
	maxName   = 40
	maxLabel  = 40
	maxTopic  = 40
	maxWord   = 80
	maxTopics = 16
	maxNotes  = 600
)

// Where a candidate's place comes from, and how sure the engine is of it.
const (
	FromCrowd = "crowd"
	FromCold  = "cold"

	High = "high"
	Some = "some"
	Low  = "low"
)

// Packet is the request: its JSON is what the model is shown.
type Packet struct {
	Packet     string         `json:"packet"`
	Library    string         `json:"library"`
	Kind       recommend.Kind `json:"kind"`
	Task       Task           `json:"task"`
	Person     Person         `json:"person"`
	Candidates []Candidate    `json:"candidates"`
}

// Task is what the model is asked to keep to.
type Task struct {
	Choose      int `json:"choose"`
	MaxMove     int `json:"maxMove"`
	MaxDrop     int `json:"maxDrop"`
	ReasonChars int `json:"reasonChars"`
}

// Person is what the packet says of the person, who is not named.
type Person struct {
	History History  `json:"history"`
	Profile *Profile `json:"profile,omitempty"`
	Leans   []string `json:"leans,omitempty"`
	Recent  []Recent `json:"recent,omitempty"`
}

// History counts the person's titles of the library.
type History struct {
	Positive int `json:"positive"`
	Rated    int `json:"rated"`
	Negative int `json:"negative"`
}

// Profile is what they declared about themselves.
type Profile struct {
	BirthYear int32    `json:"birthYear,omitempty"`
	Sex       string   `json:"sex,omitempty"`
	Region    string   `json:"region,omitempty"`
	Politics  string   `json:"politics,omitempty"`
	Likes     []string `json:"likes,omitempty"`
	Avoids    []string `json:"avoids,omitempty"`
	Notes     string   `json:"notes,omitempty"`
}

// Recent is a title they touched and what happened.
type Recent struct {
	Title  string `json:"title"`
	Year   int32  `json:"year,omitempty"`
	Signal string `json:"signal"`
}

// Candidate is one title of the head. N is its place in the list, 1 to Head,
// and the only name the reply may use.
type Candidate struct {
	N          int      `json:"n"`
	Title      string   `json:"title"`
	Year       int32    `json:"year,omitempty"`
	From       string   `json:"from"`
	Confidence string   `json:"confidence"`
	Because    []string `json:"because,omitempty"`
	Genres     []string `json:"genres,omitempty"`
	Labels     []string `json:"labels,omitempty"`
	By         []string `json:"by,omitempty"`

	// id is the title's TitleID, which the packet does not carry.
	id string
}

// Candidate is the packet's candidate of the title id.
func (p Packet) Candidate(id string) (Candidate, bool) {
	i := slices.IndexFunc(p.Candidates, func(c Candidate) bool { return c.id == id })
	if i < 0 {
		return Candidate{}, false
	}
	return p.Candidates[i], true
}

// Input is everything a packet is made from.
type Input struct {
	// List is the person's list, whose first Head entries are the candidates.
	List list.Record
	// Signals is their record.
	Signals signals.Record
	// Title is the catalog's title by id; Library the library's titles, which
	// say how rare a keyword is.
	Title   func(id string) (recommend.Title, bool)
	Library []recommend.Title
}

// Build makes the packet and cuts it to the budget. The same input gives the
// same bytes.
func Build(in Input) Packet {
	p := Packet{
		Packet: Version, Library: in.List.Library, Kind: in.List.Kind,
		Task: Task{Choose: Choose, MaxMove: MaxMove, MaxDrop: MaxDrop, ReasonChars: ReasonChars},
		Person: Person{
			History: History{Positive: in.List.History.Positive, Negative: in.List.History.Negative},
			Profile: profileOf(in.Signals.Profile),
		},
	}
	rarest := card.Rarest(in.Library)
	for i, e := range in.List.Entries[:min(len(in.List.Entries), Head)] {
		t, ok := in.Title(e.ID)
		if !ok {
			continue
		}
		c := Candidate{
			N: i + 1, id: e.ID, Title: clip(t.Title, maxTitle), Year: t.Year, From: FromCold,
			Confidence: confidence(e.Confidence),
			Genres:     clipped(t.Genres, 3, maxName), By: clipped(t.Directors, 2, maxName),
			Labels: clipped(rarest(t.Keywords), 5, maxLabel),
		}
		// The crowd's rows place a title that has one, for a person who has a
		// positive with one (section 5.4).
		if e.Support > 0 && in.List.History.WithRow > 0 {
			c.From = FromCrowd
		}
		for _, b := range e.Because {
			if bt, ok := in.Title(b.ID); ok && len(c.Because) < 3 {
				c.Because = append(c.Because, clip(bt.Title, maxTitle))
			}
		}
		p.Candidates = append(p.Candidates, c)
	}
	p.Person.History.Rated, p.Person.Leans, p.Person.Recent = personOf(in)
	cut(&p)
	return p
}

// cut brings the packet under Budget, in the design's order: recent to four,
// labels to three, by dropped, because to two, leans to four, then candidates
// from the last, never under MinCandidates. A packet still over it, which a
// long declared profile or very long names can make, then loses the notes,
// all but four likes and avoids, and all but one of each title's because,
// genres and labels.
func cut(p *Packet) {
	each := func(fn func(c *Candidate)) {
		for i := range p.Candidates {
			fn(&p.Candidates[i])
		}
	}
	steps := []func(){
		func() { p.Person.Recent = head(p.Person.Recent, 4) },
		func() { each(func(c *Candidate) { c.Labels = head(c.Labels, 3) }) },
		func() { each(func(c *Candidate) { c.By = nil }) },
		func() { each(func(c *Candidate) { c.Because = head(c.Because, 2) }) },
		func() { p.Person.Leans = head(p.Person.Leans, 4) },
		func() {
			for len(p.Candidates) > MinCandidates && len(p.Bytes()) > Budget {
				p.Candidates = p.Candidates[:len(p.Candidates)-1]
			}
		},
		func() {
			if pr := p.Person.Profile; pr != nil {
				pr.Notes = ""
			}
		},
		func() {
			if pr := p.Person.Profile; pr != nil {
				pr.Likes, pr.Avoids = head(pr.Likes, 4), head(pr.Avoids, 4)
			}
		},
		func() {
			each(func(c *Candidate) {
				c.Because, c.Genres, c.Labels = head(c.Because, 1), head(c.Genres, 1), head(c.Labels, 1)
			})
		},
	}
	for _, step := range steps {
		if len(p.Bytes()) <= Budget {
			return
		}
		step()
	}
}

// Bytes is the packet's JSON, the same for the same packet.
func (p Packet) Bytes() []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	// Strings, numbers and slices of them: encoding cannot fail.
	_ = e.Encode(p)
	return bytes.TrimRight(b.Bytes(), "\n")
}

// Digest is the SHA-256 of Bytes, in hex: a turn is due when it differs from
// the one the last answer was to.
func (p Packet) Digest() string {
	sum := sha256.Sum256(p.Bytes())
	return hex.EncodeToString(sum[:])
}

// Template is the reason of a pick the model wrote none for, from the titles
// of the person's that carry its score.
func Template(because []string) string {
	if len(because) == 0 || because[0] == "" {
		return ""
	}
	return "Like " + because[0]
}

func confidence(v float64) string {
	switch {
	case v >= 0.7:
		return High
	case v >= 0.4:
		return Some
	}
	return Low
}

// profileOf is the declared profile held to the packet's bounds; nil for one
// that states nothing.
func profileOf(p *recommend.PersonProfile) *Profile {
	if p.Empty() {
		return nil
	}
	return &Profile{
		BirthYear: p.BirthYear, Sex: clip(p.Sex, maxWord), Region: clip(p.Region, maxWord),
		Politics: clip(p.Politics, maxWord), Notes: clip(p.Notes, maxNotes),
		Likes: clipped(p.Likes, maxTopics, maxTopic), Avoids: clipped(p.Avoids, maxTopics, maxTopic),
	}
}

// personOf is how many of the person's titles of the library they rated, what
// they lean to and their last eight touches. It reads their record in its
// order, the latest touched first, and no time.
func personOf(in Input) (rated int, leans []string, recent []Recent) {
	weights := map[string]int{}
	for _, e := range in.Signals.Entries {
		t, ok := in.Title(e.ID)
		if !ok || t.Kind != in.List.Kind || t.Section != in.List.Library {
			continue
		}
		if e.Rated {
			rated++
		}
		if e.Touched() && len(recent) < 8 {
			recent = append(recent, Recent{Title: clip(t.Title, maxTitle), Year: t.Year, Signal: signal(e)})
		}
		weight := lean(e)
		if weight == 0 {
			continue
		}
		for _, g := range clipped(t.Genres, 3, maxName) {
			weights[strings.ToLower(g)] += weight
		}
		for _, k := range card.First(t.Keywords) {
			weights[clip(strings.ToLower(k), maxLabel)] += weight
		}
		by := "films by "
		if t.Kind == recommend.KindSeries {
			by = "series by "
		}
		for _, d := range clipped(t.Directors, 2, maxName) {
			weights[by+d] += weight
		}
	}
	// One title alone is no leaning.
	for w, n := range weights {
		if n >= 2 {
			leans = append(leans, w)
		}
	}
	slices.SortFunc(leans, func(a, b string) int {
		return cmp.Or(cmp.Compare(weights[b], weights[a]), cmp.Compare(a, b))
	})
	return rated, head(leans, 8), recent
}

// lean is how much a title speaks for what they like: a high rating twice, a
// title finished, marked or wanted and not rated once.
func lean(e signals.Entry) int {
	switch {
	case e.Rated:
		if e.Rating >= 7 {
			return 2
		}
		return 0
	case e.Progress == 0 && (e.Plays > 0 || e.Marked || e.Wanted || e.Episodes > 0):
		return 1
	}
	return 0
}

// signal is what happened with a touched title, in words.
func signal(e signals.Entry) string {
	switch {
	case e.Rated:
		return fmt.Sprintf("rated %d of 10", e.Rating)
	case e.Progress > 0:
		return "stopped"
	case e.Marked:
		return "marked watched"
	case e.Episodes > 0:
		return fmt.Sprintf("watched %d episodes", e.Episodes)
	}
	return "finished"
}

// clip is s on one line, at most limit bytes, cut between runes.
func clip(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return strings.TrimSpace(s[:limit])
}

// clipped is the first n of names that say something, each clipped.
func clipped(names []string, n, limit int) []string {
	var out []string
	for _, name := range names {
		if len(out) == n {
			break
		}
		if name = clip(name, limit); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func head[T any](s []T, n int) []T { return s[:min(len(s), n)] }
