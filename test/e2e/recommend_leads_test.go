//go:build e2e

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

package e2e

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear/lead"
	"github.com/mediactl/clustarr/pkg/recommend/train"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
	"github.com/mediactl/clustarr/test/fixtures/taste"
	"github.com/mediactl/clustarr/test/fixtures/tmdbstub"
)

// The recommendation engine's phase 4, section 1
// (docs/superpowers/specs/2026-12-31-recommendation-engine-phase4.md): a
// training writes a library's leads, the films the public likes that the
// library lacks, and they become a person's wants. Two tastes of the
// public's, one for each of two people: beside the first's films the public
// likes two good films, one rated too low and one with too few votes (both
// liked more than the good ones) and a faint one; beside the second's, eight
// good films.
func TestRecommendLeadsBecomeWants(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Minute)
	defer cancel()
	gated := enginePerson{Account: 7201, Name: "e2e-engine-gated"}
	capped := enginePerson{Account: 7202, Name: "e2e-engine-capped"}
	s := newEngineScenario(ctx, t, "e2e-recommend-leads", gated, capped)

	// ---- the library and the public ----
	orbit, valley := int64(tmdbstub.FamilyFirst), int64(tmdbstub.FamilyFirst+tmdbstub.FamilySize)
	// Not a family's first film: the provider lists others beside it.
	var first, second []int64
	for i := int64(1); i <= 6; i++ {
		if i <= 5 {
			first = append(first, orbit+i)
		}
		second = append(second, valley+i)
	}
	all := slices.Concat(first, second)
	rf := s.library(ctx, t, "e2e-rec-engine-leads", all)

	var many []int64
	mine := taste.Liked(1, first...)
	// The share of the taste's people who like each sets the crowd's order.
	mine = append(mine,
		taste.Film{TmdbID: tmdbstub.CrowdPoor, Share: 1},
		taste.Film{TmdbID: tmdbstub.CrowdUnvoted, Share: 0.85},
		taste.Film{TmdbID: tmdbstub.CrowdGood, Share: 0.65},
		taste.Film{TmdbID: tmdbstub.CrowdAlsoGood, Share: 0.45},
		taste.Film{TmdbID: tmdbstub.CrowdFaint, Share: 0.2})
	theirs := taste.Liked(1, second...)
	for i := range int64(tmdbstub.CrowdMany) {
		many = append(many, tmdbstub.CrowdManyFirst+i)
		theirs = append(theirs, taste.Film{TmdbID: tmdbstub.CrowdManyFirst + i, Share: 0.95 - 0.1*float64(i)})
	}
	gate := []int64{tmdbstub.CrowdPoor, tmdbstub.CrowdUnvoted, tmdbstub.CrowdGood, tmdbstub.CrowdAlsoGood, tmdbstub.CrowdFaint}
	lacked := slices.Concat(gate, many)
	s.films = append(s.films, lacked...)
	model, meta := s.crowdModel(ctx, t, all,
		taste.Group{People: 700, Films: mine}, taste.Group{People: 700, Films: theirs})

	// ---- the leads file beside the model ----
	info, body, err := s.store.Get(ctx, train.LeadsObject(engineLibrary))
	require.NoError(t, err)
	leads, err := lead.Load(body, 1<<24, model)
	require.NoError(t, body.Close())
	require.NoError(t, err, "the leads are not of the model they stand beside")
	assert.True(t, train.ParseMeta(info.Metadata).Built.Equal(meta.Built))
	var held []int64
	for i := range leads.Len() {
		held = append(held, int64(leads.ID(i)))
	}
	slices.Sort(held)
	require.Equal(t, lacked, held, "the leads are the rated films the library lacks, and no film of its own")

	// The documents the settle will look up, asked for now as it asks: so
	// that what is not wanted below was answered and turned down, not left
	// out for want of an answer.
	gateway := &media.BusGateway{Bus: s.bus}
	docs := map[int64]recommend.Title{}
	for _, id := range lacked {
		doc, err := gateway.Title(ctx, recommend.KindMovie, id)
		require.NoError(t, err, "the metadata agent does not answer %d", id)
		docs[id] = doc
	}
	require.Less(t, docs[tmdbstub.CrowdPoor].Rating, wants.MinCommunity)
	require.Less(t, docs[tmdbstub.CrowdUnvoted].Votes, int64(wants.MinVotes))
	require.Greater(t, docs[tmdbstub.CrowdUnvoted].Rating, 9.0)

	// ---- the people ----
	s.invite(ctx, t)
	s.liked(ctx, t, gated.Account, first...)
	s.liked(ctx, t, capped.Account, second[:5]...)
	s.waitSignals(ctx, t, gated.Account, first...)
	s.waitSignals(ctx, t, capped.Account, second[:5]...)

	store := wants.Store{KV: s.bus.KV(events.BucketRecommendWants)}
	crowdOf := func(r wants.Record) []int64 {
		var out []int64
		for _, w := range r.Wants {
			if w.Source == wants.SourceCrowd {
				out = append(out, w.TmdbID)
			}
		}
		slices.Sort(out)
		return out
	}
	// settleUntil publishes the person's settle, again every 30 s, until
	// their record says what done asks.
	settleUntil := func(account int64, what string, done func(wants.Record) bool) wants.Record {
		var rec wants.Record
		var asked time.Time
		waitFor(t, ctx, 4*time.Minute, what, func(ctx context.Context) (bool, error) {
			if time.Since(asked) >= 30*time.Second {
				asked = time.Now()
				s.settle(ctx, t, recommend.Settle{Account: account})
			}
			r, ok, err := store.Read(ctx, account)
			if err != nil || !ok {
				return false, nil //nolint:nilerr // keep polling
			}
			rec = r
			return done(r), nil
		}, func() string { return fmt.Sprintf("the wants of %d: %+v", account, rec) })
		return rec
	}

	// ---- the gates ----
	good := []int64{tmdbstub.CrowdGood, tmdbstub.CrowdAlsoGood}
	a := settleUntil(gated.Account, "both good leads are wanted", func(r wants.Record) bool {
		got := crowdOf(r)
		return slices.Contains(got, good[0]) && slices.Contains(got, good[1])
	})
	assert.Equal(t, good, crowdOf(a),
		"the crowd's wants: not the film rated %.1f, not the one with %d votes, not the faint one and none of the other taste's",
		docs[tmdbstub.CrowdPoor].Rating, docs[tmdbstub.CrowdUnvoted].Votes)
	for _, w := range a.Wants {
		assert.NotContains(t, []int64{tmdbstub.CrowdPoor, tmdbstub.CrowdUnvoted}, w.TmdbID, "%s is wanted by %s", w.Title, w.Source)
		assert.NotContains(t, all, w.TmdbID, "%s is wanted and the library holds it", w.Title)
		if w.Source != wants.SourceCrowd {
			continue
		}
		assert.Equal(t, tmdbstub.CrowdTitle(w.TmdbID), w.Title)
		assert.GreaterOrEqual(t, w.Score, wants.Floor)
		require.NotEmpty(t, w.Nearest, "%s names none of their films", w.Title)
		for _, n := range w.Nearest {
			_, id, ok := recommend.ParseTitleID(n)
			require.True(t, ok)
			assert.Contains(t, first, id, "%s is wanted because of a film they did not play", w.Title)
		}
	}

	// ---- the cap ----
	b := settleUntil(capped.Account, "five crowd wants", func(r wants.Record) bool { return len(crowdOf(r)) >= wants.MaxNewCrowd })
	five := crowdOf(b)
	require.Len(t, five, wants.MaxNewCrowd, "seven of the eight pass the gates and five may be new in a week")
	require.Len(t, b.CrowdNew, wants.MaxNewCrowd)
	for _, id := range five {
		assert.Contains(t, many, id)
	}
	// A further settle: one more film of theirs is liked, which the crowd
	// puts beside the same eight, so that the record is written again.
	s.liked(ctx, t, capped.Account, second[5])
	s.waitSignals(ctx, t, capped.Account, second[5])
	again := settleUntil(capped.Account, "the wants are written again from six films", func(r wants.Record) bool {
		return r.UpdatedAt.After(b.UpdatedAt)
	})
	assert.Equal(t, five, crowdOf(again), "a further settle put other films on the wants")
	assert.Len(t, again.CrowdNew, wants.MaxNewCrowd)

	// ---- what reads the record ----
	// An ImportList for each person adds their wants and nothing else. It
	// adds them unmonitored and only logs what leaves, so that nothing is
	// searched for or downloaded.
	unmonitored := false
	for _, person := range []struct {
		enginePerson
		rec wants.Record
	}{{gated, a}, {capped, again}} {
		var wanted []int64
		for _, w := range person.rec.Wants {
			if w.Kind == recommend.KindMovie {
				wanted = append(wanted, w.TmdbID)
			}
		}
		s.films = append(s.films, wanted...)
		il := &catalogv1alpha1.ImportList{
			ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-engine-wants"), Namespace: Namespace},
			Spec: catalogv1alpha1.ImportListSpec{
				Kinds:       []string{"movie"},
				Recommended: &catalogv1alpha1.RecommendedList{User: strings.ToUpper(person.Name), MinScore: 70},
				SyncLevel:   catalogv1alpha1.SyncLevelLogOnly,
				Defaults: catalogv1alpha1.ListDefaults{
					QualityProfileRef: QualityProfileName, RootFolderRef: rf.Name, Monitored: &unmonitored,
				},
			},
		}
		s.declare(ctx, t, il)
		synced := waitForImportListSynced(ctx, t, il)
		require.Empty(t, synced.Status.LastError)
		require.EqualValues(t, len(wanted), synced.Status.ItemCount, "%s's list holds their wants and nothing else", person.Name)
		require.EqualValues(t, len(wanted), synced.Status.AddedCount)
		for _, id := range wanted {
			m := findMovieByTmdbID(ctx, t, id)
			require.NotNil(t, m, "no Movie for the want %d", id)
			require.NotNil(t, m.Spec.Monitored)
			assert.False(t, *m.Spec.Monitored)
			assert.Empty(t, m.Status.Downloads, "%s is being downloaded", m.Name)
		}
	}
	for _, id := range []int64{tmdbstub.CrowdPoor, tmdbstub.CrowdUnvoted, tmdbstub.CrowdFaint} {
		assert.Nil(t, findMovieByTmdbID(ctx, t, id), "a film the gates turned down was added: %d", id)
	}
}
