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

package profile

import (
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/score"
	"github.com/mediactl/clustarr/pkg/recommend/topics"
)

// Of a person's declared profile only the likes, the avoids and the birth
// year are read here; sex, region, politics and notes are for the model's
// prompt and move no score, window or want. Nothing of the profile is
// logged.

// Reasoned says a title has a reason in the person: their record moves its
// score up (affinity above nothing), or it matches one of their declared
// likes (the personal collections design, 2026-12-30, §4.1).
func (p *Profile) Reasoned(id string) bool {
	if p.Score(id).Affinity > 0 {
		return true
	}
	t, ok := p.title(id)
	return ok && p.likes(t)
}

// likes says one of the person's likes matches the title's genres and
// keywords.
func (p *Profile) likes(t recommend.Title) bool {
	pr := p.rec.Profile
	return pr != nil && len(topics.Matching(pr.Likes, t.Genres, t.Keywords)) > 0
}

// Avoided says one of the person's avoids matches the title's genres and
// keywords: it is on no row and no wants list.
func (p *Profile) Avoided(t recommend.Title) bool {
	pr := p.rec.Profile
	return pr != nil && len(topics.Matching(pr.Avoids, t.Genres, t.Keywords)) > 0
}

// youth says the title came out when the person was eight to twenty-five.
func (p *Profile) youth(t recommend.Title) bool {
	pr := p.rec.Profile
	if pr == nil || pr.BirthYear <= 0 || t.Year <= 0 {
		return false
	}
	age := t.Year - pr.BirthYear
	return age >= score.YouthFrom && age <= score.YouthTo
}
