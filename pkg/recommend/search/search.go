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

// Package search finds a library's titles by a description typed in words
// (the library search design, 2026-12-31, section 4): by the words the
// description shares with a title's card, and by the nearness of its vector
// to the title's. Each finds what the other misses, and their orders are
// joined.
package search

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content/card"
)

// BM25's two numbers, the usual ones, and reciprocal rank fusion's.
const (
	saturation = 1.2
	byLength   = 0.75
	fusion     = 60
)

// Index is a library's titles as a description is compared with them. It does
// not change once made.
type Index struct {
	titles []recommend.Title
	// postings are, by word, the titles whose card has it.
	postings map[string][]posting
	// lengths are each card's words, and mean their mean.
	lengths []float64
	mean    float64
	// vectors are of length one; nil for a title with none.
	vectors [][]float32
}

type posting struct {
	at    int
	count float64
}

// New makes the index of titles. vectors are the titles' plots' (card.Plot),
// by position, nil for a title that has none: it is found by its words.
func New(titles []recommend.Title, vectors map[int][]float32) *Index {
	x := &Index{
		titles: titles, postings: map[string][]posting{},
		lengths: make([]float64, len(titles)), vectors: make([][]float32, len(titles)),
	}
	for i, t := range titles {
		counts := map[string]float64{}
		for _, w := range words(card.Text(t, card.First)) {
			counts[w]++
			x.lengths[i]++
		}
		for w, n := range counts {
			x.postings[w] = append(x.postings[w], posting{at: i, count: n})
		}
		x.mean += x.lengths[i] / float64(len(titles))
		x.vectors[i] = unit(vectors[i])
	}
	return x
}

// Find is the titles that answer the description, the best first, at most
// limit. vector is the description's, nil to go by words alone. A title that
// shares no word with it is found only by its vector, and with a vector there
// is always an answer: a nearness does not say that nothing is near.
func (x *Index) Find(description string, vector []float32, kind recommend.Kind, limit int) []recommend.Title {
	joined := map[int]float64{}
	add := func(scores map[int]float64) {
		order := make([]int, 0, len(scores))
		for i := range scores {
			if kind == "" || x.titles[i].Kind == kind {
				order = append(order, i)
			}
		}
		slices.SortFunc(order, func(a, b int) int { return cmp.Or(cmp.Compare(scores[b], scores[a]), cmp.Compare(a, b)) })
		for rank, i := range order {
			joined[i] += 1 / float64(fusion+rank)
		}
	}
	add(x.byWords(description))
	add(x.byVector(vector))
	order := make([]int, 0, len(joined))
	for i := range joined {
		order = append(order, i)
	}
	slices.SortFunc(order, func(a, b int) int { return cmp.Or(cmp.Compare(joined[b], joined[a]), cmp.Compare(a, b)) })
	out := make([]recommend.Title, 0, min(limit, len(order)))
	for _, i := range order[:min(limit, len(order))] {
		out = append(out, x.titles[i])
	}
	return out
}

// byWords is BM25 over the cards, of the titles that share a word.
func (x *Index) byWords(description string) map[int]float64 {
	scores := map[int]float64{}
	asked := words(description)
	slices.Sort(asked)
	for _, w := range slices.Compact(asked) {
		found := x.postings[w]
		rare := math.Log(1 + (float64(len(x.titles)-len(found))+.5)/(float64(len(found))+.5))
		for _, p := range found {
			scores[p.at] += rare * p.count * (saturation + 1) /
				(p.count + saturation*(1-byLength+byLength*x.lengths[p.at]/x.mean))
		}
	}
	return scores
}

// byVector is the cosine of every title that has a vector as long as this.
func (x *Index) byVector(vector []float32) map[int]float64 {
	scores := map[int]float64{}
	vector = unit(vector)
	if vector == nil {
		return scores
	}
	for i, v := range x.vectors {
		if len(v) != len(vector) {
			continue
		}
		sum := float32(0)
		for j := range v {
			sum += v[j] * vector[j]
		}
		scores[i] = float64(sum)
	}
	return scores
}

// unit is v at length one, nil for none.
func unit(v []float32) []float32 {
	sum := 0.0
	for _, n := range v {
		sum += float64(n) * float64(n)
	}
	if sum == 0 {
		return nil
	}
	out := make([]float32, len(v))
	for i, n := range v {
		out[i] = float32(float64(n) / math.Sqrt(sum))
	}
	return out
}

// common are the words that say nothing of what a title is.
var common = func() map[string]bool {
	out := map[string]bool{}
	for w := range strings.FieldsSeq("a an and are as at be by for from has have he her him his in into is it its of on or she that the " +
		"their them they to was who with after over out up down not does doesnt while when what why whose one two s") {
		out[w] = true
	}
	return out
}()

// Words is how many words of text the search goes by.
func Words(text string) int { return len(words(text)) }

// words are text's, small, without accents, the common ones left out and an
// English ending cut, so that "erased" and "erasing" are one word.
func words(text string) []string {
	text = strings.Map(func(r rune) rune {
		switch {
		case r == '\'' || r == '\u2019' || unicode.Is(unicode.Mn, r):
			return -1
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mc, r):
			return unicode.ToLower(r)
		}
		return ' '
	}, norm.NFKD.String(text))
	var out []string
	for w := range strings.FieldsSeq(text) {
		if !common[w] {
			out = append(out, stem(w))
		}
	}
	return out
}

func stem(w string) string {
	for _, end := range []string{"ing", "ies", "ed", "es", "s"} {
		if s, ok := strings.CutSuffix(w, end); ok && len(s) >= 3 {
			return s
		}
	}
	return w
}
