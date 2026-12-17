/*
Copyright (C) 2026 The Clustarr Authors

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

package controller_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// Two people's rows are titled alike: each has an "Up next", and a panel
// for a film both liked. cluster-plex keeps one PlexCollection of a title
// in a library and item type, compared without case, and the younger of
// two changes nothing in Plex: so each row's title says whose it is.
func TestTwoPeoplesRowsOfOneTitleAreTwoCollectionsToClusterPlex(t *testing.T) {
	theirs := recommended("fridays", "u-fridays", "")
	theirs.Spec.Title = "Fridays"
	theirs.Spec.Recommended.Rows, theirs.Spec.Recommended.Limit = 6, 12
	theirs.Spec.Recommended.Users = []string{"friend"}
	r := childrenNew(t, 6, 0, append(people(), theirs)...)

	// Who each of them is reaches the keeper as it does in the manager:
	// the feed's record of them.
	plex := newTables(t)
	feed := &controller.Feed{Plex: plex.client(), Reader: r.client, Namespace: ns, Signals: r.keeper.Signals, Clock: r.clock.Now}
	film := childrenLibrary(1)[0].(*catalogv1.Movie)
	guid := "plex://movie/" + film.Status.Metadata.ExternalIDs["plex"]
	plex.play(plexOwner, guid, at(5))
	plex.play(friend, guid, at(5))
	require.NoError(t, feed.Once(t.Context()))

	// The same rows for both: every title of one family meets its twin.
	rs := childrenRows(t, 6)
	r.answerRows(t, owner, rs)
	_, err := recommend.UpdatePicks(t.Context(), r.keeper.Picks, "u-fridays", func(p *recommend.Picks) error {
		p.BuiltAt, p.Model, p.Account, p.Rows = now, "m", friend, rs
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, r.keeper.Once(t.Context()))

	var all catalogv1.PlexCollectionList
	require.NoError(t, r.client.List(t.Context(), &all, client.InNamespace(ns)))
	held := map[string]string{}
	families := map[string][]catalogv1.PlexCollection{}
	for _, pc := range all.Items {
		key := strings.ToLower(pc.Spec.Library + "\x00" + string(pc.Spec.ItemType) + "\x00" + pc.Spec.Title)
		require.Empty(t, held[key], "%s and %s are one collection to cluster-plex: %q", pc.Name, held[key], pc.Spec.Title)
		held[key] = pc.Name
		if f := pc.Labels[controller.LabelFamily]; f != "" {
			families[f] = append(families[f], pc)
		}
	}
	for family, who := range map[string]string{"u-weeknight": "owner", "u-fridays": "friend"} {
		require.Len(t, families[family], len(rs), family)
		titles := map[string]bool{}
		for _, kid := range families[family] {
			titles[kid.Spec.Title] = true
		}
		for _, row := range rs {
			assert.True(t, titles[row.Title+" ("+who+")"], "%s: the row %q says whose it is: %v", family, row.Title, titles)
		}
	}

	// The status names each row as Plex does.
	var mine catalogv1.PlexCollection
	require.NoError(t, r.client.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: "fridays"}, &mine))
	require.NotNil(t, mine.Status.Recommended)
	require.Len(t, mine.Status.Recommended.Rows, len(rs))
	for i, st := range mine.Status.Recommended.Rows {
		assert.Equal(t, rs[i].Title+" (friend)", st.Title)
	}
}
