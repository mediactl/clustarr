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

package actions

import (
	"slices"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

// AllSeasonsMonitored is series' spec.seasons with every season but the
// specials monitored (owner, 2026-10-27: a monitored series monitors all of
// its seasons, specials excluded): every season status.seasons or
// spec.seasons names, the specials' own entry kept as it is and none added
// for them. The Series controller applies each changed season to its
// episodes once (series.SeasonCascade), as it does a season toggle. The
// monitor toggle's own use of the rule is the data service's
// (clustarr.v1.ItemService.SetItemMonitored); this copy is the Edit
// dialog's, until [EditItem] is asked of the service too.
func AllSeasonsMonitored(series *catalogv1alpha1.Series) []catalogv1alpha1.SeasonSpec {
	byNumber := map[int32]catalogv1alpha1.SeasonSpec{}
	for _, s := range series.Spec.Seasons {
		byNumber[s.Number] = s
	}
	for _, s := range series.Status.Seasons {
		if _, ok := byNumber[s.Number]; !ok && s.Number != 0 {
			byNumber[s.Number] = catalogv1alpha1.SeasonSpec{Number: s.Number}
		}
	}
	out := make([]catalogv1alpha1.SeasonSpec, 0, len(byNumber))
	for n, s := range byNumber {
		if n != 0 {
			s.Monitored = new(true)
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b catalogv1alpha1.SeasonSpec) int { return int(a.Number - b.Number) })
	return out
}
