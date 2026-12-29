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

package datatest

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
)

// The recommended world RecommendedWorld writes.
const (
	// WorldAccount is Alice's plex.tv account id: a number a page must
	// never show.
	WorldAccount = int64(424242)
	// WorldTop is her Top picks collection's name, WorldNext the collection
	// made for its Up next row and WorldPlain one nobody recommends.
	WorldTop   = "top-picks"
	WorldNext  = "top-picks-next"
	WorldPlain = "plain"
	// WorldUID is Top picks' UID, the key of her rows in her memory.
	WorldUID = "uid-top"
)

// RecommendedWorld is the recommender's records of one person, Alice, made
// by the recommender's own producers -- signals.Build for what she watched,
// memory.Store for the pool, the note, the rows and the journal,
// wants.Store for the titles the server lacks, and the catalog as the
// catalog pass marshals it -- and the PlexCollections they are for. It
// answers the buckets and the objects a fake client holds.
//
// She rated Heat 9, played Alien twice and marked Drive as watched. Top
// picks holds Collateral (leaning on Heat, her pool "neo-noir" and a note),
// Up next holds Se7en (leaning on a pool with no name), Something different
// holds Sicario. Twelve titles the server lacks score 8.0 or more for her,
// one less.
func RecommendedWorld(t testing.TB, now time.Time) (*dataserver.Recommend, []client.Object) {
	t.Helper()
	ctx := context.Background()
	b := RecommendBuckets(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	titles := map[int64]recommend.Title{
		603: {Title: "Heat", Year: 1995}, 348: {Title: "Alien", Year: 1979}, 64690: {Title: "Drive", Year: 2011},
		1573: {Title: "Collateral", Year: 2004}, 807: {Title: "Se7en", Year: 1995}, 273481: {Title: "Sicario", Year: 2015},
		78: {Title: "Blade Runner", Year: 1982},
	}
	for n, ti := range titles {
		ti.ID, ti.Kind, ti.TmdbID, ti.OnServer = recommend.TitleID(recommend.KindMovie, n), recommend.KindMovie, n, true
		v, err := json.Marshal(ti)
		must(err)
		_, err = b.Catalog.Put(ctx, recommend.CatalogKey(ti.Kind, n), v)
		must(err)
	}
	id := func(n int64) string { return recommend.TitleID(recommend.KindMovie, n) }

	item := func(n int64) signals.Item {
		return signals.Item{Kind: recommend.KindMovie, Name: titles[n].Title, TmdbID: n, Title: titles[n].Title, Year: titles[n].Year}
	}
	rec := signals.Build(signals.Record{Account: WorldAccount, Username: "alice", Owner: true, Managed: true}, signals.Input{
		Items: map[string]signals.Item{id(603): item(603), id(348): item(348), id(64690): item(64690)},
		Plays: []signals.Play{
			{ID: id(603), At: now.Add(-60 * 24 * time.Hour)},
			{ID: id(348), At: now.Add(-50 * 24 * time.Hour)},
			{ID: id(348), At: now.Add(-20 * 24 * time.Hour)},
			{ID: id(64690), At: now.Add(-10 * 24 * time.Hour), Marked: true},
		},
		Standings: []signals.Standing{{ID: id(603), Rated: true, Rating: 9, RatedAt: now.Add(-59 * 24 * time.Hour), Count: 1}},
	}, now)
	v, err := json.Marshal(rec)
	must(err)
	_, err = b.Signals.Put(ctx, signals.Key(WorldAccount), v)
	must(err)

	_, err = (memory.Store{KV: b.Memory}).Update(ctx, WorldAccount, func(r *memory.Record) error {
		r.Pools = []memory.Pool{
			{ID: "p1", Section: "Movies", Kind: recommend.KindMovie, Members: []string{id(603), id(78)}, Name: "neo-noir"},
			{ID: "p2", Section: "Movies", Kind: recommend.KindMovie, Members: []string{id(348), id(64690), id(603)}},
		}
		note := r.AddNote(memory.Note{Text: "prefers slow burns", Strength: memory.Firm, Hits: 3, Pool: "p1"}, now)
		added := now.Add(-3 * 24 * time.Hour)
		r.SetRow(WorldUID, "top", []memory.Pick{{
			ID: id(1573), Reason: "A night-time Los Angeles thriller in Heat's mould.",
			Basis: []string{id(603), "p1", fmt.Sprintf("n%d", note.N)}, AddedAt: added,
		}})
		r.SetRow(WorldUID, "next", []memory.Pick{{ID: id(807), Reason: "The detectives' next case.", Basis: []string{"p2"}, AddedAt: added}})
		r.SetRow(WorldUID, "far", []memory.Pick{{
			ID: id(273481), Reason: "Dread, but on a border.", AddedAt: added,
			Shares: "the slow build of dread", Differs: "a woman at its centre, and a desert",
		}})
		r.AddTurn(memory.Turn{
			At: now.Add(-4 * 24 * time.Hour), Kind: "update", Collection: WorldTop,
			// The journal's lines as the harness writes them.
			Changed: []string{"+" + id(1573) + " via window", "+" + id(807) + " on next via rows", "-" + id(64690)}, Seconds: 12.5, Tokens: 3400,
		})
		return nil
	})
	must(err)

	picks := recommend.Picks{
		Collection: WorldUID, BuiltAt: now, Account: WorldAccount,
		Rows: []recommend.Row{{Kind: recommend.RowNext, Key: "next", Title: "Up next"}},
		Far:  &recommend.Row{Kind: recommend.RowFar, Key: "far", Title: "Something different"},
	}
	v, err = json.Marshal(picks)
	must(err)
	_, err = b.Picks.Put(ctx, WorldUID, v)
	must(err)

	var ws []wants.Want
	for i := range 12 {
		ws = append(ws, wants.Want{
			ID: recommend.TitleID(recommend.KindMovie, int64(9000+i)), Kind: recommend.KindMovie, TmdbID: int64(9000 + i),
			Title: fmt.Sprintf("Wanted %02d", i), Year: 2020, Score: 9.5 - float64(i)*0.1, Confidence: 0.9, Nearest: []string{id(603), id(348)}, At: now,
		})
	}
	ws = append(ws, wants.Want{ID: "m9999", Kind: recommend.KindMovie, TmdbID: 9999, Title: "Below the bar", Score: 7.5, Confidence: 0.9, At: now})
	_, _, err = (wants.Store{KV: b.Wants}).Replace(ctx, WorldAccount, func(*wants.Record) wants.Record {
		return wants.Record{Username: "alice", UpdatedAt: now, TasteVersion: wants.Version, Wants: ws}
	})
	must(err)

	meta := func(name, uid string, labels map[string]string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Namespace: WorldNamespace, Name: name, UID: types.UID(uid), Generation: 1, Labels: labels}
	}
	top := &catalogv1.PlexCollection{ObjectMeta: meta(WorldTop, WorldUID, nil), Spec: catalogv1.PlexCollectionSpec{
		Library: "Movies", Title: "Top picks", ItemType: catalogv1.PlexItemMovie,
		Recommended: &catalogv1.PlexRecommended{Users: []string{"alice"}, Rows: 3},
	}, Status: catalogv1.PlexCollectionStatus{Recommended: &catalogv1.PlexRecommendedStatus{Rows: []catalogv1.PlexRecommendedRow{
		{Kind: "next", Key: "next", Title: "Up next (alice)", Collection: WorldNext, Titles: 4},
		{Kind: "far", Key: "far", Title: "Something different (alice)", Collection: WorldTop + "-far", Titles: 4},
	}}}}
	next := &catalogv1.PlexCollection{
		ObjectMeta: meta(WorldNext, "uid-next", map[string]string{"clustarr.io/recommend-family": WorldUID}),
		Spec: catalogv1.PlexCollectionSpec{
			Library: "Movies", Title: "Up next (alice)", ItemType: catalogv1.PlexItemMovie,
			Labels:  []string{recommend.RowLabel(WorldAccount)},
			Members: &catalogv1.PlexMembers{Items: []catalogv1.PlexMember{{Kind: "Movie", Name: "Se7en"}}},
		},
	}
	plain := &catalogv1.PlexCollection{ObjectMeta: meta(WorldPlain, "uid-plain", nil), Spec: catalogv1.PlexCollectionSpec{
		Library: "Movies", Title: "Plain", ItemType: catalogv1.PlexItemMovie,
		Members: &catalogv1.PlexMembers{Items: []catalogv1.PlexMember{{Kind: "Movie", Name: "Heat"}}},
	}}
	return b, []client.Object{top, next, plain}
}

// WorldNamespace is the namespace RecommendedWorld's collections are in.
const WorldNamespace = "media"
