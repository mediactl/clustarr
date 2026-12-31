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

package content

import (
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/likeness"
)

// FactsName is the name of the facts encoder.
const FactsName = "facts"

// Facts is the encoder that reads the catalog's facts: pkg/recommend/likeness.
type Facts struct {
	ix  *likeness.Index
	ids []string
}

var _ Encoder = (*Facts)(nil)

// NewFacts measures the titles of a model of kind whose TMDB ids, in model
// order, are ids. catalog is everything likeness reads its scale and its term
// weights from: pass the whole catalog, as profile.Build does, so the table
// is measured on the scale the rest of the recommender uses. A position the
// catalog lacks measures 0 to everything.
func NewFacts(kind recommend.Kind, ids []int32, catalog []recommend.Title) *Facts {
	f := &Facts{ix: likeness.New(catalog), ids: make([]string, len(ids))}
	for i, id := range ids {
		f.ids[i] = recommend.TitleID(kind, int64(id))
	}
	return f
}

// Name is FactsName.
func (f *Facts) Name() string { return FactsName }

// Measure is the likeness of the two titles, 0 to 1.
func (f *Facts) Measure(i, j int) float32 { return float32(f.ix.Likeness(f.ids[i], f.ids[j])) }
