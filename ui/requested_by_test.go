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

package ui_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// A film or a show that a list of a Plex Home's members added says, in its
// page's Information, whose watchlists hold it (spec.source.requestedBy);
// one that no such list added has no such row.
func TestAnItemAHomeListAddedSaysWhoAsked(t *testing.T) {
	asked := &commonv1.AddSource{ImportListRef: "home-watchlists", RequestedBy: []string{"Robin", "Sam"}}

	film := libMovie("default", "dune", "Dune", 2021, nil)
	body := detailPage(t, deleteServer(t, film), "/library/default/movie/dune")
	require.NotContains(t, body, `data-fact="requested-by"`)
	film.Spec.Source = &commonv1.AddSource{ImportListRef: "great-films"}
	body = detailPage(t, deleteServer(t, film), "/library/default/movie/dune")
	require.NotContains(t, body, `data-fact="requested-by"`, "a list that is nobody's names nobody")
	film.Spec.Source = asked
	fact := section(t, detailPage(t, deleteServer(t, film), "/library/default/movie/dune"), `data-fact="requested-by"`)
	require.Contains(t, fact, "Requested By")
	require.Contains(t, fact, "Robin, Sam")

	show := libSeries("default", "bluey", "Bluey", 2018, func(s *catalogv1.Series) { s.Spec.Source = asked })
	fact = section(t, detailPage(t, deleteServer(t, show), "/library/default/series/bluey"), `data-fact="requested-by"`)
	require.Contains(t, fact, "Robin, Sam")
}
